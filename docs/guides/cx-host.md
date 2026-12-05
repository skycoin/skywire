# Host CX programs on a visor

A visor can run CX programs as apps. Each program is an app entry whose binary
is `cx`. It runs inside the visor, its output goes to the app log, and the
usual app commands start, stop, restart and autostart it. The hypervisor apps
page lists it with the other apps.

The `cx` app is in the builds that include cx: `skywire` from the repository
root and `cx-skywire`. The browser and mobile builds do not have it.

## Run a program

```
skywire cli visor app add hello cx
skywire cli visor app args hello "/home/me/cx/hello.cx"
skywire cli visor app start hello
skywire cli visor app log hello beginning
```

The args are what `skywire cx` takes: cx flags, then the source files. The
system libraries are off unless the args enable them, so a
program that serves on the network needs `--enable=net`, and one that reads
files needs `--enable=file`, best with `--sandbox=<dir>`:

```
skywire cli visor app args hello "--enable=net --sandbox=/home/me/cx /home/me/cx/hello.cx"
```

The app adds `--output-mode=instant` unless the args set an output mode, so
each line the program prints shows in the app log at once.

## Stop, start and autostart

```
skywire cli visor app stop hello
skywire cli visor app restart hello
skywire cli visor app arg autostart hello true
skywire cli visor app ls
skywire cli visor app rm hello
```

Stop ends the program at its next loop step, even one that makes no host
call. A program that exits with code 0 shows as stopped, any other code as
errored, with the code in the app status.

## Expose a program to chosen keys

A program that listens on loopback, for example on port 9100, is exposed by
the visor's `serve`. Only the listed visor keys can reach it:

```
skywire cli serve add 9100 --to 127.0.0.1:9100 --whitelist <pk1>,<pk2>
skywire cli serve whitelist 9100 <pk1>,<pk2>,<pk3>
```

The listed visors reach it at `<your-pk>.skynet:9100`, with
`skywire cli skynet` or the resolving proxy. Every other key is refused. An
HTTP program can learn who called with `--inject-pk`, see
[skynet-website-auth.md](skynet-website-auth.md).

A program reaches other visors through a local port of the visor, such as a
`skynet-client` forward or the `skysocks-client` proxy. With `vpn-client`
running, all its traffic leaves through the VPN.

## Run cx-agent

The visor holds the sources of cx-agent, the coding agent written in CX, as
the app `cx-agent`. Its args are the `++name=value` arguments of cx-agent and
any cx flags:

```
skywire cli visor app add agent cx-agent
skywire cli visor app args agent "++model-backend-url=http://127.0.0.1:18080 ++task=hello"
skywire cli visor app start agent
```

It works in the app's folder below the visor's local path, with the file,
net and osproc libraries on. Its calls to the model go to
`++model-backend-url`, which holds the API key, so the visor needs none.

## Limits

Programs compile one at a time. A program that uses the net or file library
keeps the cx runtime to itself until it ends, so a second such program in the
same visor waits for the first to stop.
