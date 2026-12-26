# Desk tour

The text of the tour the desk's launcher opens as the app `tour`. Edit the
wording here; the binary embeds this file when it is built, and
`desk_tour_text.go` keeps only the wiring (the app each step opens, and which
steps make the short tour), matched by the `##` id.

How a step is written:

- `## <id>` starts a step. The id must match the wiring in `desk_tour_text.go`;
  the order of the steps here is the order of the tour, short or full.
- `Title:` and `Body:` hold the text. A field's text runs until the next field
  or step.
- The text may use `**bold**`, `*italic*`, `` `code` ``, lines starting with
  `- ` for a list, and a blank line for a paragraph break.

The copy narrates rather than instructs — it describes what a thing is, not
what the reader should do with it. This tour carries the claim the dashboard
tour deliberately does not make: a visor running in a browser tab, with a
desktop around it, is an unusual thing. The dashboard next door is an
ordinary admin console and says so.

## intro

Title: A visor, running in a browser tab

Body:
Not a page describing Skywire, and not a remote session: the **wasm binary
serving this page is a full visor**, routing on the mesh from inside this tab.
Around it is a **desk** — a real window manager whose windows move, resize,
dock and stack. Nothing was installed. Nothing is running on a server on the
reader's behalf. Everything in the following windows executes here.

The **short tour** covers the browser, the proxy, one site over two networks,
chat, the shell, the key and the dashboard. The **full tour** takes in every app on the desk.

## launcher

Title: The launcher

Body:
Every app opens from the **launcher**, the button at the corner of the taskbar,
this tour included, so it can be closed and reopened. From here each step
**opens the app it describes**, beside this window. Windows that get moved or
resized are left alone afterwards; untouched ones are tidied up.

## browser

Title: browser — two networks at once

Body:
**netscrape** resolves two kinds of address. A `<pk>.dmsg` address fetches a
site directly from another visor over dmsg: no DNS, no certificate authority,
the **public key is the address and the authentication at once**. A clearnet
address is fetched by an **exit visor** instead — selected automatically unless
one is pinned — so the site sees the exit's address. The page open now,
`ip.skycoin.com`, shows which address that is. Names like `skywire.dmsg` are a
local convenience, not a namespace anyone can squat.

## proxy-status

Title: status.skysocks — the proxy, seen from inside

Body:
That page came over the mesh, and `status.skysocks` shows how. It is served by
this tab's own proxy client rather than by any site: the **session to the
exit** visor and the route to it, each leg's transport and round-trip time, the
**tunnels** carrying the traffic, and the **streams** open on them right now
with their bytes and rate. It updates live, so every page the browser fetches
through the exit appears here as streams while it loads.

## site-dmsg

Title: A site addressed by its key

Body:
This is the status page of Skywire's deployment services, the same page
`status.skywire.dev` serves on the web. Here it comes from the visor that hosts
it, at `status.skywire.dev.<key>.dmsg`. The key in the name is that visor's
public key, so it is **the address and the authentication at once**: no DNS
lookup and no certificate authority decide where the request goes or who
answers it. The connection runs through the **dmsg relays**, which any visor
can reach.

## site-skynet

Title: The same site over skynet

Body:
The same page again, from the same visor, at the same name ending in `.skynet`
instead. This time the request travels on a **skynet route**, set up by the
visors' routers across transports, the visor-to-visor links the dashboard
lists, rather than as a plain dmsg stream. It is the network the proxy and the
other apps use. One site, one key, two networks.

## skychat

Title: skychat — the Skywire community group

Body:
**Skywire** is a public skychat group: a federated room hosted by one visor and
addressed by that visor's key and the group's id, as
`skychat://<host key>/<group id>`. It opens in the dashboard's Chat tab with the
address filled in beside a **Join** button. Nothing joins on its own. After that
click the room opens, messages posted to it from then on arrive here, and a
post goes to every member signed with this tab's key. On a native visor `skywire cli skychat group join` takes the
same address.

## console

Title: console — a shell with no server

Body:
The console is **websh**, running in the same wasm runtime as the visor. There
is no host on the other end of it. Pipes, globbing, control flow, job control,
`jq` and `awk` all work, and the visor's own commands emit JSON into the
pipeline — the same scripting surface `skywire cli` gives a native visor.

## files

Title: files — one filesystem, two views

Body:
The file browser and the shell share a single in-memory filesystem.
`echo hi > /notes.txt` in the console appears here; an edit here is visible to
`cat`. Nothing touches the host disk. The browser keeps the files in its own
storage, so they are still there after a reload.

## hostbridge

Title: host bridge — the computer's ports

Body:
A tab cannot listen on a port of its computer or open a raw socket, so other
visors cannot dial it and local programs cannot reach its proxy. The **host
bridge** is a small program, about 750 KiB, that does that on the tab's
behalf: it runs the stcpr and sudph transports on the computer's ports and
forwards local ports into the visor, such as its SOCKS proxy. It keeps no keys.
This page offers the build for this computer and the command to run it.

On a page a hypervisor serves, the **terminal** app is that host's own shell
rather than websh.

## linux

Title: linux — a guest system on this visor

Body:
Where the page serves it, the **linux** app in the launcher runs LinuxOnTab, a
Linux system in the tab. Its connections and DNS lookups go through this
visor and leave through a **proxy exit**, so the internet sees the exit's
address and never this computer's. It needs a Chromium-based browser, and it
is not opened here because its disk image is a large download.

## mail

Title: mail — addressed by key

Body:
A mailbox whose address is a **public key**, delivered across the mesh rather
than through a provider. There is no account to register and no server holding
the messages; a whitelist decides who can deliver. Mail is a visor app, so it
opens as the dashboard's Mail tab, as it does on a native visor.

Mail for a visor that is offline waits in the **Outbox**. When this tab is the
hypervisor of a desktop visor, that visor gets a sealed copy it cannot read and
delivers it after the tab is closed.

## identity

Title: identity — the key is the visor

Body:
This tab's visor *is* a keypair, and this is where it lives. **Export** backs
it up or moves the visor to another device; importing one and reloading
restarts the visor under that key. The secret half leaves the tab only as
copied text. There is nobody to recover it from.

## dashboard

Title: The dashboard is a tab in it

Body:
The **hypervisor dashboard** — visor list, transports, routing, the mesh-wide
views — is not a desk window of its own. It is a web page this visor serves
on its virtual loopback, opened here as a browser tab at `vnet:8001`, the same
page a native visor serves. That is the seam. It is ordinary admin software,
which is why it gets a separate, plainer tour, behind the **?** button in its
corner.

## pair

Title: pair — driving the host visor

Body:
Pairing asks the visor serving this page to accept **this tab** as its
hypervisor. The operator approves a fingerprint shown by
`skywire cli visor hv pair`, or hands over a one-time code. After that the
dashboard tab is managing a real visor on the host.

## settings

Title: settings — what each reload builds

Body:
This tab's `skywire.conf`: the services it points at and the options every
reload generates the visor's config from. A browser visor is rebuilt from this
file on each start, so changes have to land here to survive one.

## install

Title: install — surviving the address

Body:
Installed as an app, the desk opens on its own from the browser's storage and
keeps working when the address that served it is unreachable. For a tool whose
job is browsing a mesh, not needing the network in order to start is most of
the point. **Install Skywire** in the launcher offers it, where the browser
allows.

## close

Title: Nothing installed, still there tomorrow

Body:
No install, no account, no server: a visor, a desktop, a shell, a browser and a
mailbox in one tab. The visor stops when the tab closes. Its key, its settings
and its files stay in this browser's storage and return on the next visit,
unless the page runs in its temporary mode, which says so at the start.
Clearing the browser's data removes them, so an exported key is the backup.

The walk continues in the **dashboard**, which has just opened with its own
tour running: the visor list, transports, routing, the proxy and VPN apps, and
the mesh-wide views. This tour reopens from the launcher, and **Dashboard
tour** below reopens that one.

