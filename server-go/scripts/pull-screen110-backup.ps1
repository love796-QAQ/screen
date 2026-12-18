# Encrypted snapshot for the current Windows user. No cleartext file on disk.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Security
$remote = 'root@91.213.189.202'
$dir = Join-Path $HOME 'Documents/Screen91-Backups'
$archive = ssh -o BatchMode=yes $remote 'cd /var/backups/screen110 && ls -1 screen110-*.tar.gz | sort | tail -1'
if ($LASTEXITCODE -or $archive -notmatch '^screen110-[0-9]{8}T[0-9]{6}Z\.tar\.gz$') { throw 'Missing snapshot' }
$data = ssh -o BatchMode=yes $remote "cd /var/backups/screen110 && sha256sum -c --status $archive.sha256 && base64 -w0 $archive"
if ($LASTEXITCODE -or !$data) { throw 'Backup verification failed' }
$raw = [Convert]::FromBase64String($data)
$sealed = [Security.Cryptography.ProtectedData]::Protect($raw,$null,'CurrentUser')
New-Item -ItemType Directory -Force $dir | Out-Null
$file = Join-Path $dir "$archive.dpapi"
[IO.File]::WriteAllBytes($file,$sealed)
$check = [Security.Cryptography.ProtectedData]::Unprotect([IO.File]::ReadAllBytes($file),$null,'CurrentUser')
if ([Convert]::ToBase64String($check) -cne $data) { throw 'Local backup verification failed' }
Write-Output $file
