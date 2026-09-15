param(
  [string]$ContainerName = 'remote-ops-tenant-isolation-test',
  [int]$Port = 55432
)

$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$schema = (Resolve-Path (Join-Path $root '..\offline-staging\schema.sql')).Path
$schemaWsl = ('/mnt/' + $schema.Substring(0,1).ToLower() + $schema.Substring(2)).Replace('\','/')
$migrationDir = Join-Path $root 'cmd\server\migrations'

# This command creates and removes only the explicitly named local container.
wsl -d Debian -u root -- bash -lc "docker rm -f '$ContainerName' >/dev/null 2>&1 || true"
wsl -d Debian -u root -- docker run -d --name $ContainerName -e POSTGRES_PASSWORD=tenant-test -e POSTGRES_DB=tenant_isolation_test -p "127.0.0.1:${Port}:5432" -v "${schemaWsl}:/schema.sql:ro" postgres:16-alpine | Out-Null
try {
  for($i=0; $i -lt 30; $i++) {
    wsl -d Debian -u root -- docker exec $ContainerName pg_isready -U postgres -d tenant_isolation_test 2>$null | Out-Null
    if($LASTEXITCODE -eq 0) { break }
    Start-Sleep -Seconds 1
  }
  if($LASTEXITCODE -ne 0) { throw 'isolated PostgreSQL did not become ready' }
  wsl -d Debian -u root -- docker exec $ContainerName psql -v ON_ERROR_STOP=1 -U postgres -d tenant_isolation_test -f /schema.sql | Out-Null
  Get-ChildItem $migrationDir -Filter '*.sql' | Sort-Object Name | ForEach-Object {
    Get-Content -Raw $_.FullName | wsl -d Debian -u root -- docker exec -i $ContainerName psql -v ON_ERROR_STOP=1 -U postgres -d tenant_isolation_test | Out-Null
    if($LASTEXITCODE -ne 0) { throw "migration failed: $($_.Name)" }
  }
  wsl -d Debian -u root -- docker exec $ContainerName psql -v ON_ERROR_STOP=1 -U postgres -d tenant_isolation_test -Atc "SELECT to_regclass('organization_memberships'),to_regclass('organization_roles'),to_regclass('gateway_assignment_history');"
  # Exercise the HTTP handlers and tenant gates against this separately
  # created local database.  TEST_TENANT_DATABASE_URL is intentionally not
  # DATABASE_URL, so the Go tests refuse an accidental production target.
  $env:TEST_TENANT_DATABASE_URL = "postgres://postgres:tenant-test@127.0.0.1:${Port}/tenant_isolation_test?sslmode=disable"
  Push-Location $root
  try {
    go test ./cmd/server -count=1 -run 'Test(Tenant|GatewayHeartbeat|CrossOrganization|DepartmentTrash)'
    if($LASTEXITCODE -ne 0) { throw 'tenant HTTP integration tests failed' }
  } finally {
    Remove-Item Env:TEST_TENANT_DATABASE_URL -ErrorAction SilentlyContinue
    Pop-Location
  }
} finally {
  wsl -d Debian -u root -- bash -lc "docker rm -f '$ContainerName' >/dev/null 2>&1 || true"
}
