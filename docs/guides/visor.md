# Running `skywire visor`

`skywire visor` hosts apps and is an applications gateway to the
Skywire network. It requires a valid configuration to be provided.

_Note: Root permissions or special capabilities are required for VPN
client and VPN server apps — see [permissions.md](permissions.md)._

Run the visor:
```
skywire visor -c skywire-config.json
```
If the default `skywire-config.json` exists in the current dir, this can be shortened to:
```
skywire visor
```

When running VPN applications, make sure the permissions are configured:
```
skywire visor        # with the capability set (recommended)
sudo skywire visor   # without it
```

`skywire visor` can be run on Windows. The setup requires additional
setup steps specified in the [Windows setup docs](https://github.com/skycoin/skywire/wiki/Windows-Setup)
if not using the windows .msi installer.

## Keep it running

The packages for Linux, macOS and Windows install a service that runs the visor and
restarts it when it stops. [install.md](install.md#skywire-as-a-service) shows how to
start it, now and at boot. On Linux its settings are in `/etc/skywire.conf`. After a
change there, run:

```
sudo skywire autoconfig
```

This generates the config again and restarts the service. [install.md](install.md)
covers the packages, and [configuration.md](configuration.md) the settings.

Without systemd, a loop in a terminal does the same. Start the visor in the
folder that has its config:

```
while true ; do skywire visor ; sleep 5 ; done
```

To follow the development branch, build and generate the config before each
start. First write a settings file and edit it:

```
skywire cli config gen -q > skywire.conf
```

Then start the loop:

```
while true ; do go install github.com/skycoin/skywire@develop && SKYENV=./skywire.conf skywire cli config gen -r && skywire visor ; sleep 5 ; done
```

`go install` puts the binary in `$(go env GOPATH)/bin`, which must be in your
`PATH`. From a checkout of the repository, `scripts/dev-visor-loop.sh` does all
of this and keeps the logs of a crash.

## Transport setup

_Note: an app sets up the transports it needs when it connects. You should not need to do this by hand._

A transport is a direct link between two visors. [transports.md](transports.md)
explains the types and the commands.

The visor prefers the types in this order: `stcpr`, `squicr`, `sudph`, `stcp`, `swtr`, `swsr`, `webrtc`, `dmsg`. `routing.transport_preference` in the config changes the order.

Transports can be manually created. Existing suitable transports will be automatically used by client applications when they are started.

To create a transport, first copy the public key of an online visor from the uptime data:
```
skywire cli ut -o
```
or service discovery:
```
skywire cli vpn list #list vpn server keys
skywire cli proxy list #list proxy server keys
```

Add the transport:
```
skywire cli tp add -t <transport-type> <public-key>
```

View established transports:
```
skywire cli tp
```

Remove a transport:
```
skywire cli tp rm -i <transport-id>
```

## Files the visor creates

The visor keeps its state in the `local_path` of its config. That is
`/opt/skywire/local` for a package install and `./local` otherwise. Not every
file is there on every visor.

```
├── skywire-config.json
└── local
    ├── apps-pid.txt           process IDs of the apps
    ├── node-info.json         the reward survey
    ├── reward.txt             the reward address
    ├── <app>_log.db           log of an app
    ├── stats.db               bandwidth and latency history
    ├── uptime.db              uptime history
    ├── forwarded_ports.json   ports from `skywire cli serve`
    ├── dmsg_servers.json      dmsg servers seen last
    ├── skychat                messages and contacts of skychat
    └── log                    log files
```

Some of these files are served to the survey whitelist of the deployment, see
[the dmsghttp logserver](https://github.com/skycoin/skywire/wiki/DMSGHTTP-logserver).
