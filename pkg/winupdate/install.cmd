@echo off
rem Written and started by the visor. It runs the installer kept beside it
rem after the visor has stopped, then starts Skywire again. The installer itself
rem stops and starts the service, which SKYWIRE_SERVICE names.
cd /d "%~dp0"
"%SystemRoot%\System32\ping.exe" -n 11 127.0.0.1 >nul
"%SystemRoot%\System32\msiexec.exe" /i "%~dp0skywire-installer.msi" /qn /norestart /l*v "%~dp0install.log"
set "result=%errorlevel%"
>"%~dp0result.txt" echo %result%
del "%~dp0skywire-installer.msi"
if defined SKYWIRE_SERVICE goto service
cd /d "%~dp0.."
start "Skywire" "%SystemRoot%\System32\cmd.exe" /c skywire.bat
exit /b

:service
rem After a failure a new start of the visor shows it on the page.
if not "%result%"=="0" "%SystemRoot%\System32\net.exe" stop %SKYWIRE_SERVICE%
"%SystemRoot%\System32\net.exe" start %SKYWIRE_SERVICE%
