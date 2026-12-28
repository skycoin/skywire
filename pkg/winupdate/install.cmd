@echo off
rem Written and started by the visor. It runs the installer kept beside it
rem after the visor has stopped, then starts Skywire again.
cd /d "%~dp0"
"%SystemRoot%\System32\ping.exe" -n 11 127.0.0.1 >nul
"%SystemRoot%\System32\msiexec.exe" /i "%~dp0skywire-installer.msi" /qn /norestart /l*v "%~dp0install.log"
>"%~dp0result.txt" echo %errorlevel%
del "%~dp0skywire-installer.msi"
cd /d "%~dp0.."
start "Skywire" "%SystemRoot%\System32\cmd.exe" /c skywire.bat
