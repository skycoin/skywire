// pkg/wasmhv/browseui/desk-boot.js c3-vis-wasm
// The shared desk boot: one parameterized entry point behind both desk-first
// pages — the docs-site playground (no visor by default) and the converged
// wasm-visor page (visor terminal + hypervisor UI window). Keeping the boot
// in ONE file keeps the two pages from drifting.
//
//   skywireDeskBoot(opts) -> Promise<{panel, startedVisor}>
//
// opts (all optional):
//   persistDB       IndexedDB name for the jsfs snapshot ('skywire-desk').
//                   false is the same as ephemeral: true.
//   ephemeral       keep nothing: no jsfs snapshot is read or written, so the
//                   visor makes a fresh key on every load and its config never
//                   reaches browser storage. Also on with ?ephemeral=1, and
//                   ALWAYS on for a shared-origin host (SHARED_ORIGIN_HOSTS),
//                   where ephemeral: false does not turn it off.
//   wasmURL         the skywire command module for skywireExec — also the
//                   desk host, run out of it as `skywire desk-host`
//   wasmExecURL     Go's wasm_exec.js for command instances
//   autostartVisor  open a visor terminal running `skywire autoconfig` —
//                   unless the operator STOPPED the visor before the last
//                   reload (the session remembers; the terminal still opens,
//                   idle at the prompt, exactly as it was left)
//   helpTerminal    open a terminal that has just run `skywire --help` (default true)
//   hvWindow        once the visor's hypervisor UI listens on the virtual
//                   loopback, open a browser window on it, maximized on top
//   hvPort          hypervisor UI port on the virtual loopback (8001)
//   docsPort        port for `skywire doc serve` on the virtual loopback
//                   (8002). The desk starts it and opens it as a browser tab,
//                   so the CLI reference and the prose are readable BESIDE a
//                   terminal you can run the documented commands in. 0 = off.
//   execWorkerURL   the worker bundle that hosts the skywire commands
//                   ('skywire-worker.js'). Where it is served, every command —
//                   the visor above all — runs on that thread instead of this
//                   one; where it is not, the commands stay in-page exactly as
//                   they were. Nothing selects between the two but whether the
//                   asset answers.
//   dashboardURL    the page the browser window opens on. A hypervisor that
//                   serves this desk names its own same-origin page here;
//                   the default is the in-tab visor's UI on vnet:<hvPort>.
//   terminalURL     the host's pty page (xterm over a websocket). When set,
//                   the terminal app is that page and it opens at boot.
//   deskTour        open the desk tour on the first visit (default true).
//                   ?tour=1 in the page URL opens it again, ?tour=0 never,
//                   ?tour=short or ?tour=full on that path.
//   onStatus(msg)   boot progress for the page's overlay
(function () {
	'use strict';
	if (globalThis.skywireDeskBoot) return;

	var SESSION_KEY = 'skywire-desk-session';

	// Hosts that serve many unrelated pages from ONE origin. IndexedDB, Web
	// Storage and Cache Storage belong to the origin, not the page, so on these
	// any other page could open the jsfs snapshot and read the visor's secret
	// key out of its config. itch.io serves every HTML game from
	// html-classic.itch.zone/html/<upload-id>/. The desk is always ephemeral
	// on these hosts and their subdomains.
	var SHARED_ORIGIN_HOSTS = ['itch.zone'];

	function sharedOriginHost(hostname) {
		var h = String(hostname || '').toLowerCase().replace(/\.$/, '');
		return SHARED_ORIGIN_HOSTS.some(function (s) {
			return h === s || h.slice(-(s.length + 1)) === '.' + s;
		});
	}

	// isEphemeral decides whether this desk keeps nothing in browser storage.
	// A shared-origin host always wins: persisting there is never safe.
	function isEphemeral(cfg, loc) {
		loc = loc || {};
		if (sharedOriginHost(loc.hostname)) return true;
		if (cfg && (cfg.ephemeral === true || cfg.persistDB === false)) return true;
		try {
			var e = new URLSearchParams(loc.search || '').get('ephemeral');
			if (e === '1' || e === 'true') return true;
		} catch (err) { /* no URLSearchParams */ }
		return false;
	}
	var ephemeral = false;

	function ephemeralNotice() {
		var msg = 'This visor\'s identity is temporary on this host: nothing is saved, and a reload starts a new visor with a new key.';
		console.warn('skywire desk: ephemeral mode. ' + msg);
		try {
			var box = document.createElement('div');
			box.setAttribute('role', 'status');
			box.title = 'Click to dismiss';
			box.textContent = msg;
			box.style.cssText = 'position:fixed;z-index:2147483646;left:50%;top:8px;transform:translateX(-50%);max-width:90vw;' +
				'background:#2b2540;color:#eee;font:12px/1.4 system-ui,sans-serif;padding:6px 10px;' +
				'border:1px solid #6c5ce7;border-radius:6px;cursor:pointer';
			box.onclick = function () { box.remove(); };
			document.body.appendChild(box);
			setTimeout(function () { try { box.remove(); } catch (e) { /* gone */ } }, 20000);
		} catch (e) { /* no document: the console line stands */ }
	}

	// One live desk per origin. Every tab runs its visor in its own worker from
	// the same stored key, so a second tab used to start a second visor with the
	// same identity. The tab holding this lock is the desk; any other tab loads
	// nothing, shows a notice, and passes its deep link to the live tab over
	// deskChannel. The browser releases the lock when the holding page goes away.
	var DESK_LOCK = 'skywire-desk';
	var deskChannel = null;
	try { deskChannel = new BroadcastChannel('skywire-desk'); } catch (e) { /* no cross-tab channel */ }
	var yielding = false; // this tab is handing the desk to another one
	var bootFailure = null; // the error the boot failed with

	// labelToHex turns a key's 53 character base32 label (the form mesh names
	// use) into hex, and returns anything else unchanged.
	function labelToHex(s) {
		if (!/^[a-z2-7]{53}$/i.test(s)) return s;
		var alphabet = 'abcdefghijklmnopqrstuvwxyz234567', bits = 0, value = 0, out = '';
		s = s.toLowerCase();
		for (var i = 0; i < s.length; i++) {
			value = (value << 5) | alphabet.indexOf(s[i]);
			bits += 5;
			if (bits >= 8) {
				out += ('0' + ((value >>> (bits - 8)) & 255).toString(16)).slice(-2);
				bits -= 8;
			}
		}
		return out.length === 66 ? out : s;
	}

	// readDeepLink: what the page URL asks the desk to open, or null.
	//   ?skydm=<pk>                  a skychat conversation with <pk> (hex or base32)
	//   ?skygroup=<invite>           the skychat join panel, filled in
	//   ?skynet=<site>[&kiosk=1]     a mesh site, e.g. rewards.dmsg (?dmsg= too)
	//   ?lot=1 (or ?lot=full)        LinuxOnTab, when this page serves it
	// The same keys are read from a #k=v fragment.
	function readDeepLink() {
		var q = new URLSearchParams(location.search);
		var h = new URLSearchParams((location.hash || '').replace(/^#/, ''));
		function get(k) { return q.get(k) || h.get(k) || ''; }
		var pk = labelToHex(get('skydm'));
		if (/^[0-9a-fA-F]{66}$/.test(pk)) return { t: 'dm', pk: pk.toLowerCase() };
		var invite = get('skygroup');
		if (invite && invite.length <= 4096) return { t: 'group', invite: invite };
		var lot = get('lot');
		if (lot === '1' || lot === 'true' || lot === 'full') return { t: 'linux', disk: lot === 'full' ? 'full' : '' };
		var site = get('skynet') || get('dmsg');
		site = site.replace(/^https?:\/\//i, '');
		if (site && /^[A-Za-z0-9.-]+(:[0-9]{1,5})?(\/\S*)?$/.test(site)) {
			var k = get('kiosk');
			return { t: 'site', target: site, kiosk: k === '1' || k === 'true' };
		}
		return null;
	}

	// oneLiveTab resolves once this tab holds the desk lock. A tab that cannot
	// take it at once becomes the notice and resolves only after "Use here".
	// Pages that start no visor share freely.
	// An ephemeral desk skips this: each tab has its own fresh key, and on a
	// shared origin the lock and channel are shared with unrelated pages.
	function oneLiveTab(cfg) {
		if (ephemeral) return Promise.resolve();
		if (!cfg.autostartVisor || !globalThis.navigator || !navigator.locks) return Promise.resolve();
		return new Promise(function (resolve) {
			function hold() {
				if (inertTab.box) {
					inertTab.box.remove();
					inertTab.box = null;
					document.title = inertTab.title;
					var boot = document.getElementById('boot');
					if (boot) boot.className = inertTab.bootClass;
				}
				resolve();
				return new Promise(function () {}); // held until the page goes away
			}
			navigator.locks.request(DESK_LOCK, { ifAvailable: true }, function (lock) {
				if (lock) return hold();
				// Queue for the lock now: closing the live tab hands it here, and
				// "Use here" only has to ask that tab to let go.
				inertTab();
				navigator.locks.request(DESK_LOCK, hold);
				return null;
			});
		});
	}

	// inertTab replaces the page with the notice. "Use here" asks the live tab
	// to stand down; the queued lock request in oneLiveTab does the rest.
	function inertTab() {
		var dl = readDeepLink();
		if (dl && deskChannel) deskChannel.postMessage({ t: 'open', dl: dl });
		var box = document.createElement('div');
		box.style.cssText = 'position:fixed;inset:0;z-index:2147483647;display:flex;align-items:center;justify-content:center;' +
			'background:#0b0f14;color:#e6edf3;font:15px/1.5 system-ui,sans-serif;text-align:center';
		var card = document.createElement('div');
		card.style.cssText = 'max-width:30em;padding:2em';
		var title = document.createElement('div');
		title.style.cssText = 'font-size:1.3em;margin-bottom:.6em';
		title.textContent = 'Skywire is open in another tab';
		var text = document.createElement('div');
		text.style.cssText = 'opacity:.8;margin-bottom:1.4em';
		text.textContent = dl ? 'The link was opened there. Switch to that tab, or use Skywire here instead.'
			: 'Only one tab runs your visor. Switch to that tab, or use Skywire here instead.';
		var btn = document.createElement('button');
		btn.textContent = 'Use here';
		btn.style.cssText = 'font:inherit;padding:.5em 1.4em;border-radius:6px;border:1px solid #3b82f6;background:#1d4ed8;color:#fff;cursor:pointer';
		btn.onclick = function () {
			btn.disabled = true;
			text.textContent = 'Waiting for the other tab to stop its visor…';
			if (deskChannel) deskChannel.postMessage({ t: 'yield' });
		};
		card.appendChild(title); card.appendChild(text); card.appendChild(btn);
		box.appendChild(card);
		document.body.appendChild(box);
		var boot = document.getElementById('boot');
		inertTab.bootClass = boot ? boot.className : '';
		if (boot) boot.className = 'gone';
		inertTab.title = document.title;
		document.title = 'Skywire (open in another tab)';
		// Removed once this tab holds the lock and boots.
		inertTab.box = box;
	}

	function waitFor(fn, what, tries) {
		return new Promise(function (res, rej) {
			var n = 0;
			(function poll() {
				var v = fn();
				if (v) { res(v); return; }
				if (++n > (tries || 600)) { rej(new Error('timed out waiting for ' + what)); return; }
				setTimeout(poll, 50);
			})();
		});
	}

	function loadSession() {
		if (ephemeral) return null;
		try { return JSON.parse(localStorage.getItem(SESSION_KEY) || 'null'); } catch (e) { return null; }
	}
	// visorSawUp: whether THIS page ever observed its visor listening. The
	// session records "stopped" ONLY after up-then-down — a save that fires
	// while the visor is still booting (visibilitychange the moment another
	// tab covers the page) must not masquerade as an operator stop, or every
	// later load skips the autostart forever.
	var visorSawUp = false;
	// visorCrashed: whether the visor's exec instance ended ABNORMALLY (panic
	// or nonzero exit). A crash is not an operator stop — recording it as one
	// suppressed the autostart on every later load, so an overnight panic
	// left the desk permanently idle (observed live). Only a clean exit
	// (code 0, no crash) counts as "the operator stopped it".
	function visorCrashed() {
		try {
			// proc.tails, aliased by skywire-exec.js. Records are plain
			// {argv, tail, filtered, exitInfo}; argv is the FULL argv, so
			// argv[0] is "skywire" and the subcommand is argv[1].
			var reg = globalThis.__skywireExecTails || {};
			var crashed = false;
			Object.keys(reg).forEach(function (k) {
				var a = (reg[k].argv || []).join(' ');
				var xi = reg[k].exitInfo;
				if (/autoconfig/.test(a) && xi && (xi.crashed || xi.code !== 0)) { crashed = true; }
			});
			return crashed;
		} catch (e) { return false; }
	}
	// visorStoppedByOperator: the MOST RECENT autoconfig instance ended
	// cleanly (code 0, no crash). That is the operator stopping the visor, and
	// the liveness watchdog must leave it stopped. A crash, or no record at
	// all, is not a stop — an exec worker that went away takes its registry
	// with it, and treating that silence as "the operator meant this" is what
	// would keep a dead desk dead.
	function visorStoppedByOperator() {
		try {
			var reg = globalThis.__skywireExecTails || {};
			var best = -1, bestClean = false;
			Object.keys(reg).forEach(function (k) {
				var rec = reg[k];
				if (!/autoconfig/.test((rec.argv || []).join(' '))) { return; }
				// Keys are w1, w2, … wN — compare the number, not the string,
				// or w10 sorts before w2 and an old record wins.
				var n = parseInt(String(k).replace(/^\D+/, ''), 10);
				if (!isFinite(n) || n < best) { return; }
				best = n;
				bestClean = !!(rec.exitInfo && !rec.exitInfo.crashed && rec.exitInfo.code === 0);
			});
			return bestClean;
		} catch (e) { return false; }
	}
	// visorStillRunning: an autoconfig instance has not exited. Its RPC port can be
	// down while it boots, and a second visor would share its stores.
	function visorStillRunning() {
		try {
			var reg = globalThis.__skywireExecTails || {};
			return Object.keys(reg).some(function (k) {
				return /autoconfig/.test((reg[k].argv || []).join(' ')) && !reg[k].exitInfo;
			});
		} catch (e) { return false; }
	}
	// notifyReload: the same bargain autoupdate.js offers — say what is about
	// to happen, count down, and let the operator decline. Used where the desk
	// wants a RELOAD rather than an in-place restart: a reload is the only way
	// to pick up a new wasm module (the exec worker is created once per page
	// load and dies with the page), so a silent one would swap the code under
	// someone mid-task, and a silent refusal would strand them on a build that
	// cannot work.
	//
	// Declining is per-prompt, not a global setting: this is not the
	// autoupdate toggle and must not disable it. The caller re-arms on its own
	// schedule if the condition persists.
	var reloadNotice = null;
	function notifyReload(title, detail, secs, onDecline) {
		if (reloadNotice) { return; } // one at a time — never stack these
		secs = secs || 10;
		var box = document.createElement('div');
		reloadNotice = box;
		box.style.cssText = 'position:fixed;z-index:2147483647;right:16px;bottom:16px;max-width:340px;' +
			'background:#2b2540;color:#eee;font:13px/1.4 system-ui,sans-serif;padding:12px 14px;' +
			'border:1px solid #6c5ce7;border-radius:8px;box-shadow:0 4px 16px rgba(0,0,0,.4)';
		var cd = document.createElement('span');
		cd.textContent = String(secs);
		var head = document.createElement('b');
		head.textContent = title;
		var body = document.createElement('div');
		body.style.margin = '6px 0 8px';
		body.textContent = detail;
		var line = document.createElement('div');
		line.appendChild(document.createTextNode('Reloading in '));
		line.appendChild(cd);
		line.appendChild(document.createTextNode('s…'));
		var now = document.createElement('button');
		now.textContent = 'Reload now';
		now.style.marginRight = '8px';
		var not = document.createElement('button');
		not.textContent = 'Not now';
		var btns = document.createElement('div');
		btns.style.marginTop = '8px';
		btns.appendChild(now);
		btns.appendChild(not);
		box.appendChild(head);
		box.appendChild(body);
		box.appendChild(line);
		box.appendChild(btns);
		try { document.body.appendChild(box); } catch (e) { reloadNotice = null; return; }
		function close() { try { box.remove(); } catch (e) {} reloadNotice = null; }
		function go() { clearInterval(t); close(); setTimeout(function () { location.reload(); }, 200); }
		var t = setInterval(function () {
			secs -= 1;
			cd.textContent = String(secs);
			if (secs <= 0) { go(); }
		}, 1000);
		now.onclick = go;
		not.onclick = function () {
			clearInterval(t); close();
			console.log('[desk] reload declined: ' + title);
			if (typeof onDecline === 'function') { try { onDecline(); } catch (e) {} }
		};
	}

	// servedVersionDiffers resolves true when the server is serving a wasm
	// module other than the one this page booted with. Same fingerprint
	// autoupdate.js polls; asked only at the moment it matters, so this adds
	// no steady-state traffic.
	function servedVersionDiffers() {
		var booted = globalThis.__SKYWIRE_WASM_VERSION__ || '';
		if (!booted) { return Promise.resolve(false); }
		return fetch('wasm-version', { cache: 'no-store' }).then(function (r) {
			return r.ok ? r.text() : null;
		}).then(function (latest) {
			return !!latest && latest.trim() !== booted;
		}).catch(function () { return false; });
	}
	// attachOrigin: the same-origin transport endpoint this tab's visor dials,
	// when it has one. Set during boot; empty for a standalone page with no
	// host behind it.
	var attachOrigin = '';
	// stopVerdict: WHY the visor stopped, decided the moment it goes down
	// rather than at teardown. 'operator' — it went down while its host was
	// still answering, so something in the tab stopped it on purpose.
	// 'environment' — the host was gone too, which is not a decision anybody
	// made and must not suppress the next autostart.
	//
	// saveSession used to form this verdict itself, at pagehide, from "down
	// after having been up". Those two causes are identical by then: a visor
	// the operator stopped and a visor whose host restarted underneath it both
	// exit 0. The observed failure was the second one being recorded as the
	// first — a host restart, then a reload, and the desk came back with the
	// autostart suppressed and the liveness watchdog standing down with it,
	// because the watchdog is gated on the same flag.
	var stopVerdict = null;
	// hostAnswers resolves true when the attach origin is still serving. Any
	// HTTP response counts, including the 426 a plain GET to a WebSocket route
	// returns — the question is whether the host is there, not what it said.
	// A page with no attach origin has no host to lose, so nothing to blame.
	function hostAnswers() {
		if (!attachOrigin) { return Promise.resolve(true); }
		return fetch(attachOrigin, { method: 'GET', cache: 'no-store' })
			.then(function () { return true; })
			.catch(function () { return false; });
	}
	// proxyIsServing reports whether THIS tab has a resolving proxy listening,
	// which is the precondition for status.skysocks.
	//
	// That page is not fetched from anywhere: proxyinterstitial answers it in
	// process as a reserved host, before the port gate and before the
	// exit-reachability check, so it renders even when the exit is down — but
	// only if a proxy is running to answer it. A desk that never started one
	// has nothing to serve the page, and opening the tab anyway left a dead
	// tab whose failure the caller's catch swallowed.
	//
	// 4445 is the dmsgweb resolver, the same port the mesh-browse path checks.
	function proxyIsServing() {
		try {
			return !!(globalThis.vnet && globalThis.vnet.listening(4445));
		} catch (e) {
			return false;
		}
	}
	// openPairingDocsIfUnpaired: the desk a VISOR serves (the :8000 case, where
	// this page stands in for the host's native hypervisor UI) is not the same
	// visor as the host. The tab runs its own, and until the operator approves
	// that key on the machine the tab cannot drive it — the transport is up,
	// the dashboard renders, and every RPC the tab makes is refused. Nothing on
	// the desk said so, and the ☰ pair window only tells you once you know to
	// look for it.
	//
	// So open the prose that spells the procedure out, at its section, as an
	// ordinary tab beside the dashboard. Only when there IS a host to pair with
	// (__SKYWIRE_LOCAL_PK__ is what a visor-served page injects), only when the
	// host says this tab is not paired, and only when the docs are being
	// served — a page with no docs port has nothing to open.
	//
	// /pair/status is pre-auth by design: a tab that has no session yet still
	// has to be able to learn its own standing.
	// The desk tour opens once per browser, after the boot windows so it lands
	// on top. The first launch marks it seen, so a reload does not reopen it.
	var DESK_TOUR_SEEN_KEY = 'skywire-desk-tour-seen';
	var deskTourOffered = false;

	function openDeskTourOnce(panel, deskTourWanted) {
		if (deskTourOffered || !deskTourWanted) { return; }
		deskTourOffered = true;
		if (!panel || typeof panel.launch !== 'function') { return; }
		var asked = null;
		try { asked = new URLSearchParams(location.search).get('tour'); } catch (e) { /* no URLSearchParams */ }
		if (asked === '0') { return; }
		var framed = true;
		try { framed = window.self !== window.top; } catch (e) { /* cross-origin parent */ }
		var seen = true;
		try { seen = !!localStorage.getItem(DESK_TOUR_SEEN_KEY); } catch (e) { /* private mode: do not nag */ }
		// ?tour=short and ?tour=full open on that path; otherwise the tour's
		// first step offers the choice.
		var path = asked === 'short' || asked === 'full' ? asked : '';
		if ((seen || framed) && asked !== '1' && !path) { return; }
		try { localStorage.setItem(DESK_TOUR_SEEN_KEY, '1'); } catch (e) { /* private mode */ }
		setTimeout(function () {
			try { panel.launch('tour', path); } catch (e) { console.warn('skywire desk: tour:', e); }
		}, 1500);
	}

	function openPairingDocsIfUnpaired(panel, win, docsPort) {
		if (!docsPort || !win || !win.openTab) { return; }
		if (typeof globalThis.__SKYWIRE_LOCAL_PK__ !== 'string') { return; }
		if (!panel || typeof panel.exec !== 'function') { return; }
		// Everything here waits for something that is not ready when the tabs
		// open. On a visor-served desk the tab block does not wait for the
		// in-tab visor at all — dashboardURL is set, so it fires at once — and
		// the first version of this asked the visor for its key right then, got
		// "RPC connection failed", failed the key check and gave up for good.
		// Nothing retried, so the pairing tab never opened on the one surface
		// it exists for.
		function waitFor(ready, then, tries) {
			if (ready()) { then(); return; }
			if (tries > 0) { setTimeout(function () { waitFor(ready, then, tries - 1); }, 1000); }
		}
		var rpcUp = function () { return !!(globalThis.vnet && globalThis.vnet.listening(3435)); };
		var docsUp = function () { return !!(globalThis.vnet && globalThis.vnet.listening(docsPort)); };
		waitFor(rpcUp, function () {
			Promise.resolve(panel.exec('skywire cli visor pk'))
				.then(function (r) {
					var pk = ((r && r.out) || '').trim();
					if (!/^[0-9a-f]{66}$/.test(pk)) { return null; }
					// /pair/status is pre-auth by design: a tab with no session
					// still has to be able to learn its own standing.
					return fetch(location.origin + '/pair/status?pk=' + pk, { cache: 'no-store' })
						.then(function (resp) { return resp.ok ? resp.json() : null; });
				})
				.then(function (st) {
					if (!st || st.paired) { return; }
					// The docs server binds in seconds but not instantly, and a
					// tab opened before it listens is a dead tab nobody reloads.
					waitFor(docsUp, function () {
						try { win.openTab('vnet:' + docsPort, '/prose/guides/hypervisor.md#pairing-a-desk-tab', 'http', true); } catch (e) {}
					}, 60);
				})
				.catch(function () { /* no pairing surface here — say nothing */ });
		}, 180);
	}
	function saveSession() {
		if (yielding) return; // handing over: the next tab must start the visor
		if (ephemeral) return; // writes nothing to storage
		try {
			var up = !!(globalThis.vnet && globalThis.vnet.listening(3435));
			if (up) { visorSawUp = true; }
			if (!up && !visorSawUp) { return; } // still booting (or never started) — keep the previous verdict
			if (!up && visorCrashed()) { up = true; } // crashed ≠ stopped: restart on the next load
			// The host went away under it. Nobody decided that, so it must not read
			// as a decision — record it as running and let the next load start it.
			if (!up && stopVerdict === 'environment') { up = true; }
			localStorage.setItem(SESSION_KEY, JSON.stringify({
				visorRunning: up,
				at: Date.now(),
			}));
		} catch (e) { /* storage denied — session just resets to defaults */ }
	}

	// framedWithoutEmbed: this desk page is running INSIDE a frame and its URL
	// carries no embed marker — which can only mean a server served the desk
	// where it meant to serve the dashboard.
	//
	// Both servers decide by `Sec-Fetch-Dest: iframe` OR `?embed=1`, and through
	// bottle's vnet service worker only the second survives: Sec-Fetch-* are
	// forbidden header names, unreadable from a service worker, so vnet-sw.js
	// cannot forward them however much it would like to. Any in-frame
	// navigation that drops the query — the Angular router rewrites the frame's
	// URL to its current route within seconds of loading — therefore comes back
	// as a DESK, and a desk inside the desk's own dashboard window is never what
	// anyone wanted. The servers say so themselves, in the comment above each
	// `framed` test.
	//
	// So the page corrects its own address and lets the server answer again.
	// Bounded by construction: the retry carries embed=1, so the second load
	// cannot reach here.
	function framedWithoutEmbed() {
		try {
			if (self === top) return false;
			if (/(^|[?&])embed=1(&|$)/.test(location.search)) return false;
			return true;
		} catch (e) { return false; } // cross-origin top — not our frame to judge
	}

	// ---- boot log ----------------------------------------------------------
	// The loading screen is a log of the boot, one line per real step, stamped
	// with seconds since page load as a kernel log is, ending OK or FAIL.

	function bootLogStamp(ms) {
		var s = (Math.max(0, ms || 0) / 1000).toFixed(3);
		while (s.length < 7) s = ' ' + s;
		return '[' + s + ']';
	}

	function bootLogBytes(n) {
		if (n < 1048576) return (n / 1024).toFixed(1) + ' KiB';
		return (n / 1048576).toFixed(1) + ' MiB';
	}

	// bootLogFetchText reports a download. total is 0 when the server did not
	// say how many bytes the body decodes to; got above total means it was wrong.
	function bootLogFetchText(url, got, total) {
		if (total > 0 && got <= total) {
			return 'fetching ' + url + ': ' + bootLogBytes(got) + ' of ' + bootLogBytes(total) + ', ' + Math.floor(got * 100 / total) + '%';
		}
		return 'fetching ' + url + ': ' + bootLogBytes(got);
	}

	function bootLogSeconds(ms) { return (ms / 1000).toFixed(2) + ' s'; }

	function bootLogError(e) { return String((e && e.message) || e || 'unknown error'); }

	// bootErrorPermanent: the module will fail the same way on every fetch, so
	// a retry or a reload only downloads the same bytes again. A network error,
	// a 5xx or a timeout can pass and is not permanent.
	function bootErrorPermanent(e) {
		if (!e) return false;
		if (e.permanent === true) return true;
		if (e.name === 'CompileError' || e.name === 'LinkError') return true;
		var W = globalThis.WebAssembly;
		if (W && W.CompileError && e instanceof W.CompileError) return true;
		var msg = bootLogError(e);
		// bottle proc.js compileURL: "fetch <url>: HTTP <status>".
		// 408 and 429 ask the client to come back later.
		var http = /\bHTTP (4\d\d)\b/.exec(msg);
		if (http && http[1] !== '408' && http[1] !== '429') return true;
		// compileStreaming refuses a response that is not application/wasm.
		return /\bMIME type\b/i.test(msg);
	}

	function bootLogHex(b) {
		return Array.prototype.map.call(b, function (x) { return (x < 16 ? '0' : '') + x.toString(16); }).join(' ');
	}

	// bootLogModuleProblem checks the first bytes of a module download. It
	// returns '' for a wasm module (gzip for a .gz URL, which bottle inflates)
	// and otherwise says what arrived, with the headers that explain it.
	function bootLogModuleProblem(head, gz, contentType, contentEncoding) {
		var b = head || [];
		var hdrs = ' (Content-Type ' + (contentType || 'none') + ', Content-Encoding ' + (contentEncoding || 'none') + ')';
		var wasm = b.length >= 4 && b[0] === 0 && b[1] === 0x61 && b[2] === 0x73 && b[3] === 0x6d;
		var gzip = b.length >= 2 && b[0] === 0x1f && b[1] === 0x8b;
		if (gz ? gzip : wasm) {
			if (gz || /^application\/wasm\b/i.test(contentType || '')) return '';
			return 'a wasm module served as ' + (contentType || 'no Content-Type') + ', not application/wasm' + hdrs;
		}
		if (!b.length) return 'an empty body' + hdrs;
		if (gzip) return 'a gzip body without Content-Encoding: gzip, not a wasm module' + hdrs;
		if (wasm) return 'a wasm module where gzip was expected, already inflated by Content-Encoding' + hdrs;
		var printable = Array.prototype.every.call(b, function (x) { return x === 9 || x === 10 || x === 13 || (x >= 0x20 && x < 0x7f); });
		if (printable) {
			var lead = String.fromCharCode.apply(null, Array.prototype.slice.call(b)).trim();
			return (lead[0] === '<' ? 'an HTML page' : 'text') + ', not a wasm module' + hdrs;
		}
		return 'bytes ' + bootLogHex(Array.prototype.slice.call(b, 0, 4)) + ', not the ' + (gz ? 'gzip magic 1f 8b' : 'wasm magic 00 61 73 6d') + hdrs;
	}

	var BOOT_LOG_CSS =
		// Above the desk's windows, below the one-tab notice and the ephemeral notice.
		'#boot.bootlog{z-index:2147483000;background:#0e0c14;transition:opacity .25s ease}' +
		'#boot.bootlog.bl-leaving{opacity:0}' +
		'#boot.bootlog>.t,#boot.bootlog>.s{display:none}' +
		'.bl-panel{width:min(62em,94vw);display:flex;flex-direction:column;gap:.6em;text-align:left}' +
		'.bl-title{color:#9d7cff;font:600 15px system-ui,sans-serif}' +
		'.bl-title span{color:#9aa0a6;font-weight:400;margin-left:.6em}' +
		'.bl-log{margin:0;padding:.8em 1em;max-height:min(62vh,36em);overflow:auto;background:#12101a;' +
		'border:1px solid #2a2438;border-radius:6px;color:#cdd2da;font:12.5px/1.6 ui-monospace,SFMono-Regular,Menlo,monospace;' +
		'white-space:pre-wrap;overflow-wrap:anywhere;scrollbar-color:#2a2438 #12101a}' +
		'.bl-log::after{content:"_";color:#9d7cff;animation:bl-blink 1s steps(1) infinite}' +
		'#boot.ready .bl-log::after,#boot.bl-failed .bl-log::after{content:none}' +
		'.bl-ts{color:#6e6a85}' +
		'.bl-st{color:#9d7cff}' +
		'.bl-ok .bl-st{color:#7bd88f}' +
		'.bl-fail .bl-st,.bl-fail .bl-tx{color:#ff6b81}' +
		'.bl-bar{height:3px;background:#221d33;border-radius:2px;overflow:hidden}' +
		'.bl-bar>i{display:block;height:100%;width:0;background:#9d7cff;transition:width .2s ease}' +
		'.bl-foot{display:flex;justify-content:space-between;gap:1em;color:#9aa0a6;font:12px ui-monospace,monospace}' +
		'.bl-hint{color:#9d7cff}' +
		'@keyframes bl-blink{50%{opacity:0}}' +
		'@media (prefers-reduced-motion: reduce){#boot.bootlog,.bl-bar>i{transition:none}.bl-log::after{animation:none}}';

	// bootScreen turns the page's #boot overlay into the boot log. Phases are
	// the planned steps the progress bar counts; a step names its phase.
	// Without an overlay every call is a no-op.
	function bootScreen(root, phases) {
		function noop() {}
		var noStep = { done: true, text: noop, ok: noop, fail: noop };
		if (!root || !root.appendChild || !globalThis.document) {
			return { step: function () { return noStep; }, line: noop, skip: noop, ready: noop, finish: noop, failed: noop, fail: noop };
		}
		var t0 = (globalThis.performance && performance.now) ? 0 : Date.now();
		function now() { return t0 ? Date.now() - t0 : performance.now(); }
		var reduceMotion = !!(globalThis.matchMedia && matchMedia('(prefers-reduced-motion: reduce)').matches);
		if (!document.getElementById('skywire-bootlog-style')) {
			var css = document.createElement('style');
			css.id = 'skywire-bootlog-style';
			css.textContent = BOOT_LOG_CSS;
			document.head.appendChild(css);
		}
		function el(tag, cls, text) {
			var n = document.createElement(tag);
			if (cls) n.className = cls;
			if (text != null) n.textContent = text;
			return n;
		}
		root.classList.add('bootlog');
		root.setAttribute('aria-busy', 'true');
		var panel = el('div', 'bl-panel');
		var title = el('div', 'bl-title', 'skywire');
		title.appendChild(el('span', '', 'desk boot log'));
		var log = el('div', 'bl-log');
		log.setAttribute('role', 'log');
		log.setAttribute('aria-live', 'polite');
		// Additions only: a download's running byte count is not read out, its
		// finished line is.
		log.setAttribute('aria-relevant', 'additions');
		log.setAttribute('aria-label', 'desk boot log');
		var bar = el('div', 'bl-bar');
		bar.setAttribute('role', 'progressbar');
		bar.setAttribute('aria-label', 'desk boot progress');
		bar.setAttribute('aria-valuemin', '0');
		bar.setAttribute('aria-valuemax', '100');
		var fill = el('i');
		bar.appendChild(fill);
		var foot = el('div', 'bl-foot');
		var pct = el('span', '', '0%');
		var hint = el('span', 'bl-hint');
		hint.setAttribute('aria-live', 'polite');
		foot.appendChild(pct); foot.appendChild(hint);
		panel.appendChild(title); panel.appendChild(log); panel.appendChild(bar); panel.appendChild(foot);
		var nav = root.querySelector('nav');
		root.insertBefore(panel, nav || null);

		var phaseState = {};
		(phases || []).forEach(function (p) { phaseState[p] = 0; });
		var state = 'boot'; // boot, ready, gone
		function setMsg(text) {
			// The boot reporter sends this element's text as the stage.
			var m = document.getElementById('boot-msg');
			if (m) m.textContent = text;
		}
		function paintBar() {
			var keys = Object.keys(phaseState), sum = 0;
			keys.forEach(function (k) { sum += Math.min(1, phaseState[k]); });
			var p = keys.length ? Math.floor(sum * 100 / keys.length) : 0;
			fill.style.width = p + '%';
			bar.setAttribute('aria-valuenow', String(p));
			pct.textContent = p + '%';
		}
		function render(kind, at, text) {
			var n = el('div', 'bl-' + kind);
			n.appendChild(el('span', 'bl-ts', bootLogStamp(at)));
			n.appendChild(document.createTextNode(' '));
			if (kind !== 'info') {
				n.appendChild(el('span', 'bl-st', kind === 'ok' ? '[ OK ]' : kind === 'fail' ? '[FAIL]' : '[ .. ]'));
				n.appendChild(document.createTextNode(' '));
			}
			n.appendChild(el('span', 'bl-tx', text));
			return n;
		}
		// put appends n, removing old if given, and keeps a log that was
		// scrolled to its end there.
		function put(n, old) {
			var stick = log.scrollTop + log.clientHeight >= log.scrollHeight - 4;
			if (old) log.removeChild(old);
			log.appendChild(n);
			if (stick) log.scrollTop = log.scrollHeight;
		}
		var running = [];
		function step(text, phase) {
			var at = now(), node = render('run', at, text), painted = 0;
			put(node);
			setMsg(text);
			var s = {
				done: false,
				// text replaces the running line's text, at most every 100 ms.
				text: function (t, frac) {
					if (s.done) return;
					if (phase && frac != null) phaseState[phase] = Math.max(0, Math.min(0.999, frac));
					var ms = Date.now();
					if (ms - painted < 100) return;
					painted = ms;
					node.lastChild.textContent = t;
					setMsg(t);
					paintBar();
				},
				ok: function (t) { end('ok', t || text); },
				fail: function (e, t) { end('fail', (t || text) + ': ' + bootLogError(e)); },
			};
			function end(kind, t) {
				if (s.done) return;
				s.done = true;
				running.splice(running.indexOf(s), 1);
				// Stamped and placed when it finished, so the log reads in time
				// order. A new node, so a screen reader announces the result.
				var n = render(kind, now(), t);
				put(n, node);
				node = n;
				setMsg(t);
				if (phase) phaseState[phase] = kind === 'ok' ? 1 : phaseState[phase];
				paintBar();
			}
			running.push(s);
			return s;
		}
		function line(text, kind) {
			put(render(kind || 'info', now(), text));
			setMsg(text);
		}
		function dismiss() {
			if (state === 'gone') return;
			state = 'gone';
			removeEventListener('keydown', onKey, true);
			root.removeEventListener('pointerdown', onPointer, true);
			root.setAttribute('aria-busy', 'false');
			if (reduceMotion) { root.className = 'gone'; return; }
			root.classList.add('bl-leaving');
			setTimeout(function () { root.className = 'gone'; }, 260);
		}
		function onKey(ev) {
			if (state !== 'ready') return;
			ev.preventDefault();
			ev.stopPropagation();
			dismiss();
		}
		function onPointer(ev) {
			if (state !== 'ready') return;
			ev.preventDefault();
			dismiss();
		}
		return {
			step: step,
			line: line,
			// skip marks a planned phase that this boot has no step for.
			skip: function (phase) { if (phase in phaseState) { phaseState[phase] = 1; paintBar(); } },
			// ready: the desk is up behind the log. With more to show, a key or
			// a click goes to the desk; with nothing more, the log goes now.
			ready: function (more) {
				if (state !== 'boot') return;
				state = 'ready';
				root.classList.add('ready');
				if (!more) { dismiss(); return; }
				hint.textContent = 'press any key or click to open the desk';
				addEventListener('keydown', onKey, true);
				root.addEventListener('pointerdown', onPointer, true);
			},
			// finish: every planned step is done.
			finish: function () {
				Object.keys(phaseState).forEach(function (k) { phaseState[k] = 1; });
				paintBar();
				dismiss();
			},
			// fail ends every running step with err.
			fail: function (err) {
				running.slice().forEach(function (s) { s.fail(err); });
			},
			// failed: the boot rejected. Running steps end FAIL and the log stays.
			failed: function (err) {
				running.slice().forEach(function (s) { s.fail(err); });
				line('desk boot failed: ' + bootLogError(err), 'fail');
				root.classList.add('bl-failed');
				root.setAttribute('aria-busy', 'false');
				hint.textContent = state === 'ready' ? 'press any key or click to open the desk'
					: bootErrorPermanent(err) ? 'a reload fetches the same module, the server has to be fixed'
						: 'reload the page to try again';
			},
		};
	}

	// bootLogModule reports the download and compile of the command module
	// this page spawns the desk host from. bottle's proc fetches and compiles
	// it with the page's fetch and WebAssembly.compileStreaming, so both are
	// wrapped while the desk boots. Returns the function that unwraps them.
	// progressed is called for every part that arrives and once it is compiled.
	function bootLogModule(screen, wasmURL, progressed) {
		var target;
		try { target = new URL(wasmURL, location.href).href; } catch (e) { return function () {}; }
		// Its path is what the log shows: the origin is the page's own.
		var modulePath = new URL(target).pathname;
		var W = globalThis.WebAssembly;
		if (!W || typeof globalThis.fetch !== 'function' || typeof ReadableStream === 'undefined') return function () {};
		var rawFetch = globalThis.fetch, rawCS = W.compileStreaming, rawC = W.compile;
		var armed = false; // a tracked fetch is waiting for its compile
		var gz = /\.gz$/.test(modulePath);
		// badModule: the last download was not a module, as a permanent error.
		// Its compile fails with it instead of the browser's own wording.
		var badModule = null;
		// shortBy: the bytes the last download fell short of its stated size.
		// A server that restarts mid-download cuts the module, and that
		// compile error passes on a retry.
		var shortBy = '';
		function trackedFetch(input, init) {
			var url = typeof input === 'string' ? input : (input && input.url) || String(input);
			var method = String((init && init.method) || (input && input.method) || 'GET').toUpperCase();
			var href = '';
			try { href = new URL(url, location.href).href; } catch (e) { /* not ours */ }
			if (href !== target || method !== 'GET') return rawFetch.apply(this, arguments);
			var st = screen.step('fetching ' + modulePath, 'fetch');
			var started = Date.now();
			armed = true;
			badModule = null;
			shortBy = '';
			return rawFetch.apply(this, arguments).then(function (resp) {
				var ctype = resp.headers.get('Content-Type') || '', cenc = resp.headers.get('Content-Encoding') || '';
				if (!resp.ok || !resp.body) {
					armed = false;
					st.fail(new Error('HTTP ' + resp.status + (resp.statusText ? ' ' + resp.statusText : '') +
						' (Content-Type ' + (ctype || 'none') + ')'));
					return resp;
				}
				// A body the browser decodes from gzip is counted decoded, so the
				// encoded Content-Length does not measure it. execwasm.Serve sends
				// the decoded size in X-Decoded-Content-Length.
				var total = parseInt(resp.headers.get('X-Decoded-Content-Length') ||
					(resp.headers.get('Content-Encoding') ? '' : resp.headers.get('Content-Length')) || '0', 10) || 0;
				var got = 0, reader = resp.body.getReader(), head = [];
				// notModule fails the download at its first bytes and stops it.
				function notModule(c) {
					var why = bootLogModuleProblem(head, gz, ctype, cenc);
					if (!why) return false;
					badModule = new Error('fetched ' + modulePath + ' and got ' + why);
					badModule.permanent = true;
					st.fail(new Error('got ' + why), 'fetching ' + modulePath);
					reader.cancel(badModule).catch(function () {});
					if (c) c.error(badModule);
					return true;
				}
				// compileStreaming refuses any Content-Type but application/wasm
				// before it reads a byte, so read the first bytes here to say what arrived.
				if (!gz && !/^application\/wasm\b/i.test(ctype)) {
					return reader.read().then(function (r) {
						head = r.done ? [] : Array.prototype.slice.call(r.value.subarray(0, 4));
						notModule(null);
						return new Response('', { status: resp.status, statusText: resp.statusText, headers: resp.headers });
					}, function (e) {
						st.fail(e);
						throw e;
					});
				}
				var body = new ReadableStream({
					pull: function (c) {
						return reader.read().then(function (r) {
							if (r.done) {
								if (head.length < 4 && notModule(c)) return;
								if (total > 0 && got < total) shortBy = bootLogBytes(got) + ' of ' + bootLogBytes(total);
								st.ok('fetched ' + modulePath + ': ' + bootLogBytes(got) + ' in ' + bootLogSeconds(Date.now() - started));
								c.close();
								return;
							}
							if (head.length < 4) {
								for (var i = 0; i < r.value.byteLength && head.length < 4; i++) head.push(r.value[i]);
								if (head.length >= 4 && notModule(c)) return;
							}
							got += r.value.byteLength;
							progressed();
							st.text(bootLogFetchText(modulePath, got, total), total > 0 && got <= total ? got / total : null);
							c.enqueue(r.value);
						}, function (e) {
							st.fail(e);
							c.error(e);
						});
					},
					cancel: function (why) { return reader.cancel(why); },
				});
				return new Response(body, { status: resp.status, statusText: resp.statusText, headers: resp.headers });
			}, function (e) {
				st.fail(e);
				throw e;
			});
		}
		function trackedCompile(raw) {
			return function () {
				if (!armed) return raw.apply(W, arguments);
				armed = false;
				var cs = screen.step('compiling ' + modulePath + ' as it arrives', 'compile');
				var started = Date.now();
				return raw.apply(W, arguments).then(function (m) {
					progressed();
					cs.ok('compiled ' + modulePath + ' in ' + bootLogSeconds(Date.now() - started) + ', streamed with its download');
					return m;
				}, function (e) {
					if (badModule) {
						cs.fail(new Error('not a wasm module'), 'compiling ' + modulePath);
						throw badModule;
					}
					if (shortBy) e = new Error('the download stopped at ' + shortBy + ': ' + bootLogError(e));
					cs.fail(e, 'compiling ' + modulePath);
					throw e;
				});
			};
		}
		var wrapCS = rawCS ? trackedCompile(rawCS) : null, wrapC = trackedCompile(rawC);
		globalThis.fetch = trackedFetch;
		if (wrapCS) W.compileStreaming = wrapCS;
		W.compile = wrapC;
		return function () {
			if (globalThis.fetch === trackedFetch) globalThis.fetch = rawFetch;
			if (wrapCS && W.compileStreaming === wrapCS) W.compileStreaming = rawCS;
			if (W.compile === wrapC) W.compile = rawC;
		};
	}

	// BOOT_LOG_DMSG matches the dmsg client's first session with a server
	// (pkg/dmsg/dmsg/client_sessions.go dialSession).
	var BOOT_LOG_DMSG = /\b([a-z]+) stream session initial for ([0-9a-f]{66})/;
	// BOOT_LOG_TRANSPORT matches the visor reporting itself online with its
	// first transports (pkg/visor/netonline.go).
	var BOOT_LOG_TRANSPORT = /network: (\S+) \(([1-9][0-9]*) transports?, ([0-9]+) dmsg sessions?\)/;
	var BOOT_LOG_VISOR_MS = 120000;

	// bootLogVisor follows the visor the desk just started until its
	// hypervisor UI listens: its RPC port, its first dmsg session and its first
	// transport, read from the vnet port table and the visor's stderr ring.
	function bootLogVisor(screen, hvPort) {
		var started = Date.now();
		var rpc = screen.step('visor: waiting for its RPC on vnet:3435', 'visor');
		var dm = null, tp = null, hv = null;
		function record() {
			var reg = globalThis.__skywireExecTails || {}, best = -1, rec = null;
			Object.keys(reg).forEach(function (k) {
				if (!/autoconfig/.test((reg[k].argv || []).join(' '))) return;
				var n = parseInt(String(k).replace(/^\D+/, ''), 10);
				if (isFinite(n) && n > best) { best = n; rec = reg[k]; }
			});
			return rec;
		}
		var timer = setInterval(function () {
			// The log is colored; the patterns match the plain text.
			var v = globalThis.vnet, rec = record(), tail = ((rec && rec.tail) || '').replace(/\x1b\[[0-9;]*m/g, '');
			if (rec && rec.exitInfo) {
				clearInterval(timer);
				var last = tail.trim().split('\n').pop() || '';
				screen.failed(new Error('the visor exited (' + (rec.exitInfo.crashed ? 'crashed' : 'code ' + rec.exitInfo.code) + ')' + (last ? ': ' + last.slice(0, 300) : '')));
				return;
			}
			if (!rpc.done && v && v.listening(3435)) {
				rpc.ok('visor: RPC listening on vnet:3435 after ' + bootLogSeconds(Date.now() - started));
				dm = screen.step('dmsg: waiting for a session with a dmsg server', 'dmsg');
				tp = screen.step('transports: waiting for the first transport', 'transport');
				hv = screen.step('hypervisor UI: waiting for vnet:' + hvPort, 'hv');
			}
			if (dm && !dm.done) {
				var m = BOOT_LOG_DMSG.exec(tail);
				if (m) dm.ok('dmsg: session with server ' + m[2] + ' over ' + m[1]);
			}
			if (tp && !tp.done) {
				var t = BOOT_LOG_TRANSPORT.exec(tail);
				if (t) tp.ok('transports: ' + t[2] + ' up, network ' + t[1] + ' with ' + t[3] + ' dmsg sessions');
			}
			if (hv && !hv.done && v && v.listening(hvPort)) {
				hv.ok('hypervisor UI: listening on vnet:' + hvPort + ' after ' + bootLogSeconds(Date.now() - started));
				clearInterval(timer);
				screen.finish();
				return;
			}
			if (Date.now() - started > BOOT_LOG_VISOR_MS) {
				clearInterval(timer);
				screen.failed(new Error('not done after ' + (BOOT_LOG_VISOR_MS / 1000) + ' s, the visor terminal has its log'));
			}
		}, 250);
	}

	globalThis.skywireDeskBoot = function (opts) {
		opts = opts || {};
		ephemeral = isEphemeral(opts, globalThis.location);
		if (ephemeral) {
			globalThis.__SKYWIRE_EPHEMERAL__ = true; // identity-vault.js reads it
			if (deskChannel) { try { deskChannel.close(); } catch (e) { /* closed */ } deskChannel = null; }
		}
		var session = loadSession();
		// The log stays up for the visor only where the desk waits on the
		// tab's own visor for its dashboard.
		var watchVisor = !!opts.autostartVisor && !opts.dashboardURL && !(session && session.visorRunning === false);
		var phases = ['host', 'fs', 'fetch', 'compile', 'desk'];
		if (watchVisor) phases = phases.concat(['visor', 'dmsg', 'transport', 'hv']);
		var screen = bootScreen(opts.bootLog, phases);
		screen.line('skywire desk on ' + location.host + (ephemeral ? ', ephemeral' : ''));
		return oneLiveTab(opts).then(function () { return deskBoot(opts, screen, watchVisor); }).catch(function (e) {
			bootFailure = e;
			screen.failed(e);
			throw e;
		});
	};
	globalThis.skywireDeskBoot.isEphemeral = isEphemeral;
	// The page leaves hiding the overlay to the boot when it passes bootLog.
	globalThis.skywireDeskBoot.bootLog = true;
	globalThis.skywireDeskBoot.bootLogStamp = bootLogStamp;
	globalThis.skywireDeskBoot.bootLogFetchText = bootLogFetchText;
	globalThis.skywireDeskBoot.bootErrorPermanent = bootErrorPermanent;
	globalThis.skywireDeskBoot.bootLogModuleProblem = bootLogModuleProblem;

	function deskBoot(opts, screen, watchVisor) {
		// Drop the pre-vault plaintext key an older build left behind. It does
		// not derive this visor's public key and nothing reads it — a dead
		// 32-byte secret sitting in storage only ever benefits whoever takes
		// the device. Cheap, unconditional, and independent of whether the
		// operator has turned on a passphrase.
		if (globalThis.SkywireIdentityVault) { globalThis.SkywireIdentityVault.dropLegacyKey(); }

		// Boot guard. The chain below waits on the desk host and the shell and
		// has no terminal catch, so a module that never installs them leaves the
		// page looking alive — taskbar up, dashboard aimed at vnet:8001 — with
		// no visor, no error and no recovery but a manual reload. That is the
		// state this was found in, and the liveness watchdog further down cannot
		// help: it lives inside this boot, so a boot that never finishes never
		// arms it.
		//
		// Armed on ATTEMPT, not on load: a page that merely includes this script
		// without calling in is left alone. One prompt only — if the operator
		// declines, the desk stays as it is rather than nagging.
		// A download that still moves is not stuck, so the time counts from its last part.
		var BOOT_DEADLINE_MS = 60000; // waitFor gives up around 30s; leave room past it
		var bootProgressAt = Date.now();
		setTimeout(function bootGuard() {
			if (globalThis.__skywireDesk) { return; }
			var left = bootProgressAt + BOOT_DEADLINE_MS - Date.now();
			if (left > 0) { setTimeout(bootGuard, left); return; }
			// The boot log already says a reload fetches the same broken module.
			if (bootErrorPermanent(bootFailure)) { return; }
			console.warn('skywire desk: no desk panel and no progress for ' + (BOOT_DEADLINE_MS / 1000) + 's');
			notifyReload('The desk did not finish starting',
				'Reloading fetches the module again and starts over.', 15);
		}, BOOT_DEADLINE_MS);
		opts = opts || {};
		if (framedWithoutEmbed()) {
			location.replace(location.pathname + '?embed=1' + (location.hash || ''));
			return new Promise(function () {}); // never settles; the document is going away
		}
		var status = opts.onStatus || function () {};
		var hvPort = opts.hvPort || 8001;
		// 0 disables.
		var docsPort = opts.docsPort === 0 ? 0 : (opts.docsPort || 8002);
		// The one browser window, whichever surface opens it first. The docs do
		// not wait on the hypervisor: with no visor started — the docs-site case —
		// nothing ever listens on hvPort, and a docs tab gated on that would
		// never appear.
		var deskWin = null;

		// Deep links: this page's own, and any another tab forwards. They open as
		// tabs in the dashboard's browser window once it exists. The link is
		// taken out of the address so a reload does not open it again.
		var pendingDL = readDeepLink();
		if (pendingDL) {
			try {
				var cleaned = new URL(location.href);
				['skydm', 'skygroup', 'skynet', 'dmsg', 'kiosk', 'lot'].forEach(function (k) { cleaned.searchParams.delete(k); });
				if (/(^#|&)(skydm|skygroup|skynet|dmsg|lot)=/.test(cleaned.hash)) cleaned.hash = '';
				history.replaceState(history.state, '', cleaned.pathname + cleaned.search + cleaned.hash);
			} catch (e) { /* keep the address */ }
		}
		// LinuxOnTab opens as a desk app as soon as the panel exists; it does not
		// wait for the dashboard's browser window like the other links.
		function openLinux(disk) {
			waitFor(function () { var p = globalThis.__skywireDesk; return p && typeof p.launch === 'function' && p; }, 'the desk panel', 2400)
				.then(function (p) { try { p.launch('linux', disk || ''); } catch (e) { console.warn('skywire desk: linux:', e); } })
				.catch(function () {});
		}
		if (pendingDL && pendingDL.t === 'linux') { var ldl = pendingDL; pendingDL = null; openLinux(ldl.disk); }
		// hv serve --lot-open starts LinuxOnTab when the page carries no link of its own.
		else if (!pendingDL && globalThis.__SKYWIRE_LOT_OPEN__) openLinux('');
		var deepWin = null;
		function openDeepLink(dl) {
			if (dl.t === 'linux') { openLinux(dl.disk); return; }
			if (!deepWin || !deepWin.openTab) { pendingDL = dl; return; }
			try {
				// The chat tab of the dashboard's own visor, relative to the dashboard.
				var dash = new URL(opts.dashboardURL || ('http://vnet:' + hvPort + '/'), location.href);
				if (dl.t === 'dm') {
					var u = new URL('nodes/local/chat?embed=1&peer=' + encodeURIComponent(dl.pk), dash);
					deepWin.openTab(u.host, u.pathname + u.search, u.protocol.replace(':', ''), false);
				} else if (dl.t === 'group') {
					var g = new URL('nodes/local/chat?embed=1&join=' + encodeURIComponent(dl.invite), dash);
					deepWin.openTab(g.host, g.pathname + g.search, g.protocol.replace(':', ''), false);
				} else if (dl.t === 'site') {
					var m = /^([^/]+)(\/.*)?$/.exec(dl.target);
					if (!m) return;
					deepWin.openTab(m[1], m[2] || '/', 'http', false);
					if (dl.kiosk && deepWin.wb && deepWin.wb.maximize) deepWin.wb.maximize();
				}
			} catch (e) { console.warn('skywire desk: deep link:', e); }
		}

		// yieldDesk hands the desk to the tab that asked: stop the visor cleanly,
		// record it as running so that tab starts it, then reload into the notice.
		// The reload releases the lock to the waiting tab.
		function yieldDesk() {
			if (yielding) return;
			var running = !!(globalThis.vnet && globalThis.vnet.listening(3435));
			try {
				if (running) localStorage.setItem(SESSION_KEY, JSON.stringify({ visorRunning: true, at: Date.now() }));
			} catch (e) { /* storage denied */ }
			yielding = true;
			var d = globalThis.__skywireDesk;
			var halted = (running && d && typeof d.exec === 'function')
				? Promise.resolve(d.exec('skywire cli visor halt', { timeoutMs: 10000 })).catch(function () {})
				: Promise.resolve();
			halted.then(function () {
				return waitFor(function () { return !(globalThis.vnet && globalThis.vnet.listening(3435)); }, 'the visor to stop', 200)
					.catch(function () {});
			}).then(function () { location.reload(); });
		}
		if (deskChannel) {
			deskChannel.onmessage = function (ev) {
				var msg = ev.data || {};
				if (msg.t === 'open' && msg.dl) openDeepLink(msg.dl);
				else if (msg.t === 'yield') yieldDesk();
			};
		}

		// hostBridge: the capability probe behind the whole host/in-tab choice.
		// A page served by a NATIVE hypervisor answers a plain GET /ws with 426
		// Upgrade Required; nothing else on any desk origin does. Where one
		// answers, claim the visor's virtual-loopback ports for the HOST visor
		// (hvws-vnet.js) — after which every panel that already speaks vnet
		// reaches the host process unchanged, because from the page's side a
		// bridged port is indistinguishable from a wasm visor's.
		//
		// Nothing here is a flag or a build variant: a page that has no /ws
		// gets null and boots exactly as it does today.
		function hostBridge() {
			if (!globalThis.SkywireHVWS || !globalThis.SkywireHVBridge || !globalThis.vnet) {
				return Promise.resolve(false);
			}
			// The PROBE only — one cheap GET. The socket itself is opened later,
			// once the desk module is up: opening it here made boot wait on the
			// bridge's connect timeout before fetching the module, and a socket
			// that never opened left the desk without its host for good.
			return globalThis.SkywireHVWS.probe().catch(function () { return false; });
		}

		// hostAttachable: whether the tab's visor can hold a transport back to
		// the hypervisor that served this page — a plain GET to the attach path
		// answers 426 when the acceptor is there. Deliberately NOT the /ws probe
		// above: that one needs a session, and gating the attach on it meant a
		// tab that was not logged into the dashboard never attached, so it never
		// showed up in `hv pair` and could not be paired at all. The transport
		// authenticates itself by key and the pairing gate is on the RPC it
		// carries, so attaching needs no login; only the panels' API bridge does.
		function hostAttachable() {
			if (!opts.attach || !opts.attach.pk || !globalThis.SkywireHVWS) {
				return Promise.resolve(false);
			}
			return globalThis.SkywireHVWS.probe(opts.attach.path || '/tp/ws').catch(function () { return false; });
		}

		// execWorker: the Worker every skywire command runs in once it is up,
		// or null where this page cannot host one (see workerExec below).
		var execWorker = null;

		// workerExec moves the skywire CLI — and therefore the visor — off the
		// page main thread. Resolves the installed worker, or null to keep the
		// in-page skywireExec.
		function workerExec() {
			if (!globalThis.SkywireExecWorker) return Promise.resolve(null);
			return globalThis.SkywireExecWorker.install({
				url: opts.execWorkerURL || 'skywire-worker.js',
				persistDB: ephemeral ? '' : (opts.persistDB || 'skywire-desk'), // '' = no snapshot
				wasmURL: skywireExec.wasmURL,
				wasmExecURL: skywireExec.wasmExecURL,
			}).catch(function (e) {
				console.warn('exec worker:', e);
				return null;
			});
		}

		// bootWasm: the standalone desk — the tab IS the host. A wasm visor
		// runs in a terminal, claims the virtual-loopback ports, and every
		// panel reaches it through vnet. Unchanged by the host bridge above:
		// where a page can run its own visor there is no /ws to bridge to, so
		// the probe simply comes back empty.
		function bootWasm(bridged, attachable) {
			// The module download is followed from the desk host spawn to the desk.
			var unwrapModule = function () {}, deskStep = null;
			// The host's pty page, published BEFORE the module runs so installDesk
			// registers it as the terminal app.
			if (opts.terminalURL) {
				try { globalThis.__SKYWIRE_PTY_URL__ = new URL(opts.terminalURL, location.href).href; } catch (e) { /* keep unset */ }
			}
			// The dashboard the browser window opens on. A hypervisor serving this
			// desk names its own page: same-origin, rendered natively by the
			// DirectLoader with no service worker in the path — which matters on a
			// LAN address over plain http, where no service worker can register.
			// The default is the in-tab visor's UI on the virtual loopback.
			var dashURL = 'http://vnet:' + hvPort + '/?embed=1';
			if (opts.dashboardURL) {
				try { dashURL = new URL(opts.dashboardURL, location.href).href; } catch (e) { /* keep vnet */ }
			}
			// The browser's new-tab page: this desk's own pages, as tiles. netscrape
			// reads the list when a tab opens on its start page, so it may grow
			// after this — the proxy status page joins once a proxy serves it.
			var startLinks = [{ label: 'Skywire Hypervisor', url: dashURL }];
			if (docsPort) startLinks.push({ label: 'Documentation', url: 'http://vnet:' + docsPort + '/' });
			startLinks.push({ label: 'home.dmsg', url: 'http://home.dmsg/' });
			globalThis.__netscrapeStartLinks = startLinks;
			skywireExec.wasmURL = opts.wasmURL || 'skywire.wasm.gz';
			skywireExec.wasmExecURL = opts.wasmExecURL || 'wasm_exec.js';
			// The desk host: `skywire desk-host` out of the ONE command module,
			// spawned on THIS realm through the page's process layer (bottle
			// proc.js) — the same URL, compile cache and argv/env contract as
			// every command the terminal runs. It installs the shell, the
			// browser and the desk chrome and parks; no visor runs in it. The
			// in-page skywireExec is captured now, before the exec worker
			// replaces the global with its remote shim: the desk host draws, so
			// it runs where the document is, never in the worker.
			var localExec = globalThis.skywireExec;
			// A spawn that is rejected never ran: the module failed to download
			// or compile. The usual cause is the server restarting mid-download —
			// which an update does, at the very moment autoupdate reloads every
			// open desk — so try again rather than leave the page stalled.
			// bottle forgets a failed compile, so each attempt refetches. A module
			// that is not wasm or does not compile fails the boot at once: every
			// retry would download the same bytes (bootErrorPermanent).
			var DESK_HOST_RETRIES = [2000, 4000, 8000, 16000, 30000];
			// DESK_HOST_WAIT_MS: how long the boot waits without progress. A slow
			// download may take longer than this in all.
			var DESK_HOST_WAIT_MS = 30000;
			// startDeskHost resolves when the shell and the desk panel are up and
			// rejects with the spawn's own error when it cannot start.
			function startDeskHost() {
				if (!localExec || typeof localExec.spawn !== 'function') {
					return Promise.reject(new Error('no process layer to spawn the desk host on'));
				}
				return new Promise(function (resolve, reject) {
					var settled = false, lastErr = null, retrying = false;
					bootProgressAt = Date.now();
					function fail(e) {
						if (settled) return;
						settled = true;
						reject(e);
					}
					(function poll() {
						if (settled) return;
						if (globalThis.skywireShell && globalThis.__skywireDesk) { settled = true; resolve(); return; }
						if (!retrying && Date.now() - bootProgressAt > DESK_HOST_WAIT_MS) {
							fail(new Error('the shell and the desk panel are not up, and nothing happened for ' + (DESK_HOST_WAIT_MS / 1000) + ' s' +
								(lastErr ? ', after an earlier try failed: ' + bootLogError(lastErr) : '')));
							return;
						}
						setTimeout(poll, 50);
					})();
					(function spawnDeskHost(attempt) {
						bootProgressAt = Date.now();
						retrying = false;
						var p;
						try { p = localExec.spawn(['desk-host'], {}); } catch (e) { fail(e); return; }
						p.exited.then(function (code) {
							console.error('desk host exited (' + code + ') — the desk surfaces are gone; reload the page');
							fail(new Error('the desk host exited with code ' + code));
						}, function (e) {
							lastErr = e;
							if (bootErrorPermanent(e) || attempt >= DESK_HOST_RETRIES.length) {
								console.error('desk host:', e);
								fail(e);
								return;
							}
							console.warn('desk host: ' + bootLogError(e) + ' — retrying (' + (attempt + 1) + '/' + DESK_HOST_RETRIES.length + ')');
							status('downloading the desk again…');
							retrying = true;
							screen.line('desk host: ' + bootLogError(e) + ', retrying in ' + (DESK_HOST_RETRIES[attempt] / 1000) + ' s (' + (attempt + 1) + '/' + DESK_HOST_RETRIES.length + ')');
							setTimeout(function () { spawnDeskHost(attempt + 1); }, DESK_HOST_RETRIES[attempt]);
						});
					})(0);
				});
			}

			// The vnet service worker: registered up front (it takes a moment to
			// activate), so by the time anything opens a loopback window the
			// nested browser can use real /vnet/<port>/ URLs — native rendering
			// for the hypervisor UI. Resolves false where SWs are unavailable;
			// the browser falls back to its transcoder, as before.
			// The worker waits this long for the page to answer one request. The
			// hypervisor's tree summary can take ~15 s behind a nested hypervisor,
			// well past the worker's 8 s default, and the page side stops at 30 s.
			var vnetSWTimeoutMs = 35000;
			var swReady = (globalThis.vnet && globalThis.vnet.enableSW)
				? globalThis.vnet.enableSW(opts.vnetSWURL || 'vnet-sw.js', undefined, vnetSWTimeoutMs).catch(function () { return false; })
				: Promise.resolve(false);

			if (ephemeral) ephemeralNotice();
			status(ephemeral ? 'temporary identity: nothing is saved on this host…' : 'restoring filesystem…');
			// Where the skywire commands RUN. A Go/wasm visor never lets its
			// runtime idle — profiled on this page 2026-09-07, 95% of
			// one-second samples over 16.5 minutes sat above 90% of a core,
			// with findRunnable/stealWork/nanotime1 and NOT ONE application or
			// GC frame in the symbolized profile — so on the main thread it
			// starves the compositor and dragging a window stutters. Given a
			// Worker, every command's runtime spins over there instead and this
			// thread only draws. The retired legacy page refused an in-page
			// visor for this exact reason; the desk had regressed it.
			//
			// A capability, not a setting: no Worker, no vnet, or no
			// /skywire-worker.js served and install() resolves null, after
			// which everything below is the in-page path exactly as before.
			// The worker owns the IndexedDB snapshot when it comes up (one
			// writer, and it is the side the visor writes from), so the page
			// enables persistence only when there is no worker.
			var fsDB = opts.persistDB || 'skywire-desk';
			var workerStep = globalThis.SkywireExecWorker ? screen.step('exec worker: starting ' + (opts.execWorkerURL || 'skywire-worker.js'), 'fs') : null;
			var fsStep = null;
			return workerExec().then(function (w) {
				execWorker = w;
				if (workerStep) workerStep.ok(w ? 'exec worker: up, skywire commands run off the page thread' : 'exec worker: not available, skywire commands run on the page');
				if (!w && !ephemeral) fsStep = screen.step('jsfs: restoring the snapshot from IndexedDB \'' + fsDB + '\'', 'fs');
				if (w) return { restored: w.restored };
				if (ephemeral) return { restored: false };
				return jsfs.persist.enable(opts.persistDB || 'skywire-desk', {
					// Persist identity + config + user files; NEVER the runtime
					// stores. A bbolt database snapshotted mid-write restores corrupt
					// and hangs its consumer on the next boot (the hypervisor module
					// stalling on a restored users.db) — caches rebuild, keys don't, and
					// so ~/.cache and go build's work directories stay out too.
					exclude: function (p) {
						return /\.db$/.test(p) || p.indexOf('/opt/skywire/local/') === 0 || p === '/opt/skywire/local' ||
							/\/\.cache(\/|$)/.test(p) || p.indexOf('/tmp/go-build') === 0;
					},
				});
			}).then(function (p) {
				var fsText = ephemeral ? 'jsfs: ephemeral, no snapshot' : p.restored
					? 'jsfs: restored the snapshot from IndexedDB \'' + fsDB + '\''
					: 'jsfs: no snapshot in IndexedDB \'' + fsDB + '\' yet, starting empty';
				if (fsStep) fsStep.ok(fsText); else screen.step(fsText, 'fs').ok();
				status((p.restored ? 'filesystem restored — ' : '') + 'starting the desk…');
				// Where the hypervisor UI lives, spelled CANONICALLY as
				// vnet:<port> rather than as the served form
				// "<origin>/vnet/<port>/". Both reach the same page, but only
				// the canonical spelling keeps the plumbing out of the UI:
				// DirectLoader (pkg/wasmhv/deskhost/desk_js.go) claims vnet:<port>
				// and hands netscrape the service-worker URL as the iframe SRC,
				// leaving the canonical form in the address bar. The served form
				// is instead passed straight through as "already served", which
				// is what made the hypervisor tab read
				// "http://<host>:<port>/vnet/8001/?embed=1#/?embed=1".
				//
				// The distinction is not cosmetic. That leading 127.0.0.1 is the
				// HOST's loopback — the origin the desk is served from — while
				// the port after /vnet/ is the TAB's own virtual loopback. They
				// are different networks, and concatenating them reads as one
				// address. Spelling it "vnet" is what disambiguates the two, and
				// is why vnetTarget accepts localhost/127.0.0.1 as INPUT (real
				// server software binds those) while vnet:<port> is canonical.
				// `skywire doc serve`'s tab below is already addressed this way.
				//
				// The vnet ROOT with ?embed=1, not "/dashboard": the service worker
				// rewrites a framed page's <base href> to the "/vnet/<port>/"
				// prefix, so any deeper path is normalised away before the document
				// finishes loading — a "/dashboard" URL lands back on the root and
				// renders the desk inside the desk. At the root the hypervisor
				// serves the dashboard instead whenever the request is framed, and
				// embed=1 also rides in the hash so the injected launcher inside
				// knows not to grow a taskbar of its own.
				globalThis.__DESK_DASHBOARD_URL__ = dashURL;
				unwrapModule = bootLogModule(screen, skywireExec.wasmURL, function () { bootProgressAt = Date.now(); });
				deskStep = screen.step('desk host: spawning skywire desk-host', 'desk');
				return startDeskHost();
			}).then(function () {
				unwrapModule();
				deskStep.ok('desk host: the shell and the desk panel are up');
				// skywireVisor is the legacy in-page visor's function table. The
				// desk host publishes none (its visor is the terminal instance),
				// so the fallbacks below that reach for it simply do not apply.
				var sv = globalThis.skywireVisor || {};
				// Served by a hypervisor: claim the visor's virtual-loopback ports
				// for the HOST visor now that the module's vnet is up. 3435 is the
				// visor's control surface and hvPort its hypervisor UI — the two
				// ports the desk asks about; the bridge claims only what is free.
				// Nothing waits on the socket: vnet.listening() flips when it
				// opens, and everything below already polls that.
				if (bridged && globalThis.SkywireHVBridge) {
					globalThis.SkywireHVBridge.install({ ports: [3435, hvPort] }).then(function (b) {
						if (!b) console.warn('host bridge: /ws did not open; the desk has no visor to reach');
					});
				}
				// The desk's REAL visor is the root binary running in a terminal —
				// a separate wasm instance the page cannot call. The desk host's
				// own skywireVisor core is deliberately never booted here, so the
				// nested browser reaches everything THROUGH the running visor: its
				// hypervisor makes each request via the resolving proxy on the
				// virtual loopback (dmsgweb, vnet:4445, chained to skynetweb and the
				// proxy client) — the same chain a native browser is pointed at.
				var RESOLVER_PORT = 4445;
				// The tab's hypervisor; its /api/browse/clearnet makes a whole request,
				// TLS included, through the proxy it is handed.
				var HV_PORT = 8001;
				// b64of encodes a request body for the JSON API: Go unmarshals a
				// []byte field from base64. Chunked, because fromCharCode.apply on a
				// whole upload overflows the argument limit.
				function b64of(u8) {
					var s = '', C = 0x8000;
					for (var i = 0; i < u8.length; i += C) { s += String.fromCharCode.apply(null, u8.subarray(i, i + C)); }
					return btoa(s);
				}
				// withBrowserHeaders fills in what this browser would send and a
				// page script never sees (User-Agent, Accept, Accept-Language). The
				// visor's own Go client would otherwise send Go-http-client, which
				// sites like Wikipedia refuse with a 403. A page's own value wins.
				function withBrowserHeaders(h) {
					var out = {}, have = {};
					for (var k in (h || {})) { out[k] = h[k]; have[k.toLowerCase()] = true; }
					var nav = globalThis.navigator || {};
					if (!have['user-agent'] && nav.userAgent) out['User-Agent'] = nav.userAgent;
					if (!have.accept) out.Accept = 'text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8';
					if (!have['accept-language']) {
						var langs = (nav.languages && nav.languages.length) ? nav.languages : [nav.language || 'en-US'];
						out['Accept-Language'] = langs.map(function (l, i) { return i ? l + ';q=' + Math.max(0.1, 1 - i * 0.1).toFixed(1) : l; }).join(',');
					}
					return out;
				}
				// tabBrowseStream asks THIS tab's hypervisor to make the request
				// through the proxy on vnet:egressPort — the page cannot do TLS itself,
				// so every request goes through the visor, which verifies against its
				// own roots — and reads the answer as a stream
				// (pkg/visor/api_browse_stream.go): the hypervisor replies with
				// the upstream's own status and headers, then the body as it arrives,
				// read here into a ReadableStream. No size cap, and a large body is
				// never held whole — /api/browse/clearnet's JSON reply was both capped
				// at 16 MiB and base64'd into memory.
				function tabBrowseStream(url, method, reqBody, reqHeaders, egressPort) {
					var payload = { method: method || 'GET', url: url, proxy: 'vnet:' + egressPort };
					if (reqBody && reqBody.length) { payload.body = b64of(reqBody); }
					payload.header = withBrowserHeaders(reqHeaders);
					var v = globalThis.vnet;
					var id = v.dial(HV_PORT, 'browse-stream');
					if (id < 0) return Promise.resolve(proxyError('could not reach this tab\'s hypervisor'));
					var te = new TextEncoder(), jb = te.encode(JSON.stringify(payload));
					v.send(id, 'a', te.encode('POST /api/browse-stream/ HTTP/1.1\r\nHost: vnet\r\nContent-Type: application/json\r\nContent-Length: ' + jb.length + '\r\n\r\n'));
					v.send(id, 'a', jb);
					function closeConn() { try { v.close(id, 'a'); } catch (e) { /* gone */ } }
					// next calls back with the bytes received so far (or null at EOF).
					function next(cb) {
						(function step() {
							var got = [], b, n = 0;
							while ((b = v.recv(id, 'a'))) { got.push(b); n += b.length; }
							if (n) { var all = new Uint8Array(n), o = 0; got.forEach(function (x) { all.set(x, o); o += x.length; }); return cb(all); }
							if (v.eof(id, 'a')) return cb(null);
							v.onReadable(id, 'a', step);
						})();
					}
					return new Promise(function (resolve) {
						var buf = new Uint8Array(0);
						(function readHead() {
							next(function (b) {
								if (!b) { closeConn(); return resolve(proxyError('skywire browse: the hypervisor closed the stream')); }
								var n = new Uint8Array(buf.length + b.length); n.set(buf); n.set(b, buf.length); buf = n;
								var end = -1;
								for (var i = 3; i < buf.length; i++) { if (buf[i - 3] === 13 && buf[i - 2] === 10 && buf[i - 1] === 13 && buf[i] === 10) { end = i + 1; break; } }
								if (end < 0) return readHead();
								var lines = new TextDecoder().decode(buf.subarray(0, end - 4)).split('\r\n');
								var status = parseInt((lines[0].split(' ')[1]) || '502', 10) || 502;
								var h = new Headers(), toEOF = false, length = -1;
								lines.slice(1).forEach(function (l) {
									var c = l.indexOf(':'); if (c < 0) return;
									var k = l.slice(0, c).trim(), val = l.slice(c + 1).trim(), lk = k.toLowerCase();
									if (lk === 'connection') { toEOF = /close/i.test(val); return; }
									if (lk === 'content-length') { length = parseInt(val, 10); }
									// A Response drops Set-Cookie; the visor sends them again as
									// X-Realorigin-Set-Cookie, which the frame mirrors.
									if (lk === 'set-cookie') { return; }
									try { h.append(k, val); } catch (e) { /* forbidden name */ }
								});
								var first = buf.subarray(end), left = toEOF ? -1 : Math.max(length, 0) - first.length;
								var body = new ReadableStream({
									start: function (c) {
										if (first.length) c.enqueue(first);
										if (!toEOF && left <= 0) { c.close(); closeConn(); }
									},
									pull: function (c) {
										return new Promise(function (res) {
											next(function (b) {
												if (!b) { c.close(); closeConn(); return res(); }
												c.enqueue(b);
												if (!toEOF) { left -= b.length; if (left <= 0) { c.close(); closeConn(); } }
												res();
											});
										});
									},
									cancel: closeConn,
								});
								if (!toEOF && status >= 300) {
									// The hypervisor's own error, before any upstream answered.
									return new Response(body).text().then(function (t) { resolve(proxyError('<b>Not fetched. The visor answered this, not the site.</b><br>' + t.replace(/</g, '&lt;'))); });
								}
								var empty = status === 204 || status === 205 || status === 304;
								if (empty) { try { body.cancel(); } catch (e) { /* done */ } }
								resolve(new Response(empty ? null : body, { status: status < 200 || status > 599 ? 502 : status, headers: h }));
							});
						})();
					});
				}
				function resolverHost(pkHost) {
					var h = String(pkHost || '');
					// bare 66-hex PK → PK.dmsg (the resolver matches by suffix)
					if (/^[0-9a-f]{66}$/i.test(h)) return h + '.dmsg';
					return h;
				}
				// The desk's browser transport: mesh fetches go through the RUNNING
				// visor's resolver on the virtual loopback (the terminal instance —
				// this page's own core never boots), falling back to the in-page
				// core's providers for a page that booted it. Installed BEFORE any
				// browser window opens so the loader's page-core default never
				// takes hold (gobrowser-loader only fills __netscrapeFetch when
				// nothing did).
				// The visor's OWN loopback — where its apps listen (hypervisor,
				// resolver, proxy, status pages). In this tab that is the page's
				// vnet port table, so `vnet:<port>` (canonical) and `<port>.vnet`
				// name it; 127.0.0.1 / localhost keep resolving here too, as the
				// retired JS engine had them. Returns 0 for anything else.
				function vnetPort(u) {
					var h = String(u.hostname || '').toLowerCase();
					var m = /^(\d+)\.vnet$/.exec(h);
					if (m) return parseInt(m[1], 10) || 0;
					if (h === 'vnet' || h === 'localhost' || h === '127.0.0.1' || h === '::1' || h === '[::1]') {
						return u.port ? (parseInt(u.port, 10) || 0) : 80;
					}
					return 0;
				}
					// The browser's proxy setting (netscrape's ⚙ field) is one
					// [scheme://]host:port — netscrape publishes the address in effect.
					// proxyPort reads it: {addr, port, err} — port is set when the
					// address is this tab's own loopback (vnet:<port>, localhost:<port>),
					// the one proxy a page can speak SOCKS5 to itself; err names an
					// address that parses as nothing.
					function proxyPort(p) {
						var addr = String((p && p.proxy) || '').trim();
						if (!addr) return { addr: '', port: 0 };
						var s = /:\/\//.test(addr) ? addr : 'socks5://' + addr;
						var pu;
						try { pu = new URL(s); } catch (e) { return { addr: addr, port: 0, err: 'proxy: not [scheme://]host:port: ' + addr }; }
						if (!pu.port) return { addr: addr, port: 0, err: 'proxy: port required: ' + addr };
						return { addr: addr, port: vnetPort(pu) };
					}
					function proxyError(msg) {
						return new Response('<body style="font:14px sans-serif;padding:2em;color:#a33">' + msg + '</body>',
							{ status: 502, headers: new Headers({ 'content-type': 'text/html' }) });
					}
				// netscrape's proxy default: this tab's resolving proxy, which a person
				// sees in the ⚙ field and can change, as in a browser's proxy settings.
				if (!bridged) globalThis.__netscrapeDefaultProxy = 'socks5://vnet:' + RESOLVER_PORT;
				// The desk shell's profile: the same resolving proxy for curl, got and
				// anything else that honors ALL_PROXY, as a shell profile beside a
				// native visor would set it; NO_PROXY keeps the tab's own loopback
				// (vnet, <port>.vnet, localhost) out of it. deskhost reads this when
				// it opens a shell.
				if (!bridged) globalThis.__skywireShellEnv = { ALL_PROXY: 'socks5h://127.0.0.1:' + RESOLVER_PORT, NO_PROXY: 'localhost,127.0.0.1,::1,vnet' };
				globalThis.__netscrapeFetch = function (url, init) {
					var u;
					try { u = new URL(url, 'http://x/'); } catch (e) { return fetch(url); }
					var path = (u.pathname || '/') + (u.search || '');
					// init is optional and backward compatible: a caller passing only a
					// URL still gets the GET this transport has always done. A REAL
					// origin needs more — a form submit is a POST with a body, an XHR
					// carries its own Content-Type — so the method, headers and body
					// come from init wherever the underlying call can carry them.
					var rqM = (init && init.method) || 'GET';
					var rqH = (init && init.headers) || {};
					var rqB = (init && init.body) || null;
					function respond(r) {
						var h = new Headers();
						if (r && r.headers) { try { for (var k in r.headers) h.set(k, r.headers[k]); } catch (e) { /* ignore */ } }
						return new Response((r && r.body) || new Uint8Array(0), { status: (r && r.status) || 200, headers: h });
					}
					// Loopback first, and it NEVER falls through: a loopback address
					// that reached the proxy would be dialed by the exit, against the
					// exit's own localhost — wrong, and a surprise. When nothing listens
					// on the vnet port, say so.
					var lp = vnetPort(u);
					if (lp) {
						if (globalThis.vnet && globalThis.vnet.listening(lp)) {
							return Promise.resolve(globalThis.vnet.httpFetch(lp, rqM, path, rqB, rqH)).then(respond);
						}
						return Promise.resolve(new Response(
							'<body style="font:14px sans-serif;padding:2em;color:#a33">nothing is listening on vnet port ' + lp +
							' — this tab\'s visor has no such app running. (Loopback addresses resolve to this page\'s vnet, never to a remote exit.)</body>',
							{ status: 502, headers: new Headers({ 'content-type': 'text/html' }) }));
					}
					// Everything else goes through the proxy in netscrape's ⚙ field,
					// exactly as a browser beside a native visor goes through the proxy
					// it is set to. Its default, named below, is the resolving proxy on
					// this tab's loopback — the 127.0.0.1:4445 of the native setup — and
					// the resolver decides what each name is: .dmsg/.skynet over the
					// mesh, its status hosts in-process, per-domain rules, the rest out
					// through skysocks-client. The tab's hypervisor makes the request,
					// because the page cannot do TLS itself.
					// netscrape publishes its setting once a window has opened; until then
					// the setting is the default it would show.
					var pp = proxyPort(globalThis.__netscrapeProxy || { proxy: globalThis.__netscrapeDefaultProxy });
					if (pp.err) return Promise.resolve(proxyError(pp.err));
					if (!pp.addr) return Promise.resolve(proxyError('no proxy is set: enter one in the ⚙ panel, e.g. vnet:' + RESOLVER_PORT));
					if (!pp.port) return Promise.resolve(proxyError('a browser visor can only use a proxy on its own loopback (vnet:&lt;port&gt;); ' + pp.addr + ' is not one'));
					if (!(globalThis.vnet && globalThis.vnet.listening(pp.port))) return Promise.resolve(proxyError('the proxy ' + pp.addr + ' is not running: nothing is listening on vnet port ' + pp.port));
					if (!globalThis.vnet.listening(HV_PORT)) return Promise.resolve(proxyError('browsing needs this tab\'s hypervisor (vnet:' + HV_PORT + '), which is not running: skywire cli visor hv enable'));
					// A mesh site is fetched as http: this tab's resolver does not
					// intercept TLS, and the real-origin substrate carries https for it.
					var target = url;
					if (/\.(dmsg|skynet|skysocks)$/i.test(u.hostname) || /^[0-9a-f]{66}$/i.test(u.hostname)) {
						target = 'http://' + resolverHost(u.hostname) + (u.port && u.port !== '443' ? ':' + u.port : '') + path;
					}
					return tabBrowseStream(target, rqM, rqB, rqH, pp.port);
				};
				// A browse frame's WebSocket, opened by this tab's hypervisor through
				// the same proxy as its fetches (pkg/visor/api_browse_ws.go) — a
				// page's own WebSocket would go straight out from the reader's
				// address. o = {url, protocols, origin}; port carries the frame's
				// side: {t:'send'|'close'} in, {t:'open'|'message'|'close'|'error'} out.
				globalThis.__netscrapeWebSocket = function (o, port) {
					var closed = false;
					function toFrame(m, tr) { try { port.postMessage(m, tr || []); } catch (e) { /* frame gone */ } }
					function finish(code, reason, clean) {
						if (closed) return;
						closed = true;
						toFrame({ t: 'close', code: code, reason: reason || '', wasClean: !!clean });
						try { port.close(); } catch (e) { /* already */ }
					}
					function fail(msg) { toFrame({ t: 'error', message: msg }); finish(1006, '', false); }
					var pp = proxyPort(globalThis.__netscrapeProxy || { proxy: globalThis.__netscrapeDefaultProxy });
					if (pp.err || !pp.port) return fail(pp.err || 'websocket needs a proxy on this tab\'s loopback');
					var v = globalThis.vnet;
					if (!(v && v.listening(HV_PORT))) return fail('this tab\'s hypervisor is not running');
					var u;
					try { u = new URL(o.url); } catch (e) { return fail('bad websocket url'); }
					var target = u.href;
					if (/\.(dmsg|skynet|skysocks)$/i.test(u.hostname) || /^[0-9a-f]{66}$/i.test(u.hostname)) {
						target = 'ws://' + resolverHost(u.hostname) + (u.port ? ':' + u.port : '') + u.pathname + u.search;
					}
					var id = v.dial(HV_PORT, 'browse-ws');
					if (id < 0) return fail('could not reach this tab\'s hypervisor');
					var q = '/api/browse-ws/?url=' + encodeURIComponent(target) + '&proxy=' + encodeURIComponent('vnet:' + pp.port) +
						'&origin=' + encodeURIComponent(o.origin || '') + '&protocols=' + encodeURIComponent((o.protocols || []).join(','));
					v.send(id, 'a', new TextEncoder().encode('GET ' + q + ' HTTP/1.1\r\nHost: vnet\r\nConnection: Upgrade\r\nUpgrade: skywire-browse-ws\r\n\r\n'));
					var buf = new Uint8Array(0), upgraded = false;
					function append(b) { var n = new Uint8Array(buf.length + b.length); n.set(buf); n.set(b, buf.length); buf = n; }
					function writeFrame(t, payload) {
						var p = payload || new Uint8Array(0);
						var h = new Uint8Array(5);
						h[0] = t; new DataView(h.buffer).setUint32(1, p.length);
						if (!v.send(id, 'a', h) || (p.length && !v.send(id, 'a', p))) finish(1006, '', false);
					}
					function drain() {
						if (!upgraded) {
							var s = new TextDecoder().decode(buf), end = s.indexOf('\r\n\r\n');
							if (end < 0) return;
							var head = s.slice(0, end);
							if (!/^HTTP\/1\.1 101/.test(head)) {
								return fail('websocket relay: ' + (s.slice(end + 4) || head.split('\r\n')[0]).trim().slice(0, 200));
							}
							upgraded = true;
							buf = buf.slice(new TextEncoder().encode(s.slice(0, end + 4)).length);
						}
						while (buf.length >= 5) {
							var n = new DataView(buf.buffer, buf.byteOffset).getUint32(1);
							if (buf.length < 5 + n) return;
							var t = buf[0], p = buf.slice(5, 5 + n);
							buf = buf.slice(5 + n);
							if (t === 9) toFrame({ t: 'open', protocol: new TextDecoder().decode(p) });
							else if (t === 1) toFrame({ t: 'message', data: new TextDecoder().decode(p) });
							else if (t === 2) toFrame({ t: 'message', data: p.buffer }, [p.buffer]);
							else if (t === 8) { var c = p.length >= 2 ? new DataView(p.buffer).getUint16(0) : 1005; finish(c, '', c === 1000); }
							else if (t === 10) fail(new TextDecoder().decode(p));
						}
					}
					(function pump() {
						if (closed) return;
						var b;
						while ((b = v.recv(id, 'a'))) append(b);
						drain();
						if (v.eof(id, 'a')) { finish(1006, '', false); try { v.close(id, 'a'); } catch (e) { /* gone */ } return; }
						v.onReadable(id, 'a', pump);
					})();
					port.onmessage = function (ev) {
						var m = ev.data || {};
						if (m.t === 'send') {
							if (typeof m.data === 'string') writeFrame(1, new TextEncoder().encode(m.data));
							else writeFrame(2, new Uint8Array(m.data));
						} else if (m.t === 'close') {
							writeFrame(8, new Uint8Array(0));
							try { v.close(id, 'a'); } catch (e) { /* gone */ }
							finish(m.code || 1000, m.reason, true);
						}
					};
				};
				// The desk chrome comes from the library (0magnet/desk), mounted by
				// the desk host module itself (installDesk); its façade carries the
				// openConsole/openWindow contract this boot drives. The dashboard ☰
				// entry reads __DESK_DASHBOARD_URL__ (set above) — the running
				// visor's hypervisor UI over the vnet service worker.
				// Over the host bridge the tab runs no visor of its own, so the
				// browser's requests go to the host visor: everything but this
				// page's own origin and loopback streams through
				// /api/browse-stream (pkg/visor/api_browse_stream.go), and a frame's
				// WebSockets through /api/browse-ws — the same visor endpoints the
				// wasm desk reaches over vnet. The proxy is netscrape's ⚙ field: a
				// loopback address there is the host's own; empty is the host
				// visor's resolving proxy, which also reaches every mesh name.
				// Same-origin pages never get here: the DirectLoader renders them.
				if (bridged) {
					var isMeshHost = function (h) { return /\.(dmsg|skynet|skysocks)$/i.test(h) || /^[0-9a-f]{66}$/i.test(h); };
					var hostProxy = function (meshName) {
						if (meshName) return { proxy: '' };
						var pp = proxyPort(globalThis.__netscrapeProxy);
						if (pp.err) return { err: pp.err };
						return { proxy: pp.port ? '127.0.0.1:' + pp.port : (pp.addr || '') };
					};
					globalThis.__netscrapeFetch = function (url, init) {
						// Same init contract as the wasm desk's transport above: a caller
						// passing only a URL still gets a GET.
						var rqM = (init && init.method) || 'GET';
						var rqH = (init && init.headers) || {};
						var rqB = (init && init.body) || null;
						var u;
						try { u = new URL(url, location.href); } catch (e) { return fetch(url); }
						// This page's own assets, and the tab's own loopback (vnet:<port>),
						// are fetched here: the host would reach for a loopback of its own.
						if (u.origin === location.origin) return fetch(url);
						var lp = vnetPort(u);
						if (lp) {
							if (globalThis.vnet && globalThis.vnet.listening(lp)) {
								return Promise.resolve(globalThis.vnet.httpFetch(lp, rqM, (u.pathname || '/') + (u.search || ''), rqB, rqH)).then(function (r) {
									var h = new Headers();
									if (r && r.headers) { try { for (var k in r.headers) h.set(k, r.headers[k]); } catch (e) { /* ignore */ } }
									return new Response((r && r.body) || new Uint8Array(0), { status: (r && r.status) || 200, headers: h });
								});
							}
							return Promise.resolve(proxyError('nothing is listening on vnet port ' + lp));
						}
						var mesh = isMeshHost(u.hostname);
						var hp = hostProxy(mesh);
						if (hp.err) return Promise.resolve(proxyError(hp.err));
						var target = mesh ? 'http://' + resolverHost(u.hostname) + (u.port && u.port !== '443' ? ':' + u.port : '') + (u.pathname || '/') + (u.search || '') : u.href;
						var req = { method: rqM, url: target, proxy: hp.proxy };
						if (rqB && rqB.length) { req.body = b64of(rqB); }
						req.header = withBrowserHeaders(rqH);
						return fetch('/api/browse-stream/', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(req) })
							.then(function (res) {
								// A stream carries X-Browse-Final-Url; anything else is the
								// host visor's own error, before any upstream answered.
								if (res.headers.has('x-browse-final-url')) return res;
								return res.text().then(function (t) { return proxyError('<b>Not fetched. The visor answered this, not the site.</b><br>' + t.replace(/</g, '&lt;')); });
							});
					};
					globalThis.__netscrapeWebSocket = function (o, port) {
						var closed = false, opened = false;
						function toFrame(m, tr) { try { port.postMessage(m, tr || []); } catch (e) { /* frame gone */ } }
						function finish(code, reason, clean) {
							if (closed) return;
							closed = true;
							toFrame({ t: 'close', code: code, reason: reason || '', wasClean: !!clean });
							try { port.close(); } catch (e) { /* already */ }
						}
						var u;
						try { u = new URL(o.url); } catch (e) { toFrame({ t: 'error', message: 'bad websocket url' }); return finish(1006, '', false); }
						var mesh = isMeshHost(u.hostname);
						var hp = hostProxy(mesh);
						if (hp.err) { toFrame({ t: 'error', message: hp.err }); return finish(1006, '', false); }
						var target = mesh ? 'ws://' + resolverHost(u.hostname) + (u.port ? ':' + u.port : '') + u.pathname + u.search : u.href;
						var q = '/api/browse-ws/?url=' + encodeURIComponent(target) + '&proxy=' + encodeURIComponent(hp.proxy) +
							'&origin=' + encodeURIComponent(o.origin || '') + '&protocols=' + encodeURIComponent((o.protocols || []).join(','));
						var ws;
						try { ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + q); } catch (e) { toFrame({ t: 'error', message: String(e) }); return finish(1006, '', false); }
						ws.binaryType = 'arraybuffer';
						ws.onmessage = function (e) {
							// The relay's first message names the negotiated subprotocol.
							if (!opened) {
								var c = {};
								try { c = JSON.parse(e.data); } catch (x) { /* not the control frame */ }
								opened = true;
								return toFrame({ t: 'open', protocol: c.protocol || '' });
							}
							if (typeof e.data === 'string') toFrame({ t: 'message', data: e.data });
							else toFrame({ t: 'message', data: e.data }, [e.data]);
						};
						ws.onerror = function () { toFrame({ t: 'error', message: 'websocket relay failed' }); };
						ws.onclose = function (e) { finish(opened ? (e.code || 1006) : 1006, e.reason, opened && e.wasClean); };
						port.onmessage = function (ev) {
							var m = ev.data || {};
							if (m.t === 'send') {
								if (ws.readyState === 1) ws.send(m.data);
							} else if (m.t === 'close') {
								try { ws.close(); } catch (e) { /* gone */ }
								finish(m.code || 1000, m.reason, true);
							}
						};
					};
				}
				var panel = globalThis.__skywireDesk;
				// Session: remember across reloads whether a visor was RUNNING when
				// the page went away — a visor the operator stopped stays stopped.
				var session = loadSession();
				if (opts.autostartVisor) {
					addEventListener('pagehide', saveSession);
					addEventListener('visibilitychange', function () {
						if (document.visibilityState === 'hidden') saveSession();
					});
				}

				var startVisor = !!opts.autostartVisor && !(session && session.visorRunning === false);
				var startedVisor = false;
				if (opts.autostartVisor) {
					// The visor terminal opens either way — running autoconfig
					// (which ends by starting the visor in the foreground), or idle
					// at the prompt when the operator had stopped it.
					//
					// --ishv: the desk's browser is served by this visor's own
					// hypervisor (vnet:8001), so the desk needs it on. Saying so
					// records ISHYPERVISOR=true in /etc/skywire.conf, which every
					// regen reads. Without it the choice lived only in the derived
					// skywire.json: autoconfig re-enables a hypervisor only when
					// that file already has it on, so one boot that wrote it off
					// left it off on every reload after.
					var autoconfigCmd = 'skywire autoconfig --ishv';
					if (opts.attach && opts.attach.pk && attachable) {
						// Attached to the hypervisor that served this page: the visor's one
						// transport is a WebSocket back to this origin — an address the page
						// already has, so no address-resolver lookup — and it does not go
						// looking for public peers; everything else rides that socket.
						var tpURL = (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + (opts.attach.path || '/tp/ws');
						// The same endpoint for the liveness probe: whether the host still
						// answers is how a stop gets attributed (see stopVerdict).
						attachOrigin = new URL(opts.attach.path || '/tp/ws', location.href).href;
						autoconfigCmd += ' --disable-public-autoconn --ws-peer ' + opts.attach.pk + '@' + tpURL;
					} else if (opts.attach && opts.attach.pk) {
						// ROAMING. The page was served by a hypervisor — it carries an
						// attach PK — but that hypervisor is not answering now. Pinning
						// the visor to a WebSocket back to an origin with nothing behind
						// it would leave it with one dead transport and no way to find a
						// peer, which is what a PWA installed from the hypervisor did as
						// soon as it left the LAN.
						//
						// So drop the attach flags and let the visor come up the way a
						// standalone one does: public autoconnect finds peers, and relay
						// nomination reaches dmsg through them. Same identity, same
						// storage, different peers.
						//
						// The mode is chosen per load rather than stored, because the
						// config is regenerated on every load anyway — coming home puts
						// the host back in reach and the next load attaches again with
						// nothing to undo. What this DOES change while roaming is that
						// the visor publishes a dmsg client entry, so its key becomes
						// dialable; attached it stays unpublished. Its transports are in
						// the transport discovery either way.
						console.info('skywire desk: hypervisor ' + opts.attach.pk.slice(0, 8) +
							'… not answering — starting the visor in roaming mode');
					}
					if (!attachOrigin) {
						// Not attached: clear what an attached boot wrote. autoconfig
						// records every flag it is given in /etc/skywire.conf, and
						// config gen reads WSPEERS and DISABLEPUBLICAUTOCONN back from
						// there — so without this, one attached load pinned every later
						// roaming load to a WebSocket peer nobody answers, with public
						// autoconnect off.
						autoconfigCmd += ' --disable-public-autoconn=false --ws-peer=';
					}
					// ?loglvl=debug on the page URL boots the visor at that log level: the
					// config is regenerated on every load, so this is the one place a
					// level for the tab's visor can be set. Letters only, so the URL
					// cannot inject anything else into the command.
					var loglvl = new URLSearchParams(location.search).get('loglvl');
					if (loglvl && /^[a-z]+$/.test(loglvl)) {
						autoconfigCmd += ' --loglvl ' + loglvl;
					}
					panel.openConsole({ title: 'visor', initCmd: startVisor ? autoconfigCmd : '' });
					if (watchVisor && startVisor) {
						screen.line('visor: started in the visor terminal: ' + autoconfigCmd);
						bootLogVisor(screen, hvPort);
					}
					// Liveness watchdog. The session flag is only ever read to
					// SUPPRESS an autostart, so nothing noticed a visor that was
					// gone while the page stayed open: the desk kept pointing its
					// dashboard at vnet:8001 with nothing listening, indefinitely,
					// while localStorage still said visorRunning:true (observed
					// live). Poll the RPC port rather than trust that flag.
					//
					// Restarts are gated on this load having asked for one; the
					// up-transition tracking below runs either way, since saveSession
					// needs it to tell an operator stop from a visor that never came up.
					// A clean exit is the operator stopping it and is left alone;
					// a crash, or a worker that went away with its registry, is
					// not. Attempts are bounded and spaced because each one opens
					// a terminal tab — a visor that cannot start must not paper
					// the desk with them.
					{
						var WATCH_MS = 2000;
						var GRACE_TICKS = 45; // ~90s: a cold boot waits on the visor tree + dmsg
						var DOWN_TICKS = 3;   // ~6s down before it counts as gone, not a blip
						var MAX_RESTARTS = 3;
						var ticks = 0, downFor = 0, restarts = 0, cooldown = 0, wasDown = false;
						function restartInPlace() {
							try {
								console.warn('skywire desk: visor not listening on 3435 — restarting (' +
									restarts + '/' + MAX_RESTARTS + ')');
								panel.openConsole({ title: 'visor', initCmd: autoconfigCmd });
							} catch (e) { console.warn('skywire desk: visor restart failed:', e); }
						}
						setInterval(function () {
							var up = !!(globalThis.vnet && globalThis.vnet.listening(3435));
							ticks++;
							if (up) { visorSawUp = true; downFor = 0; wasDown = false; return; }

							// Attribute the stop the moment it happens, while the host's
							// reachability still says which kind it was. Once per
							// transition — wasDown latches so a visor that stays down
							// does not re-probe every tick.
							if (!wasDown && visorSawUp) {
								wasDown = true;
								hostAnswers().then(function (ok) {
									stopVerdict = ok ? 'operator' : 'environment';
								});
							}
							// Tracking runs whenever an autostart was possible — saveSession
							// needs the up-transition either way. Only the RESTART is gated on
							// this load having actually asked for one.
							if (!startVisor) { return; }
							if (cooldown > 0) { cooldown--; return; }
							// Never came up yet and still inside the boot grace.
							if (!visorSawUp && ticks < GRACE_TICKS) { return; }
							if (++downFor < DOWN_TICKS) { return; }
							downFor = 0;
							if (visorStoppedByOperator()) { return; }
							if (visorStillRunning()) { return; }
							if (restarts >= MAX_RESTARTS) { return; }
							restarts++;
							cooldown = 15; // ~30s to let the restart come up before judging it
							// A restart runs in the worker this page already has, on the
							// module it booted with. If the server has moved on, that
							// re-runs superseded code — and the exec worker is created
							// once per page load, so a reload is the ONLY way to reach
							// the new module. Offer that instead, with the countdown the
							// operator can decline; declining falls back to restarting
							// what we have, which is better than leaving it down.
							servedVersionDiffers().then(function (differs) {
								if (differs) {
									notifyReload('Visor stopped — a newer build is available',
										'Reloading starts it on the new version. Staying restarts the current one.',
										10, restartInPlace);
									return;
								}
								restartInPlace();
							});
						}, WATCH_MS);
					}
					startedVisor = startVisor;
				}
				// With the visor to follow, the log stays until its hypervisor UI
				// listens; otherwise the desk is all there is to wait for.
				screen.ready(watchVisor && startVisor);
				if (opts.helpTerminal !== false) {
					// bg: a background TAB of the terminal window — the visor's log
					// stays front, and this tab's session (and its `skywire --help`)
					// only starts when first clicked.
					panel.openConsole({ title: 'skywire', initCmd: 'skywire --help', bg: !!startedVisor });
				}
				// The docs server, in a terminal tab of its own — BEHIND the help
				// tab, so the reader still lands on `skywire --help`.
				//
				// It used to run through a bare skywireExec, which bound the port
				// but put the process nowhere a reader could see: on the docs site
				// the server was invisible, and the only way to tell it was alive
				// was that a tab eventually appeared. A websh tab is the same
				// process with its output somewhere — it can be read, Ctrl-C'd and
				// started again, which is what a terminal on a desk is for.
				//
				// initCmd runs on open, not on first click, so the port still binds
				// immediately and the docs browser tab below opens on schedule.
				if (docsPort && typeof panel.openConsole === 'function') {
					try {
						panel.openConsole({
							title: 'docs',
							initCmd: 'skywire doc serve --addr 127.0.0.1:' + docsPort,
							bg: true,
						});
					} catch (e) { console.warn('doc serve:', e); }
				}
				if (opts.terminalURL && typeof panel.launch === 'function') {
					// The host's pty as the terminal window — opened before the
					// dashboard, so the dashboard keeps focus.
					try { panel.launch('terminal'); } catch (e) { console.warn('terminal:', e); }
				}
				if (opts.hvWindow) {
					// The hypervisor UI comes up on the virtual loopback a while
					// after boot (its module waits on the visor tree + dmsg).
					// Open the window once something actually listens — armed even
					// when the session suppressed the autostart, so a visor the
					// operator starts BY HAND still gets its UI window. Autostarted
					// visors get a bounded wait; the manual case waits as long as
					// the page lives.
					// A same-origin dashboard (a hypervisor serving this desk) is ready the
					// moment the desk is: it is this origin's own page and needs no visor on
					// the virtual loopback to render. Only the in-tab visor's UI has to wait
					// for its port to listen.
					(function waitHV(n) {
						if (opts.dashboardURL || (globalThis.vnet && globalThis.vnet.listening(hvPort))) {
							// Hold the open until the service-worker question is
							// settled either way — opening a beat earlier would
							// route this first load through the transcoder.
							swReady.then(function () {
								try {
									// ONE browser window, everything in TABS: the
									// hypervisor UI first, then the deployment landing
									// page and the proxy status page behind it. The
									// dashboard tab renders NATIVELY — desk_js.go gives
									// netscrape a DirectLoader that claims same-origin
									// /vnet/ URLs, so the dashboard loads as an
									// ordinary document instead of being transcoded
									// into a sandbox that would strip its same-origin.
									// Share the window if the docs got here first — doc serve
									// binds in seconds and the hypervisor takes a while, so
									// that is the ordinary order, and opening a second window
									// unconditionally is how this produced two (measured).
									var win = deskWin;
									if (win && win.openTab) {
										try { var du = new URL(dashURL); win.openTab(du.host, du.pathname + du.search + du.hash, du.protocol.replace(':', ''), false); } catch (e2) {}
									} else {
										win = panel.openWindow(true, globalThis.__DESK_DASHBOARD_URL__);
										deskWin = win;
									}
									if (win && win.openTab) {
										// home.dmsg always: BrowseFetch answers it in-process as
										// the resolver's synthetic alias directory, before any
										// resolve or dial, so it renders with no proxy, no route
										// and no transport.
										try { win.openTab('home.dmsg', '/', 'http', true); } catch (e2) {}
										deepWin = win;
										if (pendingDL) { var dl0 = pendingDL; pendingDL = null; openDeepLink(dl0); }
										// status.skysocks only when something serves it. It is a
										// real page from a running skysocks-client, not a
										// synthetic one — and this desk does not start a proxy.
										// Opened unconditionally it produced a tab that could
										// never load, with the failure swallowed by the catch
										// below, which reads as a broken desk rather than as an
										// app that was never started.
										if (proxyIsServing()) {
											try { win.openTab('status.skysocks', '/', 'http', true); } catch (e2) {}
											try { globalThis.__netscrapeStartLinks.push({ label: 'status.skysocks', url: 'http://status.skysocks/' }); } catch (e2) {}
										}
										// Behind both: the pairing procedure, but only when the host says
										// this tab is not approved yet. See openPairingDocsIfUnpaired.
										openPairingDocsIfUnpaired(panel, win, docsPort);
									}
									openDeskTourOnce(panel, opts.deskTour !== false);
									// One-shot subresources (the Material icon font above
									// all) are a load-lottery on first paint: the tab opens
									// the moment the port listens, dozens of asset fetches
									// land on the still-busy visor, and whichever ones time
									// out are never retried — APIs re-poll, fonts don't, so
									// the dashboard renders icon NAMES as text. Self-heal
									// once: if the icon font hasn't arrived after the page
									// has had time to settle, reload the frame — by then the
									// visor is warm and the same fetches complete (verified
									// live: a manual frame reload cured it every time).
									setTimeout(function () {
										try {
											// *= not ^=: DirectLoader hands netscrape an ABSOLUTE
										// src ("<origin>/vnet/<port>/…"), so anchoring to a
										// leading "/vnet/" matched nothing and this repair
										// never ran.
										var fr = document.querySelector('iframe[src*="/vnet/' + hvPort + '/"]');
											if (!fr || !fr.contentWindow || !fr.contentWindow.document.fonts) return;
											if (!fr.contentWindow.document.fonts.check('24px "Material Icons"')) {
												// The reload keeps ?embed=1: it is the only framed
												// marker the server sees through bottle's vnet
												// service worker, and without it the root serves
												// the desk inside the desk.
												var w2 = fr.contentWindow;
												var u2 = new URL(w2.location.href);
												u2.searchParams.set('embed', '1');
												w2.location.replace(u2.href);
											}
										} catch (e3) { /* cross-origin or torn-down frame — leave it */ }
									}, 25000);
								} catch (e) { console.error('hv window:', e); }
							});
							return;
						}
						if (startVisor && n > 360) { openDeskTourOnce(panel, opts.deskTour !== false); return; } // ~3min — the autostarted visor never served a UI
						setTimeout(function () { waitHV(n + 1); }, 500);
					})(0);
				}
				if (!opts.hvWindow) {
					// No dashboard window to wait for, so the tour follows the boot windows.
					setTimeout(function () { openDeskTourOnce(panel, opts.deskTour !== false); }, 3000);
				}
				// The docs tab, on its own schedule. `skywire doc serve` needs no
				// visor and no dmsg — it renders the live cobra tree and the
				// embedded prose — so it binds in seconds, usually well before any
				// hypervisor UI. Gating it on hvPort would mean no docs tab at all
				// wherever no visor is started, which is exactly the docs-site case
				// this exists for. Shares the browser window when one exists and
				// opens its own otherwise; whichever surface is ready first makes it.
				if (docsPort) {
					(function waitDocs(n) {
						if (globalThis.vnet && globalThis.vnet.listening(docsPort)) {
							swReady.then(function () {
								try {
									// vnet:<port> — the canonical spelling, and what the
									// address bar shows. desk_js.go's DirectLoader claims it
									// and hands netscrape the service-worker URL that serves
									// it, so the tab renders natively without the plumbing
									// leaking into the UI.
									var docsURL = 'http://vnet:' + docsPort + '/';
									if (deskWin && deskWin.openTab) {
										// bg: the hypervisor window is already front when we
										// are sharing it.
										deskWin.openTab('vnet:' + docsPort, '/', 'http', true);
										return;
									}
									deskWin = panel.openWindow(true, docsURL);
								} catch (e) { console.warn('docs window:', e); }
							});
							return;
						}
						if (n > 120) return; // ~60s — doc serve never bound its port
						setTimeout(function () { waitDocs(n + 1); }, 500);
					})(0);
				}

				// execWorker is null on the in-page fallback — a caller (and a
				// CDP probe) can tell which thread the visor is on from it.
				return { panel: panel, startedVisor: startedVisor, execWorker: execWorker };
			});
		}

		// Which visor this desk is a shell over is decided by a CAPABILITY, not
		// by configuration: hostBridge probes for a /ws on this origin and, if
		// one answers, claims the visor's vnet ports for the host visor. Either
		// way the SAME desk boots — one desk, one code path; the bridge only
		// decides where the panels' traffic goes and whether a visor of the
		// tab's own is offered at all.
		var probeStep = globalThis.SkywireHVWS ? screen.step('host: probing ' + location.host + ' for a hypervisor', 'host') : null;
		if (!probeStep) screen.skip('host');
		return Promise.all([hostBridge(), hostAttachable()]).then(function (r) {
			if (probeStep) {
				probeStep.ok('host: ' + (r[0] ? 'a hypervisor answers /ws, the desk is a shell over it' : 'no hypervisor answers /ws, the tab runs its own visor') +
					(opts.attach && opts.attach.pk ? (r[1] ? ', its transport endpoint answers' : ', its transport endpoint does not answer, roaming') : ''));
			}
			return bootWasm(r[0], r[1]);
		});
	}
})();
