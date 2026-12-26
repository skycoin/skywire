# DMSG Client Types

Skywire components connect to the DMSG network in two ways. This document
explains both and says which component uses which.

## Services: a direct client

**Used by:** the deployment services (transport discovery, route finder, service
discovery, address resolver, config service).

The direct client (`direct.NewClient`) is an in-memory implementation of
`disc.APIClient`. It holds a list of DMSG server entries and connects with them,
without asking the discovery service first. `dmsgboot.BootstrapDmsg` sets it up:

```go
directDClient := direct.NewClient(direct.GetAllEntries(keys, servers), log)
dClient := dmsgclient.NewFallbackDiscClient(directDClient, httpDiscClient, log)
dmsgDC := dmsg.NewClient(pk, sk, dClient, config)
```

- **Server list up front**: the servers come from the service's config or from
  the embedded deployment set. The list is refreshed from discovery every 10
  minutes.
- **Lookups fall back to discovery**: an entry that is not in memory is asked
  from DMSG discovery.
- **No registration**: the service does not post an entry of its own, so it does
  not appear in discovery as a client.
- **Serves HTTP over DMSG**: a service answers at `dmsg://<service-pk>:80` to
  any DMSG client that knows its public key.

Source: `pkg/dmsg/direct/client.go`, `pkg/dmsg/direct/entries.go`,
`pkg/dmsg/dmsgboot/bootstrap.go`.

## Visors: a registered client

**Used by:** visors.

The visor's client registers in DMSG discovery and keeps its entry up to date,
so that other nodes can find it:

```go
// pkg/visor/init_dmsg.go, initDmsg
httpC := &http.Client{}
dmsgC := dmsgc.New(pk, sk, ebc, &dmsgConf, httpC, dClient, directOnly, masterLogger)
```

- **Registers in discovery**: the entry names the servers that the visor is
  connected to.
- **Two ways**: other nodes can look the visor up, and the visor can look them
  up.
- **Seeded from the config**: `initDmsgHTTP` fills a direct client with the
  servers from the config and the cache and with the keys of the services. The
  visor can therefore reach them before the first discovery lookup.
- **One client per key**: requests to `dmsg://` addresses use the same DMSG
  client. A DMSG server keeps one session for each public key, so a second
  client with the visor's key would push the first one out.
- **Serves HTTP over DMSG**: the visor's own web server answers on port 80, see
  [visor logs](visor-logging-access.md).

Source: `pkg/dmsg/dmsgc/dmsgc.go`, `pkg/dmsg/disc/client.go` (`NewHTTP()`),
`pkg/visor/init_dmsg.go`, `pkg/dmsg/dmsghttp/http_transport.go`.

## Summary

| Component | Client | Registers in discovery | Found by | Serves HTTP over DMSG |
|---|---|---|---|---|
| Services | Direct, with fallback to discovery | No | Its known public key | Yes (port 80) |
| Visor | Registered | Yes | Discovery lookup | Yes (port 80) |
