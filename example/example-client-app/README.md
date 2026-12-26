# Example client app

`example-client-app` connects to an [example-server-app](../example-server-app/README.md)
on another visor, sends `hello` and gets `hi` back. It is an external app: it is
not in the visor config, and you start it by hand while the visor runs.

Build it. The binary goes to `build/apps`:

```sh
make example-apps
```

Register it with the running visor, which prints a proc key:

```sh
skywire cli visor app register -a example-client-app
```

Run it with the address of the server and this key:

```sh
./build/apps/example-client-app -addr <server-pk>:45 -procKey <proc-key>
```

Deregister it when it has stopped:

```sh
skywire cli visor app deregister -k <proc-key>
```

| Flag | Meaning |
|---|---|
| `-addr` | public key and port of the server, required |
| `-procKey` | key from `register`, required |
| `-procAddr` | app server address of the visor, default `localhost:5505` |
