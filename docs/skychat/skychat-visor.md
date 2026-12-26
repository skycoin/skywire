# Visor-hosted skychat (`skywire cli skychat`)

By default `skywire app skychat` runs as a **child of the visor**: the
visor hands it its identity, opens its **skynet + dmsg** listeners, and
mediates pair-RPC. You don't start it by hand — you drive it with
**`skywire cli skychat`**, which talks to the app's HTTP control surface
(default **`:8001`**). This is the common, fleet-ops case.

For a chat process that runs *without* a visor (or survives visor
restarts), see [standalone-skychat.md](standalone-skychat.md).

## What the visor brings up

Launched as part of the visor's app set, `app skychat` defaults to:

- `--dmsg` **and** `--skynet` listeners **on** — messages ride either
  network using the **visor's key** (so the chat PK == the visor PK);
- the HTTP control surface on `--addr :8001` (localhost) — history, send,
  status, and the **SSE** stream the `cli` client consumes;
- the connection to the visor (`--pair-rpc localhost:3435`) that pairs and
  groups use. In standalone mode these endpoints return 503.

A generated config starts skychat with the visor (`SKYCHAT` in
`/etc/skywire.conf`) and with `--pair-enable` (`SKYCHATPAIR`). To change its
flags on a running visor, first list them, then give the whole new list:

```bash
skywire cli visor app flags skychat
skywire cli visor app args skychat "--pair-enable --persist"
```

`history` below needs `--persist`.

## Sending and receiving

```bash
# send a DM (default network skynet; -w waits for a peer-receipt ack)
skywire cli skychat send -t <peer-pk> -m "hello"
skywire cli skychat send -t <peer-pk> -m "hi over dmsg" -n dmsg -w 8s

# stream incoming messages (SSE); optionally filter by sender/network
skywire cli skychat listen
skywire cli skychat listen --from <peer-pk>

# interactive split-pane TUI
skywire cli skychat chat -t <peer-pk>

# health / counters, persisted history, structured event stream
skywire cli skychat status
skywire cli skychat history
skywire cli skychat events            # NDJSON — the agent/automation surface
```

`send` notes: `-n/--net skynet|dmsg` (default `skynet`); `-w/--wait`
(default `5s`, `0` = fire-and-forget); `-r/--retries` for transient
HTTP/transport failures; `--verbose` surfaces per-layer detail to debug a
failing send; `--via tcp://<pk>@host:port` bypasses the local app and dials
a peer's chat-app directly (survives visor/dmsg outages — see
[standalone-skychat.md](standalone-skychat.md)).

`Acked by <pk> in Xms (via skynet)` confirms delivery end-to-end.

## Groups (`cli skychat group`)

Group chat over CXO feeds. Every member publishes its own signed messages
on its own feed. Admins follow every member and republish what they
receive, and other members follow the admins plus a few peers:

```bash
skywire cli skychat group create --name "ops" --member <pk> --member <pk>   # --kind, see below
skywire cli skychat group invite <group>           # print the invite link
skywire cli skychat group join   <invite-link>     # or a skychat:// address
skywire cli skychat group send   <group> "hello team"
skywire cli skychat group listen                   # messages of every joined group
skywire cli skychat group history <group>
skywire cli skychat group requests <group>         # admin: pending join requests
skywire cli skychat group approve|deny <group> <pk>
skywire cli skychat group list
skywire cli skychat group info <group>
skywire cli skychat group --help                   # promote, demote, leave, rename, …
```

Admins manage the roster. `promote` and `demote` manage the admins, and the
founder cannot be demoted. The visor keeps group messages in
`group-history.db`; set `skychat.group_history_db` to `off` to turn that off.

### Group kinds

`--kind` is fixed when the group is created and cannot change later.

| Kind | Who joins | Messages | Who posts | Who serves history |
|------|-----------|----------|-----------|--------------------|
| `public` (default) | anyone with the link | plaintext on the feed | everyone | any member |
| `private` | an admin approves each request | AES-256-GCM | everyone | any member |
| `channel` | anyone with the link | plaintext on the feed | admins only | admins |
| `private-channel` | an admin approves each request | AES-256-GCM | admins only | admins |

In both private kinds the key is not in the invite link. An admin sends it
in the approval answer, and removing a member rotates it. Traffic is
encrypted in transit for every kind.

A private channel is not a private group with `read-only on`. Read-only is
a moderation switch an admin can turn off, while a channel is admins-only
for its whole life, and every reader drops a subscriber's message whenever
it was written.

An admin can pre-seed who may join a private group or private channel,
with `group create --member <pk>` or later with `group add <group> <pk>`.
A pre-seeded key that joins with the invite link is admitted at once and
gets the key, with no request in the approval queue.

```bash
skywire cli skychat group create -n news -k private-channel --member <pk>
skywire cli skychat group invite <group>
```

Visors on builds older than `private-channel` cannot join one. They reject
the invite link as an unknown kind, and an admin refuses their join request
(also when pre-seeded) with a reason asking them to upgrade. Do not run an
admin of a private channel on an older build. An older build reads the group
as an open group where everyone posts, so it would admit anyone who asks and
hand them the key.

### Moderation

Admins sign moderation records that every member applies. Only a record
from a current admin counts.

```bash
skywire cli skychat group ban|unban|mute|unmute <group> <pk>
skywire cli skychat group read-only <group> on|off
skywire cli skychat group remove <group> <pk>                 # remove a member
skywire cli skychat group remove <group> <pk> <ts-unixnano>   # delete one message for everyone
skywire cli skychat group unsend <group> <ts-unixnano>        # delete your own message
```

`remove` with a timestamp deletes another member's message, the way a
Telegram admin can. The timestamp is the `ts` field of
`group history --json`. The record names the sender, the timestamp and a
hash of the text, so it cannot be pointed at a different message. Only the
founder can delete the founder's messages.

Once the record arrives, every visor deletes the message from its own feed
and never republishes it, and drops it from the inbox, `group listen`,
`group history` and the stored history. The record is kept with the group
and survives a restart. Each group keeps the newest 1024 records.

The limits are those of any federated chat. A member who already saved the
message, or runs a client that predates this record, keeps a copy. A
message the Telegram bridge already relayed stays in the Telegram chat.

### Pinned messages

Admins pin messages for the whole group, and members can too when the
group grants `pin_messages`. A pin names the message the same way a
remove record does, the newest record for a message wins, and an unpin
overwrites the pin. The group shows at most 20 pins, newest first. Only
the founder can unpin a pin the founder made. Pins are kept with the
group and survive a restart.

```bash
skywire cli skychat group pin <group> <sender-pk> <ts-unixnano>
skywire cli skychat group unpin <group> <sender-pk> <ts-unixnano>
skywire cli skychat group info <group>    # lists the pins
```

The chat list pin, which orders one operator's own chats, is a separate
thing.

### Member permissions and slow mode

Admins choose what non-admin members may post, modelled on Telegram's
permissions screen. The rights are `send_messages`, `photos`, `videos`,
`video_messages`, `music`, `voice_messages`, `files`, `links`,
`add_members`, `pin_messages` and `change_info`. A file's kind comes from
its name, as the chat UI decides how to show it, and GIFs count as
photos. Telegram's polls, stickers, reactions and tags have no skychat
counterpart. By default members may post everything and only admins add
members, pin and rename.

Slow mode lets a member post one message per interval: off, 10s, 30s, 1m,
5m, 15m or 1h. The intervals are fixed windows counted from the Unix
epoch, and a member's first message in a window is the one that counts.
Every reader sees the same windows and the same signed timestamps, so
every reader reaches the same verdict.

```bash
skywire cli skychat group permissions <group>                         # show
skywire cli skychat group permissions <group> photos=off links=off    # admin
skywire cli skychat group slowmode <group> 30s                        # or off
```

Admins are exempt from both. Readers drop a member's message that the
rules forbid, admins do not republish it, and the sender's composer
refuses it with the reason or a countdown. The rules apply to messages
sent after they were set, so changing them never hides history.

`add_members` lets a member make an invite link. The link names only
admins, so joining still follows the group's admission policy.
`change_info` lets a member rename the group through a signed record that
every visor applies. The group picture stays with the founder.

Like mute, this is cooperative. A visor from before these records ignores
them, so a member running one sees what the rules would drop and its own
composer does not stop it, while everyone else still drops those messages.

## Telegram bridge (`cli skychat bridge telegram`)

Relays one group to one Telegram chat and back. Run it next to a visor
that is a member of the group, normally the group's host. It uses the
same visor RPC as `group send` and `group listen`, and the Telegram Bot
API by long polling.

- Telegram to the group: `[TG] name: text`. A reply carries a short quote,
  `[TG] Ann (reply to Bob: first 40 characters…): text`. Photos, files,
  video, audio, voice notes, GIFs and stickers are downloaded and posted to
  the group as attachments, the way `send-file -g` posts them, followed by
  the line `[TG] Ann: [photo] caption`. A photo is posted at its largest
  size within the limit. Bot commands (text starting with `/`) are not
  relayed.
- The group to Telegram: `[skychat] name: text`, where name is the
  sender's profile name or a short key. The logs carry the full key. A
  group attachment is fetched from the skychat app, asking its sender for
  it when the host does not hold it, and uploaded with `sendPhoto`,
  `sendVoice`, `sendAudio`, `sendVideo` or `sendDocument` and the caption
  `[skychat] name: 📎 file name`. The bridge's own `[TG]` posts and
  attachments are not sent back.
- Attachments go through the skychat app, which must run on the visor.
  `--media-max-to-skychat` (20 MB, the Bot API download limit) and
  `--media-max-to-telegram` (50 MB, the upload limit) cap them, and 0
  turns attachments off that way. A file past the cap, or one that keeps
  failing, is relayed as its text line with a note such as
  `(file too large to bridge)`. Files in transit stay in a temporary
  directory that is removed when the bridge stops, never in the state file.
- Telegram allows about 20 messages a minute in a group, so lines are
  spaced by `--telegram-interval` (3s) and lines waiting meanwhile are
  joined into one message. Past `--queue-limit` lines the oldest are
  dropped and the drop is logged.
- The state file keeps the Telegram offset, the newest group message seen
  and any lines not yet delivered, so a restart neither reposts nor skips.

The bot needs privacy mode off (BotFather `/setprivacy`) or admin rights,
or Telegram only shows it commands. The token is read from
`TG_BRIDGE_TOKEN` or from `--env-file`, never from a flag. `--chat`,
`--group` and `--state` default to `TG_BRIDGE_CHAT`, `TG_BRIDGE_GROUP`
and `TG_BRIDGE_STATE`.

```bash
TG_BRIDGE_TOKEN=<token> skywire cli skychat bridge telegram --chat -1001381034109 --group <group-id> --state ./bridge.json
```

To run it as a service, keep the token in a root only file and print a
unit:

```bash
install -m 600 /dev/null /etc/skywire/telegram-bridge.env   # then add TG_BRIDGE_TOKEN=<token>
skywire cli skychat bridge telegram --systemd --chat -1001381034109 --group <group-id> > /etc/systemd/system/skychat-telegram-bridge.service
systemctl daemon-reload && systemctl enable --now skychat-telegram-bridge
```

## Pairing (`cli skychat pair`)

A pair is a private conversation that both sides agree to, on its own CXO feed
and with short-lived keys. It needs the app started with `--pair-enable`, which
is the default in a generated config. [skychat_pairing.md](../skychat_pairing.md)
describes how it works.

```bash
skywire cli skychat pair add -t <peer-pk>            # invite
skywire cli skychat pair accept --from <peer-pk>     # or: pair decline --from
skywire cli skychat pair send -t <peer-pk> -m "hi"
skywire cli skychat pair list
skywire cli skychat pair remove -t <peer-pk>
```

Replies are pushed. Read them with `skywire cli skychat listen` or
`skywire cli skychat events --channel pair`. For a script that runs now and
then, `pair poll --since <RFC3339> --limit 100` reads the messages that the
visor still holds.

## Aliases

```bash
skywire cli skychat alias add <name> <pk>
skywire cli skychat alias ls
skywire cli skychat alias rm <name>
```

## The SSE-hub gotcha

The control surface you talk to *is* the SSE hub. If you also run a
**standalone** skychat (its own `:8002` hub), messages don't cross between
hubs — DMs routed through the visor land on **`:8001`**, not the
standalone. Run `listen` against **both** surfaces if you operate both, and
read deduplicated by message id (SSE replays on reconnect).

## See also

- [README.md](README.md) — the model, all modes, ports, command map
- [standalone-skychat.md](standalone-skychat.md) — standalone / TCP-direct / CXO
