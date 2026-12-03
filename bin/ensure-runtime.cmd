@echo off
setlocal
set "ROOT=%~dp0.."
if exist "%ROOT%\runtime\node.exe" goto run
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0ensure-runtime.ps1" || exit /b 1
:run
"%ROOT%\runtime\node.exe" "%ROOT%\bin\gooddy-acp.js" %*
