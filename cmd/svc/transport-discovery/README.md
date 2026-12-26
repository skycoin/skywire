# Transport Discovery

The transport discovery holds the list of all transports between visors, with
their bandwidth, latency and uptime.

## Running

```bash
docker run -p 6379:6379 -d redis
skywire svc tpd --redis redis://localhost:6379
curl http://localhost:9091/all-transports
```

It listens on `:9091`. Run the tests with:

```bash
go test ./pkg/deployment/tpd/... -race
```

## API endpoints

These need a request signed by the visor (`SW-Public`, `SW-Nonce` and `SW-Sig`
headers):

| Method and path | Purpose |
|---|---|
| `GET /transports/id:{id}` | one transport |
| `GET /transports/edge:{pk}` | transports of one visor |
| `POST /transports/` | register transports |
| `POST /v3/transports/` | register transports, without a signature per entry |
| `DELETE /transports/id:{id}` | delete a transport |
| `POST /transports/delete-batch` | delete several |
| `GET /v4/update` | heartbeat of a visor |

These are public:

| Method and path | Purpose |
|---|---|
| `GET /all-transports` | all transports |
| `GET /all-transports/stats` | numbers for the whole network |
| `GET /all-transports/per-key-stats` | numbers for every visor |
| `GET /v3/transports/edge:{pk}` | transports of one visor |
| `POST /transports/edges` | transports of several visors |
| `GET /transports/stats/{pk}` | numbers for one visor |
| `GET /metric`, `/metric/visor/{pks}` | combined bandwidth and latency |
| `GET /metrics`, `/metrics/{ids}`, `/metrics/visor/{pks}` | bandwidth and latency per transport |
| `GET /metrics/uptime`, `/metrics/uptime/{ids}`, `/metrics/uptime/visor/{pks}` | transport uptime |
| `GET /uptimes`, `/uptimes/transports` | uptime of visors and of transports |
| `GET /versions`, `/versions/{pks}` | visor versions |
| `GET /bandwidth/transport/{id}`, `/bandwidth/visor/{pk}` | older form of the bandwidth data |
| `GET /security/nonces/{pk}` | nonce for the next signed request |
| `GET /health` | build, start time and dmsg address |

`/` is a page with charts and `/graph` a drawing of the network.
`DELETE /transports/deregister` is for whitelisted keys only.
