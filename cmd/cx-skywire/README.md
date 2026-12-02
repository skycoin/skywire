# cx-skywire

The `skywire` binary with the CX language tools added as `skywire cx`.
It has no `skywire skycoin`. The root module (`go build .`) has both, and
[cmd/cx-skycoin-skywire](../cx-skycoin-skywire/README.md) is the same
build as the root.

`skywire cx` is the `cx` command of
[skycoin-cx](https://github.com/skycoin/skycoin-cx) and takes the same
arguments and flags.

```
skywire cx hello.cx                 run a program
skywire cx -ast hello.cx            print its AST, every flag takes one or two dashes
skywire cx hello.cx ++n=3           pass arguments to the program
skywire cx                          start the REPL
skywire cx --version                the skycoin-cx module version linked in
```

## Building executables

`skywire cx build hello.cx` writes an executable made from a core binary
and the compiled program. skywire does not carry the cores. Build them
once with

```
skywire cx cores
```

which downloads the skycoin-cx version linked into skywire into the Go
module cache and builds the cores into the user cache, where
`skywire cx build` finds them. It needs Go on `PATH`. A skywire built
from a checkout with an unreleased skycoin-cx version cannot download it.

```
skywire cx cores
skywire cx build -o hello hello.cx
./hello
```
