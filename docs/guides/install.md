# Installing Skywire

Skywire can be installed by package, downloaded as a release binary, or
compiled from source via `go install` / `go run`.

For a tailored one-liner (platform, mirror, auto-update mechanism,
config flags), use the [install command generator](install-generator.md).

## `go install` or `go run` Skywire (go1.27.5+)

Skywire commands can be executed via `go run`. This prints the list of commands:

```
go run github.com/skycoin/skywire@develop
```

The visor runs the same way:

```
go run github.com/skycoin/skywire@develop cli config gen -r   # generate skywire-config.json, retaining any existing keys
go run github.com/skycoin/skywire@develop visor               # uses skywire-config.json by default
```

By default the bundled apps (vpn, skysocks, skychat, …) run **in-process** —
there are no separate app binaries to install or manage, and `config gen`
produces this config automatically. For most users nothing else is needed.

> Want the visor to launch apps as **separate executables** instead — e.g. to
> run a custom app? See
> [Running apps as external binaries](#running-apps-as-external-binaries) at the
> end of this page.

## Installing Skywire from Release

Releases for Windows & macOS are available from the [release section](https://github.com/skycoin/skywire/releases/).

Install as a package on Debian or Arch Linux: [Package Installation Guide](https://github.com/skycoin/skywire/wiki/Skywire-Package-Installation).

[Binary Releases](https://github.com/skycoin/skywire/releases) for many platforms and architectures are provided if none of the other installation methods are preferred.

### macOS

Each release has a package and a tarball for Apple silicon and for Intel Macs.

```
skywire-<version>-darwin-arm64.pkg
skywire-<version>-darwin-arm64.tar.xz
skywire-<version>-darwin-amd64.pkg
skywire-<version>-darwin-amd64.tar.xz
```

The `.pkg` installs `/usr/local/bin/skywire` and a system service. Like the Linux
packages, it runs `skywire autoconfig` after each install and update. That creates
`/etc/skywire.conf` if it is missing and updates the config with the same key. An
update restarts the service if it runs. The log of the install is
`/Library/Logs/Skywire/install.log`.

The service is off after the first install. See [Skywire as a
service](#skywire-as-a-service) for how to start it, now and at boot.

There is no menu bar or Applications
integration. See [configuration.md](configuration.md) and [visor.md](visor.md).

The binary carries the linker's ad hoc signature, but the `.pkg` is not signed
or notarized. Gatekeeper therefore blocks a double clicked `.pkg`. Allow it in
System Settings, Privacy & Security, with "Open Anyway", or install it from
Terminal.

```
sudo installer -pkg skywire-<version>-darwin-arm64.pkg -target /
```

A tarball downloaded with a browser is quarantined. Unpack it and clear the
flag before running the binary.

```
tar -xf skywire-<version>-darwin-arm64.tar.xz
xattr -d com.apple.quarantine ./skywire
```

These steps are standard macOS behaviour for unsigned downloads. The project
has not tested them on a Mac for this guide.

## Skywire as a service

The packages for Linux, macOS and Windows install a service that runs the visor
without a login. It is off after a first install. An update keeps it as it was.

| | Linux | macOS | Windows |
|---|---|---|---|
| Start | `sudo systemctl start skywire` | `sudo skywire service start` | `sc.exe start skywire` |
| Stop | `sudo systemctl stop skywire` | `sudo skywire service stop` | `sc.exe stop skywire` |
| Restart | `sudo systemctl restart skywire` | `sudo skywire service restart` | `Restart-Service skywire` in PowerShell |
| Status | `systemctl status skywire` | `skywire service status` | `sc.exe query skywire` |
| Start at boot, on | `sudo systemctl enable skywire` | `sudo skywire service enable` | `sc.exe config skywire start= auto` |
| Start at boot, off | `sudo systemctl disable skywire` | `sudo skywire service disable` | `sc.exe config skywire start= demand` |
| Log | `sudo journalctl -u skywire` | `/Library/Logs/Skywire/visor.log` | `local\logs\skywire_service.log` in the install folder |
| Settings | `/etc/skywire.conf` | `/etc/skywire.conf` | `%ProgramData%\Skywire\skywire.conf` |
| Account | root, or the one in `SKYWIRE_USER` | root | LocalSystem |

`skywire service` with `start`, `stop`, `restart`, `status`, `enable` or `disable`
does the same on all three systems. All but `status` need `sudo` on Linux and
macOS. On Windows, open a terminal with "Run as administrator". The service is
also in `services.msc` there, under the name Skywire.

### User level

With `--user` the same commands run the visor as you, without administrator
rights. It starts at your login and not at boot.

```
skywire service start --user
skywire service enable --user
```

| | Linux | macOS | Windows |
|---|---|---|---|
| Config | `~/skywire-config.json` | `~/skywire-config.json` | `%USERPROFILE%\skywire-config.json` |
| Settings | `/etc/skywire.conf` | `~/Library/Application Support/Skywire/skywire.conf` | `%LOCALAPPDATA%\Skywire\skywire.conf` |
| Log | `journalctl --user -u skywire` | `~/Library/Application Support/Skywire/visor.log` | `%LOCALAPPDATA%\Skywire\visor.log` |

macOS and Windows create the config at the first start. On Linux, set
`USRENV=true` in `/etc/skywire.conf`, comment out `PKGENV` and run
`skywire autoconfig` as your user first.

The user unit of the Linux packages up to 1.3.148 does not start, because it asks for
the config of root. This corrects it:

```
mkdir -p ~/.config/systemd/user/skywire.service.d
printf '[Service]\nExecStart=\nExecStart=/usr/bin/skywire visor -us -q http\n' > ~/.config/systemd/user/skywire.service.d/user.conf
systemctl --user daemon-reload
```

On Windows it opens no window, and the VPN client does not work this way, see
[permissions.md](permissions.md).

Only one visor runs at a time. Stop the service of the computer before you start
the one of a user.

## Linux Packages

All Linux packages provide a virtually identical installation, helper scripts, and systemd services regardless of the linux distro.

Consider the [skywire PKGBUILD](https://github.com/skycoin/AUR/blob/main/skywire/PKGBUILD) as a reference for building and installing skywire on any linux distribution.

### Debian packages

Debian packages are maintained for skywire, as well as several build variants for archlinux.

It's recommended to install the debian packages from the apt repo - see the instructions here:

https://deb.skywire.skycoin.com/

### Arch Linux AUR packages

Installing [skywire-bin](https://aur.archlinux.org/packages/skywire-bin) from the AUR will install the release binaries provided by the release section of this repository:
```
yay -S skywire-bin
```

**To build the debian packages using the release binaries:**
```
yay --mflags " -p cc.deb.PKGBUILD " -S skywire-bin
```

Installing [skywire](https://aur.archlinux.org/packages/skywire) from the AUR will compile binaries using the source archive for the latest version release:
```
yay -S skywire
```

Build the skywire Arch Linux package from git sources to the latest commits on the develop branch:
```
yay --mflags " -p git.PKGBUILD " -S skywire
```

### NixOS / Nix flake

Two derivations under [`/nix/`](https://github.com/skycoin/skywire/blob/develop/nix/README.md) — same flavors as the AUR
packages: `skywire` (source build, static-musl, mirrors
`make build-static`) and `skywire-bin` (the upstream release
tarball).

From a checkout:
```
cd nix
nix build .#skywire        # source, static musl
nix build .#skywire-bin    # prebuilt tarball
nix run   .#skywire -- --bv
```

Or as a flake input from elsewhere:
```nix
inputs.skywire.url = "github:skycoin/skywire?dir=nix";
# ...
environment.systemPackages = [ skywire.packages.${system}.skywire ];
```

See the [nix details page](https://github.com/skycoin/skywire/blob/develop/nix/README.md) for the per-arch hash-fill
flow on `skywire-bin`, the visor's `--apps-dir` integration, and
the static-binary sanity check.

## Running apps as external binaries

*Advanced — most users should use the default in-process apps described above.*

By default each app entry in `skywire-config.json` just names the app and its
args, and the visor runs it inside its own process:

```json
{ "name": "skysocks", "auto_start": true, "port": 3 }
```

To launch an app as a **separate executable** instead, the entry adds a
`"binary"` field and prepends the `skywire` subcommand that runs the app to its args:

```json
{ "name": "skysocks", "binary": "skywire", "args": ["app", "skysocks", "serve"], "auto_start": true, "port": 3 }
```

This requires the app binaries to be reachable. Install skywire:

```
go install github.com/skycoin/skywire@develop
```

then either run the visor from the directory containing the binary, or set
`BINPATH='<dir>'` in skywire.conf and run `skywire autoconfig`, so `bin_path`
points at the directory holding the app binaries. A custom app must have its binary present in `bin_path`.

## Docker

For docker-specific documentation, see the [Docker guide](docker.md).
