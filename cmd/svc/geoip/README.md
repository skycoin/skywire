# GeoIP Service

Looks up where an IP address is, on the command line or over HTTP.

```bash
skywire svc ip 8.8.8.8
```

As a web service:

```bash
skywire svc ip --api
curl "http://localhost:8080?ip=8.8.8.8"
```

Without the `ip` parameter the service answers for the address of the caller.
`--addr :9090` changes the port.

## Database

The binary holds a GeoLite2-City database. To use a newer one, give its file:

```bash
skywire svc ip --db ./GeoLite2-City.mmdb 8.8.8.8
```

## License

The database is MaxMind's GeoLite2. By using this service you agree to the
[GeoLite2 End User License Agreement](https://www.maxmind.com/en/geolite2/eula).
