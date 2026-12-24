---
name: skywire-pty
description: The skywire pty subsystem. Remote command execution, interactive shell and filesystem mount over dmsgpty, the transport choice (auto, dmsg, skynet, tcp), whitelist auth and remote ops traps. Load for running commands on remote visors or remote debugging.
---

# skywire pty, the ssh of skywire

Key addressed remote access over the dmsgpty subsystem. It is noise authenticated and gated by the remote visor's dmsgpty whitelist. Commands run as the remote visor's user unless its `pty.key_access` says otherwise. Everything is under `skywire cli pty`. Use `--help` for the flags. `skywire cli scp` is the scp and `pty fs mount` is the sshfs.

## Commands
- `<pk>` may be a name: a contact, or the hostname of a visor attached to the hypervisor. A name shared by several visors is refused with their keys.
- `pty exec <pk> -- <cmd...>` runs one command with no TTY. Stdout and stderr come back, and the remote exit code is returned. The host caps output at 16 MiB and runtime at 5 minutes. Use `-t` or `--timeout`, `-e KEY=VAL` for environment. For pipelines use `-- /bin/sh -c '<script>'`.
- `pty start <pk>` is an interactive shell over dmsg and needs a TTY.
- `pty shell <pk>@<host>:<port> [-- <cmd>]` is a shell or exec over direct TCP to a `pty host` listener.
- `pty host` runs a direct TCP pty server. `pty list` shows connected visors. `pty ui` and `pty url` give the web UI.
- `pty fs mount <pk>[@host:port] <mountpoint>` mounts a peer filesystem with sftp and FUSE. `pty fs umount <mountpoint>` removes it. `--persist` saves it to `pty_fs_mounts` instead, and the visor keeps it mounted across restarts and desk reloads. `pty fs mounts [ls|rm <dir>]` lists or removes saved ones. A visor running as root mounts as root, so add `--local-user <name>` for a desktop user to open the files.
- On Android there is no FUSE. In the Gio app a mount, saved or from `pty fs mount`, shows in the Files app and the document picker as a storage location named after its dir (provider authority `com.skycoin.skywire.term.documents`). pkg/ptyfsdocuments answers the provider calls.

## Whitelist
- `pty whitelist [ls|add|rm|clear] [pk]...` lists or edits `pty.whitelist` on the running visor. Add `--via <pk>` for a remote visor and `--json` for scripts. A change applies at once with no restart. An added key can connect, and a removed key is refused on its next connection. It is written to the config and to DMSGPTYPKS in skywire.conf.
- The visor's own key and its configured hypervisors are allowed implicitly. `ls` marks them `implicit`, and `rm` and `clear` never remove them. To take a hypervisor's access away, use `skywire cli visor hv rm <pk>`. Keys a connected hypervisor vouched for show as `implicit (transitive)`.
- The ui2 terminal tab has the same list with add and remove.
- `--remote-user <name>` on exec, start, shell and fs mount (saved as `remote_user`) asks the remote to run as that user. The remote allows it only if its `pty.key_access` entry for your key lists it (`user` or `users`), and only a root visor can switch. A refused or older remote answers "the remote refused to serve this key as user ..."; the reason is in the remote's log.
- `pty.key_access` limits a key to files in one folder: `skywire cli config set pty.key_access '[{"pk":"<pk>","root":"/srv/share"}]'`. That key's mount sees the folder as `/` (os.Root, no `..` or symlink escape), and its shell and exec are refused. Keys without an entry keep full access. Add `"user":"alice"` to run a key's shell, exec and mount as that account (root visors only; the mount runs `skywire cli pty sftp-server` as that user).

## Transport
Exec, start, shell, fs and `scp` take `--transport auto|dmsg|skynet|tcp`. A target can also select it: `dmsg://<pk>`, `skynet://<pk>` or `tcp://<pk>@host:port`. A scheme that disagrees with `--transport` is an error.
- exec supports all four. `auto` tries skynet first and falls back to dmsg.
- shell is direct TCP only. start supports auto, dmsg and tcp. fs mount supports auto, dmsg, skynet and tcp, and auto tries skynet then dmsg. A saved mount (--persist) keeps its transport.
- `dmsg` needs no route or transport setup. It is the best choice for one off commands and for fan out to many hosts. Pass it explicitly, because `auto` picks skynet.
- `skynet` rides a route. It is fast only when the route is one direct transport of a solid type (stcpr, sudph, stcp). Over a multi hop route, a webrtc hop or a dmsg transport it can take tens of seconds.
- When dmsg times out and a direct transport exists, try `skynet://<pk>` before raising the timeout.
- Check for a direct transport with `skywire cli tp -p <pk>`. Create one with `skywire cli tp add <pk> --type stcpr`.
- If you cannot dial the remote because of NAT, ask the remote to dial you. `skywire cli tp add --remote <remote-pk> <local-visor-pk> --type stcpr` goes through the Transport Setup Node. See skywire-transport-setup.
- The auto, dmsg and skynet paths go through the local visor RPC, so the local visor must be up. Only direct TCP bypasses it.

## Keys on direct TCP
The noise key comes from `--sk` or `DMSGPTY_SK`, then the borrowed visor key when `--visor-key` is set, then a random one.
- `shell` and `fs` borrow the visor key by default.
- `exec` and `start` do not. Running `pty exec --via tcp://<pk>@host:port` without `--visor-key` uses a random key and a whitelisted host rejects it with `NewPtyClient: failed to read response: EOF`. Add `--visor-key` or `--sk <whitelisted key>`.

## Traps
- `pty exec` does not forward stdin. A pipe into it goes nowhere. To send a small file, pass it as base64 inside the command: `pty exec <pk> -- /bin/sh -c 'echo <b64> | base64 -d > /path'`. For bigger files use `skywire cli scp`.
- `pty fs mount` without `--ro` is writable, so you can copy files in. It runs in the foreground, so background it or use another terminal.
- A mount that failed leaves an empty local directory. Before writing into the mountpoint, check `mountpoint <dir>`, or you will write into the empty local directory.
- Unmount with `pty fs umount` before restarting the local visor. The via-visor mode breaks when the visor halts.
- `--remote-root <path>` limits and speeds up a mount, and is the usual way to read remote logs.
- `pkill -f "<pattern>"` inside `pty exec` matches the exec's own command line and kills your session. Split the pattern (`pkill -f "sky""net"`) or kill by PID.
- A process started with `&` inside `pty exec` dies when the session ends. Use `systemd-run --unit=<name> --collect <cmd>` or `setsid`.
- Empty output or a timeout usually means a slow fallback, a busy remote, or a race with a background launch. Retry, then change transport.
- Do not run many `pty exec` in parallel from one host. Go sequentially, or dedupe hosts first with `skywire cli visor hv ls`.

## Recipes
- `pty exec <pk> --transport dmsg -- /bin/sh -c 'grep -vE "^\s*#|^\s*$" /etc/skywire.conf'`
- `pty exec <pk> --transport skynet -- journalctl -u skywire --since '5 min ago'`
- `skywire cli scp <pk>:/remote/file ./file` and `skywire cli scp ./file <pk>:/remote/file`. `scp --transport dmsg` with a random key is rejected by the remote whitelist, so use `auto` or a whitelisted `--sk`.
