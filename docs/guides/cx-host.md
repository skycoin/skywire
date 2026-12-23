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

## Run agent-server and its web GUI

The app `agent-server` runs the cx-agent server of skycoin-cx-agents inside
the visor, with its web GUI. Its turns run on the cx built into the visor, so
no cx binary is needed. It is not in the default config. Add it with:

```
skywire cli visor app add agent-server agent-server
skywire cli visor app start agent-server
```

Its args are the flags of `agent-server`. The app adds
`-data=<the app's folder>` and `-turn-runner=in-process` unless the args set
them. It listens on `127.0.0.1:18090`. Another port is
`skywire cli visor app args agent-server "-listen=127.0.0.1:18100"`.

The GUI needs the server's API token. The app publishes it as its OTP, so it
shows in the OTP column of the hypervisor apps list and never in the app log.
In the hypervisor apps list, the open icon of a running agent-server opens
`http://127.0.0.1:18090/#token=<OTP>` in a new tab. That address works from
the visor's own host.

The `run_cx` code tool and replays need a cx binary. Give one with
`-cx=/path/to/cx`, or leave them off.

### Reach the GUI from another visor

The server answers only loopback host names, so reach it through a forward
to a local port, and publish it only to chosen keys:

```
skywire cli serve add 18090 --to 127.0.0.1:18090 --whitelist <pk>
```

On the visor `<pk>`, forward a local port to it, then open
`http://127.0.0.1:18090/#token=<OTP>` there:

```
skywire cli skynet start --pk <server-pk> --remote 18090 --local 18090
```

Anyone holding the token controls the server, so never publish the port
without `--whitelist`.

### Use a shared model key

A visor that holds a model key can serve it to chosen visors with
`skywire cli serve add 18560 --model-key-file <file> --whitelist <pk>`. On
the visor `<pk>`, give agent-server a backends file whose backend has no key
and reaches that service through the visor's dmsgweb SOCKS:

```
backend shared
provider anthropic
model claude-haiku-5-5
upstream http://<key-visor-pk>.dmsg:18560/v1/messages
proxy socks5h://127.0.0.1:4445
```

`<key-visor-pk>` is the base32 public key of the visor that serves the key.
Then set the args, and pick the backend `shared` in the GUI:

```
skywire cli visor app args agent-server "-backends=/home/me/backends.txt"
```

The dmsgweb SOCKS listens on `127.0.0.1:4445` while `skywire cli resolver up`
runs. Without a backends file the GUI offers only the free `stub` model.

## Play Tetris against another visor

The app `cx-tetris` is a two player Tetris written in CX. Each player has a
board and sees both. One visor is the host and the other the guest. The match
goes through a skynet port forward, so each side names the other by its public
key and only the invited key gets in.

On the host:

```
skywire cli visor app add tetris cx-tetris
skywire cli visor app args tetris "++match=host"
skywire cli serve add 9200 --to 127.0.0.1:9200 --landing=false --whitelist <guest-pk>
skywire cli visor app start tetris
```

On the guest:

```
skywire cli visor app add tetris cx-tetris
skywire cli visor app args tetris "++match=guest"
skywire cli skynet start --pk <host-pk> --remote 9200 --local 9200
skywire cli visor app start tetris
```

Then each player opens the game in a terminal of at least 80 columns and 24
rows on the host of their visor:

```
skywire cli util nc --raw 127.0.0.1 9201
```

In `skywire --tui` type `!cli util nc --raw 127.0.0.1 9201`. In the hypervisor,
run the command in the terminal of the visor.

A visor in a browser tab has a loopback of its own, so `127.0.0.1` there is not
your computer. To play from the terminal of skywire.dev, let the key of the tab
(`skywire cli visor pk` there) reach the screen of your visor:

```
skywire cli serve add 9201 --to 127.0.0.1:9201 --landing=false --whitelist <tab-pk>
```

Then in the tab:

```
skywire cli skynet start --pk <your-visor-pk> --remote 9201 --local 9201
skywire cli util nc --raw 127.0.0.1 9201
```

Press Enter when you are ready. The match starts when both players are. A and
D or the arrows move, Q and E rotate, Space falls one row and S drops. Ctrl-]
closes the terminal and leaves the game running. Esc closes it too, and in a
running match it loses that match. The app stays and waits for the next match.

A full board ends the game of that player and the other plays on. When both
boards are full, more rows win, then more turns. The result is in
`skywire cli visor app log tetris beginning`, the same line on both visors.

When the connection is lost the match stops on both sides and goes on when it
comes back within 60 seconds. After that nobody wins. Enter after a result
starts a new match with new pieces.

| Arg | Does |
|---|---|
| `++port=N` | the port the host listens on and the guest dials on loopback, 9200 by default |
| `++screen-port=N` | the loopback port of the screen, 9201 by default. Two games on one visor need two |
| `++seed=N` | the pieces of the first match, chosen by the host |
| `++resume-seconds=N` | how long to wait for a lost connection |
| `++player=auto` | the visor plays by itself |

## Limits

Programs compile one at a time. Programs that use the file, net, terminal,
osproc, clock and random libraries then run at the same time in one visor,
such as a server and several clients that write files. Each has its own open
files and sockets, and a program that stops closes only its own.

A program that uses another system library, such as cipher, reflect or
serialize, keeps the cx runtime to itself until it ends, so start it after the
others. No other program can start while it runs. So does a program in the
browser that keeps its files in local storage.
