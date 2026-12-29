@echo off
rem Starts the visor. The desktop and Start menu icons run this file.
rem Keep it plain ASCII with CRLF line ends, see skywire-autoconfig.bat.

rem When a service runs, of the computer or of this user, the icon only shows its page and
rem a tray icon. A second visor cannot run. skywirew.exe opens no window.
"%~dp0skywire.exe" service status >nul 2>&1
if not errorlevel 1 goto service_runs
"%~dp0skywire.exe" service status --user >nul 2>&1
if errorlevel 1 goto no_service
:service_runs
start "" "%~dp0skywirew.exe" visor --systray-only
start "" http://127.0.0.1:8000
exit /b
:no_service

rem fltmc works only for an administrator. The argument stops an endless restart.
fltmc >nul 2>&1
if not errorlevel 1 goto admin
if "%~1"=="elevated" goto no_admin
echo Requesting administrator privileges...
powershell -NoProfile -Command "Start-Process cmd -ArgumentList '/c \"\"%~f0\" elevated\"' -Verb RunAs"
exit /b

:no_admin
echo Skywire needs administrator privileges and did not get them.
pause
exit /b 1

:admin
cd /d "%~dp0"

echo(
echo        ########################################################################
echo        #                                                                      #
echo        #                     Welcome to Skywire [Windows]                     #
echo        #                                                                      #
echo        #    - The hypervisor UI is at http://127.0.0.1:8000                   #
echo        #    - The logs are in local\logs in the folder of Skywire.             #
echo        #    - Ctrl+C stops Skywire.                                           #
echo        #                                                                      #
echo        ########################################################################
echo(

if not exist "local\logs\" mkdir "local\logs" >nul 2>&1
if exist "wintun.dll" move /Y wintun.dll "%SystemRoot%\System32" >nul 2>&1

set "start_time=visor"
for /f %%a in ('powershell -NoProfile -Command "Get-Date -Format yyyy-MM-dd_HH-mm-ss"') do set "start_time=%%a"

rem A config in the user folder is from an older version or a failed first setup.
rem It replaces the one here, which holds a key too, so keep that file.
if not exist "%USERPROFILE%\skywire-config.json" goto config_set
rem With this file it is the config of the service of this user.
if exist "%LOCALAPPDATA%\Skywire\skywire.conf" goto config_set
if exist "skywire-config.json" move /Y "skywire-config.json" "skywire-config_replaced_%start_time%.json" >nul 2>&1
move /Y "%USERPROFILE%\skywire-config.json" . >nul 2>&1
:config_set

rem This also sets SKYENV for the visor.
call "%~dp0skywire-autoconfig.bat"

rem --browser opens the page once it answers. It would turn on a page that is turned off.
set "page="
findstr /c:"\"hypervisor\":" skywire-config.json >nul 2>&1 && set "page=--browser"
skywire.exe visor -c "skywire-config.json" --systray %page% >> "local\logs\skywire_%start_time%.log"
