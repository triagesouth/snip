@echo off
setlocal
cd /d "%~dp0"
title snip

rem Go and PostgreSQL: use the PATH, fall back to the portable install in %USERPROFILE%\Tools.
where go >nul 2>nul || set "PATH=%USERPROFILE%\Tools\go\bin;%PATH%"
where pg_ctl >nul 2>nul || set "PATH=%USERPROFILE%\Tools\pgsql\bin;%PATH%"
where go >nul 2>nul || (echo Go was not found. Install it from https://go.dev/dl/ & goto :fail)
where pg_ctl >nul 2>nul || (echo PostgreSQL was not found. & goto :fail)

echo Starting the database...
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\dev-db.ps1 start || goto :fail

rem A fixed salt keeps visitor counts correct across restarts. Created once, never committed.
if not exist ".snip-salt" powershell -NoProfile -Command "$b = New-Object byte[] 32; [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b); [Convert]::ToBase64String($b) | Set-Content -NoNewline .snip-salt"
set /p SNIP_SALT=<.snip-salt

rem Asks for a password without showing it. Empty means no password.
set "SNIP_TOKEN="
echo.
echo Choose a password for making changes (press Enter for none):
for /f "usebackq delims=" %%p in (`powershell -NoProfile -Command "$s = Read-Host 'Password' -AsSecureString; [Runtime.InteropServices.Marshal]::PtrToStringBSTR([Runtime.InteropServices.Marshal]::SecureStringToBSTR($s))"`) do set "SNIP_TOKEN=%%p"
if defined SNIP_TOKEN (echo Password set.) else (echo No password, anyone on this PC can make changes.)

set "SNIP_DATABASE_URL=postgres://snip@localhost:5433/snip"

echo.
echo Building the server...
pushd server
go build -o snip.exe . || (popd & goto :fail)
popd

rem Second window for the command line tool. It inherits the password from this one.
start "snip cli" /d "%~dp0cli" cmd /k "echo Create a link:  python snip_cli.py new https://example.com && echo List links:     python snip_cli.py ls && echo."

echo.
echo snip is running on http://127.0.0.1:8080
echo Stop it with Ctrl+C, the database is stopped afterwards.
echo.
server\snip.exe

echo Stopping the database...
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\dev-db.ps1 stop
goto :eof

:fail
echo.
echo Something went wrong, see the messages above.
pause
