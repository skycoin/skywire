# Removing the Angular hypervisor UI

The server rendered UI (templ and htmx, `pkg/visor/ui2` and
`pkg/visor/hypervisor_handlers_ui2*.go`) is the default at the root of the
hypervisor. The Angular UI in `static/skywire-manager-src` is served at
`/angular/` from its committed build in `pkg/visor/static`. Old `/ui2/...`
URLs redirect to the same path at the root. The Angular routes below are hash
routes under `/angular/#`.

This file is the checklist for removing the Angular UI. Tick a line in the
pull request that does it. The parity tables say what ui2 still lacks, and the
stages say what has to change outside the Angular source tree.

Last audited against `develop` on 2026-12-03.

## Stages

### Stage 1. ui2 owns its assets (done)

- [x] Translations live in `pkg/visor/ui2/i18n/<lang>.json`, embedded with ui2
  (`ui2.Translations`). They are the files to edit. The Angular copies in
  `static/skywire-manager-src/src/assets/i18n` must stay byte for byte equal,
  which `TestTranslationsMatchAngular` checks. Delete that test with Angular.
- [x] The Skycoin and Material Icons fonts and the Skywire icon are in
  `pkg/visor/ui2/static` and served at `static/` with the CSS and JS.
- [x] `TestUI2AssetsWithoutAngular` renders every ui2 page with an empty Angular
  build and fails when a page or its CSS loads a file that is not embedded with
  ui2. `TestStaticNoAngularAssets` fails when a template, CSS or JS file names
  the Angular `assets/` tree.

### Stage 2. Close the parity gaps that block removal

The "missing" and "partial" lines in the tables below. These block removal,
the rest can follow later.

- [x] Chrome-less mode `?embed=1` for desk windows. Inside a frame it drops
  the top bar and the page frame and keeps the visor tabs. Links, forms,
  htmx history and redirects keep `embed=1`.
- [x] `/nodes/local` and `/nodes/local/<tab>` alias for the serving visor.
- [x] Hide host-only tabs on a wasm visor, and the host-bridge tab.
- [x] Chat deep link `?join=<invite>`.
- [x] VPN client UI (section VPN client below).
- [x] Built-in wallet that needs no process (`#/wallet`), at `wallet/pages/`
  (section Built-in wallet below).
- [x] Dashboard tour (`hv-tour.js`, `hv-tour.md`) rewritten for ui2 pages, in
  `pkg/visor/ui2/static`.

### Stage 3. Point every caller at ui2

- [x] `pkg/wasmhv/browseui/desk-boot.js` dashboard URL, dm and group deep
  links, and the Material Icons font reload workaround.
- [x] `pkg/wasmhv/deskhost/desk_tour_text.go` (dashboard, mail and skychat
  group URLs) and `desk_tour_js.go` (dashboard tour URLs).
- [x] `pkg/visor/hypervisor_handlers_browse.go` `dashboardURL` and the
  `/?embed=1` and `/index.html` redirects to `angular/`.
- [x] `pkg/visor/gui.go` systray VPN link `/angular/#/vpn/<pk>/status`, to
  `/vpn/<pk>/status`.
- [x] `cmd/skywire-cli/commands/vpn/vvpnui.go` (`skywire cli vpn ui`).
- [x] `cmd/skywire/commands/autoconfig.go` (prints the VPN URL).
- [x] `cmd/hvinspect` README and main.go target `#/nodes/list/1`.
- [x] `pkg/visor/hypervisor_handlers_wallet.go` redirect of `web/angular` to
  `angular/#/wallet`, and of `/wallet/` to `../angular/#/wallet`. Both go to
  `wallet/pages/`.
- [x] `docs/guides/reward-xpub.md` opens `/#/wallet`, which is now the visor
  list. Its steps name Angular wallet fields and need checking against
  `wallet/pages/` before the link moves.

### Stage 4. Remove the fallbacks to Angular

- [x] `ui2.NotPorted`, `ClassicURL`, the "Classic UI" button in `layout.templ`,
  the `ui2.classic*` and `ui2.not-ported` keys, `hv.ui2NotPorted` and the
  `/visors/{pk}/{tab}` catch-all.
- [ ] The Angular "Try ui2" link goes with the Angular source.
- [x] `pkg/visor/hypervisor_handlers_clientlog.go`, the Angular error
  reporter's sink.
- [x] JSON `/api` routes used only by the Angular UI. ui2 calls `ctx.API`
  directly. The routes left are the ones the Android app, ui2 links and
  scripts, the desk shell, the route visualizer, the host bridge page, the
  CLI, the e2e tests and the Postman collection call.
- [x] `/assets/scripts/wasm_exec.js` and `skycoin-lite.wasm` routes in
  `pkg/visor/hypervisor.go`, used by the Angular wallet. The built-in wallet
  serves the cipher under `wallet/pages/`.
- [ ] `pkg/wasmhv/browseui/walletconfig.go` stays. The ui2 wallet tab frames
  it at `wallet/config`, and it sets the `skywire-coin-node` cookie the
  built-in wallet reads. It goes once ui2 has its own coin node setting.

### Stage 5. Delete the Angular source, build and tooling

- [ ] `static/skywire-manager-src` and the committed build `pkg/visor/static`.
- [ ] `pkg/visor/static_embed.go` and `static_mobile.go`, `uiAssets`,
  `initUI` and `HypervisorUIFS` in `pkg/visor/visor.go`,
  `visorconfig.HypervisorConfig.UIAssets`, and `pkg/visor/wasmserve.go`
  serving `HypervisorUIFS()` for `skywire cli hv serve`.
- [ ] `hypervisor_handlers_browse.go` `serveAngular`, the `/angular` branch,
  `serveInjectedIndex` (`__SKYWIRE_UI_VERSION__`) and `isUIFile`.
- [ ] Tests that assert Angular behavior: `hypervisor_desk_test.go`,
  `hypervisor_handlers_wallet_test.go`, the classic vpn link in
  `hypervisor_handlers_ui2_shell_test.go`, and `TestTranslationsMatchAngular`.
- [ ] Makefile `MANAGER_UI_DIR`, `MANAGER_UI_BUILT_DIR`, `install-deps-ui`,
  `lint-ui`, `test-ui`, `build-ui`, `build-ui-windows`, `check-ui`,
  `check-onpush`, `check-template-literals`, `check-lang-zh` and
  `check-scss-imports`. Keep a zh check for `pkg/visor/ui2/i18n`.
- [ ] `.github/workflows/test.yml` job `ui`.
- [ ] `ci-scripts/check-onpush-marks.js`, `check-template-literals.js`,
  `template-literals-allowlist.txt` and `ci-scripts/ui-smoke/`.
- [ ] `scripts/run-manager-ui.sh`, and `scripts/sync-skycoin-wallet.sh`, which
  `cmd/skycoin/commands/root.go` names as the wallet update path.
- [ ] `.gitignore` entries for the Angular dist and `.angular/`.
- [ ] Docs: `docs/tours.md`, `docs/wasm-hv-spa-backend.md`,
  `docs/design/gui-embedding-standardization.md`,
  `docs/design/route-visualizer.md`, `docs/mobile-ui-boundary.md`, the
  README links into `pkg/visor/static/assets`, `AGENTS.md` and the devflow
  skill (`make build-ui`), and this file.
- [ ] `pkg/tpviz/ui/src/cosmos-go-graph.ts` comment about the Angular
  BundleMount. tp-viz itself does not depend on Angular.

Many Go comments say "hvui" and mean the dashboard in general, not Angular.
They need no change.

## Parity

Status is **yes** (present), **partial** (says what is missing), **no**
(missing) or **n/a** (the Angular feature calls a backend the hypervisor does
not serve, or is internal to Angular).

### Shell, auth and global UI

| Angular | Feature | ui2 | Notes |
|---|---|---|---|
| `/` start, `/login` | login, first account creation | yes | `login` |
| top bar | logout | yes | |
| top bar | language (en es de pt zh) | yes | cookie and the same localStorage key |
| top bar | theme (system, light, dark) | yes | same `hvui-theme` key |
| top bar | home tabs | yes | header nav. The visualizer is `tp-viz/`, plus `route-viz` |
| top bar | VPN connection indicator | no | |
| top bar | "Try ui2" link | n/a | goes with Angular |
| layout | command palette (Ctrl+K over visors, pages, tabs and actions) | no | ui2 Ctrl+K only searches chats on the chat tab |
| layout | visor switcher that keeps the tab | no | |
| layout | tab chooser on narrow screens | yes | a More menu holds the tabs that do not fit, phones scroll the tab bar |
| layout | snackbars, confirmation dialogs | yes | toast, hx-confirm |
| layout | refresh button and refresh rate | yes | |
| services | client error reporter (`/api/client-log`) | n/a | removed with its sink |
| `/app/:name/:key` | full page app host | no | ui2 tabs are full page already. Only the vpn mount matters |

### Visor list (`/nodes/list`, `/nodes/rewards`)

| Feature | ui2 | Notes |
|---|---|---|
| list with nested sub-hypervisor visors | yes | |
| search, online, offline, outdated and no-reward chips | yes | |
| "hidden" filter that shows forgotten visors | no | |
| filter dialog (key, label, online, dmsg server) | partial | search covers key and label, no dmsg server filter |
| apps filter and apps column | no | |
| compact view | no | |
| drag to reorder | no | |
| collapse a sub-hypervisor | partial | children always shown, with a count badge |
| dmsg servers and services columns | no | minor |
| column sort | yes | |
| state, ping, version, transports, IP and location columns | yes | |
| copy key, edit label | yes | labels in the same localStorage entry |
| remove visor, remove all offline | yes | |
| bulk restart, reward address, add, start and stop app | yes | `nodes/bulk` |
| update one or all visors | n/a | `visors/{pk}/update/*` is not served |
| rewards page, address and last 7 days per visor | yes | `rewards` |

### Mesh pages

| Angular route | Feature | ui2 | Notes |
|---|---|---|---|
| `/nodes/services-health` | service health, /health payload, RSN stats | yes | `services` |
| `/nodes/network` | SD, TPD and UT view with filters | yes | `network`, paged |
| `/nodes/visualizer` | cosmos-go WebGL graph in the shell | partial | links to the standalone `tp-viz/` and `route-viz` |
| `/nodes/resources` | CPU, memory, disk and traffic per visor | yes | `resources` |
| `/nodes/uptime` | fleet uptime and version history | yes | `uptime` |
| `/nodes/transports` | network transports, compact and tree views | yes | `transports` |
| `/nodes/dmsg-settings` | dmsg client sessions | yes | per-visor `dmsg` tab |

### Hypervisor settings (`/settings`)

| Feature | ui2 | Notes |
|---|---|---|
| change password, refresh rate, theme, language | yes | |
| label list, edit, delete | yes | |
| label filter by type, multi-select delete | partial | one label at a time |
| updater config | n/a | only feeds update, which has no backend |
| auto update, reload worker | n/a | Angular service worker settings |
| visor switcher row | n/a | Angular navigation option |

### Visor tabs

| Tab | Feature | ui2 | Notes |
|---|---|---|---|
| info | overview cards, network, dmsg and hypervisor sections | yes | |
| info | config view and edit, restart, shut down, router settings | yes | |
| info | edit the visor's label | no | only on the list |
| info | update visor, simple terminal (`/exec`) | n/a | no backend route |
| routing | rules list, delete one, route groups, policies, find, calc | yes | |
| routing | rules filter dialog | partial | text search only |
| routing | route details dialog (`routes/{rid}`) | no | |
| routing | multi-select delete of rules | no | |
| routing | mux view | partial | links to `route-viz` |
| routing | traffic chart | no | |
| transports | list, search, add, delete, remove all, details, label, sort | yes | |
| transports | autoconnect, public, persistent per row | yes | |
| transports | multi-select persistent, non-persistent, delete | partial | only "remove all" |
| transports | filter dialog | partial | text search only |
| bandwidth | per-transport snapshot and daily history | yes | |
| uptime | bars and service uptimes | yes | |
| apps | lists, start, stop, autostart, filter, multi-select | yes | |
| apps | settings, flags form, server picker, help, logs | yes | |
| apps | catalog, add app, another instance | yes | `apps/catalog` |
| apps | app log time range | no | minor |
| apps | "open" link to skychat's own web UI | no | minor |
| apps | skysocks sub-tab with country and latency | partial | start, stop and picker from apps, no country or latency |
| chat | DMs, rooms, password, voice, live updates over SSE | yes | |
| chat | voice spectrogram | no | |
| chat | deep link `?peer=` | yes | |
| chat | deep link `?join=<invite>` | yes | fills in the join dialog, joining takes a click |
| mail | mailbox, compose, settings, whitelist, retry | yes | |
| contacts | list, add, edit, delete, import, export, payments | yes | |
| rewards | address, xpub addresses, exposure warning, history, rules | yes | |
| dmsg | sessions, clients, connect all, session count | yes | |
| skynet | ports, whitelist, proxies | yes | |
| web-proxy | status, on and off, upstream | yes | |
| vpn | vpn-client and vpn-server state, start, stop, settings, flags, picker | yes | |
| vpn | full VPN client UI | yes | see VPN client |
| resources | host and process stats, history, GC | yes | |
| terminal | dmsgpty terminal | yes | not checked on the wasm visor |
| wallet | skycoin-web framed when the app runs, coin node config | yes | |
| wallet | built-in wallet that needs no process | yes | see Built-in wallet |
| wallet | skycoin-daemon instances on the wallet tab | partial | from apps and catalog only |
| logs | runtime logs, level, module, search, pause | yes | |
| settings | skyenv editor, offline alerts, push devices | yes | |

### VPN client (`/vpn/...`, `/vpnlogin/:key`)

The pages are `visors/<pk>/vpn/status`, `visors/<pk>/vpn/servers/<list>`
(public, history, favorites, blocked) and `visors/<pk>/vpn/settings`.
`vpn/<pk>`, `vpn/<pk>/status`, `vpn/<pk>/servers` and `vpn/<pk>/settings`
redirect there, so a caller only drops `angular/#/` from the Angular URL.
Saved servers and the IP and units settings move from the browser to
`vpn-servers.json` beside `users.db`. A VPN page posts the Angular
localStorage copy once, and the hypervisor merges it.

| Feature | ui2 | Notes |
|---|---|---|
| status page, connect, disconnect, IP and country | yes | the IP lookup runs on the hypervisor, ip.skycoin.com sends no CORS header |
| live upload, download and latency graphs | yes | samples on each 3 second poll, drawn by ui2.js |
| server list with country, name, key, note, date | yes | |
| ratings, latency, congestion and hops columns | n/a | turned off in Angular too, the discovery has no such data |
| favorites, history, blocked, name and note, manual server | yes | |
| killswitch, get IP, DNS, minimum hops, data units | yes | |
| remote access warning | yes | |
| vpnlogin password gate | yes | login returns to the VPN page through `?next=` |

### Built-in wallet (`#/wallet`)

The wallet tab frames `wallet/pages/`, or skycoin-web's own pages at
`wallet/web/` while that app runs in the hypervisor. `wallet/pages/` needs no
visor key, so the desk and the CLI can open it as is. It serves skycoin's own
server rendered wallet (`github.com/skycoin/skycoin/src/ui2`) in its browser
wallet mode, over the dmsg node proxy the Angular wallet uses.

Keys are handled as today. The wallets stay in the browser's localStorage in
the Angular wallet's format, so a wallet made at `#/wallet` opens here. Seeds,
passwords and keys stay in the page (`bw.js`) and the TinyGo cipher, which
derive addresses and sign. The server renders balances, addresses,
transactions and outputs from the public addresses the page posts, and
broadcasts transactions the page signed. The node's wallet API is refused, the
pages always run in browser mode, and the only writes they take are the
`bw/`, `hw/list`, `tx/review` and `tx/broadcast` routes, behind the session
and the CSRF check.

| Feature | ui2 | Notes |
|---|---|---|
| list, create, load, encrypt, rename, delete, app password | yes | in the page |
| balances, addresses, history, outputs, pending | yes | rendered by the hypervisor |
| send, sign, broadcast, unsigned and raw transactions | yes | signed in the page |
| Skywallet hardware wallet | partial | the pages and `hw/list` are served, not checked with a device |
| coin node choice | partial | the deployment default or a skycoin-daemon app of this visor, named by the `skywire-coin-node` cookie. Any other node reads the default |
| BTC and other coins | no | Skycoin only. The Angular wallet's coin picker needs skycoin-web |

### Wasm visor, desk and tours

| Feature | ui2 | Notes |
|---|---|---|
| ui2 served by the in-tab visor | yes | vnet base rewrite in `layout.templ` |
| chrome-less `?embed=1` | yes | |
| `/nodes/local` alias | yes | |
| hide host-only tabs on a wasm visor | yes | the tabs Angular hides except VPN, whose client runs in the tab, and Rewards and Resources in the top bar |
| host-bridge tab | yes | links `hostbridge/` |
| desk dashboard, mail and skychat group windows | yes | `/?embed=1`, `nodes/local/mail?embed=1` and `nodes/local/chat?embed=1&join=` |
| desk deep links (dm, group invite) | yes | `?peer=` and `?join=` |
| dashboard tour | yes | `pkg/visor/ui2/static/hv-tour.js`, resumes across page loads |
| desk tour hand-off to the dashboard tour | yes | `/?embed=1&tour=short` or `tour=1` |
| ui build version reload | n/a | ui2 assets are hashed per build |
