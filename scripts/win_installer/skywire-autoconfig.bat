@echo off
rem Writes skywire.conf and the visor config, as the Linux packages do. The MSI runs
rem it after the install, before PATH is set, and skywire.bat runs it at each start.
rem
rem Keep both scripts plain ASCII with CRLF line ends. Otherwise cmd loses its place
rem in the file on a Windows with a multibyte character set, such as Chinese.

cd /d "%~dp0"

rem The file is outside of Program Files, so an upgrade keeps it.
set "SKYENV=%ProgramData%\Skywire\skywire.conf"
if not exist "%ProgramData%\Skywire\" mkdir "%ProgramData%\Skywire" >nul 2>&1

rem The MSI ignores a failure here. The log tells what happened, and which version ran.
set "SKYLOG=%ProgramData%\Skywire\autoconfig-install.log"
echo(>> "%SKYLOG%"
echo ===== skywire-autoconfig %DATE% %TIME% =====>> "%SKYLOG%"
"%~dp0skywire.exe" --version >> "%SKYLOG%" 2>&1

rem Closes the folders for changes by normal users, then registers the service. It is
rem done again at the end for the files made here.
"%~dp0skywire.exe" service installer register >nul 2>&1

rem An install into another folder takes the config and the data of the old one along.
rem The config goes last, because it ends this step.
set "SKYOLD=%ProgramFiles%\Skywire"
if exist "skywire-config.json" goto data_here
if not exist "%SKYOLD%\skywire-config.json" goto data_here
echo moving the data from "%SKYOLD%" to "%CD%">> "%SKYLOG%"
for %%D in (local contacts mail dmsg-async) do if exist "%SKYOLD%\%%D\" robocopy "%SKYOLD%\%%D" "%%D" /E /MOVE /R:2 /W:2 /NFL /NDL /NP >> "%SKYLOG%" 2>&1
if exist "%SKYOLD%\users.db" move /Y "%SKYOLD%\users.db" . >> "%SKYLOG%" 2>&1
move /Y "%SKYOLD%\skywire-config.json" . >> "%SKYLOG%" 2>&1
:data_here

rem Only a new file gets these defaults. Later runs keep what the user set.
set "SKYDEFAULTS="
if exist "%SKYENV%" goto conf_exists
set "SKYDEFAULTS=--ishv --no-vpnserver"
"%~dp0skywire.exe" cli config gen -pqQ "%SKYENV%" >> "%SKYLOG%" 2>&1
:conf_exists

rem A first setup that failed can leave a file for the user mode. The config would then
rem get a new key in the user folder at each start, where skywire.bat does not look.
findstr /b "PKGENV=" "%SKYENV%" >nul 2>&1
if not errorlevel 1 goto mode_set
powershell -NoProfile -Command "$f = $env:SKYENV; $t = [IO.File]::ReadAllText($f) -replace '(?m)^USRENV=', '#USRENV='; [IO.File]::WriteAllText($f, $t.TrimEnd() + [Environment]::NewLine + 'PKGENV=true' + [Environment]::NewLine)" >> "%SKYLOG%" 2>&1
:mode_set

"%~dp0skywire.exe" autoconfig %SKYDEFAULTS% >> "%SKYLOG%" 2>&1
echo ----- autoconfig exit %ERRORLEVEL% ----->> "%SKYLOG%"
"%~dp0skywire.exe" service installer register >nul 2>&1
rem Starts the service when an update had stopped it.
"%~dp0skywire.exe" service installer resume >nul 2>&1
