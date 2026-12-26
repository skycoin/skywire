# skywire app skychat

[← skywire app](../README.md)

```
┌─┐┬┌─┬ ┬┌─┐┬ ┬┌─┐┌┬┐
└─┐├┴┐└┬┘│  ├─┤├─┤ │ 
└─┘┴ ┴ ┴ └─┘┴ ┴┴ ┴ ┴
```

## Usage

```
skywire app skychat
```

## Flags

```
      --addr string                   address to bind. ":PORT" binds localhost only; use "*:PORT" or "0.0.0.0:PORT" for all interfaces (default "127.0.0.1:8001")
  -c, --config string                 path to skywire.json — only the sk field is read, for TCP-direct / CXO identity
      --cxo                           enable CXO-backed messaging over native TCP (no dmsg): publish outbound to your CXO feed, subscribe to --cxo-peer feeds. Works in --standalone.
      --cxo-group string              enable federated CXO GROUP chat with this group id (over native TCP, roster/signing/gossip); members from --cxo-peer, owner from --cxo-group-owner
      --cxo-group-name string         name the web page shows for the --cxo-group (default: the group id)
      --cxo-group-owner string        group owner PK (your role is owner if it equals your identity, else member)
      --cxo-listen string             CXO-TCP listen address for your feed (peers dial this) (default ":8802")
      --cxo-peer strings              subscribe to a peer's CXO feed: tcp://<feedpk>@host:port (repeat for many)
      --dmsg                          listen on dmsg network (default true)
      --internal-token string         shared secret used by the hypervisor's reverse proxy to bypass the password gate; managed automatically by the visor
      --max-file-size int             largest file accepted from a peer, in MB (0 = no limit). Also the largest file this node sends (default 100)
      --max-files-total int           total size of the skychat-downloads dir, in MB, above which new incoming files are refused (0 = no limit). Nothing is deleted to make room (default 2048)
      --os-notify                     post host-OS desktop notifications for inbound messages when no browser UI is showing them (no-ops on a headless host) (default true)
      --pair-enable                   enable per-partner CXO pair feeds (HTTP /pair endpoints + handshake)
      --pair-poll-interval duration   how often skychat drains the visor's pair-message inbox onto the SSE stream (default 1s)
      --pair-rpc string               visor RPC address used by the pair manager (default "localhost:3435")
      --password-file string          file with a line <hex salt>:<hex SHA-256 of password and salt>; when set, the HTTP endpoints need that password (basic auth)
      --persist                       persist chat history to a local BoltDB (off by default)
      --persist-db string             path to the BoltDB file (default: <work-dir>/skychat-history.db)
      --persist-max-size int          maximum persisted message size in bytes (default 4096)
      --persist-per-peer-cap int      maximum persisted messages per peer (FIFO eviction) (default 500)
      --persist-per-peer-rate int     persisted messages per minute per peer (rate limit) (default 20)
      --persist-seed int              number of recent messages to seed new SSE clients with (0 disables) (default 50)
      --persist-total-cap int         total persisted storage cap in MB (default 10)
      --persist-ttl int               days to keep persisted messages before sweep (0 disables) (default 30)
      --persist-whitelist string      path to file with one peer PK per line; if set, only these peers are persisted
      --port uint16                   routing port for communication between app and visor
      --portless                      don't bind a TCP port; reach the UI only through the visor's control surface (the in-process surface is published either way)
      --sk string                     identity SK for TCP-direct (hex). Overrides env + config.
      --skynet                        listen on skynet network (default true)
      --standalone                    run without a parent visor: skip PROC_CONFIG handshake, disable skynet/dmsg listenLoops, keep --tcp-listen/--tcp-peer + the HTTP control surface. Pair-RPC endpoints become 503 (no visor pair-rpc to relay through). Use this to run a long-lived chat-app that survives visor restarts — reachable via TCP-direct only.
      --tcp-listen string             accept noise-XK on TCP (e.g. ':8800'); needs an identity (--sk/-c/env). --tcp-whitelist optional (empty = open to any authenticated key). Bidirectional once established.
      --tcp-peer strings              persistent outbound TCP-direct peer: tcp://<pk>@host:port (repeat for many). For NAT-side hosts that dial out to public-IP peers.
      --tcp-whitelist string          comma-separated peer PKs allowed to connect via --tcp-listen (empty = open to any authenticated key, matching skynet/CXO convention)
```

## Global Flags

```
  -h, --help        show help menu
      --jq string   filter JSON output through a jq/gojq expression (implies --json)
      --json        print output as JSON
      --shape       print the output schema skeleton (zero values, all fields) instead of data
      --tui         browse commands and help interactively
```

---
_Generated by `skywire doc` — do not edit by hand._
