# DMSG end-to-end tests

These tests start a small dmsg network with Docker Compose and run
`skywire dmsg curl` and `skywire dmsg web srv` against it. The network is a redis,
a dmsg discovery, a dmsg server and a client container, on ports 6380, 9090 and
8080 of the host.

CI does not run these tests. It runs the
[IPv6 test](#ipv6-test) below. `docker/dmsg/docker-compose.e2e.yml` builds its
images from `docker/dmsg-discovery.dockerfile`, `docker/dmsg-server.dockerfile`
and `docker/dmsg-client.dockerfile`.

## Running

From the root of the repository:

```bash
docker compose -f docker/dmsg/docker-compose.e2e.yml up -d --build
go test -v ./internal/dmsg-e2e/
docker compose -f docker/dmsg/docker-compose.e2e.yml down -v
```

The build tag `no_ci` leaves the tests out.

## Tests

| Test | Checks |
|---|---|
| `TestDiscoveryIsRunning`, `TestDmsgServerIsRunning` | the containers run |
| `TestDiscoveryHealth` | the discovery answers |
| `TestDiscoveryHasServer` | the server is registered |
| `TestDmsgCurl_DirectClient` | curl without a discovery |
| `TestDmsgCurl_HTTPDiscovery` | curl with a discovery over HTTP |
| `TestDmsgCurl_SpecificServer` | curl through a named server |
| `TestDmsgCurl_DiscoveryOverDmsg` | curl to the discovery itself |
| `TestHTTPServerOverDmsg` | a web server behind `dmsg web srv` |

New tests go into `e2e_test.go`. `TestEnv` runs commands in the containers.

## IPv6 test

`.github/workflows/test-ipv6.yml` runs this one:

```bash
docker build -f docker/skywire-dmsg-e2e.dockerfile -t skywire-dmsg-e2e:local .
docker compose -f docker/dmsg/docker-compose.e2e-v6.yml up -d --wait
bash docker/dmsg/scripts/assert-ipv6-e2e.sh
docker compose -f docker/dmsg/docker-compose.e2e-v6.yml down -v
```

The script checks that the discovery and the server answer over IPv6, and that a
client completes a full handshake with the server over IPv6.
