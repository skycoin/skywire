# skywire cli config gen

[← skywire cli config](../README.md)

Generate a config file

	Config defaults file may also be specified with:
	SKYENV=/path/to/skywire.conf skywire-cli config gen
	print the SKYENV file template with:
	skywire-cli config gen -q

## Usage

```
skywire cli config gen
```

## Flags

```
  -n, --stdout                               write config to stdout
  -N, --squash                               output config without whitespace or newlines
  -o, --out string                           output config: skywire-config.json
  -w, --hide                                 suppress config output to terminal
      --wallet-custody string                where the skycoin-web wallet keeps keys: browser|disk|remote
      --wallet-dir string                    wallet dir for --wallet-custody=disk (a seed-wallet store, not per-coin)
      --wallet-remote string                 visor PK holding the wallets, for --wallet-custody=remote
      --no-wallet                            do not serve the skycoin-web wallet frontend
  -q, --envs                                 show the conf template (reflects flags passed)
  -Q, --envout string                        write conf template to file (reflects flags passed)
  -f, --force                                remove pre-existing config
  -r, --regen                                regenerate existing config and retain keys
  -x, --retainhv                             retain existing hypervisors with regen
  -a, --url string                           services conf url
                                              (default "dmsg://021f751cb8690a96585e10c4d253513cd208bd659fd4f6c227ad49d2b75eec1ff2:80")
  -d, --dmsghttp                             use only dmsg for skywire services, no http (this is the default)
  -D, --dmsgconf string                      dmsghttp config path
      --nofetch                              do not fetch the services from the service conf url
  -S, --svcconf string                       fallback service configuration file
      --nodefaults                           has no effect (DEPRECATED: it has no effect)
      --minsess int                          number of dmsg servers to connect to (0 = unlimited) (default 2)
  -y, --autoconn                             disable autoconnect to public visors
  -z, --public                               publicize visor in service discovery
      --stcpr int                            tcp transport listening port (0 = random / shared master port)
      --sudph int                            udp transport listening port (0 = random / shared master port)
      --transport-port int                   shared master transport port for all transport types (0 = per-type ports)
      --min-hops int                         minimum hops per route (1 allows a direct route, 2 puts one visor in between, 0 turns routing off) (default 1)
      --ar-transport-limit int               address-resolver registration: >=0 = register (default), <0 = never register (no inbound direct transports); only the sign matters
      --no-direct-transports                 never create direct p2p transports; dmsg (relay) is still allowed
      --no-dmsg-server-transports            do not keep a transport to each dmsg server the visor holds a session with
      --pty-rpc-exec                         allow visor-RPC-initiated dmsgpty exec (control/jump node opt-in; off = closes a local privilege-escalation vector)
      --routesetup string                    add route setup node PKs
      --tpsetup string                       add transport setup node PKs
      --cascade                              opt into source-driven cascade route setup (default: legacy setup-node path)
      --policy string                        per-dial routing policy: preset:<name> (e.g. preset:adaptive), @/path/policy.star, @/path/policy.wasm, inline Starlark, or empty for built-in defaults
      --sn                                   generate config for route setup node
      --dmsgdisc                             generate config for dmsg-discovery service
      --dmsgsrv                              generate config for dmsg-server service
      --tpd                                  generate config for transport-discovery service
      --sd                                   generate config for service-discovery service
      --ar                                   generate config for address-resolver service
      --rf                                   generate config for route-finder service
      --calculate-routes                     enable local route calculation
      --flight-recorder                      keep a rolling execution trace for stall diagnosis
      --mux-fec                              forward error correction on mux routes
      --hv-ui-disable                        run the hypervisor without its web UI
      --log-hook-level string                most verbose level kept for /debug/log (info when empty)
      --log-server-addr string               also serve the log server on this local address, without auth
      --pty-ssh-listen string                direct TCP pty listener address
      --pty-persist                          keep pty sessions alive across a client disconnect
      --no-dmsgscp                           do not serve files over dmsgscp
      --dmsgscp-root string                  directory dmsgscp serves (local/scp-root when empty)
      --no-stats                             do not keep or publish local telemetry
      --stats-retention int                  days of local telemetry to keep (30 when 0)
      --memory-limit string                  Go memory limit of the visor, none, auto or a size like 256MiB (none when empty)
      --autoconn-max-total int               cap on transports autoconnect dials of all types, 0 for no cap (-1 leaves it as it was) (default -1)
      --autoconn-site-links int              transports kept between two sites, 0 for no limit (-1 leaves the default of 2) (default -1)
      --autoconn-max-per-type string         cap on transports autoconnect dials per type, like sudph=40,webrtc=10
  -i, --ishv                                 local hypervisor configuration
      --hvdeskaddr string                    hypervisor desk address: where the wasm-visor hypervisor UI is served, beside the dashboard on hvaddr (default 127.0.0.1:8010)
  -j, --hvpks string                         list of public keys to add as hypervisor
      --ws-peer string                       peers to hold a WebSocket transport to, <pk>@<ws(s)://host[:port]/path>, comma-separated — pins each in transport.ws_table and makes it a persistent transport (no address-resolver lookup; the address is the one given)
  -c, --noauth                               disable authentication for hypervisor UI
  -e, --auth                                 enable auth on hypervisor UI
      --pk-endpoint                          expose unauthenticated GET /api/pk on the hypervisor (skybian / Arch-ARM image builds set this)
      --dmsgpty string                       add dmsgpty whitelist PKs
      --survey string                        add survey whitelist PKs
  -l, --publicip                             display visor ip in service discovery
  -m, --example-apps                         add example apps to the config
      --external-apps                        configure launcher apps as external processes
  -g, --disableapps string                   comma separated list of apps to disable
      --binpath string                       set bin_path for visor native apps
  -v, --servevpn                             autostart vpn server (default true)
      --servevpnrouter                       autostart the vpn router (LAN/WiFi gateway that NATs into the vpn-client tunnel; needs --vpnrouter-lan-ifc)
      --vpnrouter-lan-ifc string             downstream LAN/WiFi interface the vpn router serves (e.g. eth1 or wlan0)
      --vpnrouter-subnet string              vpn router gateway+subnet as <gateway-ip>/<prefix> (default 192.168.42.1/24)
      --vpnrouter-wifi                       vpn router WiFi-out: run hostapd (AP) on the downstream interface
      --vpnrouter-ssid string                vpn router WiFi SSID (with --vpnrouter-wifi)
      --vpnrouter-passphrase string          vpn router WiFi WPA2 passphrase, 8–63 chars (with --vpnrouter-wifi)
      --vpnrouter-band string                vpn router WiFi band: 2.4 or 5 (default 2.4)
      --vpnrouter-channel int                vpn router WiFi channel (0 = default for the band)
      --vpnrouter-country string             vpn router WiFi regulatory country code (default US)
      --vpnrouter-open                       vpn router WiFi: allow an open (passphrase-less) network
      --vpnrouter-mesh-gateway               vpn router: also act as a mesh gateway (resolve *.dmsg / *.skynet for clients)
      --vpnrouter-mesh-gateway-cidr string   vpn router mesh-gateway synthetic-IP pool (default 100.64.0.0/16)
      --vpnrouter-mesh-gateway-tls           vpn router mesh gateway: TLS-MITM HTTPS to *.dmsg/*.skynet (clients must trust the generated CA)
      --killsw string                        vpn client killswitch
      --addvpn string                        set vpn server public key for vpn client
      --vpnwl string                         vpn server whitelist (comma separated; empty allows all)
      --secure string                        true (default) keeps vpn clients out of the local network of the vpn server, false lets them reach it
      --netifc string                        VPN Server network interface (detected: eno1)
      --proxyclientpk string                 set server public key for proxy client
      --startproxyclient                     autostart proxy client
      --serveproxy                           autostart proxy server (default true)
      --proxywl string                       proxy server whitelist (comma separated; empty allows all)
      --dmsgweb                              enable embedded .dmsg resolving SOCKS5 proxy on 127.0.0.1:4445
      --dmsgweb-sk string                    run the embedded resolver under THIS secret key instead of the visor's, attached in-process (for a key a deployment already knows, e.g. a survey whitelist)
      --skynetweb                            enable embedded .skynet resolving SOCKS5 proxy on 127.0.0.1:4446
      --wisp-socks string                    SOCKS5 proxy the embedded Wisp server (browser visor only) carries streams over (default: the local skysocks-client)
      --skymail-bridge                       enable SMTP to skywire bridge on 127.0.0.1:1025
      --dmsgweb-upstream string              upstream SOCKS5 for non .dmsg traffic (empty chains to skynetweb, direct dials it directly, none refuses it)
      --skynetweb-upstream string            upstream SOCKS5 for non .skynet traffic (empty chains to skysocks-client when it autostarts, direct dials it directly, none refuses it)
      --dmsgweb-addr string                  host the .dmsg SOCKS5 proxy binds to (empty=127.0.0.1; 0.0.0.0 or a LAN IP to serve the LAN)
      --skynetweb-addr string                host the .skynet SOCKS5 proxy binds to (empty=127.0.0.1; 0.0.0.0 or a LAN IP to serve the LAN)
      --resolver-ca string                   directory with ca.crt and ca.key from "skywire cli resolver ca gen": both resolvers terminate HTTPS for .dmsg and .skynet with it (browsers must trust ca.crt)
      --skydns                               autostart skydns: .dmsg and .skynet names for every program on this host (on by default where systemd-resolved runs and the config is made as root; elsewhere it needs CAP_NET_ADMIN and edits /etc/resolv.conf)
      --resolvers string                     additional resolving proxies; CSV of <kind>:<port>[;name=|addr=|suffix=|sk=|upstream=|chain=|alias=]
      --no-browse-origin                     do not serve the loopback real-origin browse proxy / HTTPS proxy-status pages (status-<surface>.<suffix>)
      --browse-suffix string                 browse-origin domain suffix (leading dot) for the loopback browse proxy + HTTPS proxy-status pages. Empty = deployment default (".theskywirenetwork.net")
      --browse-tls-cert string               PEM cert for the browse-origin listener — a real wildcard cert for *.<browse-suffix> so status-<surface>.<suffix> loads over warning-free HTTPS. Requires --browse-tls-key; empty = plain HTTP on loopback
      --browse-tls-key string                PEM key paired with --browse-tls-cert
      --servechat                            autostart skychat (default true)
      --chataddr string                      skychat local address (default "127.0.0.1:8001")
      --servechatpair                        skychat pair RPC channel (required for group chat) (default true)
      --chatportless                         run skychat with no TCP port; reach its UI only through the hypervisor
      --skycoind                             autostart skycoin daemon (legacy single instance)
      --skycoindfiber string                 legacy FIBER_TOML path (single instance)
      --skycoindapi string                   legacy api sets (single instance)
      --skycoindUSER string                  skycoin daemon UID (applies to every instance)
      --skycoindinstances string             skycoin daemon instances (comma separated; skycoin or fiber.toml path)
      --skycoindflags string                 extra flags appended to every skycoin daemon (port and data dir auto allocated)
      --coin-nodes string                    fibercoin nodes to forward over dmsg + advertise (type=coin); CSV of local_addr[@dmsg_port]
      --skycoinweb                           autostart skycoin web wallet (thin client)
      --skycoinwebaddr string                skycoin web bind address (host:port), or none for no port (default "127.0.0.1:8002")
      --skycoinwebnodes string               node URLs the skycoin web wallet talks to (comma separated)
      --skycoinwebwallet string              skycoin web wallet dir override
      --skycoinwebelectrum string            skycoin web electrum servers (comma separated), default, or none
      --skycoinwebuser string                skycoin web UID (empty inherits visor UID)
      --rewardaddr string                    reward account xpub (BIP44, account level)
      --alert-email string                   email address(es), comma separated, to alert when a watched visor goes offline
  -k, --os string                            (linux / mac / win) paths (default "linux")
  -p, --pkg                                  use path for package: /opt/skywire
  -u, --user                                 use paths for user space: <home>
      --loglvl string                        level of logging in config (default "info")
  -s, --sk cipher.SecKey                     a random key is generated if unspecified
                                              (default 0000000000000000000000000000000000000000000000000000000000000000)
      --version string                       custom version testing override
      --hvaddr string                        hypervisor HTTP address (empty = 127.0.0.1:8000)
      --stun string                          comma-separated list of STUN servers
      --dmsg-servers string                  use only these dmsg servers, comma-separated <pk>@<ip:port>; the visor connects to no other
      --timeout string                       graceful shutdown timeout (e.g. 10s)
      --regtimeout string                    public visor registration timeout (e.g. 10m)
      --maxtransports int                    public visor: stop advertising in service discovery above N distinct peers (soft limit, closes nothing)
      --cliaddr string                       CLI RPC address (e.g. 0.0.0.0:3435 for Docker)
      --lan-dmsg-port int                    embedded DMSG server TCP port (0 = OS-assigned at runtime; pin via LANDMSGPORT for stable WAN reachability)
      --lan-dmsg-public string               embedded DMSG server WAN-reachable address (host:port; requires port-forward)
      --dmsg-server-conf string              run the dmsg server from this standalone dmsg-server config file inside the visor (replaces a separate dmsg server unit)
      --dmsg-server                          run a dmsg server inside the visor on the visor's OWN key, sharing its transport port
      --dmsg-server-public string            address that in-visor dmsg server advertises (host:port); empty advertises whatever its listener resolves to
      --dmsg-server-ws-tls string            address (":443") where the in-visor dmsg server self-terminates TLS for its wss front via Let's Encrypt; empty leaves TLS to a reverse proxy on this host
      --deployment string                    run a whole deployment in this visor and use it instead of prod. Takes the public host[:port] of its dmsg server (port 8080 by default), which runs on the visor key and becomes the transport port; the address resolver takes UDP port+13
      --deployment-redis string              redis URL or socket path for the deployment; empty keeps its entries in memory
      --deployment-wss-suffix string         domain suffix of the deployment dmsg server's wss front, wss://<pk label>.<suffix>/dmsg, for browser visors
      --dmsg-relay-addr string               loopback host:port for the dmsg relay acceptor, for local services that cannot use the unix socket (a different user than the visor). Requires --dmsg-relay-keys
      --dmsg-relay-keys string               public keys allowed to attach to the dmsg relay, comma-separated. Required with --dmsg-relay-addr: a TCP listener has no filesystem gate
      --no-dmsg-relay                        do not serve the local dmsg relay acceptor at all (it is served by default)
      --all                                  show all flags
```

## Global Flags

```
  -h, --help              show help menu
      --jq string         filter JSON output through a jq/gojq expression (implies --json)
      --json              print output as JSON
      --shape             print the output schema skeleton (zero values, all fields) instead of data
      --tui               browse commands and help interactively
      --via auto://<pk>   remote visor target — auto://<pk> (skynet, then dmsg after 5s), `dmsg://<pk>`, `skynet://<pk>` or `hv://<pk>` (a visor attached to the local hypervisor)
```

---
_Generated by `skywire doc` — do not edit by hand._
