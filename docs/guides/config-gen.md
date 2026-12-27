# Visor configuration — config generation

How the visor's JSON config is produced, and the SKYENV variables that drive
it.

**On a packaged install, you want `skywire autoconfig`, not `config gen`
directly** — every package update regenerates the config from
`/etc/skywire.conf`, so a hand-run `config gen` is replaced at the next
update. See [which one to use](configuration.md#which-one-autoconfig-or-config-gen).
This page documents what both of them are driving.

For runtime configuration — changing a running visor without editing the
config — see [config-runtime.md](config-runtime.md).

## The two things to run

This page does not reproduce the command's help or the SKYENV template,
because the binary prints both and a pasted copy goes stale (it had, in three
separate places, each differently):

```bash
skywire cli config gen --all      # every flag, including the hidden ones
skywire cli config gen -q         # the annotated SKYENV template
```

The Linux packages write that template to `/etc/skywire.conf` when the file
does not exist. Without a package, write it yourself. This replaces an
existing file:

```bash
skywire cli config gen -q | sudo tee /etc/skywire.conf   # write the template
# edit /etc/skywire.conf, uncommenting what you want
skywire autoconfig                                        # apply it
```

The per-flag reference is generated from the live command tree and served
alongside this page at [cli/config](../skywire/cli/config/README.md).

## SKYENV variables

Every variable of the template, taken from `skywire cli config gen -q`.

The template carries each variable commented out, and "Template value" is the
value on that commented line. It is an example, not always the default. Where
the description gives a default, that is what applies when the variable is not
set. Uncomment a line to use it.

### Installation path

| Variable | Template value | Description |
|----------|----------------|-------------|
| `PKGENV` | `true` | Default config paths for the installer or package (system paths) |
| `USRENV` | `true` | Default config paths for the current userspace |
| `SVCCONF` | `"services-config.json"` | service conf path override |
| `DMSGCONF` | `"dmsghttp-config.json"` | dmsghttp config path override |
| `OUTPUT` | `'./skywire-config.json'` | Output path of the config file |
| `BINPATH` | `'./apps'` | Set app bin_path |

### Deployment

| Variable | Template value | Description |
|----------|----------------|-------------|
| `SVCCONFADDR` | `('')` | Set custom service conf URLs |
| `DMSGHTTP` | `true` | Use dmsghttp to connect to the production deployment |
| `MINDMSGSESS` | `8` | Number of dmsg serverts to connect to (0 unlimits) |
| `DMSGSERVERS` | `('')` | Use only these dmsg servers, each as &lt;public key&gt;@&lt;ip:port&gt;. The visor then connects to no other dmsg server, not even to reach a visor on one |

### Transports

| Variable | Template value | Description |
|----------|----------------|-------------|
| `VISORISPUBLIC` | `true` | Other Visors will automatically establish transports to this visor requires port forwarding or public ip |
| `DISABLEPUBLICAUTOCONN` | `true` | Disable auto-transports to public visors from this visor |
| `TPSETUPPKS` | `('')` | Add transport setup public keys |

### Ports

| Variable | Template value | Description |
|----------|----------------|-------------|
| `SUDPHPORT` | `0` | set port for UDP connections / SUDPH transports |
| `STCPRPORT` | `0` | set port for TCP connections / STCPR or STCP transports |
| `TRANSPORTPORT` | `0` | set ONE shared master port for all transport types (stcpr+WS on &lt;port&gt;/tcp, quic+sudph+wt+webrtc on &lt;port&gt;/udp). Overrides SUDPHPORT/STCPRPORT unless those are set to break a type out onto its own port. 0 = per-type ports. |

### Routing

| Variable | Template value | Description |
|----------|----------------|-------------|
| `ROUTESETUPPKS` | `('')` | Add route setup-node public keys |
| `CASCADE` | `true` | Set up routes from the source (cascade) instead of through a route setup node. A browser visor uses it by default; CASCADE=false turns it off there. |
| `CALCULATEROUTES` | `true` | Enable local route calculation (instead of using route finder) |
| `MINHOPS` | `1` | Minimum route hops. 0 turns routing off, 1 allows direct routes, 2 or more always goes through other visors, for sender privacy |
| `NODIRECTTRANSPORTS` | `true` | Never create direct transports. dmsg is still used |
| `NODMSGSERVERTRANSPORTS` | `true` | Do not keep a transport to each dmsg server the visor holds a session with |
| `ARTRANSPORTLIMIT` | `0` | Address resolver registration: 0 or more registers (the default); a negative value never registers, so other visors cannot open direct transports to this one. It can still dial out. Only the sign matters. |
| `MUXFEC` | `true` | Forward error correction on mux routes. Both ends must enable it. |
| `FLIGHTRECORDER` | `true` | Keep a rolling execution trace in local/log/flightrec for stall diagnosis |

### Remote Access

| Variable | Template value | Description |
|----------|----------------|-------------|
| `HYPERVISORPKS` | `('')` | Set remote hypervisor public keys |
| `WSPEERS` | `('')` | Peers held as WebSocket transports at a known address: &lt;pk&gt;@&lt;ws(s)://host[:port]/path&gt; |
| `DMSGPTYPKS` | `('')` | Grant access to pseudoterminal (pty) for public keys |
| `PTYRPCEXEC` | `true` | Let the visor RPC start pty commands (for a control or jump host only) |
| `PTYSSHLISTEN` | `':2022'` | Serve pty on a direct TCP listener too |
| `PTYPERSIST` | `true` | Keep pty sessions alive when the client disconnects |
| `NODMSGSCP` | `true` | Do not serve files over dmsgscp |
| `DMSGSCPROOT` | `''` | Directory dmsgscp serves. Default is local/scp-root |

### Survey Access

| Variable | Template value | Description |
|----------|----------------|-------------|
| `SURVEYPKS` | `('')` | Grant access for survey collection to these public keys |

### Hypervisor UI

| Variable | Template value | Description |
|----------|----------------|-------------|
| `ISHYPERVISOR` | `true` | Start the hypervisor interface for this visor |
| `HVHTTPADDR` | `'127.0.0.1:8000'` | Hypervisor web-UI listen address (host:port). Default '127.0.0.1:8000', reachable only from this machine. Set ':8000' to serve it on every interface (http://&lt;this-host-ip&gt;:8000 from the LAN, as a Skyminer router forward needs), or pin one LAN IP, e.g. '192.168.0.2:8000'. |
| `HVDESKADDR` | `'127.0.0.1:8010'` | Desk listen address (host:port): the wasm-visor hypervisor UI, served beside the dashboard with the same API and the same login. Default '127.0.0.1:8010'; set ':8010' to serve it on the LAN. |
| `ENABLEPKENDPOINT` | `true` | Expose an unauthenticated GET /api/pk on the hypervisor (returns this visor's public key). Off by default; skybian / Arch-ARM image builds set it so a freshly-imaged board can be discovered on the LAN, which also needs HVHTTPADDR on a LAN address such as ':8000'. |

### Browse origin

| Variable | Template value | Description |
|----------|----------------|-------------|
| `BROWSESUFFIX` | `'.example.net'` | Domain the "real-origin" browse path serves untrusted mesh content under — a SEPARATE eTLD+1 from the visor's own domain, so browsed content is cookie- and origin-isolated from the visor identity. Leading dot. Empty uses the deployment default from services-config.json, and on a local visor that is '.mesh.localhost' (loopback, a secure context, no certificate needed). |
| `BROWSETLSCERT` | `'/etc/skywire/browse.crt'` | A real wildcard certificate for \*.&lt;BROWSESUFFIX&gt;, so the browse origin and the status pages load over HTTPS with no warning. Both are needed; empty means plain HTTP on loopback. |
| `BROWSETLSKEY` | `'/etc/skywire/browse.key'` | See `BROWSETLSCERT` above. |

### Hypervisor login, dmsg server and deployment

| Variable | Template value | Description |
|----------|----------------|-------------|
| `HVAUTH` | `false` | Password gate on the hypervisor UI. Unset leaves it as-is: on for a first run, and a regen keeps whatever the config already had. Set it to make the choice survive a config rebuild (autoconfig runs on every package update). Windows and macOS force the gate on regardless. |
| `HVUIDISABLE` | `true` | Run the hypervisor without its web UI. The RPC and managed visors stay up. |
| `LANDMSGPORT` | `8082` | Pin the DMSG server's TCP port for stable WAN reachability. Default 0 = OS-assigned at runtime (changes every restart — fine for LAN-only, bad for remote visors that need a stable address). Set to a chosen port (e.g. 8082) and port-forward it on your router for WAN access. |
| `LANDMSGPUBLIC` | `'203.0.113.42:8082'` | Advertise a WAN-reachable address to remote visors (host:port). Empty = LAN-only. Combine with LANDMSGPORT + a router port-forward for hypervisors on a NAT. |
| `DMSGSERVERCONF` | `'/etc/skywire-dmsg.json'` | Run a public dmsg server inside the visor from a standalone dmsg-server config file (the one "skywire dmsg server start &lt;file&gt;" used). Replaces a separate dmsg server unit on the same host: stop and disable that unit first, and drop it from RESTART_SERVICES. The server keeps its own key, ports, wss domain and health endpoint from that file. |
| `DMSGSERVER` | `true` | Run a dmsg server inside the visor on the visor's OWN key, so the host has one identity and one discovery entry carrying both roles. The server shares the visor's transport port, so pin TRANSPORTPORT to a port that is actually reachable from outside. Mutually exclusive with DMSGSERVERCONF, which runs a server on its own key instead. |
| `DMSGSERVERPUBLIC` | `'1.2.3.4:30084'` | Address the in-visor dmsg server advertises (host:port). Empty advertises whatever its listener resolves to, which is only right on a LAN. |
| `DEPLOYMENT` | `'1.2.3.4:8080'` | Run a whole deployment in this visor and use it instead of prod: dmsg discovery, a dmsg server on the visor's key, setup and transport setup nodes, transport and service discovery, the address resolver and the route finder. Give the public host[:port] of its dmsg server. That port becomes the visor's transport port. It and UDP port+13 must be reachable. 'skywire cli config deployment' prints the services-config other visors join with. |
| `DEPLOYMENTREDIS` | `'redis://127.0.0.1:6379'` | Redis for the deployment, a URL or a socket path. Empty keeps every entry in memory, so a restart starts the deployment empty. |
| `DEPLOYMENTWSSSUFFIX` | `'dmsg.example.net'` | Domain suffix of the deployment dmsg server's wss front, so browser visors can reach it at wss://&lt;pk label&gt;.&lt;suffix&gt;/dmsg. Point that name at this host and terminate TLS for it, or set DMSGSERVERWSTLS. See [custom-deployment.md](custom-deployment.md). |
| `SKYDEPLOY` | `'/opt/skywire/deployment-services.json'` | Join a private deployment: the services-config its host prints with 'skywire cli config deployment'. It replaces prod's for config gen and, through a drop-in autoconfig writes, for the visor. A deployment host gets its own export here. |
| `DMSGSERVERWSTLS` | `':443'` | Where the in-visor dmsg server self-terminates TLS for its wss front via Let's Encrypt, so a browser or wasm visor can reach it. Set it on a host with NO reverse proxy — including any host where the standalone dmsg server used to be the thing serving :443, since folding it into the visor retired that listener. Leave it empty where Caddy (or another front) already owns :443. |
| `NODMSGRELAY` | `true` | The local dmsg relay is served on a unix socket by default. NODMSGRELAY=true turns it off. DMSGRELAYADDR also serves it on a loopback address, for local services running as another user, and needs DMSGRELAYKEYS. |
| `DMSGRELAYADDR` | `'127.0.0.1:8083'` | See `NODMSGRELAY` above. |
| `DMSGRELAYKEYS` | `''` | See `NODMSGRELAY` above. |

### Rewards

| Variable | Template value | Description |
|----------|----------------|-------------|
| `REWARDSKYADDR` | `''` | Reward account xpub (BIP44, account level). A single address set earlier still works, but a new one must be an xpub. |

### Alerts

| Variable | Template value | Description |
|----------|----------------|-------------|
| `ALERTEMAIL` | `''` | Email address(es), comma separated, to mail when a visor this one watches goes offline and when it is back. Watched are the visors its hypervisor manages. Delay, relay and webhook are set with 'skywire cli visor alerts set' or the hypervisor UI. |

### Apps

| Variable | Template value | Description |
|----------|----------------|-------------|
| `DISPLAYNODEIP` | `true` | Display the node ip in the service discovery for any public services this visor is running |
| `VPNSERVER` | `true` | Autostart vpn server for this visor |
| `DISABLEAPPS` | `'vpn-server,skychat'` | Apps to leave out of the launcher config, comma separated. |
| `EXTERNALAPPS` | `true` | Run the launcher apps as their own processes instead of inside the visor. |
| `VPNROUTER` | `false` | Autostart the vpn-router: a LAN/WiFi gateway that NATs downstream clients into the vpn-client tunnel. Needs VPNROUTERLANIFC (the downstream interface). Requires root + the vpn-client running. |
| `VPNROUTERLANIFC` | `'eth1'` | Downstream interface the vpn-router serves. Ethernet-out: a second/USB NIC (e.g. eth1). WiFi-out: the wireless interface (e.g. wlan0) — also set VPNROUTERWIFI=true. The visor's own uplink (that reaches the vpn-server over the mesh) must be a DIFFERENT interface. |
| `VPNROUTERSUBNET` | `'192.168.42.1/24'` | vpn-router gateway + downstream subnet, as &lt;gateway-ip&gt;/&lt;prefix&gt; (default 192.168.42.1/24) |
| `VPNROUTERWIFI` | `false` | WiFi-out: run hostapd (an access point) on VPNROUTERLANIFC so wireless clients associate and are routed through the VPN. Leave false for the ethernet-out variant. (rtl8723bs on the original skyminer boards can be unstable in AP mode — a USB WiFi dongle is the robust option.) |
| `VPNROUTERSSID` | `'skywire-vpn'` | WiFi SSID / WPA2 passphrase (8–63 chars) for the WiFi-out variant. Set VPNROUTEROPEN=true for a passphrase-less open network instead. |
| `VPNROUTERPASSPHRASE` | `''` | See `VPNROUTERSSID` above. |
| `VPNROUTEROPEN` | `false` | See `VPNROUTERSSID` above. |
| `VPNROUTERBAND` | `'2.4'` | WiFi band ('2.4' or '5'), channel (0 = default for the band), and regulatory country code for the WiFi-out variant. |
| `VPNROUTERCHANNEL` | `0` | See `VPNROUTERBAND` above. |
| `VPNROUTERCOUNTRY` | `'US'` | See `VPNROUTERBAND` above. |
| `VPNROUTERMESHGW` | `false` | Mesh gateway: additionally let downstream clients reach mesh services by name — resolve \*.dmsg / \*.skynet to a synthetic IP and transparently proxy the connection over the mesh (no SOCKS, no per-device setup). The dest port is the mesh routing port. VPNROUTERMESHGWCIDR is the synthetic-IP pool (default 100.64.0.0/16; change only if it collides with your LAN). |
| `VPNROUTERMESHGWCIDR` | `'100.64.0.0/16'` | See `VPNROUTERMESHGW` above. |
| `VPNROUTERMESHTLS` | `false` | Mesh gateway HTTPS: TLS-MITM connections to \*.dmsg / \*.skynet on :443 — the gateway terminates TLS with a self-generated CA (persisted under &lt;local&gt;/mesh-gateway-ca/) and bridges plaintext to the mesh service, so browsers get a secure context. LAN clients must install that CA as trusted; its path + fingerprint are logged on first start. |
| `PROXYCLIENTPK` | `''` | Set server public key for proxy client to connect to |
| `STARTPROXYCLIENT` | `true` | Enable autostart of the proxy client |
| `PROXYSERVER` | `false` | Autostart proxy server |
| `SKYCHAT` | `false` | Autostart skychat |
| `SKYCHATADDR` | `'127.0.0.1:8001'` | Skychat local address |
| `SKYCHATPORTLESS` | `false` | Run skychat with no TCP port at all: the UI is then reachable only through the hypervisor. Default: false (skychat binds SKYCHATADDR). |
| `SKYCHATPAIR` | `false` | Skychat pair-RPC channel to visor (required for group chat). Default: true. Set to false to disable group-chat plumbing. |
| `DMSGWEB` | `true` | Autostart the dmsgweb SOCKS bridge (browse dmsg sites over a local SOCKS5 proxy). Off by default. |
| `DMSGWEBUPSTREAM` | `'127.0.0.1:4446'` | Upstream SOCKS5 server dmsgweb forwards NON-.dmsg traffic to. Leave unset to auto-chain to skynetweb (4445 -&gt; 4446), which is what makes one proxy cover .dmsg, .skynet and clearnet. |
| `SKYNETWEB` | `true` | Autostart the skynetweb bridge (serve/reach skynet sites). Off by default. |
| `SKYNETWEBUPSTREAM` | `'127.0.0.1:1080'` | Upstream SOCKS5 server skynetweb forwards NON-.skynet traffic to. 127.0.0.1:1080 is the skysocks-client, i.e. the clearnet exit. Unset, it is skysocks-client when that autostarts. 'direct' dials it from this host, and 'none' refuses it so the proxy reaches only .dmsg and .skynet names. |
| `DMSGWEBADDR` | `'0.0.0.0'` | See `SKYNETWEBUPSTREAM` above. |
| `SKYNETWEBADDR` | `'0.0.0.0'` | See `SKYNETWEBUPSTREAM` above. |
| `DMSGWEBSK` | `''` | Run the dmsg resolver under this secret key instead of the visor's |
| `NOBROWSEORIGIN` | `true` | Do not serve the local real-origin browse proxy and status pages |
| `RESOLVERCA` | `'/root/.skywire/resolver'` | Serve HTTPS for .dmsg and .skynet from both resolvers, with the CA in this directory (ca.crt and ca.key from 'skywire cli resolver ca gen'). Browsers must trust ca.crt, and the URL needs the base32 key: 'skywire cli pk dnslabel'. |
| `SKYDNS` | `true` | Autostart skydns: .dmsg and .skynet names for every program on this host, with no proxy settings. It takes a tun, so it needs CAP_NET_ADMIN. It is on by default where systemd-resolved runs and the config is made as root, and then only answers the mesh names. Elsewhere it puts itself first in /etc/resolv.conf, so it stays off unless set here. With RESOLVERCA set it serves HTTPS too. |
| `WISPSOCKS` | `'127.0.0.1:1080'` | Embedded Wisp server: the backend a browser-side Linux guest asks to open its connections. Every browser visor runs it on virtual-loopback port 6001, and no native visor does. Its streams leave over skywire, through this SOCKS5 proxy. Leave unset for the local skysocks-client, i.e. the clearnet exit. |
| `RESOLVERS` | `('')` | ADDITIONAL resolving proxies, beyond the DMSGWEB/SKYNETWEB pair above. One array element per proxy: &lt;kind&gt;:&lt;port&gt;[;key=value…], where kind is dmsg or skynet and the options are name=, addr=, suffix=, sk=, upstream=, chain= and alias=. The port is required — there is no default for an extra resolver, since defaulting one would land it on top of DMSGWEB's 4445. A second .dmsg proxy on the LAN, under its OWN dmsg identity (so the LAN's requests are attributable to a key you can revoke without rotating the visor's), not chained to anything (so it does not become an open clearnet proxy for every device on the network): RESOLVERS=('dmsg:4447;name=lan;addr=0.0.0.0;sk=&lt;64-hex-secret-key&gt;;chain=false') A .dmsg and a .skynet proxy side by side: RESOLVERS=('dmsg:4447;name=alt' 'skynet:4448;name=alt-skynet') |
| `SKYMAILBRIDGE` | `false` | Autostart the skymail bridge (SMTP &lt;-&gt; skywire mail gateway). Off by default. |
| `PROXYSERVERWL` | `('')` | Whitelist public keys for the proxy server (empty = allow all) |
| `VPNKS` | `true` | Set VPN client killswitch |
| `ADDVPNPK` | `''` | Set vpn server public key for the vpn client to use |
| `VPNSERVERWL` | `('')` | Whitelist public keys for the vpn server (empty = allow all) |
| `VPNSEVERSECURE` | `''` | Keep VPN clients out of the local network of the VPN server. `false` lets them reach it |
| `VPNSEVERNETIFC` | `''` | Set VPN Server network interface - i.e. eth0 |

### Skycoin embedded apps

| Variable | Template value | Description |
|----------|----------------|-------------|
| `SKYCOIND` | `true` | Autostart skycoin daemon (full node, syncs the chain) |
| `SKYCOIND_FIBER_TOML` | `'/path/to/fiber.toml'` | FIBER_TOML path. Empty = vanilla skycoin. Set to a fiber.toml to make the daemon serve a fibercoin chain instead. |
| `SKYCOIND_API_SETS` | `'STATUS,WALLET,READ'` | API sets to enable on the daemon (comma-separated list). Empty = all of them. See: 'skywire skycoin daemon --help' for the full list. Common values: STATUS,WALLET,READ,TXN,BACKGROUND_SCANNER |
| `SKYCOIND_USER` | `'youruser'` | Drop skycoin daemon to this user (POSIX setuid before exec). Empty = run as the visor's own UID. The chain ends up under ~&lt;user&gt;/.skycoin/data.db, so picking the right user matters for chain ownership across upgrades. |
| `SKYCOIND_INSTANCES` | `('skycoin' 'mdl')` | Run multiple skycoin daemon instances (one per fibercoin chain), comma-separated instance names. Empty = the single default daemon. Each instance takes its own fiber.toml / API-sets / port set. |
| `SKYCOIND_FLAGS` | `'-launch-browser=false'` | Extra flags passed verbatim to each skycoin daemon invocation. |
| `SKYCOINWEB` | `true` | Autostart skycoin-web thin-client wallet. On by default in a browser visor, where the dashboard's Wallet tab is its page. |
| `SKYCOINWEBADDR` | `'127.0.0.1:8002'` | skycoin-web bind address (default 127.0.0.1:8002 — bumped one up from skycoin's upstream default of 8001 because skychat is already pinned at 127.0.0.1:8001 in skywire). none opens no port; the dashboard's Wallet tab still serves it. none is the default in a browser visor. |
| `SKYCOINWEBNODES` | `('')` | Node URLs the wallet talks to. Bash array — set one per fibercoin you want the wallet to multi-coin-browse. Empty = upstream default (https://node.skycoin.com). For local-daemon use, point at the daemon's bind: SKYCOINWEBNODES=('http://127.0.0.1:6420') For multi-chain: SKYCOINWEBNODES=('http://127.0.0.1:6420' 'http://127.0.0.1:6421') |
| `WALLETCUSTODY` | `'browser'` | Where the skycoin-web wallet keeps its keys: browser, disk or remote. disk uses WALLETDIR, remote uses the wallets on the visor WALLETREMOTE. |
| `WALLETDIR` | `'/root/.skycoin/wallets'` | See `WALLETCUSTODY` above. |
| `WALLETREMOTE` | `'<visor-pk>'` | See `WALLETCUSTODY` above. |
| `NOWALLET` | `true` | Do not serve the skycoin-web wallet frontend. |
| `SKYCOINWEBWALLET` | `''` | Wallet directory override. Empty = upstream default at $HOME/.skycoin/wallets of whichever user the app runs as (see SKYCOINWEBUSER below). A browser visor defaults to /opt/skywire/wallets, which the tab keeps across reloads. |
| `SKYCOINWEBELECTRUM` | `''` | Electrum servers for Bitcoin, comma separated and tried in order. Empty = skycoin-web's built-in list. none = no Bitcoin. A value here also replaces the one in an existing config on the next regeneration. |
| `SKYCOINWEBUSER` | `'youruser'` | Drop skycoin-web to this user (POSIX setuid before exec). Empty = run as the visor's own UID. Required when the visor runs as _skywire and the wallet should access the operator's ~/.skycoin/wallets directory. The launcher only honors this in external mode (Binary set on the AppConfig entry, which the default skycoin-web entry already has). |
| `COIN_NODES` | `('')` | Advertise already-running fibercoin nodes over dmsg + service discovery (type=coin), so a thin-client wallet — including the browser wasm visor — can discover and reach a node for the right coin over the mesh, with no local full node and no launch flags. Bash array. Each entry is "&lt;local_addr&gt;[@&lt;dmsg_port&gt;]" where local_addr is the node's HTTP API on this host; dmsg_port defaults to local_addr's port. The node runs INDEPENDENTLY of the visor (it need not be a skywire SKYCOIND app) and is health-gated: the visor advertises it only while its /api/v1/health answers. COIN_NODES=('127.0.0.1:6420') Multi-coin (skycoin + a fibercoin on 6430): COIN_NODES=('127.0.0.1:6420' '127.0.0.1:6430@6430') |

### Advanced Tuning

| Variable | Template value | Description |
|----------|----------------|-------------|
| `CLIADDR` | `'localhost:3435'` | CLI RPC address (default localhost:3435) Use 0.0.0.0:3435 for Docker/remote access |
| `STUNSERVERS` | `('')` | STUN servers for NAT traversal |
| `SHUTDOWNTIMEOUT` | `'10s'` | Graceful shutdown timeout (default 10s) |
| `REGTIMEOUT` | `'10m'` | Public visor registration timeout (default 10m) |
| `MAXTRANSPORTS` | `2048` | Public visor only: stop advertising in service discovery while this visor serves more than N distinct peers (default 2048). A soft limit: it counts peers, not transports, and closes nothing. |
| `MUXROUTES` | `0` | Number of parallel mux routes per connection (default 0) |
| `POLICYPERDIAL` | `''` | Per-dial routing policy: preset:&lt;name&gt; (e.g. preset:adaptive), @/path/policy.star, @/path/policy.wasm, inline Starlark, or empty |

### Auto-Update (skywire-autoupdate package)

| Variable | Template value | Description |
|----------|----------------|-------------|
| `UPDATE_CHANNEL` | `binary` | Update channel: "binary" = download the prebuilt linux binary for this arch from the rolling develop-latest GitHub pre-release, rebuilt on every push to develop and verified against SHA256SUMS. No compile, no Go toolchain, no Go caches. The default on amd64, arm64 and arm. "binary-develop" = the same as "binary" "develop" = build the latest develop branch commit from source (the default on other architectures) "latest" = build the latest tagged release version from source "&lt;hash&gt;" = build a specific commit hash from source |
| `GOPROXY_MODE` | `(empty)` | Go module proxy mode for the source-build channels (develop/latest/&lt;hash&gt;). Unset (default): try GOPROXY=direct first, then fall back to the default module proxy (proxy.golang.org) if the direct git fetch fails. "direct" = only ever fetch direct from git (no proxy fallback) "proxy" = only ever use the default module proxy (never direct) |
| `DEPLOY_DIR` | `''` | Docker deployment directory (for skywire-docker-update) Set this to enable auto-updating docker-based deployment services. The directory must contain a compose.yaml or docker-compose.yml. |
| `RESTART_SERVICES` | `('dmsgweb-surveys.service')` | Extra services to restart after a successful binary update. Bash array of systemd unit names, restarted at the END of skywire-update — ONLY when a new binary was actually installed (never on a no-op update tick or a plain 'skywire autoconfig' run). Use for standalone units that depend on the skywire binary, e.g. a separate dmsgweb SOCKS5 proxy. The skywire service is always restarted on update; do not list it here. |

### Miscellaneous

| Variable | Template value | Description |
|----------|----------------|-------------|
| `SK` | `''` | Set secret key |
| `VERSION` | `''` | Custom config version override |
| `LOGLVL` | `debug` | Set visor runtime log level. Default is info ; uncomment for debug logging |
| `LOGHOOKLEVEL` | `'debug'` | Most verbose level kept for /debug/log. Default is info |
| `LOGSERVERADDR` | `'localhost:8002'` | Also serve the log server on a local address, without auth |
| `STATSRETENTION` | `30` | Keep up to this many days of local telemetry (default 30) |
| `NOSTATS` | `true` | Do not keep or publish local telemetry |
| `MEMORYLIMIT` | `none` | Go memory limit of the visor: none (default), auto or a size like 256MiB |
| `AUTOCONNMAXTOTAL` | `0` | Cap on transports public autoconnect dials, all types together (0 = no cap) |
| `AUTOCONNSITELINKS` | `2` | Transports autoconnect keeps between two sites (default 2, 0 = no limit) |
| `AUTOCONNMAXPERTYPE` | `'sudph=40,webrtc=10'` | Cap on transports autoconnect dials per type |

## JSON Config Sections

The main sections of the generated `skywire-config.json`. `skywire cli config
show` prints all of them.

| Section | Description | Runtime equivalent |
|---------|-------------|--------------------|
| `dmsg` | DMSG client configuration | [DMSG management](config-runtime.md#dmsg-dmsg) |
| `pty` | Terminal access: the whitelist of keys and what they may do | [Hypervisor](config-runtime.md#hypervisor-hypervisor) |
| `transport` | Transport layer config | [Transport management](config-runtime.md#transport-transport) |
| `routing` | Route setup nodes, route finder | [Route management](config-runtime.md#routing-routing) |
| `launcher` | App launcher, service discovery | [App management](config-runtime.md#apps-launcher) |
| `skynet_web`, `dmsg_web` | The resolving proxies | [Resolving proxies](config-runtime.md#resolving-proxies) |
| `rewards` | For the operator of a reward system: its web UI | — |
| `hypervisor` | Hypervisor web UI | [Hypervisor](config-runtime.md#hypervisor-hypervisor) |

## Config Update (persistent)

Update the config file without regenerating (changes apply on restart):

```bash
skywire cli config update -a                          # refresh service endpoints
skywire cli config update hv --add-pks <pk>           # add hypervisor
skywire cli config update ss --whitelist <pk1>,<pk2>  # proxy server whitelist
skywire cli config update vpns --netifc eth0          # VPN server interface
skywire cli config update vpnc --add-server <pk>      # VPN client server
skywire cli config update sc --add-server <pk>        # proxy client server
skywire cli config update --log-level debug           # log level
skywire cli config update --public-autoconn true      # public autoconnect
skywire cli config update --set-minhop 1              # minimum route hops
```

For runtime changes that take effect immediately (without restart),
see [config-runtime.md](config-runtime.md).
