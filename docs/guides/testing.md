# Testing a change

Before you push a change to Go code, run:

```
make format check
```

`make check` runs the linters, the naming and comment checks, a smoke test of
the config generation and the help menus, and the tests. Two runs at the same
time wait for each other. The linters and `goimports` come from
`make install-linters`.

To run only the tests:

```
make test
```

To test one package:

```
go test ./pkg/router/...
```
