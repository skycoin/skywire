# Hypervisor dashboard tour

The text of the tour behind the **?** button of the dashboard. `hv-tour.js`
beside this file holds the wiring, which page each step opens and which
element it lights up, matched by the `##` id. The order here is the order of
the tour. `short: true` in the wiring marks the steps of the short tour.

- `## <id>` starts a step.
- `Title:` and `Body:` hold the text. `Title (wasm):`, `Body (native):` and so
  on give a browser visor and a native one different text.
- `More: <label>` adds a panel opened by clicking the label, and
  `Notice: <label>` a notice opened the same way.
- A field runs until the next field or step. It may use `**bold**`,
  `*italic*`, `` `code` ``, `- ` list lines and blank lines between
  paragraphs.

The text describes the screen, not the reader.

## visor-list

Title (wasm): The dashboard, served from this tab
Title (native): The hypervisor dashboard

Body (wasm):
A **hypervisor** lists the visors it manages and opens each one. Here the
visor is the wasm core running in this tab, and the tab also serves this page.
Nothing is installed. Closing the tab ends the visor unless its key was
exported.

Body (native):
A **hypervisor** lists the visors it manages and opens each one. It is a visor
itself, and it holds the keys of the visors it manages.

Notice: Open source, no warranty
Skywire and the Skycoin wallet are experimental open source software, provided
as is and without warranty. Visors hold their own keys and coins. Nobody else
can access or recover them.

## key

Title: A visor is a public key

Body:
Each visor is named by a **public key** of 66 hex characters. There are no
accounts. The key is both the identity and the address, and every link to the
visor is encrypted to it.

Body (wasm):
Each visor is named by a **public key** of 66 hex characters. There are no
accounts. The key is both the identity and the address. Its secret half stays
in this browser.

## label

Title: Label

Body:
A label to recognize a visor at a glance. It is stored in this browser and is
only cosmetic.

## dmsg

Title: dmsg ping

Body:
The round trip to the visor over **dmsg**, the encrypted relay network every
visor joins. Two visors reach each other through a dmsg server when no direct
link exists.

Body (wasm):
The round trip to the visor over **dmsg**, the encrypted relay network every
visor joins. A browser cannot open a raw socket, so it reaches the dmsg servers
over **WSS** and **WebTransport**.

## transport-counts

Title: Transports

Body:
The number of live **transports**, direct links to other visors. The count
grows as a visor finds peers. More direct links mean less relaying.

## info

Title: Info

Body:
A visor opens on **Info**: version, uptime, identity and the dmsg servers it
is connected to.

## transports

Title: Transports

Body (wasm):
One row per direct link. From a browser these are mostly WebTransport and
WebRTC.

Body (native):
One row per direct link: stcpr, sudph, quic and dmsg. NATs are hole punched
where needed, so traffic takes the shortest path.

More: Transport types
- **stcpr** is TCP, with the peer found through the address resolver.
- **sudph** is UDP through a NAT hole punch.
- **quic** is QUIC over UDP.
- **ws** and **webtransport** reach browsers.
- **webrtc** links two browsers directly.
- **dmsg** is the relayed transport.

## routing

Title: Routing

Body:
The paths traffic takes over those transports. A route is **direct** (one
hop), **multihop** (no single hop sees both ends) or **multiplexed** (several
paths at once). The route finder builds them on demand.

## bandwidth

Title: Bandwidth

Body:
What each transport carried, sent and received over time.

## apps

Title: Apps

Body (wasm):
The apps this visor runs. In a tab the useful one is
**skysocks-client-lite**, which sends this tab's web requests out through an
exit visor. It opens no local port.

Body (native):
Apps start, stop and are configured here: the **skysocks** proxy, the **VPN**
client and server, and **skychat**. On a native visor they open real local
ports.

## mail

Title: Mail

Body:
The visor's own mailbox. Mail is addressed to a public key and delivered to
that visor over dmsg or skynet. There is no account and no mail server. An
empty whitelist accepts mail from any visor.

## terminal

Title: Terminal

Body (wasm):
A shell inside this visor. In a tab it is websh, with the `skywire` command
built in.

Body (native):
A shell on the machine that runs this visor, over its pty.

## uptime

Title: Uptime

Body:
This visor's record of staying online, day by day. Rewards are paid against
it.

## logs

Title: Logs

Body:
A live tail of the visor's log.

## visor-settings

Title: Visor settings

Body:
Settings for this one visor. Settings for the whole hypervisor are on their
own page, at the end of the tour.

## mesh-visors

Title: Every visor on the mesh

Body:
A searchable directory of the whole mesh, filtered by country, version and
transport type.

## mesh-transports

Title: Every transport on the mesh

Body:
Every direct link across the mesh, which the route finder draws on. On a large
deployment this page takes a while to load.

## visualizer

Title: The mesh, drawn

Body:
The transport and route visualizers draw the same data as a graph. They open
from the top bar.

## services

Title: Services

Body:
Health of the services the mesh uses: dmsg discovery, transport discovery,
route finder, address resolver and service discovery. Each is probed over
dmsg.

## mesh-uptime

Title: Mesh uptime

Body:
How consistently each visor stayed online over 1, 7 and 30 days.

## rewards

Title: Rewards

Body:
Skycoin paid to visors that stay online and reachable.

## resources

Title: Host resources

Body:
CPU, memory and disk of the machines that run the managed visors.

## hv-settings

Title: Hypervisor settings

Body:
Password, language, theme, refresh rate and labels, for every visor this
hypervisor manages.

## close

Title: Done

Body (wasm):
That was the dashboard. The desktop around it, with the browser, shell, files
and identity, has its own tour in the launcher. This one reopens from the **?**
button.

Body (native):
That was the dashboard. It reopens from the **?** button.
