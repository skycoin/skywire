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

## Install and run

Double click the installer. Then open the `Skywire` shortcut on the desktop or in
the start menu. It asks for administrator rights, starts the visor and shows a
tray icon. The hypervisor page is at `http://127.0.0.1:8000`.

There is no Windows service. The visor runs until you close it, and it does not
start at boot unless you add the shortcut to the startup items.

## Another folder

The installer window has a `Change` button for the folder. Without the window, run
this in an administrator terminal. The folder must not end with a backslash.

```
msiexec /i skywire-installer.msi /qn INSTALLDIR="D:\Skywire"
```

Updates keep the folder. An install that moves from `C:\Program Files\Skywire` to
another folder takes the config, its key and the data along.

## Files on the machine

| What | Where |
|---|---|
| program | `C:\Program Files\Skywire`, or the folder chosen in the installer |
| visor config | `skywire-config.json` in that folder |
| chats, files, logs | `local` in that folder |
| settings | `%ProgramData%\Skywire\skywire.conf` |
| log of the config step | `%ProgramData%\Skywire\autoconfig-install.log` |

`skywire-autoconfig.bat` runs at each install, update and start. It creates
`skywire.conf` if it is missing and runs `skywire autoconfig`, which updates the
visor config and keeps its key.

Only a new `skywire.conf` gets the Windows defaults, which are a hypervisor on
and a VPN server off. Later runs keep what you set there.

`autoconfig-test.ps1` checks this in CI.
