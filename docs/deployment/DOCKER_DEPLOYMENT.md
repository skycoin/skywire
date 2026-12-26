# Skywire Docker Deployment

This document describes deploying skywire services using Docker Compose.

For systemd / direct-on-host deployment see [DEPLOYMENT_SYSTEMD.md](DEPLOYMENT_SYSTEMD.md). For Kubernetes notes (illustrative — no production K8s deployment exists today) see [KUBERNETES_DEPLOYMENT.md](KUBERNETES_DEPLOYMENT.md).

All services use the `skycoin/skywire:test` Docker image, which contains the unified skywire binary.

## Prerequisites

- Docker and Docker Compose
- A server with a public IP address
- For the STUN server: **two distinct public IP addresses** bound to the server's network interfaces (see [STUN Server](#stun-server))

### Minimum Server Specifications

- **CPU**: 2+ cores
- **RAM**: 4 GB minimum, 8 GB recommended
- **Storage**: 40 GB SSD
- **Network**: Public IPv4 address with unrestricted UDP (for STUN and SUDPH)
- **Ports**: The following ports must be accessible:
  - TCP: 9090 (dmsg discovery, configurable via `.env`)
  - UDP: 30178 (address resolver SUDPH), 3478-3479 (STUN)
  - TCP: 30081+ (dmsg servers)

## Services Overview

The compose file defines the following services:

| Service | Command | Default Port | Dependencies | Description |
|---------|---------|-------------|--------------|-------------|
| address-resolver | `svc ar` | 30178 (UDP) | redis, dmsg-discovery | Resolves visor addresses for STCPR/SUDPH transports |
| conf-service | `svc confbs` | none | none | Config bootstrap server for visor configuration |
| dmsg-discovery | `dmsg disc` | 9090 (TCP) | redis | DMSG discovery server |
| dmsg-server | `dmsg server start` | 8080 (internal) | none | DMSG relay server |
| route-finder | `svc rf` | none | redis, dmsg-discovery, transport-discovery | Finds routes between visors |
| service-discovery | `svc sd` | none | redis, dmsg-discovery | Service discovery (VPN servers, etc.) |
| setup-node | `svc sn` | none | dmsg-discovery | Route setup node |
| transport-discovery | `svc tpd` | none | redis, dmsg-discovery | Transport discovery and registration |
| transport-setup | `svc tps` | none | none | Transport setup service |
| stun | `svc stun` | 3478, 3479 | none | STUN server for NAT detection |
| geoip | `svc ip` | configurable | none | GeoIP service (embedded database) |
| redis | redis image | 6379 | none | Key-value store for service state |
| skywire-visor | `visor` | none | most services | Optional deployment visor |

A service that has a secret key serves over dmsg, at `dmsg://<service-pk>:80`,
and opens no HTTP port. Only dmsg discovery also publishes HTTP, because dmsg
servers and clients need it before they have dmsg. Add `--mode dual` to a
service and map its port if it must answer plain HTTP too.

## Configuration

### Environment File (.env)

All configuration is done through a `.env` file in the same directory as `compose.yaml`. A template is provided as `env.template` — copy it and fill in the values:

```
cp env.template .env
```

The `.env` file contains:
- Service and pprof ports
- Secret keys for each service (generate with `skywire cli config gen-keys`)
- Redis credentials
- Public keys allowed to deregister entries
- DMSG server configuration

### Key Generation

Generate a keypair for each service:

```
skywire cli config gen-keys
```

Each service that accepts `--sk` needs its own unique secret key.

### Config Bootstrapper

The config bootstrapper (`svc confbs`) serves deployment configuration to visors. It reads from a `config.json` file mounted at `/etc/skywire/config.json`. This file should contain the deployment's service URLs, STUN server addresses, and other configuration that visors need.

### DMSG Server Configuration

Each dmsg server requires its own `config.json` with a unique keypair. Generate with:

```
skywire dmsg server config gen -o dmsg-server-config.json
```

Update the `public_address` and `discovery` fields to match your deployment. Mount the config directory as a volume in the compose file.

The dmsg server needs no Redis. If an old config has the fields `enable_dht`,
`redis_addr` or `persist_path`, remove them. Nothing reads them.

### Setup Node Configuration

The setup node requires a config file with a keypair and DMSG/transport discovery endpoints. Generate with:

```
skywire cli config gen --sn
```

## STUN Server

The STUN server implements RFC 3489 NAT type detection and **requires two distinct public IP addresses bound locally** on the server.

### Why Two IPs?

STUN NAT detection works by having the server respond from different IP addresses. The server binds four UDP sockets:
- primary IP : primary port (3478)
- primary IP : alt port (3479)
- secondary IP : primary port (3478)
- secondary IP : alt port (3479)

Both IPs must be configured on the server's network interfaces (`ip addr` should show both).

### Configuration

The STUN container uses `network_mode: "host"` to bind directly to the host's network interfaces:

```yaml
stun:
  container_name: stun
  image: "skycoin/skywire:test"
  network_mode: "host"
  restart: always
  command:
    - svc
    - stun
    - --primary-ip
    - "YOUR_PRIMARY_IP"
    - --secondary-ip
    - "YOUR_SECONDARY_IP"
    - --port
    - "3478"
    - --alt-port
    - "3479"
```

Verify your server has two public IPs with `ip addr`. If you only have one, you will need to add a secondary IP through your hosting provider.

### Verifying STUN

After starting the STUN server, verify it is working:

```
# Check that the process is listening
ss -ulnp | grep 3478

```

## GeoIP Service

The GeoIP service (`svc ip`) uses an embedded MaxMind GeoLite2-City database. No external database download is required:

```yaml
geoip:
  command:
    - svc
    - ip
    - --api
    - --addr
    - :${GEOIP_PORT}
    - --pprof
    - :${GEOIP_PPROF}
```

## Address Resolver UDP Port

The address resolver uses UDP port 30178 for hole punching (SUDPH). The port
must be mapped as it is:

```yaml
ports:
  - 30178:30178/udp
```

Visors that reach the address resolver over dmsg learn its UDP address from
`--public-udp-address <public-host>:30178`.

## Deployment

1. Copy `compose.yaml` and your `.env` file to the deployment server
2. Create required config directories and files:
   - `config-bootstrapper/config.json` — config bootstrapper service config
   - `dmsg-server/<name>/config.json` — dmsg server configs
   - `setup-node/config.json` — setup node config
3. Pull the image and start services:

```bash
docker pull skycoin/skywire:test
docker compose up -d
```

4. Check service health:

```bash
docker compose ps
docker compose logs -f --tail 20
```

5. Verify individual services:

```bash
curl http://localhost:9090/health    # dmsg-discovery
skywire dmsg curl dmsg://<service-pk>:80/health    # any other service
```

## Reverse Proxy

Put dmsg discovery behind a reverse proxy with TLS. Example for Caddy:

```
dmsgd.skywire.example.com {
  reverse_proxy http://127.0.0.1:9090
}
```

The other services need one only when they run with `--mode dual`. The STUN
server and the address resolver's UDP port are not HTTP services and cannot be
proxied.

## Troubleshooting

### STUN server restart loop
- Check `docker logs stun` — usually a port conflict with another process (e.g. old coturn)
- Run `ss -ulnp | grep 3478` to find conflicting processes

### SUDPH handshake timeout
- Verify the AR UDP port mapping is `30178:30178/udp`
- Check `docker logs address-resolver` for incoming UDP traffic
- Test UDP reachability: `echo "test" | nc -u -w5 <ar-host> 30178`

### Services not starting
- Check `.env` file exists and has all required variables
- Check `docker compose logs <service-name>`
- Verify redis is healthy: `docker compose ps`
