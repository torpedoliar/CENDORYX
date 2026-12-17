@echo off
rem Double-click to install the Indonesia basemap package later (revisi pilot item 283).
rem Asks for administrator rights, then for the package folder, and runs
rem setup.ps1 -Mode install-basemap. With an argument the folder is not asked:
rem   Pasang-Peta.cmd -Path D:\Peta\package
setlocal
set "PS=%~dp0Pasang-Peta.ps1"
if not exist "%PS%" (
  echo Pasang-Peta.ps1 tidak ditemukan di %~dp0
  pause
  exit /b 1
)
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%PS%" %*
set "RC=%ERRORLEVEL%"
echo.
pause
exit /b %RC%
