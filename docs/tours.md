# The two tours

Skywire ships two guided walkthroughs, one for each front end.

| | dashboard tour | desk tour |
|---|---|---|
| covers | the hypervisor dashboard (ui2) | the desktop around it |
| words in | `pkg/visor/ui2/static/hv-tour.md` | `pkg/wasmhv/deskhost/desk-tour.md` |
| wiring in | `pkg/visor/ui2/static/hv-tour.js` | `pkg/wasmhv/deskhost/desk_tour_text.go` (`tourApps`) |
| written in | dependency-free JS, loaded by `Layout` on every page | Go, as a desk app |
| opened from | the **?** button, bottom right, or the desk tour's last step | the launcher, app `tour` |
| shows itself | once, on first run (`localStorage`), not when framed; `?tour=short` or `?tour=1` again | once, on the first visit to the desk (`localStorage`); `?tour=1` again, `?tour=short` or `?tour=full` on that path, `?tour=0` never |
| mechanism | dims the page, spotlights one element | opens the app each step describes |
| short path | `short: true` in the wiring | `tourPathShortIDs` |

## Two paths

Both tours have a short path and a full one. The first step offers the choice
as two buttons, **Short tour** and **Full tour** (**All steps** on the
dashboard), and shows no step count until one is picked.

The desk's short path is the intro, the browser, `status.skysocks`, the
deployment status page over `.dmsg` and then over `.skynet`, the Skywire
skychat group, the console, identity, the dashboard and the close. The
dashboard's is the visor list, a visor is a key, the transport count, a
visor's transports, routing and apps, the mesh-wide visor list and the close.

The desk hands off on the reader's path: its last step opens the dashboard at
`/?embed=1&tour=short` after the short path and `/?embed=1&tour=1` after the
full one, and the dashboard tour then starts on that path without asking
again. `?tour=full` means the same as `?tour=1` there. The dashboard drops the
parameter once it starts, so a reload does not start over. A path passed as
the desk app's argument (`tour short`, or `?tour=short` on the desk's own URL)
skips the choice too.

The skychat step opens the dashboard's Chat tab at
`nodes/local/chat?embed=1&join=<address>`.
That link fills in the join panel and leaves joining to the reader's click. When the room is already joined, or
once the click joins it, the tab opens the room itself.

## Editing the words

Each tour's text is a Markdown file, and the head of each file explains the
format: a `## <id>` per step, then `Title:` and `Body:` fields, with `(wasm)` /
`(native)` variants and `More:` / `Notice:` panels on the dashboard tour. The
file's order is the tour's order. The code keeps only the wiring (the page or
element a dashboard step shows, the app a desk step opens), matched by id;
`TestHVTourTextMatchesWiring` and `TestDeskTourTextMatchesWiring` fail when the
two disagree, and `TestDeskTourShortPath` when the desk's short path names a
missing step or runs out of the file's order.

Both files are embedded in the binary, so an edit reaches a visor with the
next build.

## Why two

The two surfaces do not share a DOM, a language, or a subject:

- the **dashboard** is about *visors*: one visor's transports, routes, apps and
  logs, and the mesh-wide views over all of them;
- the **desk** is a window manager about *this tab*: its browser, its shell,
  its filesystem, its key, its mailbox.

## The seam

The desk renders the dashboard as a browser tab. The visor serves the
dashboard on its virtual loopback, the desk's browser opens it at `vnet:8001`,
and `netscrape.DirectLoader` renders that tab natively rather than through the
transcoding sandbox (see the `DirectLoader` assignment in `desk_js.go`). So the
desk's tour and the dashboard's tour are one click apart, and each ends by
naming the other.

What each side owns:

**Desk** (`pkg/wasmhv/deskhost` + `0magnet/desk` + `websh` + `netscrape` + vnet)
— the window manager and taskbar; `browser` (mesh and clearnet, real-origin
rendering); `console` and `terminal` (websh, and a host pty where a host serves
the desk); `files` (the shared jsfs the shell sees); `mail` (the dashboard's Mail tab); `identity`;
`pair`; `settings`; `install`.

**Dashboard** (`pkg/visor/ui2`) — the visor list; a visor's own tabs (info,
transports, routing, bandwidth, apps, mail, terminal, uptime, logs, settings,
and the rest); the mesh-wide pages (network, transports, services, uptime,
and, native only, rewards and resources); the hypervisor settings page.

## Voice

Both tours describe what is on the screen rather than addressing a reader:
"Each row is a visor", never "you can see your visors here". The same
dashboard text is read by someone who installed a daemon and by someone who
clicked a link, and second person keeps addressing the wrong one.

The dashboard is an ordinary admin console, so its tour opens flatly with what
a hypervisor is. The unusual part, a full visor routing on a mesh from inside a
browser tab with a window manager around it, is the desk, and the desk tour
makes that claim.

## The two audiences

- **Browser visor**: arrived by following a link. Nothing installed, nothing
  persists, the key is gone with the tab unless exported. Clearnet fetches leave
  through an exit visor chosen automatically (`skysocks-client-lite`, no local
  port).
- **Native visor**: persistent, holds its key on disk, binds local ports, can
  serve other machines, and builds the uptime record that rewards pay against.

## Native and wasm in the dashboard tour

The script tag carries `data-wasm` when the hypervisor runs in a browser tab
(`ui2.Page.Wasm`). A field may have `(wasm)` and `(native)` variants, and
`nativeOnly` drops a step on a browser visor rather than skipping it at render
time, so the "N / total" counter stays honest. The steps marked `nativeOnly`
are the pages a browser visor hides: the bandwidth, uptime and settings tabs,
and the Rewards and Resources pages.

## Gotchas worth keeping

- **Each step is a page load.** ui2 pages are server rendered, so a step on
  another page saves `{path, i}` in `sessionStorage` and loads the page, and
  the script resumes there. A resumed step does not navigate again, so a step
  that went through a redirect such as `nodes/local/<tab>` does not loop.
- **Address the visor by the page's own key.** The visor steps use the `<body>`
  `data-hvpk` attribute, the hypervisor's own visor, and fall back to
  `nodes/local/<tab>`. Never a key scraped from the list, which is whichever row
  sorted first.
- **Keep `embed=1`.** In a desk window the page is framed with `?embed=1`, and
  the tour keeps it on every page it opens, as `ui2.js` does for links.
- **A missing target is not an error.** After an 8 second deadline the step
  renders centred with no spotlight rather than stalling the tour. A hidden
  element, such as the top bar in a desk window, counts as missing.
- **htmx replaces polled lists.** A lit element that leaves the document is
  found again once a second.
- **The desk tour closes only what the reader has not touched.** `windowMark`
  records position, size and the min/max/full flags when a step opens a window;
  if any of it changed, the window has been adopted and the tour leaves it open.
- **Do not put `system-ui` first in the callout's font stack.** On Linux it can
  resolve to a face that gives `'` the advance width of an `o`, so "you're"
  reads as "you ' re". The stack leads with the dashboard's own `Skycoin` face.
- **`localStorage` and `sessionStorage` can throw**, in a private window or
  with site data blocked. Every access is wrapped, and a throw means "do not
  nag", not "show it again".
