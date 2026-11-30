# local postgres for dev, data goes to .pgdata/
#   ./scripts/dev-db.ps1 start | stop | status | reset | psql
# set PG_BIN if postgres isn't on your PATH
param([ValidateSet("start", "stop", "status", "reset", "psql")] [string]$Action = "start")
$ErrorActionPreference = "Stop"

$root = Split-Path -Parent $PSScriptRoot
$data = Join-Path $root ".pgdata"
$port = 5433
$bin = if ($env:PG_BIN) { $env:PG_BIN } else { Split-Path -Parent (Get-Command pg_ctl).Source }
function pg([string]$exe) { Join-Path $bin "$exe.exe" }

function Initialize-Db {
    # trust is ok, it only listens on localhost
    & (pg initdb) -D $data -U snip --auth=trust --encoding=UTF8 --locale=C | Out-Null
    Add-Content (Join-Path $data "postgresql.conf") "`nport = $port`nlisten_addresses = 'localhost'"
}

switch ($Action) {
    "start" {
        if (-not (Test-Path $data)) { Initialize-Db }
        & (pg pg_ctl) -D $data -l (Join-Path $data "server.log") -w start
        $exists = & (pg psql) -p $port -U snip -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname = 'snip'"
        if (-not $exists) { & (pg createdb) -p $port -U snip snip }
        Write-Host "database: postgres://snip@localhost:$port/snip"
    }
    "stop"   { & (pg pg_ctl) -D $data -m fast stop }
    "status" { & (pg pg_ctl) -D $data status }
    "reset" {
        if (Test-Path (Join-Path $data "postmaster.pid")) { & (pg pg_ctl) -D $data -m fast stop }
        Remove-Item -Recurse -Force $data
        Write-Host "removed $data, run 'start' to create a fresh one"
    }
    "psql"   { & (pg psql) -p $port -U snip snip }
}
