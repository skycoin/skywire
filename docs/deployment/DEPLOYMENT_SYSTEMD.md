# Skywire Systemd Deployment

This document describes running the deployment services directly on a host, one
systemd unit for each service.

There are other ways to run a deployment:

- [One visor that runs all services](../guides/custom-deployment.md). This is
  the shortest way, and the config is generated for you.
- [Docker Compose](DOCKER_DEPLOYMENT.md).
- [Kubernetes notes](KUBERNETES_DEPLOYMENT.md), illustrative only.

Every service is a subcommand of the one `skywire` binary. Build it with
`go build .` in the repository root, or [install a package](../guides/install.md).
This document assumes that `skywire` is in the `PATH`.

## Services

| Service | Command | Default HTTP port | Needs Redis |
|---|---|---|---|
| [dmsg discovery](#dmsg-discovery) | `skywire dmsg disc` | 9090 | yes |
| [dmsg server](#dmsg-server) | `skywire dmsg server start` | - | no |
| [transport discovery](#transport-discovery) | `skywire svc tpd` | 9091 | yes |
| [route finder](#route-finder) | `skywire svc rf` | 9092 | yes |
| [address resolver](#address-resolver) | `skywire svc ar` | 9093, UDP 30178 | yes |
| [service discovery](#service-discovery) | `skywire svc sd` | 9098 | yes |
| [route setup node](#route-setup-node) | `skywire svc sn` | - | no |
| transport setup node | `skywire svc tps` | - | no |
| config service, optional | `skywire svc confbs` | 9082 | no |

`skywire svc run -c services.json` runs several of them in one process.

One Redis instance can back every service. Install it and start its unit, which
may be called `valkey.service`.

### Listeners

A service that has a secret key serves over dmsg, at `dmsg://<service-pk>:80`.
It does not open its HTTP port. Dmsg discovery is the exception: it serves both,
because dmsg servers and clients need it before they have dmsg. Use `--mode
dual` on another service to open its HTTP port too.

## Keys

Each service needs a key pair of its own. The first line of the output is the
public key and the second line is the secret key:

```
skywire cli config gen-keys > tpd-keys.txt
skywire svc tpd --sk $(tail -n1 tpd-keys.txt)
```

The `svc` services that take `--sk`, and dmsg discovery, also take
`--keyfile <path>`. The service then reads the secret key from that
file and generates it when the file is missing. The key does not appear in
the process list.

## dmsg discovery

```
skywire cli config gen-keys > dmsgd-keys.txt
skywire dmsg disc --addr ":9090" --redis "redis://localhost:6379" --sk $(tail -n1 dmsgd-keys.txt)
```

## dmsg server

Generate a config:

```
skywire dmsg server config gen -o dmsg-config.json
```

Then change these fields:

- `discovery`: the address of your dmsg discovery.
- `public_address`: the public IP address and port that clients dial. Forward
  the port if the host is behind a router.

The defaults are `:8081` for `local_address` and `:8082` for
`health_endpoint_address`. Start it:

```
skywire dmsg server start dmsg-config.json
```

## transport discovery

```
skywire cli config gen-keys > tpd-keys.txt
skywire svc tpd --redis "redis://localhost:6379" --dmsg-disc "http://127.0.0.1:9090" --sk $(tail -n1 tpd-keys.txt)
```

## route finder

```
skywire cli config gen-keys > rf-keys.txt
skywire svc rf --redis "redis://localhost:6379" --dmsg-disc "http://127.0.0.1:9090" --sk $(tail -n1 rf-keys.txt)
```

## address resolver

UDP port 30178 must be reachable from the internet. Change it with `--udp-addr`.
Visors that reach the address resolver over dmsg learn its UDP address from
`--public-udp-address`, so set that to the public host and port.

```
skywire cli config gen-keys > ar-keys.txt
skywire svc ar --redis "redis://localhost:6379" --public-udp-address "ar.example.com:30178" --dmsg-disc "http://127.0.0.1:9090" --sk $(tail -n1 ar-keys.txt)
```

## service discovery

```
skywire cli config gen-keys > sd-keys.txt
skywire svc sd --redis "redis://localhost:6379" --dmsg-disc "http://127.0.0.1:9090" --sk $(tail -n1 sd-keys.txt)
```

## route setup node

Generate a config, change its `dmsg.discovery` and `transport_discovery` to
those of your deployment, and start it:

```
skywire cli config gen --sn -o sn-config.json
skywire svc sn sn-config.json
```

## Point visors at the deployment

The binary contains the addresses of the production deployment. To use another
one, write a services-config file and set `SKYDEPLOY` to its path, for the
command that generates the config and for the visor:

```
export SKYDEPLOY=/path/to/services-config.json
skywire cli config gen -o skywire-config.json
skywire visor -c skywire-config.json
```

[`deployment/services-config.json`](https://github.com/skycoin/skywire/blob/develop/deployment/services-config.json)
shows the format. Everything is under the key `prod`: `dmsg_servers`, one
`<service>_dmsg` address for each service, `route_setup_nodes`,
`transport_setup`, `stun_servers` and the rest. Every service and every visor of
the deployment must use the same file. `skywire svc conf` prints the file that
the binary uses.

[Join a visor](../guides/custom-deployment.md#join-a-visor) explains the same
for a packaged install.

## A systemd unit

One unit for each service, for example:

```
[Unit]
Description=Skywire transport discovery
After=network-online.target redis.service
Wants=network-online.target

[Service]
ExecStart=/usr/bin/skywire svc tpd --redis redis://localhost:6379 --dmsg-disc http://127.0.0.1:9090 --keyfile /etc/skywire/tpd.key
Restart=always

[Install]
WantedBy=multi-user.target
```

## HTTP names

Dmsg discovery can stand behind a reverse proxy with TLS. With
[Caddy](https://caddyserver.com/):

```
dmsgd.example.com {
  reverse_proxy http://127.0.0.1:9090
}
```

The other services need this only when they run with `--mode dual` and something
has to reach them over plain HTTP.
