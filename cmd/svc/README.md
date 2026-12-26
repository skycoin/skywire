# skywire svc

`skywire svc` runs the services of a Skywire deployment. A visor does not need
them, because it uses the services of the network it is configured for. To run
your own network, start with the
[custom deployment guide](../../docs/guides/custom-deployment.md).

| Command | Service |
|---|---|
| `ar` | [address resolver](address-resolver/README.md) |
| `confbs` | [config bootstrapper](config-bootstrapper/README.md) |
| `ip` | [GeoIP lookup](geoip/README.md) |
| `rf` | [route finder](route-finder/README.md) |
| `sd` | service discovery |
| `sn` | route setup node |
| `stun` | STUN server |
| `tpd` | [transport discovery](transport-discovery/README.md) |
| `tps` | transport setup node |
| `se` | [environment generator for tests](sw-env/README.md) |

The [command reference](../../docs/skywire/svc/README.md) has the flags of
each command, and lists `conf` and `run` too. It is generated with
`skywire doc`.
