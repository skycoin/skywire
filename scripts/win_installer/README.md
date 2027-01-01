# Windows installer

These files build `skywire.msi`. Releases build it in
`.github/workflows/release.yml`.

## Build

You need a Windows machine with
[.NET Framework 3.5 SP1](https://dotnet.microsoft.com/en-us/download/dotnet-framework/thank-you/net35-sp1-web-installer).
The script downloads the release, WiX and wintun by itself. Clone the repository
on the partition that holds Windows, and use a terminal without administrator
rights.

```
make win-installer-latest
make win-installer CUSTOM_VERSION=v1.3.143
```

Both build an installer for amd64 and one for 386.

`script.ps1` also takes the path of your own `skywire.exe` as third argument, with
`skywirew.exe` beside it. `skywirew.exe` starts Skywire without a console window. Build
it with `go build -ldflags "-H windowsgui" ./cmd/skywirew`. Releases before 1.3.149
do not have it, so build their installer from their own tag.

## Install and run

Double click the installer. Then open the `Skywire` shortcut on the desktop or in
the start menu. It asks for administrator rights, starts the service and shows a
tray icon. Then it opens the hypervisor page at `http://127.0.0.1:8000`.

The service runs until the computer shuts down or you click `Stop Skywire` in the tray
menu. `Close this icon` leaves it running. `Start with the computer` starts it at each boot.

## Service

The installer registers a service named `skywire`. It is off after a first install,
as on Linux. Run these in an administrator terminal:

```
skywire service start
skywire service stop
skywire service enable
skywire service disable
```

`enable` starts it at each boot. `sc.exe`, `Start-Service` and `services.msc` work
too. After `enable` the tray icon also comes at each login, and the task manager can
turn it off. While the service runs, the shortcut opens its page and a tray icon and does
not start a second visor. The tray menu can start and stop the service, and turn its start
with the computer on and off. Windows asks for administrator rights then.

`skywire.bat` in the install folder still runs the visor in a window, without the service.

An update stops the service and starts it again only if it ran before. It keeps the
start at boot on or off. It also opens the tray icon again for each user who had it open.
An uninstall removes the service.

The service runs as LocalSystem, because the VPN needs to create adapters and
routes. The installer therefore lets only administrators write to the install folder
and to `%ProgramData%\Skywire`, and only they can read the config with its key.

`skywire service start --user` runs the visor as the current user without
administrator rights, and `enable --user` starts it at each login. An update stops
it, and it starts again at the next login.

## Another folder

The installer window has a `Change` button for the folder. Without the window, run
this in an administrator terminal. The folder must not end with a backslash.

```
msiexec /i skywire-installer.msi /qn INSTALLDIR="D:\Skywire"
```

Use a folder of its own for Skywire. The service is not registered when the folder
is the root of a drive or holds files of other programs. A folder named `Skywire` may
hold other files, such as uploads, but no other `.exe` or `.dll`. Do not put it into a home
folder. The owner of that could swap the files that the service runs.

Updates keep the folder. An install that moves from `C:\Program Files\Skywire` to
another folder takes the config, its key and the data along.

## Files on the machine

| What | Where |
|---|---|
| program | `C:\Program Files\Skywire`, or the folder chosen in the installer |
| visor config | `skywire-config.json` in that folder |
| chats, files, logs | `local` in that folder |
| log of the service | `local\logs\skywire_service.log` in that folder |
| settings | `%ProgramData%\Skywire\skywire.conf` |
| log of the config step | `%ProgramData%\Skywire\autoconfig-install.log` |

`skywire-autoconfig.bat` runs at each install, update and start. It creates
`skywire.conf` if it is missing and runs `skywire autoconfig`, which updates the
visor config and keeps its key.

Only a new `skywire.conf` gets the Windows defaults, which are a hypervisor on
and a VPN server off. Later runs keep what you set there.

`autoconfig-test.ps1` checks this in CI, and `service-test.ps1` checks the service.
