@powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0runner.ps1" stop %*
@timeout /t 5 >nul
