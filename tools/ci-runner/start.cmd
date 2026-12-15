@powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0runner.ps1" start %*
@timeout /t 5 >nul
