# HTTP server over skynet

This server listens on local port 9080 and registers the port with the visor,
so other visors can open it.

Start a visor first, then run the server on the same machine:

```sh
go run ./example/http-server/server.go
```

On another visor:

```sh
skywire cli skynet start --pk <server-pk> --remote 9080 --local 9080
curl http://localhost:9080
```
