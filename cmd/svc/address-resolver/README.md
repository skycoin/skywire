# Address Resolver

The address resolver tells a visor how to reach another one directly. Visors
register their STCPR, SUDPH, QUIC and WebTransport addresses here.

```bash
skywire svc ar --redis redis://localhost:6379
```

It needs redis. HTTP listens on `:9093`, and UDP on `:30178`. The UDP port must
be reachable from the internet, or SUDPH does not work.

## API endpoints

### POST `/bind/stcpr`
Binds the visor with `STCPR` and saves the connection data. `/bind/quic` and `/bind/wt` do the same for QUIC and WebTransport.

### DELETE `/bind/stcpr`
Deletes the bind of a visor. Only the visor itself can delete its bind.

###  GET `/resolve/{type}/{pk}`
Gets the address of a public key for one transport type, if it has one.

###  GET `/health`
Gets the health info of the service. e.g.
```
{
    "build_info": {
        "version": "v1.0.1-267-ge1617c5b",
        "commit": "e1617c5b0121182cfd2b610dc518e4753e56440e",
        "date": "2022-10-25T11:01:52Z"
    },
    "started_at": "2022-10-25T11:10:45.152629597Z"
}
```

### GET `/transports`
Gets the public keys that are bound, by transport type. e.g.
```
{
    "sudph": [
        "0218905f5d9079bab0b62985a05bd162623b193e948e17e7b719133f2c60b92093",
        "0214456f6727b0dffacc3e4a9b331ff9bf7b7d97a9810c213772199f0f7ee59247"
    ],
    "stcpr": [
        "0218905f5d9079bab0b62985a05bd162623b193e948e17e7b719133f2c60b92093"
    ]
}
```

### DELETE `/deregister/{network}`
Deletes the bindings of the public keys in the request. Only whitelisted keys may do this.

### GET `/security/nonces/{pk}`
Gets the nonce for a particular PK. Used by the nonce store.
