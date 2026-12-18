# Windows DPAPI, scoped to the current user. Stream directly from SSH.
param([string]$RestoreFile, [string]$OutputArchive)
$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Security
function Read-ScreenArchive([string]$Path,[string]$Output) {
  $r=[IO.BinaryReader]::new([IO.File]::OpenRead($Path))
  $hash=[Security.Cryptography.SHA256]::Create()
  $dest=$null
  try {
    $expected=$r.ReadString()
    if ($Output) { $dest=[IO.File]::Open($Output,[IO.FileMode]::CreateNew) }
    while ($r.BaseStream.Position -lt $r.BaseStream.Length) {
      $n=$r.ReadInt32()
      if ($n -le 0 -or $n -gt 2100000) {throw 'Invalid block'}
      $part=[Security.Cryptography.ProtectedData]::Unprotect($r.ReadBytes($n),$null,'CurrentUser')
      $null=$hash.TransformBlock($part,0,$part.Length,$null,0)
      if ($dest) {$dest.Write($part,0,$part.Length)}
    }
    $null=$hash.TransformFinalBlock([byte[]]::new(0),0,0)
    if ([BitConverter]::ToString($hash.Hash).Replace('-','') -ne $expected) {throw 'Archive digest mismatch'}
    if ($Output) {[IO.File]::WriteAllText("$Output.sha256","$expected  $([IO.Path]::GetFileName($Output))") }
  } finally {if ($dest){$dest.Dispose()};$hash.Dispose();$r.Dispose()}
}
if ($RestoreFile) {Read-ScreenArchive $RestoreFile $OutputArchive;return}
$dir=Join-Path $HOME 'Documents/Screen91-Backups'
New-Item -ItemType Directory -Path $dir -Force|Out-Null
$remote='root@91.213.189.202'
$line=ssh -o BatchMode=yes $remote 'cd /var/backups/screen110-full && cat "$(ls -1 screen110-full-*.tar.gz.sha256 | sort | tail -1)"'
if ($LASTEXITCODE -or $line -notmatch '^([a-f0-9]{64})  (screen110-full-\d{8}T\d{6}Z\.tar\.gz)$'){throw 'No verified snapshot'}
$digest=$Matches[1]
$name=$Matches[2]
$file=Join-Path $dir "$name.blocks"
if (Test-Path -LiteralPath $file){Read-ScreenArchive $file '';Write-Output $file;return}
$tmp="$file.$PID.tmp"
$psi=[Diagnostics.ProcessStartInfo]::new('ssh',"-T -o BatchMode=yes $remote cat /var/backups/screen110-full/$name")
$psi.UseShellExecute=$false
$psi.RedirectStandardOutput=$true
$psi.CreateNoWindow=$true
$p=[Diagnostics.Process]::Start($psi)
$w=[IO.BinaryWriter]::new([IO.File]::Open($tmp,[IO.FileMode]::CreateNew))
try {
  $w.Write([string]$digest)
  $s=$p.StandardOutput.BaseStream
  $buffer=[byte[]]::new(1048576)
  do {
    $n=0
    while($n -lt $buffer.Length){
      $k=$s.Read($buffer,$n,$buffer.Length-$n)
      if(!$k){break}
      $n+=$k
    }
    if (!$n){break}
    $data=[byte[]]::new($n)
    [Array]::Copy($buffer,$data,$n)
    $sealed=[Security.Cryptography.ProtectedData]::Protect($data,$null,'CurrentUser')
    $w.Write([int]$sealed.Length)
    $w.Write($sealed)
  } while ($n -eq $buffer.Length)
  $p.WaitForExit()
  if($p.ExitCode){throw 'Download failed'}
} finally {$w.Dispose();$p.Dispose()}
Read-ScreenArchive $tmp ''
[IO.File]::Move($tmp,$file)
Write-Output $file
