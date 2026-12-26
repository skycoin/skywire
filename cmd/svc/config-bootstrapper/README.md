# Config Bootstrapper

The config bootstrapper serves the addresses of the services of a network over
HTTP.

```bash
skywire svc confbs --config ./config.json
```

It listens on `:9082`.

## API endpoints

### GET `/health`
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

### GET `/`
Gets the addresses of the services
```
{
    "dmsg_discovery": "dmsg://<pk>:80",
    "transport_discovery": "dmsg://<pk>:80",
    "address_resolver": "dmsg://<pk>:80",
    "route_finder": "dmsg://<pk>:80",
    "service_discovery": "dmsg://<pk>:80",
    "route_setup_nodes": ["<pk>"],
    "transport_setup": ["<pk>"],
    "stun_servers": ["<host>:<port>"]
}
```

### GET `/dmsghttp`
Gets the dmsg servers and the dmsg addresses of the services, for visors that
reach the services over dmsg only.
