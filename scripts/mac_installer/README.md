# macOS package

`package/` holds what the release workflow (`.github/workflows/release.yml`)
needs to build the macOS `.pkg`. How to install and use the package is in the
[install guide](../../docs/guides/install.md#macos).

On a Mac:

```sh
scripts/mac_installer/package/build.sh <skywire binary> <version> <output.pkg>
```

| File | Purpose |
|---|---|
| `build.sh` | builds the package with `pkgbuild` |
| `postinstall` | runs after each install and update |
| `com.skycoin.skywire.plist` | the launchd service that runs the visor |
| `com.skycoin.skywire.logtrim.plist` | empties the visor log every hour when it is over 50 MB |
| `test.sh` | installs the package and checks the result, for CI only |

The package installs `/usr/local/bin/skywire` and the two plist files. The
`postinstall` script creates `/etc/skywire.conf` if it is missing and runs
`skywire autoconfig`, which updates the config and keeps its key. The service
stays off until the user turns it on. After an update a running service is
restarted.

| What | Where |
|---|---|
| settings | `/etc/skywire.conf` |
| visor config | `/Library/Application Support/Skywire/skywire-config.json` |
| install log | `/Library/Logs/Skywire/install.log` |
| visor log | `/Library/Logs/Skywire/visor.log` |

## The other files

`create_installer.sh` and the files beside it build the older `Skywire.app`
installer. Releases do not use it. Only `make mac-installer` still calls it.
