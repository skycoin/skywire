# Mode 1 — the visor-hosted pty (`skywire cli pty`)

When you run `skywire visor`, it launches the pty as a managed
**Internal app** (`RestartPolicy=Always`; RFC #2775 Phase 3.3). This is
the interface most people mean by "the skywire pty": no separate daemon,
no SSH keys — any peer whose PK is whitelisted can open a shell, run a
command, mount the filesystem, or open the web terminal, keyed by public
key over noise-XK, **over skynet or dmsg using the visor's own key**.

The visor-hosted mode is deliberately **not** exposed under
`skywire app pty` — you drive it with **`skywire cli pty`**. For hosts
that run *without* a visor, see [standalone-pty.md](standalone-pty.md).

## What the visor brings up

On start the visor's `pty` Internal app opens, per its config:

- a **dmsg listener** on `pty.dmsg_port` (default `22`) — the
  dmsg-overlay entry point, reached through dmsg discovery;
- a **skynet/route listener** in parallel, so the visor's MultiDialer can
  reach peers over skywire routes as well as dmsg (skynet-first, dmsg
  fallback);
- a **local CLI control socket** on `pty.cli_network` + `pty.cli_address`
  (default `unix` at `/tmp/pty.sock`) — used by same-host tooling and the
  web UI;
- a **direct-TCP listener** on `pty.ssh_listen` **only if that field is
  set** (e.g. `:2022`) — see the note below;
- a **web terminal** at `/pty` on the visor's dmsg and skynet web server,
  gated by the same whitelist.

Teardown is automatic on `skywire cli visor halt`.

> **`pty.ssh_listen` vs. mode 3.** Setting `pty.ssh_listen` makes the
> visor *itself* serve the TCP entry point — but it shares the visor's
> process lifecycle. If you want a TCP pty that **survives visor
> restarts** (e.g. to update skywire), run a *separate* mode-3 process
> instead — see [standalone-pty.md](standalone-pty.md).

## Configuration (`pty` section of `skywire-config.json`)

With a package, set the whitelist with `sudo skywire autoconfig --dmsgpty-pks
<pk>,<pk>` or `skywire cli pty whitelist add <pk>`. Both keep it in
`/etc/skywire.conf`, and the JSON below is generated from that. The legacy key
`dmsgpty` is still accepted on load.

```json
{
  "pty": {
    "dmsg_port": 22,
    "cli_network": "unix",
    "cli_address": "/tmp/pty.sock",
    "whitelist": [
      "0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c"
    ],
    "ssh_listen": ":2022",
    "persistent_sessions": false
  }
}
```

| JSON key | Meaning |
|----------|---------|
| `dmsg_port` | dmsg-overlay listener port. Default `22`. |
| `cli_network` / `cli_address` | local control socket. Default `unix` / `/tmp/pty.sock`. |
| `whitelist` | client PKs allowed to connect (in addition to the implicit ones below). |
| `ssh_listen` | optional direct-TCP entry point (`:2022`, `0.0.0.0:2022`, …). **Empty (default) = dmsg/skynet only.** |
| `persistent_sessions` | keep an interactive shell running across a dropped stream instead of killing it, so a reconnecting client reattaches to the **same** shell and replays the output produced while disconnected. Default `false`. See below. |
| `allow_rpc_exec` | let programs that reach the visor RPC run commands on other visors with this visor's key. Default `false`. |
| `key_access` | limits for single whitelisted keys: a root folder for file access, or an account to run as. |

Set these in skywire.conf and run `skywire autoconfig`: `DMSGPTYPKS` for
`whitelist`, `PTYSSHLISTEN` for `ssh_listen` and `PTYPERSIST` for
`persistent_sessions`. The generated json above is rebuilt by each autoconfig,
so an edit made there does not last.

### Persistent sessions (reconnect)

With `persistent_sessions: true`, a dropped pty stream no longer kills the
shell: the host detaches it and a reconnecting client — the hypervisor web
terminal, or `cli pty` — reattaches by session id and replays the buffered
output, instead of dropping you into a fresh shell. The web terminal does this
automatically on a connection blip; against a visor that has the flag **off**
(the default) it falls back to a fresh shell, with no change in behavior. A
bounded garbage-collector reaps a detached session after it has been idle (no
client attached) past a timeout, so an abandoned shell can't leak.

### Who is authorized

The effective whitelist is assembled at start from:

1. the visor's **own PK**;
2. every PK in the visor's **`hypervisors`** list;
3. every PK in **`pty.whitelist`**.

One whitelist gates the dmsg path, the skynet path, the `ssh_listen` TCP
path, and the `/pty` web terminal.

#### Changing the whitelist at runtime

`skywire cli pty whitelist [ls|add|rm|clear] [pk]...` edits
`pty.whitelist` on the running visor over its RPC, so it works with
`--via` too. The change applies at once and is written to the config
and skywire.conf. The visor's own key and its hypervisors are listed as
implicit and are never removed by `rm` or `clear`; remove a hypervisor
with `skywire cli visor hv rm <pk>`. The ui2 terminal tab has the same
list.

The host's **control socket** still edits the live whitelist without
persisting it (run these *on the visor's host*, pointed at
`pty.cli_address`):

```bash
skywire app pty exec whitelist-add    <pk> [<pk>…] --cliaddr /tmp/pty.sock
skywire app pty exec whitelist-remove <pk> [<pk>…] --cliaddr /tmp/pty.sock
skywire app pty exec whitelist                      --cliaddr /tmp/pty.sock   # list
# (hidden-alias equivalents: `dmsg pty cli whitelist-add`, etc.)
```

To persist across restarts, use `skywire cli pty whitelist` instead.

Removing a key with `skywire cli pty whitelist rm` also ends what the key has
open on the visor: its shells, commands, file mounts and remote control
sessions.

#### Limiting a key to one folder

By default a whitelisted key gets everything the visor's user has: a
shell, exec and the whole filesystem over `pty fs mount`. `pty.key_access`
limits a key to file access inside one folder:

```
skywire cli config set 'pty.key_access=[{"pk":"<pk>","root":"/srv/share"}]'
```

For that key the visor serves `/srv/share` as `/` of its file mount, through
Go's `os.Root`, so `..` and symlinks cannot leave the folder. Its shell
(`pty start`, `pty shell`) and exec are refused, because a shell can leave
any folder. The web terminal, `scp` and control of the visor over the network
are refused too, here and for every other key with an entry. The change
applies at once and ends what the key has open. Keys without an
entry keep full access. An entry whose root is not an absolute path is
refused when it is set; if one reaches the config another way, the visor
refuses that key everything until the entry is fixed. Under TinyGo,
`os.Root` checks paths lexically, so a symlink swapped in during a request
is not caught there.

#### Running a key as another user

A visor that runs as root gives every whitelisted key root's shell and
files. The `user` field of a `pty.key_access` entry runs that key as
another account instead:

```
skywire cli config set 'pty.key_access=[{"pk":"<pk>","user":"alice"}]'
```

The key's shell, exec and file mount then run with alice's uid, gid and
groups, in her home directory with her `HOME`, `USER` and `LOGNAME`. The
shell is her login shell, and her terminal device is given to her as sshd
does. The file mount runs in a child process, the visor binary's hidden
`skywire cli pty sftp-server` started as alice, so that binary must be
executable by her. `user` and `root` can be combined: the key then gets
only that folder, as alice, and no shell.

Only a visor running as root can switch users. A visor running as anyone
else accepts only its own user name here, and `config set` refuses any
other. A shell that is already running keeps the user it started with when
the entry changes.

#### Asking for a remote user from the client

Like `ssh alice@host`, a client can ask the remote to run as a given user
with `--remote-user` on `pty exec`, `pty start`, `pty shell` and
`pty fs mount` (also saved in a `--persist` mount as `remote_user`):

```
skywire cli pty fs mount <pk> ~/mnt/peer --remote-user alice
skywire cli pty exec <pk> --remote-user alice -- id
```

`skywire cli rsync` asks for a user as `alice@<pk>:path`. The Files tab of the
visor's web page has the field "Work as another user" for it.

The remote allows it only when its `pty.key_access` entry for the client's
key lists that user, as `user` or in `users`:

```
skywire cli config set 'pty.key_access=[{"pk":"<pk>","users":["alice","bob"]}]'
```

Without `--remote-user` the key runs as its entry's `user`, or as the
visor's user. A key with no entry may ask only for the visor's own user,
and a key whose entry names a `user` may not ask for any user it does not
list. A visor that does not run as root refuses any other user.

The request names the user in the stream's request path, so a remote that
predates this refuses it rather than serving the visor's user. The refusal
does not carry a reason; the remote logs it. Through the local visor,
`exec` and `start` with `--remote-user` open a bridged stream and do the
pty handshake in the CLI. `exec --transport tcp` dialed by the visor does
not take it; use `--via tcp://<pk>@host:port --visor-key` instead.

## Reaching the host

### Through your local visor (the common path)

Your CLI talks to your **local** visor over RPC (`localhost:3435`); the
visor dials the remote host over its best transport.

```bash
# one-shot exec — captures stdout/stderr/exit (agent-friendly)
skywire cli pty exec <remote-pk> -- systemctl status skywire

# interactive shell
skywire cli pty start <remote-pk>

# peers the local visor can see
skywire cli pty list
```

`cli pty exec` mirrors the remote exit code locally (`0` ok, remote code
on failure, `124` on timeout, `1` on RPC-layer failure). Up to 16 MiB each of
stdout/stderr is captured.

A command has 30 seconds by default. Set `--timeout` for more, up to **5m**.
When the time is up the remote stops the command. On Linux and macOS it also
stops the processes that the command started. On Windows it stops the command
only. Use `start` for anything long.

**Pick the transport.** The default `auto` tries skynet for up to 5 seconds and
then dmsg:

```bash
skywire cli pty exec <remote-pk> --transport dmsg   -- uname -a
skywire cli pty exec <remote-pk> --transport skynet -- uname -a
```

### Direct TCP (ssh-shaped) — needs `ssh_listen` (or a mode-3 host)

```bash
skywire cli pty shell <remote-pk>@<host-ip>:2022                 # interactive
skywire cli pty shell <remote-pk>@<host-ip>:2022 -- uptime       # one-shot
skywire cli pty exec  <remote-pk> --via tcp://<remote-pk>@<host-ip>:2022 -- hostname
```

The client borrows the **local visor's SK** as its identity by default
(`--sk <hex>` to pin, `--visor-key=false` for a random one). Default port
`2022` (`--port`).

### Remote filesystem — `fs` (the `sshfs` equivalent)

`mount` works on Linux (with FUSE), Windows and macOS. A bare key goes through your
visor. A `<pk>@host:port` dials a TCP host directly:

```bash
skywire cli pty fs mount <remote-pk> ~/mnt/peer
skywire cli pty fs mount <remote-pk>@<host-ip>:2022 ~/mnt/peer
skywire cli pty fs umount ~/mnt/peer
```

On Windows the peer is a drive letter. Windows and macOS need no driver, as the
command serves the files as WebDAV on this computer and the system mounts that:

```bash
skywire cli pty fs mount <remote-pk> X:
```

The drive is there until Ctrl-C. Windows opens files of up to 50 MB on it.
`skywire cli pty fs mount --help` on Windows shows how to raise that to 4 GB.

`skywire cli pty fs webdav <remote-pk>` only serves the files and prints the
address, for any program that opens WebDAV. It works on Linux too, without FUSE.
The address holds a secret and works only on this computer. Do not share it.

On Linux, to keep a mount across restarts, save it with `--persist`. The visor mounts
it in its own process at every start, and retries while the peer is
unreachable. In the browser desk it comes back after a page reload. The
terminal tab of the hypervisor UI lists and edits the same entries.

```bash
skywire cli pty fs mount --persist <remote-pk> ~/mnt/peer --remote-root /srv
skywire cli pty fs mounts              # list
skywire cli pty fs mounts rm ~/mnt/peer
```

A visor that runs as root mounts as root, so only root can open the
mount. Give the mount a local user to own its files, and that user can
open them as their mode allows:

```bash
skywire cli pty fs mount --persist --local-user alice <remote-pk> /mnt/peer
```

### Web terminal

```bash
skywire cli pty url                 # print the URL
skywire cli pty ui                  # open it
skywire cli pty ui  --visor <pk>    # a specific remote visor, via your hypervisor
```

`-p/--pkg` reads identity from `/opt/skywire/skywire.json`; `-i/--input`
from a named config. The page belongs to the hypervisor UI, so it needs the UI
login when authentication is on. The terminal closes when you log out or change
the password.

## Operational notes

- **Detached long-running work.** A `pty exec` is bounded (5m cap, and the
  transport can drop). For anything that must outlive the call — a package
  upgrade, a long build — launch it as a detached unit so it survives both
  the pty session dropping *and* the controlling visor restarting:

  ```bash
  skywire cli pty exec <pk> -- systemd-run --unit=myjob --collect \
    --service-type=oneshot --property=TimeoutStartSec=4h --no-block \
    /usr/local/sbin/myjob.sh
  skywire cli pty exec <pk> -- systemctl is-active myjob          # poll
  ```

  (`--no-block` so `systemd-run` returns immediately instead of blocking
  your `exec` until the oneshot finishes.)

- **A package upgrade can restart the remote visor** — which restarts its
  pty host and drops your in-flight `exec`. A `systemd-run` unit owned by
  the remote's PID 1 is unaffected. (This is exactly why **mode 3** — a
  TCP pty independent of the visor lifecycle — is the right tool for
  updating skywire itself.)

## See also

- [README.md](README.md) — the model, all modes, command map
- [standalone-pty.md](standalone-pty.md) — modes 2 & 3, http/exec clients
