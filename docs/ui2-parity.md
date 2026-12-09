# Removing the Angular hypervisor UI (done)

The Angular hypervisor UI is gone. The server rendered ui2 pages
(`pkg/visor/ui2` and `pkg/visor/hypervisor_handlers_ui2*.go`) are the whole
hypervisor UI, on the native visor, on `skywire cli hv serve` and in the
browser visor.

The removal ran in five stages:

1. ui2 owns its translations, fonts and icon (#6477).
2. ui2 closed the parity gaps that blocked removal: `?embed=1`, `/nodes/local`,
   the VPN client, the built-in wallet and the dashboard tour (#6479, #6480).
3. Every caller points at ui2: the desk, the systray, the CLI and the docs
   (#6530, #6532, #6533, #6534).
4. The fallbacks to Angular and the `/api` routes only Angular called are
   removed (#6535, #6536, #6537).
5. The Angular source, the embedded bundle, its Makefile targets, CI job and
   scripts are deleted (#6538 and the change that added this note).

`/angular/` still answers for one release. It forwards `/angular/#/<route>`
to the same ui2 page (`pkg/visor/hypervisor_handlers_angular.go`). Remove that
file after the v1.3.118 release.

Two things outlive the Angular UI on purpose:

- `pkg/wasmhv/browseui/walletconfig.go`. The ui2 wallet tab frames it at
  `wallet/config`, and it sets the `skywire-coin-node` cookie the built-in
  wallet reads. It goes once ui2 has its own coin node setting.
- skycoin's wallet pages link "Classic wallet" to `../../angular/#/wallet`,
  which `/angular/` forwards to `wallet/pages/`. That link is skycoin's to
  remove.

The ui2 parity gaps that did not block removal (command palette, visor
switcher, compact list view, multi-select in some tabs and the like) are in
this file's history before #6538.
