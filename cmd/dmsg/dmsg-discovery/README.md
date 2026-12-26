# dmsg-discovery

The dmsg discovery is the address book of a dmsg network. Servers and clients
register an entry there, and others look it up by public key.

```bash
skywire dmsg disc --redis redis://localhost:6379
```

It needs redis and listens on `:9090`. `skywire dmsg disc --help` lists the
flags and shows an example of each response.

## Entry

An entry represents a `dmsg.Server` or a `dmsg.Client`. The discovery is a key-value store, in which entries (of either server or client) use their public keys as their "key".

The following is the representation of an Entry in Golang.

```golang
// Entry represents an entity's entry in the Discovery database.
type Entry struct {
    // The data structure's version.
    Version string `json:"version"`

    // A Entry of a given public key may need to iterate. This is the iteration sequence.
    Sequence uint64 `json:"sequence"`

    // Timestamp of the current iteration.
    Timestamp int64 `json:"timestamp"`

    // Public key that represents the entity.
    Static cipher.PubKey `json:"static"`

    // Contains the entity's required client meta if it's to be advertised as a Client.
    Client *Client `json:"client,omitempty"`

    // The kind of client, for example "visor".
    ClientType string `json:"client_type,omitempty"`

    // Contains the entity's required server meta if it's to be advertised as a Server.
    Server *Server `json:"server,omitempty"`

    // Signature for proving authenticity of the Entry.
    Signature string `json:"signature,omitempty"`

    // Protocol for multiplexing.
    Protocol string `json:"protocol,omitempty"`
}

// Client contains the entity's required client meta, if it is to be advertised as a Client.
type Client struct {
    // DelegatedServers contains a list of delegated servers represented by their public keys.
    DelegatedServers []cipher.PubKey `json:"delegated_servers"`
}

// Server contains the entity's required server meta, if it is to be advertised as a dmsg Server.
type Server struct {
    // host:port for TCP, over IPv4 and over IPv6.
    Address   string `json:"address"`
    AddressV6 string `json:"address_v6,omitempty"`

    // host:port for QUIC.
    AddressUDP   string `json:"address_udp,omitempty"`
    AddressUDPV6 string `json:"address_udp_v6,omitempty"`

    // URL for WebSocket.
    AddressWS string `json:"address_ws,omitempty"`

    // URL for WebTransport, with the hashes of its current and next certificate.
    AddressWT      string `json:"address_wt,omitempty"`
    CertHashWT     string `json:"cert_hash_wt,omitempty"`
    CertHashWTNext string `json:"cert_hash_wt_next,omitempty"`

    // Number of sessions still available.
    AvailableSessions int `json:"availableSessions"`

    ServerType   string `json:"serverType,omitempty"`
    DHTBootstrap bool   `json:"dht_bootstrap,omitempty"`
}
```

**Definition rules:**

- A record **MUST** have either a "Server" field, a "Client" field, or both "Server" and "Client" fields. In other words, a dmsg node can be a dmsg Server, a dmsg Client, or both a dmsg Server and a dmsg Client.

**Iteration rules:**

- The first entry submitted of a given static public key, needs to have a "Sequence" value of `0`. Any later entry must have a higher "Sequence" value than the one before.
- The "Timestamp" field is in unix nanoseconds. It must not be older than the "Timestamp" value of the previous entry. For a server entry it must also be close to the current time.

**Signature Rules:**

The "Signature" field authenticates the entry. This is the process of generating a signature of the entry:

1. Obtain a JSON representation of the Entry, in which:
   1. There is no whitespace (no ` ` or `\n` characters).
   2. The `"signature"` field is non-existent.
2. Hash this JSON representation, ensuring the above rules.
3. Create a Signature of the hash using the node's static secret key.

The process of verifying an entry's signature will be similar.

## Endpoints

| Method and path | Purpose |
|---|---|
| `GET /dmsg-discovery/entry/{pk}` | one entry |
| `POST /dmsg-discovery/entry/` | register or update an entry |
| `DELETE /dmsg-discovery/entry` | delete the signed entry in the body |
| `GET /dmsg-discovery/entries` | public keys of all clients |
| `POST /dmsg-discovery/entries/batch` | entries for a list of public keys |
| `GET /dmsg-discovery/visorEntries` | public keys of all visors |
| `DELETE /dmsg-discovery/deregister` | remove entries, for whitelisted keys only |
| `GET /dmsg-discovery/available_servers` | servers with free sessions |
| `GET /dmsg-discovery/all_servers` | all servers |
| `GET /dmsg-discovery/servers/clients` | clients of every server |
| `GET /dmsg-discovery/server/{pk}/clients` | clients of one server |
| `GET`, `POST /dmsg-discovery/inbox/{pk}` | the [inbox hosts](../../../skywire-specs/specifications/35-Dmsg_Async.md) of a key |
| `GET /uptimes` | uptime of the visors |
| `GET /health` | build, start time and dmsg address |

## Status codes

| Code | Meaning |
|---|---|
| 200 | success |
| 400 | the request could not be read |
| 401 | wrong signature |
| 404 | no such entry, or no servers |
| 413 | the body is larger than 1 MiB |
| 422 | the entry breaks one of the rules above |
| 500 | something unexpected happened |

An error has a JSON body with `code` and `message`.
