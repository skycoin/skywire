// pkg/visor/ui2/static/ui2.js c3-vis-core
// Glue for the htmx pages: a fresh CSRF token per write, confirms, toasts,
// copy-to-clipboard, readable errors, the theme and the language.

// ui2EmbedHref keeps ?embed=1 on a same-origin URL while the page is framed
// chrome-less. The hypervisor serves its desk at a framed root that lacks it
// (framedWithoutEmbed in pkg/wasmhv/browseui/desk-boot.js).
function ui2EmbedHref(href) {
	if (!document.documentElement.hasAttribute('data-embed')) return href;
	try {
		var u = new URL(href, document.baseURI);
		if (u.origin !== location.origin || u.searchParams.get('embed') === '1') return href;
		u.searchParams.set('embed', '1');
		return u.href;
	} catch (_) { return href; }
}
(function () {
	'use strict';
	function embedded() { return document.documentElement.hasAttribute('data-embed'); }
	document.addEventListener('click', function (e) {
		var a = embedded() && e.target.closest && e.target.closest('a[href]');
		if (!a || (a.target && a.target !== '_self') || a.hasAttribute('download') || a.getAttribute('href').charAt(0) === '#') return;
		a.href = ui2EmbedHref(a.href);
	}, true);
	document.addEventListener('submit', function (e) {
		var f = e.target;
		if (embedded() && f.getAttribute && f.getAttribute('action')) f.action = ui2EmbedHref(f.action);
	}, true);
	document.addEventListener('htmx:beforeHistoryUpdate', function (e) {
		if (embedded() && e.detail.history && e.detail.history.path) e.detail.history.path = ui2EmbedHref(e.detail.history.path);
	});
})();

(function () {
	'use strict';
	var token = '';
	var toastTimer = 0;

	function toast(msg, isErr) {
		var t = document.getElementById('toast');
		if (!t) return;
		t.textContent = msg;
		t.className = 'show' + (isErr ? ' err' : '');
		arm();
	}
	// failed is msg after the page language's error lead-in (ui2.Failed).
	function failed(msg) {
		var f = document.body.getAttribute('data-failed');
		return f ? f.replace('{{ error }}', msg) : msg;
	}
	function arm() {
		clearTimeout(toastTimer);
		toastTimer = setTimeout(function () {
			var t = document.getElementById('toast');
			if (t) t.className = '';
		}, document.getElementById('toast').classList.contains('err') ? 10000 : 3000);
	}
	function store(k, v) {
		try { if (v === null) localStorage.removeItem(k); else localStorage.setItem(k, v); } catch (_) { /* private mode */ }
	}
	function load(k) {
		try { return localStorage.getItem(k); } catch (_) { return null; }
	}

	// The hypervisor checks X-CSRF-Token on every write and a token lives 30s,
	// so fetch one right before the request (pkg/visor/csrf.go).
	document.addEventListener('htmx:confirm', function (e) {
		if (e.detail.verb === 'get') return;
		e.preventDefault();
		if (e.detail.question && !window.confirm(e.detail.question)) return;
		fetch('api/csrf', { credentials: 'same-origin' })
			.then(function (r) { return r.json(); })
			.then(function (j) { token = j.csrf_token || ''; e.detail.issueRequest(true); })
			.catch(function (err) { toast(failed('csrf: ' + err), true); });
	});
	document.addEventListener('htmx:configRequest', function (e) {
		if (e.detail.verb !== 'get' && token) e.detail.headers['X-CSRF-Token'] = token;
	});

	// The upload of the Files tab shows how far it is, with a button to stop it.
	function filesSendingEnd(e) {
		var sending = e.target.matches && e.target.matches('[data-files-upload]') && e.target.querySelector('[data-files-sending]');
		if (!sending) return;
		sending.hidden = true;
		sending.filesSeen = null;
		e.target.reset();
	}
	document.addEventListener('htmx:sendAbort', filesSendingEnd);
	document.addEventListener('click', function (e) {
		var stop = e.target.closest('[data-files-cancel]');
		if (stop) htmx.trigger(stop.closest('form'), 'htmx:abort');
	});
	// The server lists a download as soon as it is asked for it.
	document.addEventListener('click', function (e) {
		if (e.target.closest('a[download]') && document.getElementById('files-downloads')) setTimeout(function () { htmx.trigger(document.body, 'filesDownload'); }, 700);
	});
	// filesSpeed is the rate over the last seconds, so that a stall shows.
	function filesSpeed(sending, loaded) {
		var now = Date.now(), seen = sending.filesSeen;
		if (!seen || loaded < seen[seen.length - 1].loaded) seen = sending.filesSeen = [];
		seen.push({at: now, loaded: loaded});
		while (seen.length > 2 && now - seen[1].at > 3000) seen.shift();
		var ms = now - seen[0].at;
		return ms < 500 ? '' : ', ' + ((loaded - seen[0].loaded) / ms / 1000).toFixed(1) + ' MB/s';
	}
	document.addEventListener('htmx:xhr:progress', function (e) {
		var bar = e.target.matches && e.target.matches('[data-files-upload]') && e.target.querySelector('progress');
		if (!bar || !e.detail.lengthComputable) return;
		bar.parentElement.hidden = false;
		bar.max = e.detail.total;
		bar.value = e.detail.loaded;
		bar.parentElement.querySelector('[data-files-speed]').textContent = (e.detail.loaded / 1e6).toFixed(1) + ' / ' + (e.detail.total / 1e6).toFixed(1) + ' MB' + filesSpeed(bar.parentElement, e.detail.loaded);
	});

	// The folders saved in the Files tab stay in this browser, one list per visor.
	function filesSavedKey(box) { return (document.body.getAttribute('data-hvpk') || '') + 'filesPlaces:' + box.getAttribute('data-files-saved'); }
	function filesSaved(box) {
		var list;
		try { list = JSON.parse(load(filesSavedKey(box)) || '[]'); } catch (_) { /* not JSON */ }
		return Array.isArray(list) ? list.filter(function (p) { return typeof p === 'string' && p; }) : [];
	}
	function filesSavedShow() {
		var box = document.querySelector('[data-files-saved]');
		if (!box) return;
		box.textContent = '';
		filesSaved(box).forEach(function (path) {
			var one = document.createElement('span'), a = document.createElement('a'), x = document.createElement('button'), i = document.createElement('span');
			var open = new URL(box.getAttribute('data-open'), document.baseURI);
			open.searchParams.set('path', path);
			one.className = 'files-saved-one';
			a.className = 'btn sm';
			a.href = open.href;
			a.title = path;
			a.textContent = path.replace(/\/+$/, '').split('/').pop() || path;
			x.className = 'icon-btn sm';
			x.type = 'button';
			x.title = box.getAttribute('data-remove');
			x.setAttribute('aria-label', x.title + ' ' + path);
			x.setAttribute('data-files-unsave', path);
			i.className = 'mi';
			i.textContent = 'close';
			x.appendChild(i);
			one.appendChild(a);
			one.appendChild(x);
			box.appendChild(one);
		});
	}
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-files-save], [data-files-unsave], [data-files-refresh]');
		if (!b) return;
		if (b.hasAttribute('data-files-refresh')) { htmx.trigger('#files-places', 'refresh'); return; }
		var box = document.querySelector('[data-files-saved]'), saved = filesSaved(box), gone = b.getAttribute('data-files-unsave');
		var at = document.querySelector('#files .files-path');
		if (gone !== null) saved = saved.filter(function (p) { return p !== gone; });
		else if (at && at.value.trim() && saved.indexOf(at.value.trim()) < 0) saved.push(at.value.trim());
		store(filesSavedKey(box), saved.length ? JSON.stringify(saved) : null);
		filesSavedShow();
	});
	document.addEventListener('DOMContentLoaded', filesSavedShow);

	// The ticks of the Files tab belong to the form #files-picked, which makes one zip of them.
	function filesPicks() { return Array.prototype.slice.call(document.querySelectorAll('#files td.files-pick input')); }
	function filesPickedShow() {
		var form = document.getElementById('files-picked');
		if (!form) return;
		var all = filesPicks(), count = all.filter(function (i) { return i.checked; }).length;
		var head = document.querySelector('[data-files-pick-all]');
		form.classList.toggle('some', count > 0);
		form.querySelector('[data-files-picked-count]').textContent = count;
		head.checked = count > 0 && count === all.length;
		head.indeterminate = count > 0 && count < all.length;
	}
	document.addEventListener('change', function (e) {
		if (!e.target.closest || !e.target.closest('.files-pick')) return;
		if (e.target.hasAttribute('data-files-pick-all')) filesPicks().forEach(function (i) { i.checked = e.target.checked; });
		filesPickedShow();
	});
	document.addEventListener('submit', function (e) {
		if (e.target.id === 'files-picked') setTimeout(function () { htmx.trigger(document.body, 'filesDownload'); }, 700);
	});
	window.addEventListener('pageshow', filesPickedShow);
	document.addEventListener('htmx:afterSwap', filesSavedShow);

	document.addEventListener('htmx:oobAfterSwap', function (e) {
		if (e.detail.target && e.detail.target.id === 'toast') arm();
	});

	// A row's settings or options open in a panel above the list, out of sight
	// when the list is scrolled down. Bring the panel into view.
	document.addEventListener('htmx:afterSwap', function (e) {
		var p = e.detail.target;
		if (!p || (p.id !== 'app-panel' && p.id !== 'tp-panel') || !p.firstElementChild) return;
		var top = p.getBoundingClientRect().top;
		if (top < parseFloat(getComputedStyle(p).scrollMarginTop || '0') || top > window.innerHeight) p.scrollIntoView({ block: 'start' });
	});

	// The JSON handlers answer errors as {"error": "..."}. The text after the
	// translated lead-in may be the API's own English.
	document.addEventListener('htmx:responseError', function (e) {
		var x = e.detail.xhr, msg = '';
		if (x.status === 401) { window.location.href = ui2EmbedHref('login'); return; }
		try { msg = JSON.parse(x.responseText).error || ''; } catch (_) { /* not JSON */ }
		if (msg) toast(failed(msg), true);
		else toast((document.body.getAttribute('data-request-failed') || '{{ status }}').replace('{{ status }}', x.status), true);
	});
	document.addEventListener('htmx:sendError', function (e) {
		filesSendingEnd(e);
		if (!e.target.closest('[data-quiet]')) toast(document.body.getAttribute('data-unreachable'), true);
	});

	// Capture phase, so a click on a key copies it instead of opening the row.
	document.addEventListener('click', function (e) {
		var k = e.target.closest && e.target.closest('[data-copy]');
		if (k) {
			e.stopPropagation();
			e.preventDefault();
			if (navigator.clipboard) {
				navigator.clipboard.writeText(k.getAttribute('data-copy')).then(function () { toast('✓'); });
			}
			return;
		}
		var row = e.target.closest && e.target.closest('[data-href]');
		if (row && !e.target.closest('a, button, input, select, textarea, label')) {
			window.location.href = ui2EmbedHref(row.getAttribute('data-href'));
		}
	}, true);
	// data-clear="#id" empties a panel; a sub nav marks the view it opened.
	document.addEventListener('click', function (e) {
		var c = e.target.closest && e.target.closest('[data-clear]');
		if (c) { var p = document.querySelector(c.getAttribute('data-clear')); if (p) p.innerHTML = ''; return; }
		var s = e.target.closest && e.target.closest('[data-subnav]');
		if (s) { s.parentNode.querySelectorAll('[data-subnav]').forEach(function (a) { a.classList.toggle('primary', a === s); }); }
	});
	document.addEventListener('keydown', function (e) {
		if (e.key === 'Enter' && e.target.classList && e.target.classList.contains('row')) e.target.click();
	});

	// Theme: system, light, dark, kept under the Angular UI's own key so the
	// two UIs agree.
	document.addEventListener('click', function (e) {
		if (!e.target.closest || !e.target.closest('[data-theme-toggle]')) return;
		var cur = document.documentElement.getAttribute('data-theme');
		var next = cur === 'light' ? 'dark' : cur === 'dark' ? null : 'light';
		if (next) document.documentElement.setAttribute('data-theme', next);
		else document.documentElement.removeAttribute('data-theme');
		store('hvui-theme', next);
	});

	// Language: the server reads a cookie, the Angular UI reads localStorage.
	function setLang(code) {
		document.cookie = 'ui2-lang=' + code + ';path=/;max-age=31536000;samesite=lax';
		store('lang', code);
	}
	document.addEventListener('change', function (e) {
		if (!e.target.matches || !e.target.matches('[data-lang]')) return;
		setLang(e.target.value);
		window.location.reload();
	});
	// First visit after choosing a language in the Angular UI.
	if (document.cookie.indexOf('ui2-lang=') < 0) {
		var ng = load('lang');
		if (ng && ng !== document.documentElement.lang) { setLang(ng); window.location.reload(); }
		else if (document.documentElement.lang) setLang(document.documentElement.lang);
	}

	// Times: the server formats them in the zone of this cookie. A page that came
	// with another offset is loaded once more, but never twice for the same offset.
	function setZone() {
		var name = '';
		try { name = Intl.DateTimeFormat().resolvedOptions().timeZone || ''; } catch (e) { /* the offset is enough */ }
		var minutes = String(-new Date().getTimezoneOffset());
		document.cookie = 'ui2-zone=' + name + ':' + minutes + ';path=/;max-age=31536000;samesite=lax';
		return minutes;
	}
	var zone = document.body && document.body.getAttribute('data-zone');
	var zoneNow = setZone();
	try {
		if (zone === zoneNow) sessionStorage.removeItem('ui2-zone-tried');
		else if (zone && sessionStorage.getItem('ui2-zone-tried') !== zoneNow) {
			sessionStorage.setItem('ui2-zone-tried', zoneNow);
			window.location.reload();
		}
	} catch (e) { /* without storage the next page has it right */ }
	document.addEventListener('visibilitychange', setZone);
})();

// A [data-follow] list keeps showing its newest line while the reader is at
// the bottom, and a [data-max-children] list drops its oldest.
(function () {
	'use strict';
	var stick = true;
	document.addEventListener('htmx:oobBeforeSwap', function (e) {
		var el = document.querySelector('[data-follow]');
		if (el) stick = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
	});
	function settle() {
		document.querySelectorAll('[data-max-children]').forEach(function (el) {
			var max = parseInt(el.getAttribute('data-max-children'), 10) || 0;
			while (max > 0 && el.children.length > max) el.removeChild(el.firstElementChild);
		});
		document.querySelectorAll('[data-follow]').forEach(function (el) {
			if (stick) el.scrollTop = el.scrollHeight;
		});
	}
	document.addEventListener('htmx:oobAfterSwap', settle);
	document.addEventListener('htmx:afterSettle', function (e) {
		var el = e.detail.elt;
		if (el && el.matches && (el.matches('[data-follow]') || el.querySelector('[data-follow]'))) { stick = true; settle(); }
	});
	document.addEventListener('DOMContentLoaded', settle);
})();

// Filter: an input with data-filter="<selector>" shows the matching elements
// whose data-text holds its text; a data-filter-set checkbox keeps only those
// with data-set="1". A [data-filter-count] in the same form counts them.
(function () {
	'use strict';
	function apply(form) {
		var q = form.querySelector('[data-filter]');
		var only = form.querySelector('[data-filter-set]');
		var sel = (q || only).getAttribute(q ? 'data-filter' : 'data-filter-set');
		var text = q ? q.value.toLowerCase().trim() : '';
		var shown = 0;
		form.querySelectorAll(sel).forEach(function (el) {
			var ok = (!text || (el.getAttribute('data-text') || '').indexOf(text) >= 0) &&
				(!only || !only.checked || el.getAttribute('data-set') === '1');
			el.style.display = ok ? '' : 'none';
			if (ok) shown++;
		});
		var c = form.querySelector('[data-filter-count]');
		if (c) c.textContent = String(shown);
	}
	function onEvent(e) {
		if (!e.target.matches || !e.target.matches('[data-filter],[data-filter-set]')) return;
		apply(e.target.closest('form') || document);
	}
	document.addEventListener('input', onEvent);
	document.addEventListener('change', onEvent);
})();

// The tab bar scrolls on phones: keep the current tab in view and fade an
// edge that has more tabs behind it.
document.addEventListener('DOMContentLoaded', function () {
	var nav = document.querySelector('nav.tabs');
	if (!nav) return;
	function fades() {
		var more = nav.scrollWidth - nav.clientWidth;
		nav.classList.toggle('fade-l', more > 1 && nav.scrollLeft > 1);
		nav.classList.toggle('fade-r', more > 1 && nav.scrollLeft < more - 1);
	}
	var a = nav.querySelector('.tab.active');
	if (a && nav.scrollWidth > nav.clientWidth) nav.scrollLeft = a.offsetLeft - nav.offsetLeft - (nav.clientWidth - a.offsetWidth) / 2;
	fades();
	nav.addEventListener('scroll', fades, { passive: true });
	window.addEventListener('resize', fades);
	if (document.fonts) document.fonts.ready.then(fades);
});

// Wider than a phone the tab row stays on one row. The tabs that do not fit,
// from the end and never the open one, move into the More menu.
(function () {
	'use strict';
	var phone = window.matchMedia('(max-width: 600px)');
	function parts() {
		var nav = document.querySelector('nav.tabs[data-tabs]');
		var more = nav && nav.querySelector('[data-tab-more]');
		if (!more) return null;
		return {
			more: more,
			btn: more.querySelector('[data-tab-more-toggle]'),
			menu: more.querySelector('[role=menu]'),
			tabs: Array.prototype.slice.call(nav.querySelectorAll(':scope > a.tab')),
			items: Array.prototype.slice.call(more.querySelectorAll('[role=menuitem]')),
		};
	}
	function shown(p) { return p.items.filter(function (i) { return !i.hidden; }); }
	function open(p, on, last) {
		p.menu.hidden = !on;
		p.btn.setAttribute('aria-expanded', on ? 'true' : 'false');
		var vis = shown(p);
		if (on && vis.length) vis[last ? vis.length - 1 : 0].focus();
	}
	function oneRow(p) {
		var first = p.tabs[0], last = p.more.hidden ? p.tabs[p.tabs.length - 1] : p.more;
		return !first || last.offsetTop <= first.offsetTop + 1;
	}
	function fit() {
		var p = parts();
		if (!p) return;
		p.more.parentNode.setAttribute('data-tabs-fitted', '');
		open(p, false);
		p.tabs.forEach(function (t) { t.hidden = false; });
		p.items.forEach(function (i) { i.hidden = true; });
		p.more.hidden = true;
		if (phone.matches || oneRow(p)) return;
		p.more.hidden = false;
		for (var i = p.tabs.length - 1; i >= 0 && !oneRow(p); i--) {
			if (p.tabs[i].classList.contains('active')) continue;
			p.tabs[i].hidden = true;
			p.items[i].hidden = false;
		}
	}
	document.addEventListener('click', function (e) {
		var p = parts();
		if (!p || !e.target.closest) return;
		if (e.target.closest('[data-tab-more-toggle]')) { open(p, p.menu.hidden); return; }
		if (!p.menu.hidden && !e.target.closest('[data-tab-more]')) open(p, false);
	});
	document.addEventListener('keydown', function (e) {
		var p = parts();
		if (!p) return;
		if (e.target === p.btn && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
			e.preventDefault();
			open(p, true, e.key === 'ArrowUp');
			return;
		}
		if (p.menu.hidden || !p.menu.contains(e.target)) return;
		var vis = shown(p), i = vis.indexOf(e.target);
		switch (e.key) {
		case 'ArrowDown': e.preventDefault(); vis[(i + 1) % vis.length].focus(); break;
		case 'ArrowUp': e.preventDefault(); vis[(i - 1 + vis.length) % vis.length].focus(); break;
		case 'Home': e.preventDefault(); vis[0].focus(); break;
		case 'End': e.preventDefault(); vis[vis.length - 1].focus(); break;
		case 'Escape': e.preventDefault(); open(p, false); p.btn.focus(); break;
		case 'Tab': open(p, false); break;
		}
	});
	var frame = 0;
	window.addEventListener('resize', function () { cancelAnimationFrame(frame); frame = requestAnimationFrame(fit); });
	// Deferred, so the tabs are there: fit them before the first paint.
	fit();
	if (document.fonts) document.fonts.ready.then(fit);
	// Runs before a paint, so a font that widens the tabs shows no second row.
	var nav = document.querySelector('nav.tabs[data-tabs]');
	if (nav && window.ResizeObserver) new ResizeObserver(fit).observe(nav);
})();

// A ?join= link opens the chat's join dialog filled in. Joining stays a click.
document.addEventListener('DOMContentLoaded', function () {
	var d = document.getElementById('chat-join');
	if (!d || !d.hasAttribute('data-join-show') || !d.showModal) return;
	d.showModal();
	d.querySelector('[data-join-input]').focus();
});

// The top bar's menu on narrow screens: the button opens it, and a click
// outside it or Escape closes it.
(function () {
	'use strict';
	function set(open) {
		var top = document.querySelector('header.top');
		var b = top && top.querySelector('[data-menu-toggle]');
		if (!b) return;
		top.classList.toggle('open', open);
		b.setAttribute('aria-expanded', open ? 'true' : 'false');
	}
	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		if (e.target.closest('[data-menu-toggle]')) { set(!document.querySelector('header.top.open')); return; }
		if (!e.target.closest('.menu-items')) set(false);
	});
	document.addEventListener('keydown', function (e) { if (e.key === 'Escape') set(false); });
})();

// The visor list: the labels set in the Angular UI (kept in this origin's
// localStorage under <hypervisor key>labelsData, storage.service.ts), the
// search box, the quick filters, the column sort and the nested rows of a
// sub-hypervisor. Applied again after every poll.
(function () {
	'use strict';
	var expanded = {};
	var sortKey = '', sortDesc = false;
	try { var s0 = JSON.parse(localStorage.getItem('ui2-node-sort') || 'null'); if (s0) { sortKey = s0.k || ''; sortDesc = !!s0.d; } } catch (_) { /* none */ }
	function hvKey(k) { return (document.body.getAttribute('data-hvpk') || '') + k; }
	function readJSON(k) {
		try { return JSON.parse(localStorage.getItem(hvKey(k)) || '[]') || []; } catch (_) { return []; }
	}
	function writeJSON(k, v) {
		try { localStorage.setItem(hvKey(k), JSON.stringify(v)); } catch (_) { /* no storage */ }
	}
	function labels() {
		var m = {};
		if (!document.body.getAttribute('data-hvpk')) return m;
		readJSON('labelsData').forEach(function (l) { if (l && l.id && l.label) m[l.id] = l.label; });
		return m;
	}
	// saveLabel follows storage.service.ts saveLabel: an empty label removes it.
	function saveLabel(pk, label, type) {
		var ls = readJSON('labelsData').filter(function (l) { return l && l.id !== pk; });
		if (label) ls.push({ id: pk, label: label, identifiedElementType: type || 'nd' });
		writeJSON('labelsData', ls);
	}
	// hide marks forgotten visors hidden for the Angular list too
	// (storage.service.ts setLocalNodesAsHidden).
	function hide(pks) {
		var ns = readJSON('localNodesData'), seen = {};
		ns.forEach(function (n) { if (pks.indexOf(n.publicKey) >= 0) { n.hidden = true; seen[n.publicKey] = 1; } });
		pks.forEach(function (pk) { if (!seen[pk]) ns.push({ publicKey: pk, hidden: true, ip: null }); });
		writeJSON('localNodesData', ns);
	}
	function sortVal(tr, k) {
		if (k === 'label') { var a = tr.querySelector('[data-label-for]'); return a ? a.textContent.toLowerCase() : ''; }
		if (k === 'pk') return tr.getAttribute('data-pk') || '';
		if (k === 'reward') return tr.getAttribute('data-reward') || '';
		var v = tr.getAttribute('data-sk-' + k) || '';
		return (k === 'tps' || k === 'apps' || k === 'ping') ? Number(v) || 0 : v.toLowerCase();
	}
	function sortRows(card) {
		card.querySelectorAll('[data-node-sort]').forEach(function (b) {
			var on = b.getAttribute('data-node-sort') === sortKey;
			b.parentNode.setAttribute('aria-sort', on ? (sortDesc ? 'descending' : 'ascending') : 'none');
			b.querySelector('.mi').textContent = on ? (sortDesc ? 'arrow_downward' : 'arrow_upward') : '';
		});
		var tb = card.querySelector('#nodes tbody');
		if (!tb || !sortKey) return;
		var groups = [], cur = null;
		Array.prototype.forEach.call(tb.children, function (tr) {
			if (!tr.getAttribute('data-parent') || !cur) { cur = { head: tr, rows: [] }; groups.push(cur); }
			cur.rows.push(tr);
		});
		groups.sort(function (x, y) {
			var a = sortVal(x.head, sortKey), b = sortVal(y.head, sortKey);
			var c = a < b ? -1 : a > b ? 1 : 0;
			return sortDesc ? -c : c;
		});
		groups.forEach(function (g) { g.rows.forEach(function (tr) { tb.appendChild(tr); }); });
	}
	function matches(tr, st) {
		switch (st) {
		case 'on': return tr.getAttribute('data-online') === '1';
		case 'off': return tr.getAttribute('data-online') !== '1';
		case 'outdated': return tr.getAttribute('data-outdated') === '1';
		case 'noreward': return tr.getAttribute('data-reward') !== '1';
		}
		return true;
	}
	var sel = {};
	// syncBulk keeps the ticked visors across polls and fills the bulk bar.
	function syncBulk(card) {
		var bar = document.querySelector('[data-bulk]');
		if (!bar) return;
		var present = {}, pks = [];
		card.querySelectorAll('[data-bulk-sel]').forEach(function (cb) {
			var pk = cb.getAttribute('data-bulk-sel');
			present[pk] = 1;
			cb.checked = !!sel[pk];
		});
		Object.keys(sel).forEach(function (pk) { if (present[pk]) pks.push(pk); else delete sel[pk]; });
		bar.hidden = pks.length === 0;
		var c = bar.querySelector('[data-bulk-count]');
		if (c) c.textContent = c.getAttribute('data-fmt').replace('{{ n }}', pks.length);
		var box = bar.querySelector('[data-bulk-pks]');
		if (box) {
			box.textContent = '';
			pks.forEach(function (pk) { var i = document.createElement('input'); i.type = 'hidden'; i.name = 'pk'; i.value = pk; box.appendChild(i); });
		}
	}
	function apply() {
		var card = document.querySelector('[data-nodes]');
		if (!card) return;
		var m = labels();
		var qi = card.querySelector('[data-node-q]');
		var q = qi ? qi.value.toLowerCase().trim() : '';
		var sb = card.querySelector('[data-node-state][aria-pressed="true"]');
		var st = sb ? sb.getAttribute('data-node-state') : '';
		var shown = 0, total = 0;
		card.querySelectorAll('#nodes tbody tr').forEach(function (tr) {
			var pk = tr.getAttribute('data-pk'), parent = tr.getAttribute('data-parent'), ok = true;
			if (pk) {
				var lab = m[pk], a = tr.querySelector('[data-label-for]'), h = tr.querySelector('[data-host-for]');
				if (a) a.textContent = lab || (h ? h.textContent : a.textContent);
				if (h) h.hidden = !lab || h.textContent === lab;
				var text = (tr.getAttribute('data-text') || '') + ' ' + (lab || '').toLowerCase();
				ok = (!q || text.indexOf(q) >= 0) && matches(tr, st);
			}
			if (!parent) { total++; if (ok) shown++; }
			tr.classList.toggle('open', !parent || !!expanded[parent] || (!!q && ok));
			tr.style.display = ok ? '' : 'none';
		});
		card.querySelectorAll('[data-node-toggle]').forEach(function (b) {
			b.setAttribute('aria-expanded', expanded[b.getAttribute('data-node-toggle')] ? 'true' : 'false');
		});
		sortRows(card);
		syncBulk(card);
		document.querySelectorAll('#bulk-panel [data-label-for]').forEach(function (el) { var l = m[el.getAttribute('data-label-for')]; if (l) el.textContent = l; });
		var c = card.querySelector('[data-node-shown]');
		if (c) c.textContent = (q || st) ? c.getAttribute('data-fmt').replace('{{ n }}', shown).replace('{{ total }}', total) : '';
	}
	document.addEventListener('input', function (e) { if (e.target.matches && e.target.matches('[data-node-q]')) apply(); });
	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		var s = e.target.closest('[data-node-state]');
		if (s) {
			var on = s.getAttribute('aria-pressed') !== 'true';
			document.querySelectorAll('[data-node-state]').forEach(function (b) { b.setAttribute('aria-pressed', 'false'); });
			s.setAttribute('aria-pressed', on ? 'true' : 'false');
			apply();
			return;
		}
		var so = e.target.closest('[data-node-sort]');
		if (so) {
			var k = so.getAttribute('data-node-sort');
			if (k !== sortKey) { sortKey = k; sortDesc = false; } else if (!sortDesc) { sortDesc = true; } else { sortKey = ''; sortDesc = false; }
			try { localStorage.setItem('ui2-node-sort', JSON.stringify({ k: sortKey, d: sortDesc })); } catch (_) { /* no storage */ }
			apply();
			return;
		}
		var el = e.target.closest('[data-edit-label]');
		if (el) {
			var pk = el.getAttribute('data-edit-label');
			var l = window.prompt(el.getAttribute('data-prompt'), labels()[pk] || '');
			if (l !== null) { saveLabel(pk, l.trim(), el.getAttribute('data-label-type')); apply(); document.dispatchEvent(new Event('ui2:labels')); }
			return;
		}
		var t = e.target.closest('[data-node-toggle]');
		if (t) { var tp = t.getAttribute('data-node-toggle'); expanded[tp] = !expanded[tp]; apply(); }
	});
	document.addEventListener('change', function (e) {
		var t = e.target;
		if (!t.matches) return;
		if (t.matches('[data-bulk-sel]')) {
			if (t.checked) sel[t.getAttribute('data-bulk-sel')] = 1; else delete sel[t.getAttribute('data-bulk-sel')];
		} else if (t.matches('[data-bulk-all]')) {
			document.querySelectorAll('#nodes tbody tr').forEach(function (tr) {
				var cb = tr.querySelector('[data-bulk-sel]');
				if (!cb || tr.style.display === 'none' || !tr.classList.contains('open')) return;
				if (t.checked) sel[cb.getAttribute('data-bulk-sel')] = 1; else delete sel[cb.getAttribute('data-bulk-sel')];
			});
		} else return;
		apply();
	});
	document.addEventListener('click', function (e) {
		if (!e.target.closest || !e.target.closest('[data-bulk-clear]')) return;
		sel = {};
		var p = document.getElementById('bulk-panel');
		if (p) p.textContent = '';
		var a = document.querySelector('[data-bulk-all]');
		if (a) a.checked = false;
		apply();
	});
	document.addEventListener('htmx:beforeRequest', function (e) {
		var el = e.detail.elt;
		if (!el || !el.hasAttribute || !el.hasAttribute('data-hide-offline')) return;
		var pks = [];
		document.querySelectorAll('#nodes tbody tr[data-online="0"] [data-hide-pk]').forEach(function (b) { pks.push(b.getAttribute('data-hide-pk')); });
		el.setAttribute('data-hide-list', pks.join(','));
	});
	document.addEventListener('htmx:afterRequest', function (e) {
		var el = e.detail.elt;
		if (!e.detail.successful || !el || !el.getAttribute) return;
		var one = el.getAttribute('data-hide-pk'), list = el.getAttribute('data-hide-list');
		if (one) hide([one]);
		else if (list) hide(list.split(','));
	});
	document.addEventListener('htmx:afterSettle', apply);
	document.addEventListener('DOMContentLoaded', apply);
})();

// The hypervisor settings page: theme, refresh rate and the label list, all
// kept in this browser under the Angular UI's keys (storage.service.ts).
(function () {
	'use strict';
	function hvKey(k) { return (document.body.getAttribute('data-hvpk') || '') + k; }
	function readLabels() {
		try { return JSON.parse(localStorage.getItem(hvKey('labelsData')) || '[]') || []; } catch (_) { return []; }
	}
	function writeLabels(ls) {
		try { localStorage.setItem(hvKey('labelsData'), JSON.stringify(ls)); } catch (_) { /* no storage */ }
	}
	function cell(tr, text, cls) {
		var td = document.createElement('td');
		if (cls) td.className = cls;
		td.textContent = text;
		tr.appendChild(td);
		return td;
	}
	function iconBtn(icon, label, attr, id) {
		var b = document.createElement('button');
		b.type = 'button';
		b.className = 'icon-btn sm';
		b.title = label;
		b.setAttribute('aria-label', label);
		b.setAttribute(attr, id);
		var s = document.createElement('span');
		s.className = 'mi';
		s.textContent = icon;
		b.appendChild(s);
		return b;
	}
	function renderLabels() {
		var box = document.querySelector('[data-labels-list]');
		if (!box) return;
		var d = box.dataset, ls = readLabels();
		box.textContent = '';
		if (ls.length === 0) {
			var p = document.createElement('p');
			p.className = 'dim';
			p.textContent = d.empty;
			box.appendChild(p);
			return;
		}
		var wrap = document.createElement('div'), t = document.createElement('table'), hr = document.createElement('tr');
		wrap.className = 'table-wrap';
		t.className = 'list';
		[d.colLabel, d.colId, d.colType, ''].forEach(function (h) { var th = document.createElement('th'); th.textContent = h; hr.appendChild(th); });
		var th = document.createElement('thead'), tb = document.createElement('tbody');
		th.appendChild(hr);
		ls.forEach(function (l) {
			if (!l || !l.id) return;
			var tr = document.createElement('tr');
			cell(tr, l.label).setAttribute('data-label', d.colLabel);
			cell(tr, l.id, 'mono small pk-text').setAttribute('data-label', d.colId);
			cell(tr, d['type' + (l.identifiedElementType || '').charAt(0).toUpperCase() + (l.identifiedElementType || '').slice(1)] || l.identifiedElementType || '').setAttribute('data-label', d.colType);
			var a = cell(tr, '', 'actions');
			a.appendChild(iconBtn('edit', d.edit, 'data-label-edit', l.id));
			a.appendChild(iconBtn('delete', d['delete'], 'data-label-del', l.id));
			tb.appendChild(tr);
		});
		t.appendChild(th);
		t.appendChild(tb);
		wrap.appendChild(t);
		box.appendChild(wrap);
	}
	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		var box = document.querySelector('[data-labels-list]');
		var ed = e.target.closest('[data-label-edit]'), del = e.target.closest('[data-label-del]');
		if (!box || (!ed && !del)) return;
		var id = (ed || del).getAttribute(ed ? 'data-label-edit' : 'data-label-del'), ls = readLabels();
		if (del) {
			if (!window.confirm(box.dataset.confirm)) return;
			writeLabels(ls.filter(function (l) { return l && l.id !== id; }));
		} else {
			var cur = ls.filter(function (l) { return l && l.id === id; })[0];
			var v = window.prompt(box.dataset.prompt, cur ? cur.label : '');
			if (v === null) return;
			v = v.trim();
			writeLabels(v ? ls.map(function (l) { if (l && l.id === id) l.label = v; return l; }) : ls.filter(function (l) { return l && l.id !== id; }));
		}
		renderLabels();
	});
	document.addEventListener('change', function (e) {
		var t = e.target;
		if (!t.matches) return;
		if (t.matches('[data-theme-choice] input')) {
			if (t.value === 'system') document.documentElement.removeAttribute('data-theme');
			else document.documentElement.setAttribute('data-theme', t.value);
			try { if (t.value === 'system') localStorage.removeItem('hvui-theme'); else localStorage.setItem('hvui-theme', t.value); } catch (_) { /* no storage */ }
		} else if (t.matches('[data-refresh]')) {
			document.cookie = 'ui2-refresh=' + t.value + ';path=/;max-age=31536000;samesite=lax';
			try { localStorage.setItem(hvKey('refreshSeconds'), t.value); } catch (_) { /* no storage */ }
			var toast = document.getElementById('toast');
			if (toast) { toast.textContent = t.getAttribute('data-done'); toast.className = 'show'; setTimeout(function () { toast.className = ''; }, 3000); }
		}
	});
	document.addEventListener('DOMContentLoaded', function () {
		var th = document.documentElement.getAttribute('data-theme') || 'system';
		document.querySelectorAll('[data-theme-choice] input').forEach(function (i) { i.checked = i.value === th; });
		renderLabels();
	});
	// First visit after choosing a refresh rate in the Angular UI.
	if (document.cookie.indexOf('ui2-refresh=') < 0) {
		try {
			var r = localStorage.getItem(hvKey('refreshSeconds'));
			if (r) document.cookie = 'ui2-refresh=' + r + ';path=/;max-age=31536000;samesite=lax';
		} catch (_) { /* no storage */ }
	}
})();

// A [data-labels] section outside the visor list shows the same labels.
(function () {
	'use strict';
	function apply() {
		var hv = document.body.getAttribute('data-hvpk'), m = {};
		if (!hv) return;
		try {
			(JSON.parse(localStorage.getItem(hv + 'labelsData') || '[]') || []).forEach(function (l) { if (l && l.id && l.label) m[l.id] = l.label; });
		} catch (_) { return; }
		document.querySelectorAll('[data-labels] [data-label-for]').forEach(function (a) {
			var pk = a.getAttribute('data-label-for'), lab = m[pk], h = a.closest('td, div').parentNode.querySelector('[data-host-for="' + pk + '"]');
			if (a.hasAttribute('data-label-only')) { a.textContent = lab || ''; a.hidden = !lab; if (h) h.hidden = !!lab; return; }
			if (lab) a.textContent = lab;
			if (h) h.hidden = !lab || h.textContent === lab;
		});
	}
	document.addEventListener('ui2:labels', apply);
	document.addEventListener('htmx:afterSettle', apply);
	document.addEventListener('DOMContentLoaded', apply);
	// The visor filters the long lists and does not know the labels, so a search carries the
	// keys and IDs whose label matches. The cap keeps the URL short.
	document.addEventListener('htmx:configRequest', function (e) {
		var q = String(e.detail.parameters.q || '').trim().toLowerCase(), hv = document.body.getAttribute('data-hvpk');
		if (!q || !hv) return;
		try {
			var ids = (JSON.parse(localStorage.getItem(hv + 'labelsData') || '[]') || []).filter(function (l) {
				return l && l.id && l.label && l.label.toLowerCase().indexOf(q) >= 0;
			}).map(function (l) { return l.id; });
			if (ids.length) e.detail.parameters.label_ids = ids.slice(0, 50).join(',');
		} catch (_) { /* no storage */ }
	});
})();

// Chat: the Telegram style tab. Replies, Enter to send, a log that keeps its
// place across polls, unread badges, search, delivery ticks and a live
// stream from skychat's /sse.
(function () {
	'use strict';
	function root() { return document.querySelector('[data-chat]'); }
	function log() { return document.getElementById('chat-log'); }
	function load(k) { try { return localStorage.getItem(k); } catch (_) { return null; } }
	function store(k, v) { try { localStorage.setItem(k, v); } catch (_) { /* private mode */ } }

	// The page sits under the top bar and tabs, so size it to what is left.
	function fit() {
		var r = root();
		if (r) r.style.setProperty('--tg-top', Math.max(0, r.getBoundingClientRect().top + window.scrollY) + 'px');
	}
	window.addEventListener('resize', fit);
	// Before the first paint, so the chat does not jump to its place.
	fit();
	var tabs = root() && document.querySelector('nav.tabs');
	if (tabs && window.ResizeObserver) new ResizeObserver(fit).observe(tabs);

	// The bare chat page opens the last conversation again, next to the list. A phone shows
	// one of the two, so it keeps the list.
	(function () {
		var r = root(), open = r && r.getAttribute('data-chat-open');
		if (!r) return;
		var key = 'ui2-chat-last-' + r.getAttribute('data-chat-pk');
		if (open) { store(key, open); return; }
		var asked = false;
		new URLSearchParams(location.search).forEach(function (_, k) { asked = asked || k !== 'embed'; });
		var main = r.querySelector('.tg-main'), last = load(key);
		if (asked || !last || !main || !main.offsetParent) return;
		r.querySelectorAll('#chat-list [data-conv]').forEach(function (row) {
			if (row.getAttribute('data-conv') === last) location.replace(ui2EmbedHref(row.href));
		});
	})();

	function msgFlash(m) {
		m.scrollIntoView({ behavior: 'smooth', block: 'center' });
		m.classList.add('flash');
		setTimeout(function () { m.classList.remove('flash'); }, 1200);
	}

	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		var f = document.getElementById('chat-form');
		var r = e.target.closest('[data-reply]');
		if (r && f) {
			f.querySelector('[data-reply-input]').value = r.getAttribute('data-reply');
			f.querySelector('[data-reply-text]').textContent = (r.getAttribute('data-reply-quote') || '').slice(0, 120);
			f.querySelector('[data-reply-show]').hidden = false;
			var rp = f.querySelector('[data-reply-preview]');
			if (rp) rp.value = r.getAttribute('data-reply-quote') || '';
			var ta = f.querySelector('textarea');
			if (ta) ta.focus();
			return;
		}
		if (e.target.closest('[data-reply-cancel]') && f) {
			f.querySelector('[data-reply-input]').value = '';
			f.querySelector('[data-reply-show]').hidden = true;
			return;
		}
		var q = e.target.closest('[data-quote-of]');
		if (q) {
			e.preventDefault();
			var m = document.querySelector('[data-msg="' + q.getAttribute('data-quote-of') + '"]');
			if (m) {
				// The down button returns to the reply first, as in Telegram.
				var from = q.closest('.tg-msg[data-msg]'), db = document.querySelector('[data-chat-down]');
				if (from && db) { db.setAttribute('data-back-to', from.getAttribute('data-msg')); db.hidden = false; }
				msgFlash(m);
			}
			return;
		}
		var back = e.target.closest('[data-chat-down][data-back-to]');
		if (back) {
			var rm = document.querySelector('[data-msg="' + back.getAttribute('data-back-to') + '"]');
			back.removeAttribute('data-back-to');
			if (rm) { msgFlash(rm); return; }
		}
		if (e.target.closest('[data-chat-down], [data-chat-fresh]')) {
			var l = log();
			if (e.target.closest('[data-chat-fresh]') && window.getSelection) window.getSelection().removeAllRanges();
			if (l) l.scrollTo({ top: l.scrollHeight, behavior: 'smooth' });
		}
	});

	// A poll that brings nothing new is answered 204 and not swapped in. A
	// swap keeps the reader's place: at the bottom it follows new messages.
	// While the reader is scrolled up or has text selected nothing is
	// swapped, and a pill counts the new messages waiting below.
	var fromEnd = 0, prevTop = 0, height = 0, first = true, swapped = false, last = {}, hash = {}, lastSeen = '', held = false, heldPoke = 0;
	function logAway(l) { return l.scrollHeight - l.scrollTop - l.clientHeight >= 40; }
	// logMoving is a scroll in progress. A swap then would cut a fling short,
	// so the next poll brings the messages instead.
	var scrolledAt = 0;
	function logMoving() { return Date.now() - scrolledAt < 700; }
	function logPicked(l) {
		var s = window.getSelection && window.getSelection();
		return !!(s && !s.isCollapsed && s.rangeCount && (l.contains(s.anchorNode) || l.contains(s.focusNode)));
	}
	function logKeys(el) {
		var k = {};
		el.querySelectorAll('.tg-msg[data-msg]').forEach(function (m) { k[m.getAttribute('data-msg') + '@' + m.getAttribute('data-ts')] = !m.classList.contains('out'); });
		return k;
	}
	function freshShow(n) {
		var p = document.querySelector('[data-chat-fresh]');
		if (!p) return;
		var c = p.querySelector('[data-fresh-count]');
		if (c) c.textContent = n > 99 ? '99+' : String(n);
		p.hidden = n === 0;
	}
	// freshCount is the number of inbound messages in a held response that
	// the shown log does not have yet.
	function freshCount(l, resp) {
		var t = document.createElement('template');
		t.innerHTML = resp;
		var nl = t.content.querySelector('#chat-log');
		if (!nl) return 0;
		var have = logKeys(l), got = logKeys(nl), n = 0;
		Object.keys(got).forEach(function (k) { if (got[k] && !(k in have)) n++; });
		return n;
	}
	// heldRelease fetches the log again once the reader is back at the bottom
	// with nothing selected.
	function heldRelease() {
		var l = log();
		if (!held || !l || logAway(l) || logPicked(l)) return;
		clearTimeout(heldPoke);
		heldPoke = setTimeout(function () { if (window.htmx) window.htmx.trigger(document.body, 'chat:new'); }, 100);
	}
	document.addEventListener('selectionchange', heldRelease);
	document.addEventListener('htmx:configRequest', function (e) {
		var l = log();
		if (!l || e.detail.elt !== l || e.detail.verb !== 'get') return;
		var h = hash[e.detail.path];
		if (h) e.detail.headers['X-UI2-Hash'] = h;
	});
	// down shows the jump button while the reader is scrolled up, with the
	// count of inbound messages that arrived below the last one they saw.
	function down() {
		var l = log(), b = document.querySelector('[data-chat-down]');
		if (!l || !b) return;
		var away = l.scrollHeight - l.scrollTop - l.clientHeight >= 200, ms = l.querySelectorAll('.tg-msg[data-msg]'), n = 0, past = false;
		if (!away || !lastSeen) lastSeen = ms.length ? ms[ms.length - 1].getAttribute('data-msg') : '';
		ms.forEach(function (m) {
			if (past && !m.classList.contains('out')) n++;
			if (m.getAttribute('data-msg') === lastSeen) past = true;
		});
		if (!away || !past) n = 0;
		var c = b.querySelector('[data-down-count]');
		if (c) { c.textContent = n > 99 ? '99+' : String(n); c.hidden = n === 0; }
		b.hidden = !away && !b.hasAttribute('data-back-to');
	}
	// Each chat keeps its scroll position for this tab, as its distance from
	// the newest message.
	function posKey() {
		var r = root(), id = r && r.getAttribute('data-chat-open');
		return id ? 'ui2-chat-pos-' + id : '';
	}
	var posTimer = 0;
	function posSave() {
		var l = log(), k = posKey();
		if (!l || !k || first) return;
		try { sessionStorage.setItem(k, String(Math.round(l.scrollHeight - l.scrollTop - l.clientHeight))); } catch (_) { /* private mode */ }
	}
	function posLoad() {
		try { return Number(sessionStorage.getItem(posKey())) || 0; } catch (_) { return 0; }
	}
	window.addEventListener('pagehide', posSave);
	document.addEventListener('htmx:beforeSwap', function (e) {
		var l = log();
		if (!l || e.detail.target !== l || !e.detail.shouldSwap) return;
		var rc = e.detail.requestConfig || {}, key = rc.path || 'log', resp = e.detail.serverResponse;
		if (rc.verb === 'get') {
			var h = (e.detail.xhr && e.detail.xhr.getResponseHeader('X-UI2-Hash')) || '';
			if (last[key] === resp) { e.detail.shouldSwap = false; hash[key] = h; return; }
			if (logMoving()) { e.detail.shouldSwap = false; return; }
			if (logAway(l) || logPicked(l)) {
				// The room list and pins still update out of band.
				e.detail.swapOverride = 'none';
				held = true;
				freshShow(freshCount(l, resp));
				return;
			}
			last[key] = resp;
			hash[key] = h;
			fromEnd = l.scrollHeight - l.scrollTop - l.clientHeight;
		} else {
			last = {};
			hash = {};
			fromEnd = 0;
		}
		held = false;
		freshShow(0);
		prevTop = l.scrollTop;
		height = l.scrollHeight;
		swapped = true;
	});
	document.addEventListener('htmx:afterSwap', function () {
		if (!swapped) return;
		swapped = false;
		var l = log();
		if (!l) return;
		var grew = l.scrollHeight > height;
		if (fromEnd < 40) {
			l.scrollTop = Math.max(prevTop, height - l.clientHeight);
			if (l.scrollHeight - l.clientHeight - l.scrollTop > 2) l.scrollTo({ top: l.scrollHeight, behavior: 'smooth' });
		} else {
			l.scrollTop = prevTop;
		}
		down(grew);
	});
	function place() {
		var l = log();
		if (!l || !first) return;
		l.scrollTop = l.scrollHeight - l.clientHeight - (posKey() ? posLoad() : 0);
		first = false;
		down();
	}
	// down walks every message, so a fast scroll runs it once a frame, not
	// once an event, which made scrolling drag on a phone.
	var downFrame = 0;
	document.addEventListener('scroll', function (e) {
		if (!e.target || e.target.id !== 'chat-log') return;
		scrolledAt = Date.now();
		if (!downFrame) downFrame = requestAnimationFrame(function () { downFrame = 0; down(); heldRelease(); });
		clearTimeout(posTimer);
		posTimer = setTimeout(posSave, 150);
	}, true);

	// Enter sends and Shift+Enter breaks the line, on a keyboard; on a touch
	// screen Enter breaks the line and the button sends. In the large editor
	// Enter breaks the line everywhere and Ctrl+Enter sends. The box grows
	// with its text.
	var keyboard = window.matchMedia && window.matchMedia('(pointer: fine)').matches;
	function composing(f) { return !!(f && f.classList.contains('composing')); }
	document.addEventListener('keydown', function (e) {
		if (e.key !== 'Enter' || e.shiftKey || e.isComposing || !e.target.matches || !e.target.matches('[data-enter-send]')) return;
		if ((!keyboard || composing(e.target.form)) && !(e.ctrlKey || e.metaKey)) return;
		e.preventDefault();
		if (e.target.form && e.target.value.trim()) e.target.form.requestSubmit();
	});
	function composeSet(f, on) {
		var b = f.querySelector('[data-compose-toggle]'), ta = f.querySelector('textarea');
		f.classList.toggle('composing', on);
		if (b) {
			b.setAttribute('aria-pressed', on ? 'true' : 'false');
			b.title = b.getAttribute(on ? 'data-close' : 'data-open');
			b.setAttribute('aria-label', b.title);
			b.querySelector('.mi').textContent = on ? 'fullscreen_exit' : 'fullscreen';
		}
		if (ta) { grow(ta); ta.focus(); }
	}
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-compose-toggle]');
		if (b && b.form) composeSet(b.form, !composing(b.form));
		var t = e.target.closest && e.target.closest('[data-compose-tools]');
		if (t && t.form) {
			var on = t.form.classList.toggle('tools');
			t.setAttribute('aria-expanded', on ? 'true' : 'false');
			t.title = t.getAttribute(on ? 'data-close' : 'data-open');
			t.setAttribute('aria-label', t.title);
			t.querySelector('.mi').textContent = on ? 'cancel' : 'add_circle_outline';
		}
	});
	// It grows up to half the window and then scrolls. A height dragged with
	// the resize handle stays as the least it shows until the message is sent.
	// The large editor takes its height from the page style.
	function grow(ta) {
		ta.style.height = 'auto';
		if (composing(ta.form)) { ta.style.height = ''; return; }
		ta.style.height = Math.min(Math.max(ta.scrollHeight + 2, ta.dragged || 0), window.innerHeight * 0.5) + 'px';
	}
	document.addEventListener('input', function (e) { if (e.target.matches && e.target.matches('[data-enter-send]')) grow(e.target); });
	document.addEventListener('pointerdown', function (e) {
		var ta = e.target;
		if (!ta.matches || !ta.matches('[data-enter-send]')) return;
		var h = ta.offsetHeight;
		document.addEventListener('pointerup', function up() {
			document.removeEventListener('pointerup', up);
			if (Math.abs(ta.offsetHeight - h) > 2) ta.dragged = ta.offsetHeight;
		});
	});
	document.addEventListener('htmx:beforeRequest', function (e) {
		var el = e.detail.elt, ta = el && el.matches && el.matches('form[data-reset-on-ok]') && el.querySelector('textarea');
		if (ta) ta.sent = ta.value;
	});
	document.addEventListener('htmx:afterRequest', function (e) {
		var el = e.detail.elt;
		if (!e.detail.successful || !el || !el.matches || !el.matches('form[data-reset-on-ok]')) return;
		// A message that was not sent stays in the box, to send again.
		if (e.detail.xhr && e.detail.xhr.getResponseHeader('X-Chat-Failed')) return;
		var ta = el.querySelector('textarea');
		// What was typed while a slow message went out stays.
		if (ta && ta.sent !== undefined && ta.value !== ta.sent) return;
		if (ta) { ta.value = ''; ta.dragged = 0; }
		if (composing(el)) composeSet(el, false);
		else if (ta) { grow(ta); ta.focus(); }
		var ri = el.querySelector('[data-reply-input]');
		if (ri) { ri.value = ''; el.querySelector('[data-reply-show]').hidden = true; }
		var mi = el.querySelector('[data-mention-input]');
		if (mi) mi.value = '';
		fromEnd = 0;
	});

	// Mentions: @ in a room's composer offers its members. A pick writes @
	// and the member's name, and the form carries the picks so the server
	// writes each as the member's whole key (pkg/skychat/group/mention.go).
	function mentionPop(ta) { return ta && ta.form && ta.form.querySelector('[data-mention-pop]'); }
	function mentionQuery(ta) {
		var m = /(^|\s)@([^\s@]*)$/.exec(ta.value.slice(0, ta.selectionStart));
		return m ? { q: m[2].toLowerCase(), at: ta.selectionStart - m[2].length - 1 } : null;
	}
	function mentionShown(pop) { return Array.prototype.filter.call(pop.querySelectorAll('[data-mention-pick]'), function (o) { return !o.hidden; }); }
	function mentionMark(pop, i) {
		var opts = mentionShown(pop);
		opts.forEach(function (o, j) { o.classList.toggle('on', j === i); o.setAttribute('aria-selected', j === i ? 'true' : 'false'); });
		if (opts[i]) opts[i].scrollIntoView({ block: 'nearest' });
	}
	// mentionFilter shows every member matching the typed name, keeping the
	// member keyed keep highlighted when it still matches.
	function mentionFilter(ta, keep) {
		var pop = mentionPop(ta);
		if (!pop) return;
		var mq = mentionQuery(ta), at = 0;
		pop.querySelectorAll('[data-mention-pick]').forEach(function (o) {
			var s = o.getAttribute('data-mention-search'), k = s.lastIndexOf(' ');
			o.hidden = !mq || (s.slice(0, k).indexOf(mq.q) < 0 && s.slice(k + 1).indexOf(mq.q) !== 0);
		});
		var opts = mentionShown(pop);
		pop.hidden = !opts.length;
		if (pop.hidden) return;
		if (keep) at = Math.max(0, opts.findIndex(function (o) { return mentionKey(o) === keep; }));
		var vv = window.visualViewport, pane = ta.closest('.tg-main') || ta.form;
		var room = ta.form.getBoundingClientRect().top - Math.max(vv ? vv.offsetTop : 0, pane.getBoundingClientRect().top) - 8;
		pop.style.maxHeight = Math.max(132, Math.min(320, room)) + 'px';
		mentionMark(pop, at);
		mentionReload(ta);
	}
	function mentionKey(o) { return o && JSON.parse(o.getAttribute('data-mention-pick')).pk; }
	// Member profiles arrive in the background. While some are missing the
	// open list reloads, to show their names and pictures as they come.
	function mentionReload(ta) {
		var pop = mentionPop(ta), url = pop && pop.getAttribute('data-mention-reload');
		if (!url || pop.reloading) return;
		pop.reloading = true;
		setTimeout(function () {
			fetch(url, { credentials: 'same-origin' }).then(function (r) { return r.ok ? r.text() : ''; }).then(function (html) {
				var t = document.createElement('template');
				t.innerHTML = html;
				var fresh = t.content.querySelector('[data-mention-pop]');
				if (!fresh || mentionPop(ta) !== pop) return;
				var keep = mentionKey(pop.querySelector('[data-mention-pick].on')), top = pop.scrollTop;
				pop.innerHTML = fresh.innerHTML;
				if (!fresh.hasAttribute('data-mention-reload')) pop.removeAttribute('data-mention-reload');
				if (!pop.hidden) {
					mentionFilter(ta, keep);
					pop.scrollTop = top;
				}
			}).catch(function () {}).then(function () {
				pop.reloading = false;
				if (!pop.hidden) mentionReload(ta);
			});
		}, pop.reloaded ? 3000 : 0);
		pop.reloaded = true;
	}
	function mentionPick(ta, o) {
		var mq = mentionQuery(ta), pop = mentionPop(ta);
		if (!mq || !o) return;
		var p = JSON.parse(o.getAttribute('data-mention-pick')), end = ta.selectionStart, ins = '@' + p.name + ' ';
		ta.value = ta.value.slice(0, mq.at) + ins + ta.value.slice(end);
		ta.selectionStart = ta.selectionEnd = mq.at + ins.length;
		mentionRecord(ta.form, p);
		pop.hidden = true;
		grow(ta);
		ta.focus();
	}
	function mentionRecord(f, p) {
		var inp = f.querySelector('[data-mention-input]'), picks = [];
		try { picks = JSON.parse(inp.value || '[]'); } catch (_) { picks = []; }
		if (!picks.some(function (x) { return x.pk === p.pk; })) picks.push(p);
		inp.value = JSON.stringify(picks);
	}
	// The profile panel's Mention writes @name at the composer's caret.
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-mention-from]');
		var f = b && document.getElementById('chat-form'), ta = f && f.querySelector('[data-enter-send]');
		if (!ta || !f.querySelector('[data-mention-input]')) return;
		var p = JSON.parse(b.getAttribute('data-mention-from')), pre = ta.value.slice(0, ta.selectionStart);
		var ins = (pre && !/\s$/.test(pre) ? ' @' : '@') + p.name + ' ';
		ta.value = pre + ins + ta.value.slice(ta.selectionEnd);
		ta.selectionStart = ta.selectionEnd = pre.length + ins.length;
		mentionRecord(f, p);
		panelClose();
		grow(ta);
		ta.focus();
	});
	document.addEventListener('input', function (e) { if (e.target.matches && e.target.matches('[data-enter-send]')) mentionFilter(e.target); });
	document.addEventListener('keydown', function (e) {
		var ta = e.target, pop = ta.matches && ta.matches('[data-enter-send]') && mentionPop(ta);
		if (!pop || pop.hidden) return;
		var opts = mentionShown(pop), i = opts.findIndex(function (o) { return o.classList.contains('on'); });
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
			mentionMark(pop, (i + (e.key === 'ArrowDown' ? 1 : opts.length - 1)) % opts.length);
		} else if ((e.key === 'Enter' || e.key === 'Tab') && !e.shiftKey && !e.isComposing) {
			mentionPick(ta, opts[Math.max(i, 0)]);
		} else if (e.key === 'Escape') {
			pop.hidden = true;
		} else {
			return;
		}
		e.preventDefault();
		e.stopPropagation();
	}, true);
	// A press anywhere in the list keeps the composer focused, so dragging
	// its scroll bar does not close it.
	document.addEventListener('mousedown', function (e) {
		var pop = e.target.closest && e.target.closest('[data-mention-pop]');
		if (!pop) return;
		e.preventDefault();
		var o = e.target.closest('[data-mention-pick]');
		if (o) mentionPick(pop.closest('form').querySelector('[data-enter-send]'), o);
	});
	document.addEventListener('focusout', function (e) {
		var pop = e.target.matches && e.target.matches('[data-enter-send]') && mentionPop(e.target);
		if (pop) pop.hidden = true;
	});

	// A key pasted from a page or a chat app can carry spaces, line breaks and
	// invisible characters. Key fields drop them as they are typed, as the
	// server does (pkg/skychat/chatpage/pkfield.go).
	var keyJunk = /[\s\u200B-\u200D\u2060\uFEFF]/g;
	document.addEventListener('input', function (e) {
		var inp = e.target;
		if (!inp.matches || !inp.matches('input.pk-input, input[data-key-paste]')) return;
		var v = inp.value, clean = v.replace(keyJunk, '');
		if (clean === v) return;
		var at = inp.selectionStart == null ? clean.length : v.slice(0, inp.selectionStart).replace(keyJunk, '').length;
		inp.value = clean;
		try { inp.setSelectionRange(at, at); } catch (_) { /* not a text input */ }
	}, true);

	// Contact picker: typing in its key field filters it by name or key, and
	// the arrow keys and Enter pick a contact from the keyboard.
	function contactPickOf(inp) { return inp && inp.id && document.querySelector('[data-contact-pick][data-contact-field="' + inp.id + '"]'); }
	function contactPickShown(p) { return Array.prototype.filter.call(p.querySelectorAll('[data-contact-key]'), function (o) { return !o.hidden; }); }
	function contactPickMark(p, inp, i) {
		var opts = contactPickShown(p);
		opts.forEach(function (o, j) { o.classList.toggle('on', j === i); o.setAttribute('aria-selected', j === i ? 'true' : 'false'); });
		if (opts[i]) { opts[i].scrollIntoView({ block: 'nearest' }); inp.setAttribute('aria-activedescendant', opts[i].id); } else inp.removeAttribute('aria-activedescendant');
	}
	// A pick with a message already typed sends it, as the send button would.
	// Otherwise the link opens the chat.
	function contactPickChoose(inp, o, e) {
		inp.value = o.getAttribute('data-contact-key');
		var f = inp.form, ta = f && f.querySelector('[data-enter-send]');
		if (ta && ta.value.trim()) {
			if (e) e.preventDefault();
			f.requestSubmit();
		} else if (!e) {
			o.click();
		}
	}
	document.addEventListener('input', function (e) {
		var inp = e.target, p = contactPickOf(inp);
		if (!p) return;
		var q = inp.value.trim().toLowerCase(), n = 0;
		p.querySelectorAll('[data-contact-key]').forEach(function (o) {
			o.hidden = q !== '' && o.getAttribute('data-contact-search').indexOf(q) < 0;
			if (!o.hidden) n++;
		});
		p.querySelector('[data-contact-none]').hidden = n > 0;
		contactPickMark(p, inp, -1);
	});
	document.addEventListener('keydown', function (e) {
		var inp = e.target, p = contactPickOf(inp);
		if (!p) return;
		var opts = contactPickShown(p), i = opts.findIndex(function (o) { return o.classList.contains('on'); });
		if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && opts.length) {
			contactPickMark(p, inp, i < 0 ? (e.key === 'ArrowDown' ? 0 : opts.length - 1) : (i + (e.key === 'ArrowDown' ? 1 : opts.length - 1)) % opts.length);
		} else if (e.key === 'Enter' && i >= 0 && !e.isComposing) {
			contactPickChoose(inp, opts[i]);
		} else if (e.key === 'Escape' && i >= 0) {
			contactPickMark(p, inp, -1);
		} else {
			return;
		}
		e.preventDefault();
	});
	document.addEventListener('click', function (e) {
		var o = e.target.closest && e.target.closest('[data-contact-pick] [data-contact-key]');
		if (o) contactPickChoose(document.getElementById(o.closest('[data-contact-pick]').getAttribute('data-contact-field')), o, e);
	});

	// A profile picture that does not load leaves the initials.
	document.addEventListener('error', function (e) {
		if (e.target.matches && e.target.matches('.tg-av img')) e.target.remove();
	}, true);

	// Search filters the list by name, key and last message.
	function filter() {
		var i = document.querySelector('[data-chat-search]'), q = i ? i.value.trim().toLowerCase() : '';
		document.querySelectorAll('#chat-list [data-search]').forEach(function (r) {
			r.hidden = q !== '' && r.getAttribute('data-search').indexOf(q) < 0;
		});
	}
	document.addEventListener('input', function (e) { if (e.target.matches && e.target.matches('[data-chat-search]')) { filter(); folders(); } });

	// Unread badges: this browser keeps when it last saw each conversation.
	// The first visit counts everything as read.
	function seenKey() { return 'ui2-chat-seen-' + root().getAttribute('data-chat-pk'); }
	function seenLoad() {
		var seen = {};
		try { seen = JSON.parse(load(seenKey()) || '{}') || {}; } catch (_) { seen = {}; }
		return seen;
	}
	function inbound(row) { return (row.getAttribute('data-in') || '').split(' ').filter(Boolean).map(Number); }
	// markSeen marks a row read, or unread from its newest message on.
	function markSeen(row, read) {
		var seen = seenLoad(), ins = inbound(row), id = row.getAttribute('data-conv');
		seen[id] = read ? (ins[ins.length - 1] || 0) : (ins.length > 1 ? ins[ins.length - 2] : 0);
		store(seenKey(), JSON.stringify(seen));
	}
	function badges() {
		var r = root();
		if (!r) return;
		var key = seenKey(), raw = load(key), seen = seenLoad(), fresh = raw === null;
		var open = r.getAttribute('data-chat-open'), visible = document.visibilityState === 'visible';
		document.querySelectorAll('#chat-list [data-conv]').forEach(function (row) {
			var id = row.getAttribute('data-conv'), ins = inbound(row);
			var newest = ins.length ? ins[ins.length - 1] : 0;
			if (fresh || (id === open && visible)) seen[id] = Math.max(seen[id] || 0, newest);
			var n = ins.filter(function (t) { return t > (seen[id] || 0); }).length, b = row.querySelector('[data-badge]');
			if (b) { b.textContent = n > 99 ? '99+' : String(n); b.hidden = n === 0; }
			var at = row.querySelector('[data-at-badge]');
			if (at) at.hidden = !(row.getAttribute('data-at') || '').split(' ').filter(Boolean).some(function (t) { return Number(t) > (seen[id] || 0); });
		});
		store(key, JSON.stringify(seen));
		titleCount();
	}
	// titleCount puts the number of unread chats in the browser tab.
	function titleCount() {
		var n = Array.prototype.filter.call(document.querySelectorAll('#chat-list [data-conv]:not([data-muted])'), unreadRow).length;
		var t = document.title.replace(/^\(\d+\) /, '');
		document.title = n ? '(' + n + ') ' + t : t;
	}
	document.addEventListener('visibilitychange', function () { badges(); folders(); });

	// Folders: All, Direct, Groups and Unread filter the list in this
	// browser, and each tab counts its unread chats. A search looks in all.
	function folderKey() { return 'ui2-chat-folder-' + root().getAttribute('data-chat-pk'); }
	function unreadRow(row) {
		var b = row.querySelector('[data-badge]'), at = row.querySelector('[data-at-badge]');
		return !!((b && !b.hidden) || (at && !at.hidden));
	}
	function inFolder(row, f) {
		if (f === 'unread') return unreadRow(row) || row.classList.contains('active');
		return f === 'all' || row.getAttribute('data-kind') === f;
	}
	function folders() {
		var r = root();
		if (!r) return;
		var f = load(folderKey()) || 'all', rows = document.querySelectorAll('#chat-list [data-conv]'), shown = 0;
		var s = document.querySelector('[data-chat-search]'), searching = !!(s && s.value.trim());
		r.querySelectorAll('[data-folder]').forEach(function (t) {
			var id = t.getAttribute('data-folder'), n = 0, c = t.querySelector('[data-folder-count]');
			t.classList.toggle('on', id === f);
			t.setAttribute('aria-selected', id === f ? 'true' : 'false');
			rows.forEach(function (row) { if (id !== 'unread' && inFolder(row, id) && unreadRow(row)) n++; });
			if (id === 'unread') rows.forEach(function (row) { if (unreadRow(row)) n++; });
			if (c) { c.textContent = n > 99 ? '99+' : String(n); c.hidden = n === 0; }
		});
		rows.forEach(function (row) {
			var out = !searching && !inFolder(row, f);
			row.classList.toggle('folded', out);
			if (!out && !row.hidden) shown++;
		});
		var e = document.querySelector('#chat-list [data-folder-empty]');
		if (e) e.hidden = shown > 0;
	}
	document.addEventListener('click', function (e) {
		var t = e.target.closest && e.target.closest('[data-folder]');
		if (!t || !root()) return;
		store(folderKey(), t.getAttribute('data-folder'));
		folders();
	});

	// The row menu: a right click, the menu key or a long press on a row.
	var menuRow = null, pressTimer = 0, pressed = false;
	function menu() { return document.getElementById('chat-row-menu'); }
	function menuClose() {
		var m = menu();
		if (m) m.hidden = true;
		menuRow = null;
	}
	function menuOpen(row, x, y) {
		var m = menu();
		if (!m) return;
		var flags = { any: true }, role = row.getAttribute('data-role');
		flags[row.getAttribute('data-kind')] = true;
		flags[row.hasAttribute('data-pinned') ? 'pinned' : 'unpinned'] = true;
		flags[row.hasAttribute('data-muted') ? 'muted' : 'unmuted'] = true;
		flags[unreadRow(row) ? 'unread' : 'read'] = true;
		if (role) flags[role] = true;
		m.querySelectorAll('[data-show]').forEach(function (b) { b.hidden = !flags[b.getAttribute('data-show')]; });
		menuRow = row;
		m.hidden = false;
		m.style.left = Math.max(4, Math.min(x, window.innerWidth - m.offsetWidth - 4)) + 'px';
		m.style.top = Math.max(4, Math.min(y, window.innerHeight - m.offsetHeight - 4)) + 'px';
		var first = m.querySelector('[data-show]:not([hidden])');
		if (first) first.focus();
	}
	document.addEventListener('contextmenu', function (e) {
		var row = e.target.closest && e.target.closest('#chat-list [data-conv]');
		if (!row) return;
		e.preventDefault();
		var x = e.clientX, y = e.clientY;
		if (!x && !y) { var b = row.getBoundingClientRect(); x = b.left + 24; y = b.bottom - 8; }
		menuOpen(row, x, y);
	});
	document.addEventListener('touchstart', function (e) {
		var row = e.target.closest && e.target.closest('#chat-list [data-conv]');
		if (!row || e.touches.length !== 1) return;
		var t = e.touches[0];
		pressed = false;
		clearTimeout(pressTimer);
		pressTimer = setTimeout(function () {
			pressed = true;
			if (navigator.vibrate) navigator.vibrate(10);
			menuOpen(row, t.clientX, t.clientY);
		}, 500);
	}, { passive: true });
	['touchend', 'touchmove', 'touchcancel'].forEach(function (n) {
		document.addEventListener(n, function () { clearTimeout(pressTimer); }, { passive: true });
	});
	document.addEventListener('click', function (e) {
		if (pressed && e.target.closest && e.target.closest('#chat-list [data-conv]')) { e.preventDefault(); e.stopPropagation(); pressed = false; }
	}, true);
	function openVals() {
		var r = root(), id = r.getAttribute('data-chat-open');
		return r.getAttribute('data-chat-mode') === 'groups' ? { mode: 'groups', group: id } : { mode: 'dm', peer: id };
	}
	function post(url, values, target) {
		if (window.htmx) window.htmx.ajax('POST', url, { values: values, target: target || document.body, swap: target ? 'outerHTML' : 'none' });
	}
	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		var b = e.target.closest('#chat-row-menu [data-ctx]');
		if (!b) {
			if (menuRow && !e.target.closest('#chat-row-menu')) menuClose();
			return;
		}
		var row = menuRow, act = b.getAttribute('data-ctx'), base = root().getAttribute('data-chat-base'), v = openVals();
		menuClose();
		if (!row) return;
		var id = row.getAttribute('data-conv');
		switch (act) {
		case 'tab':
			window.open(row.href, '_blank', 'noopener');
			return;
		case 'read': case 'unread':
			markSeen(row, act === 'read');
			badges();
			folders();
			return;
		case 'pin': case 'unpin':
			v.key = id;
			v.pinned = act === 'pin' ? '1' : '0';
			post(base + '/pin', v, '#chat-list');
			return;
		case 'mute': case 'unmute':
			v.key = id;
			v.muted = act === 'mute' ? '1' : '0';
			v.list = '1';
			post(base + '/notify', v, '#chat-list');
			return;
		}
		var q = b.getAttribute('data-confirm');
		if (q && !window.confirm(q)) return;
		post(base + '/' + act, row.getAttribute('data-kind') === 'group' ? { group: id } : { peer: id }, null);
	});
	document.addEventListener('keydown', function (e) {
		var m = menu();
		if (!m || m.hidden) return;
		var items = Array.prototype.filter.call(m.querySelectorAll('[data-show]'), function (b) { return !b.hidden; });
		var i = items.indexOf(document.activeElement);
		if (e.key === 'Escape') { menuClose(); e.preventDefault(); e.stopPropagation(); return; }
		if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
		e.preventDefault();
		var n = items[(i + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length];
		if (n) n.focus();
	}, true);
	window.addEventListener('resize', menuClose);
	function listScroll(e) { return e.target && (e.target.id === 'chat-log' || e.target.id === 'chat-list'); }
	document.addEventListener('scroll', function (e) { if (menuRow && listScroll(e)) menuClose(); }, true);

	// Ctrl+K or Ctrl+F searches the chats, and a click outside an open
	// header menu closes it.
	document.addEventListener('keydown', function (e) {
		if (!root() || !(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || (e.key !== 'k' && e.key !== 'f')) return;
		var s = document.querySelector('[data-chat-search]');
		if (!s || !s.offsetParent) return;
		e.preventDefault();
		s.focus();
		s.select();
	});
	document.addEventListener('click', function (e) {
		if (!root() || !e.target.closest) return;
		document.querySelectorAll('.tg details.tg-pop[open]').forEach(function (d) { if (!d.contains(e.target)) d.removeAttribute('open'); });
	});

	// Delivery ticks and new messages arrive on skychat's event stream,
	// through the hypervisor's proxy, as the Angular tab reads them.
	var ticks = {}, es = null, poke = 0;
	function applyTicks() {
		document.querySelectorAll('[data-tick]').forEach(function (t) {
			var m = t.closest('[data-msg]'), s = m && ticks[m.getAttribute('data-msg')];
			t.textContent = s ? 'done_all' : 'done';
			t.classList.toggle('read', s === 'read');
			t.title = t.getAttribute('data-' + (s || 'sent')) || '';
		});
	}
	// streamAbout says whether event d is about the open chat. Events for
	// other chats reach the list through the log's poll.
	function streamAbout(d) {
		var r = root(), open = r && r.getAttribute('data-chat-open');
		if (!open) return false;
		if (r.getAttribute('data-chat-mode') === 'groups') return d.group_id === open;
		if (d.group_id) return false;
		if (d.channel === 'file-ready' || d.channel === 'file-refused') {
			var l = log();
			return !!(l && d.file_id && l.innerHTML.indexOf(d.file_id) >= 0);
		}
		return d.sender === open || d.to === open || d.peer === open;
	}
	// pairNews shows a pairing request, or the answer to one, and refreshes
	// what lists the pairings.
	function pairNews(d) {
		var r = root(), msg = r && r.getAttribute('data-pair-' + d.event), t = document.getElementById('toast');
		if (window.htmx) window.htmx.trigger(document.body, 'chat:pairs');
		if (!msg || !t) return;
		t.textContent = msg;
		t.className = 'show';
		clearTimeout(pairNews.timer);
		pairNews.timer = setTimeout(function () { t.className = ''; }, 8000);
	}
	function stream() {
		var r = root();
		if (!r || es || !window.EventSource) return;
		var conn = r.querySelector('[data-chat-conn]');
		function state(on) {
			if (!conn) return;
			conn.hidden = false;
			conn.classList.toggle('on', on);
			conn.title = conn.getAttribute(on ? 'data-on' : 'data-off');
		}
		es = new EventSource('api/visors/' + r.getAttribute('data-chat-pk') + '/skychat/proxy/sse');
		es.onopen = function () { state(true); };
		es.onerror = function () { state(false); };
		es.onmessage = function (ev) {
			var d;
			try { d = JSON.parse(ev.data); } catch (_) { return; }
			if (!d || typeof d !== 'object') return;
			document.dispatchEvent(new CustomEvent('chat:event', { detail: d }));
			if (d.channel === 'dm-status') {
				if ((d.status === 'received' || d.status === 'read') && d.id && ticks[d.id] !== 'read') { ticks[d.id] = d.status; applyTicks(); return; }
				if (d.status !== 'deleted') return;
			}
			if (d.channel === 'pair-invite') pairNews(d);
			if (!log() && d.channel !== 'dm-status' && window.htmx) window.htmx.trigger(document.body, 'chat:list');
			if (!streamAbout(d)) return;
			clearTimeout(poke);
			poke = setTimeout(function () { if (window.htmx) window.htmx.trigger(document.body, 'chat:new'); }, 250);
		};
	}

	// The side panel takes a history entry, so Back closes it before it
	// leaves the chat, and so do Escape and its close button.
	function panel() { return document.getElementById('chat-info'); }
	function panelOpen() { var p = panel(); return !!(p && p.children.length); }
	function panelClear() { var p = panel(); if (p) { p.innerHTML = ''; p.classList.remove('open'); } }
	function panelClose() {
		if (history.state && history.state.tgPanel) history.back();
		else panelClear();
	}
	document.addEventListener('htmx:afterSettle', function () {
		if (panelOpen() && !(history.state && history.state.tgPanel)) history.pushState({ tgPanel: true }, '');
	});
	window.addEventListener('popstate', function () { if (panelOpen()) panelClear(); });
	document.addEventListener('click', function (e) {
		if (!e.target.closest || !e.target.closest('[data-clear="#chat-info"]')) return;
		e.preventDefault();
		e.stopPropagation();
		panelClose();
	}, true);
	// A click outside the panel closes it, unless it opens another panel or
	// lands in a menu or dialog.
	document.addEventListener('click', function (e) {
		var t = e.target;
		if (!panelOpen() || !t.closest || !t.isConnected) return;
		if (t.closest('#chat-info, [hx-target="#chat-info"], .tg-ctx, dialog, details, .toast')) return;
		panelClose();
	});

	function replyCancel(f) {
		f.querySelector('[data-reply-input]').value = '';
		f.querySelector('[data-reply-show]').hidden = true;
	}
	// replyStep moves the reply target to the message before or after it,
	// from the newest, as Up and Down do in an empty composer.
	function replyStep(ta, up) {
		var f = ta.form, bs = Array.prototype.slice.call(document.querySelectorAll('#chat-log [data-reply]'));
		var cur = f.querySelector('[data-reply-input]').value;
		var i = bs.findIndex(function (b) { return b.getAttribute('data-reply') === cur; });
		if (!up && i < 0) return false;
		i = up ? (i < 0 ? bs.length - 1 : Math.max(0, i - 1)) : i + 1;
		if (i >= bs.length) { replyCancel(f); return true; }
		if (!bs[i]) return false;
		bs[i].click();
		var m = bs[i].closest('.tg-msg');
		if (m) {
			m.scrollIntoView({ block: 'nearest' });
			m.classList.add('flash');
			setTimeout(function () { m.classList.remove('flash'); }, 600);
		}
		return true;
	}
	// escape closes the innermost thing open: a header menu, the side panel,
	// a reply, the search, then the chat itself. A draft is never dropped.
	function escape() {
		var d = document.querySelector('.tg details[open]');
		if (d) { d.removeAttribute('open'); return true; }
		if (panelOpen()) { panelClose(); return true; }
		if (selecting()) { selectEnd(); return true; }
		var f = document.getElementById('chat-form'), a = document.activeElement;
		if (f && f.querySelector('[data-reply-input]').value) { replyCancel(f); return true; }
		var s = document.querySelector('[data-chat-search]');
		if (s && (a === s || s.value)) {
			s.value = '';
			s.dispatchEvent(new Event('input', { bubbles: true }));
			s.dispatchEvent(new Event('search', { bubbles: true }));
			s.blur();
			return true;
		}
		if (a && a.matches && a.matches('[data-enter-send]') && a.value) { a.blur(); return true; }
		if (a && a !== document.body && !(a.matches && a.matches('[data-enter-send], .tg-log, .tg-row'))) return false;
		var back = document.querySelector('.tg.thread-open .tg-back');
		if (back) { window.location.href = ui2EmbedHref(back.href); return true; }
		return false;
	}
	document.addEventListener('keydown', function (e) {
		if (!root() || e.defaultPrevented || e.isComposing || document.querySelector('dialog[open]')) return;
		var t = e.target;
		if (e.key === 'Escape' && !e.ctrlKey && !e.altKey && !e.metaKey) {
			if (escape()) e.preventDefault();
			return;
		}
		if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
		if (e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey) {
			var rows = Array.prototype.filter.call(document.querySelectorAll('#chat-list [data-conv]'), function (r) { return r.offsetParent; });
			var i = rows.findIndex(function (r) { return r.classList.contains('active'); });
			var n = i < 0 ? rows[0] : rows[i + (e.key === 'ArrowDown' ? 1 : -1)];
			if (n) { e.preventDefault(); window.location.href = ui2EmbedHref(n.href); }
			return;
		}
		if (!e.ctrlKey && !e.metaKey && !e.shiftKey && t.matches && t.matches('[data-enter-send]') && t.value === '' && replyStep(t, e.key === 'ArrowUp')) e.preventDefault();
	});

	// Swipe right on a phone closes the side panel, else goes back to the list.
	var narrow = window.matchMedia ? window.matchMedia('(max-width: 760px)') : { matches: false }, swipe = null;
	document.addEventListener('touchstart', function (e) {
		swipe = null;
		if (!narrow.matches || e.touches.length !== 1 || !e.target.closest || e.target.closest('textarea, input, select, .tg-pop-body, .tg-ctx')) return;
		var el = panelOpen() && e.target.closest('#chat-info') ? panel() : e.target.closest('.tg.thread-open .tg-main');
		if (!el) return;
		swipe = { el: el, x: e.touches[0].clientX, y: e.touches[0].clientY, dx: 0, on: false };
	}, { passive: true });
	document.addEventListener('touchmove', function (e) {
		if (!swipe) return;
		var dx = e.touches[0].clientX - swipe.x, dy = e.touches[0].clientY - swipe.y;
		if (!swipe.on) {
			if (Math.abs(dy) > 12 && Math.abs(dy) > Math.abs(dx)) { swipe = null; return; }
			if (dx < 12) return;
			swipe.on = true;
			swipe.el.style.transition = 'none';
		}
		swipe.dx = Math.max(0, dx);
		swipe.el.style.transform = 'translateX(' + swipe.dx + 'px)';
	}, { passive: true });
	document.addEventListener('touchend', function () {
		if (!swipe || !swipe.on) { swipe = null; return; }
		var s = swipe, done = s.dx > Math.min(100, s.el.offsetWidth * 0.3);
		swipe = null;
		s.el.style.transition = 'transform 0.18s ease-out';
		s.el.style.transform = done ? 'translateX(100%)' : '';
		if (!done) return;
		setTimeout(function () {
			if (s.el.id === 'chat-info') { s.el.style.transform = ''; s.el.style.transition = ''; panelClose(); return; }
			var back = document.querySelector('.tg.thread-open .tg-back');
			if (back) window.location.href = ui2EmbedHref(back.href);
		}, 180);
	});

	// Messages: a right click, or a tap on a touch screen, opens a message's menu, and
	// Select picks several to copy, forward or delete together.
	function msgText(m) {
		var t = m.querySelector('.tg-text:not(.tg-deleted)');
		if (!t) return '';
		var c = t.cloneNode(true);
		c.querySelectorAll('.tg-meta').forEach(function (x) { x.remove(); });
		return c.textContent.trim();
	}
	function flash() {
		var t = document.getElementById('toast');
		if (!t) return;
		t.textContent = '✓';
		t.className = 'show';
		setTimeout(function () { t.className = ''; }, 1500);
	}
	function copyText(s) { if (s && navigator.clipboard) navigator.clipboard.writeText(s).then(flash); }
	var menuMsg = null, msgPressed = false;
	function msgMenu() { return document.getElementById('chat-msg-menu'); }
	function msgMenuClose() {
		var m = msgMenu();
		if (m) m.hidden = true;
		menuMsg = null;
	}
	function msgMenuOpen(msg, x, y) {
		var m = msgMenu();
		if (!m) return;
		var flags = { any: true };
		if (msgText(msg)) flags.text = true;
		msg.querySelectorAll('[data-act]').forEach(function (b) { flags[b.getAttribute('data-act')] = true; });
		m.querySelectorAll('[data-show]').forEach(function (b) { b.hidden = !flags[b.getAttribute('data-show')]; });
		menuMsg = msg;
		m.hidden = false;
		m.style.left = Math.max(4, Math.min(x, window.innerWidth - m.offsetWidth - 4)) + 'px';
		m.style.top = Math.max(4, Math.min(y, window.innerHeight - m.offsetHeight - 4)) + 'px';
		var first = m.querySelector('[data-show]:not([hidden])');
		if (first) first.focus();
	}
	function msgAt(t) { return t.closest && t.closest('#chat-log .tg-msg[data-msg]:not([data-msg=""])'); }
	// On a touch screen a tap opens the menu, as in Telegram's phone app, and
	// a long press is left to the browser, which selects text with it.
	var touchLast = false, msgTap = null;
	document.addEventListener('pointerdown', function (e) { touchLast = e.pointerType === 'touch'; }, { passive: true, capture: true });
	document.addEventListener('contextmenu', function (e) {
		var msg = msgAt(e.target);
		if (!msg || touchLast || selecting() || String(window.getSelection())) return;
		e.preventDefault();
		var x = e.clientX, y = e.clientY;
		if (!x && !y) { var b = msg.getBoundingClientRect(); x = b.left + 24; y = b.top + 24; }
		msgMenuOpen(msg, x, y);
	});
	function msgTapTarget(msg, t) {
		var c = t.closest && t.closest('a, button, input, textarea, select, label, img, video, audio, canvas, summary, [hx-get], [hx-post], [data-act]');
		return !(c && msg.contains(c));
	}
	document.addEventListener('touchstart', function (e) {
		var msg = e.touches.length === 1 && msgAt(e.target);
		msgPressed = false;
		msgTap = null;
		if (!msg || selecting() || !msgTapTarget(msg, e.target)) return;
		var t = e.touches[0];
		msgTap = { msg: msg, x: t.clientX, y: t.clientY, at: Date.now() };
	}, { passive: true });
	document.addEventListener('touchmove', function (e) {
		if (!msgTap) return;
		var t = e.touches[0];
		if (Math.abs(t.clientX - msgTap.x) > 10 || Math.abs(t.clientY - msgTap.y) > 10) msgTap = null;
	}, { passive: true });
	document.addEventListener('touchcancel', function () { msgTap = null; }, { passive: true });
	document.addEventListener('touchend', function () {
		var tap = msgTap;
		msgTap = null;
		if (!tap || Date.now() - tap.at > 400 || String(window.getSelection())) return;
		msgPressed = true;
		if (menuMsg) { msgMenuClose(); return; }
		msgMenuOpen(tap.msg, tap.x, tap.y);
	}, { passive: true });
	document.addEventListener('keydown', function (e) {
		var m = msgMenu();
		if (!m || m.hidden) return;
		var items = Array.prototype.filter.call(m.querySelectorAll('[data-show]'), function (b) { return !b.hidden; });
		var i = items.indexOf(document.activeElement);
		if (e.key === 'Escape') { msgMenuClose(); e.preventDefault(); e.stopPropagation(); return; }
		if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
		e.preventDefault();
		var n = items[(i + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length];
		if (n) n.focus();
	}, true);
	window.addEventListener('resize', msgMenuClose);
	document.addEventListener('scroll', function (e) { if (menuMsg && listScroll(e)) msgMenuClose(); }, true);
	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		if (msgPressed && msgAt(e.target)) { e.preventDefault(); e.stopPropagation(); msgPressed = false; return; }
		var b = e.target.closest('#chat-msg-menu [data-msg-act]');
		if (!b) {
			if (menuMsg && !e.target.closest('#chat-msg-menu')) msgMenuClose();
			return;
		}
		var msg = menuMsg, act = b.getAttribute('data-msg-act');
		msgMenuClose();
		if (!msg) return;
		switch (act) {
		case 'copy': copyText(msgText(msg)); return;
		case 'forward': fwdOpen([msgText(msg)]); return;
		case 'save': post(root().getAttribute('data-chat-base') + '/forward', { kind: 'dm', to: root().getAttribute('data-chat-pk'), text: [msgText(msg)], stay: '1' }, null); return;
		case 'select': selectStart(msg); return;
		}
		var own = msg.querySelector('[data-act="' + act + '"]');
		if (own) own.click();
	}, true);

	var picked = {};
	function selecting() { var r = root(); return !!(r && r.classList.contains('selecting')); }
	function bar() { return document.querySelector('[data-selbar]'); }
	function selected() {
		return Array.prototype.filter.call(document.querySelectorAll('#chat-log .tg-msg[data-msg]'), function (m) { return picked[m.getAttribute('data-msg')]; });
	}
	function selectSync() {
		var s = selected(), b = bar();
		if (!b || !s.length) { selectEnd(); return; }
		var n = b.querySelector('[data-sel-count]'), text = s.some(msgText);
		n.textContent = n.getAttribute('data-fmt').replace('#', s.length);
		document.querySelectorAll('#chat-log .tg-msg[data-msg]').forEach(function (m) { m.classList.toggle('selected', !!picked[m.getAttribute('data-msg')]); });
		b.querySelector('[data-sel="delete"]').hidden = !s.every(function (m) { return m.querySelector('[data-act="delete"], [data-act="unsend"]'); });
		var fg = b.querySelector('[data-sel="forget"]');
		if (fg) fg.hidden = !s.every(function (m) { return m.querySelector('[data-act="forget"]'); });
		b.querySelector('[data-sel="copy"]').hidden = !text;
		b.querySelector('[data-sel="forward"]').hidden = !text;
	}
	function selectStart(msg) {
		var b = bar();
		if (!b) return;
		picked = {};
		picked[msg.getAttribute('data-msg')] = true;
		root().classList.add('selecting');
		b.hidden = false;
		selectSync();
	}
	function selectEnd() {
		var r = root(), b = bar();
		picked = {};
		if (r) r.classList.remove('selecting');
		if (b) b.hidden = true;
		document.querySelectorAll('#chat-log .tg-msg.selected').forEach(function (m) { m.classList.remove('selected'); });
	}
	document.addEventListener('htmx:afterSettle', function () { if (selecting()) selectSync(); });
	document.addEventListener('click', function (e) {
		if (!selecting() || !e.target.closest) return;
		var msg = msgAt(e.target);
		if (!msg) return;
		e.preventDefault();
		e.stopPropagation();
		var id = msg.getAttribute('data-msg');
		if (picked[id]) delete picked[id];
		else picked[id] = true;
		selectSync();
	}, true);
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-selbar] [data-sel]');
		if (!b) return;
		var s = selected(), act = b.getAttribute('data-sel'), base = root().getAttribute('data-chat-base'), v = openVals();
		var texts = s.map(msgText).filter(Boolean);
		switch (act) {
		case 'cancel': selectEnd(); return;
		case 'copy': copyText(texts.join('\n\n')); return;
		case 'forward': fwdOpen(texts); return;
		}
		var q = b.getAttribute('data-confirm');
		if (q && !window.confirm(q)) return;
		if (v.mode === 'groups') {
			v.ts = s.map(function (m) { return m.getAttribute('data-ts'); });
			post(base + '/groups/unsend', v, '#chat-log');
		} else {
			v.id = s.map(function (m) { return m.getAttribute('data-msg'); });
			post(base + (act === 'forget' ? '/forget-message' : '/delete'), v, '#chat-log');
		}
		selectEnd();
	});

	// Join: the list header, the pencil menu and the empty view open the join
	// dialog.
	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		var d = document.getElementById('chat-join');
		if (!d || !d.showModal) return;
		if (e.target.closest('[data-join-open]')) {
			document.querySelectorAll('.tg details.tg-pop[open]').forEach(function (p) { p.removeAttribute('open'); });
			if (!d.open) d.showModal();
			d.querySelector('[data-join-input]').focus();
		} else if (e.target.closest('[data-join-close]') || e.target === d) {
			d.close();
		}
	});

	// Forward: pick a chat in the dialog, and the texts go there as forwards.
	var fwdTexts = [];
	function fwd() { return document.getElementById('chat-forward'); }
	function fwdFilter() {
		var d = fwd(), q = d.querySelector('[data-fwd-search]').value.trim().toLowerCase();
		d.querySelectorAll('[data-fwd-to]').forEach(function (r) { r.hidden = q !== '' && r.getAttribute('data-search').indexOf(q) < 0; });
	}
	function fwdOpen(texts) {
		var d = fwd();
		fwdTexts = texts.filter(Boolean);
		if (!d || !d.showModal || !fwdTexts.length) return;
		d.querySelector('[data-fwd-search]').value = '';
		fwdFilter();
		d.showModal();
		d.querySelector('[data-fwd-search]').focus();
	}
	document.addEventListener('input', function (e) { if (e.target.matches && e.target.matches('[data-fwd-search]')) fwdFilter(); });
	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		var d = fwd();
		if (!d) return;
		if (e.target.closest('[data-fwd-close]') || e.target === d) { d.close(); return; }
		var r = e.target.closest('[data-fwd-to]');
		if (!r || !fwdTexts.length) return;
		d.close();
		post(root().getAttribute('data-chat-base') + '/forward', { kind: r.getAttribute('data-fwd-kind'), to: r.getAttribute('data-fwd-to'), text: fwdTexts }, null);
		if (selecting()) selectEnd();
	});

	function settle() {
		if (!root()) return;
		document.querySelectorAll('.tg-av img').forEach(function (i) { if (i.complete && !i.naturalWidth) i.remove(); });
		fit();
		place();
		filter();
		badges();
		folders();
		applyTicks();
		stream();
	}
	document.addEventListener('htmx:afterSettle', settle);
	document.addEventListener('DOMContentLoaded', settle);
	window.addEventListener('load', function () { first = true; settle(); });
})();

// Chat files and the settings' extras: the attach button, a drop or a paste
// on the open chat sends files through skychat's /send-file, an archive
// file goes to /import, and the browser notifies new messages while the page
// is hidden, once the operator turns that on.
(function () {
	'use strict';
	function root() { return document.querySelector('[data-chat]'); }
	function api(rest) { return 'api/visors/' + root().getAttribute('data-chat-pk') + '/skychat/proxy/' + rest; }
	function toast(msg, isErr) {
		var t = document.getElementById('toast');
		if (!t) return;
		t.textContent = msg;
		t.className = 'show' + (isErr ? ' err' : '');
		clearTimeout(toast.timer);
		toast.timer = setTimeout(function () { t.className = ''; }, 4000);
	}
	function failed(msg) {
		var f = document.body.getAttribute('data-failed');
		return f ? f.replace('{{ error }}', msg) : msg;
	}
	// write posts body to the skychat API with the hypervisor's CSRF token,
	// which the skychat app answers with an empty one.
	function write(rest, body, type) {
		return fetch('api/csrf', { credentials: 'same-origin' })
			.then(function (r) { return r.json(); })
			.then(function (j) {
				var h = { 'X-CSRF-Token': j.csrf_token || '' };
				if (type) h['Content-Type'] = type;
				return fetch(api(rest), { method: 'POST', credentials: 'same-origin', headers: h, body: body });
			})
			.then(function (r) {
				if (r.ok) return r.text();
				return r.text().then(function (t) { throw new Error(t.trim() || r.statusText); });
			});
	}
	// target is the open chat's form field naming where a file goes.
	function target() {
		var f = document.getElementById('chat-form');
		if (!f) return null;
		var g = f.querySelector('input[name=group]'), to = f.querySelector('input[name=to][type=hidden]');
		if (g && g.value) return ['group', g.value];
		if (to && to.value === root().getAttribute('data-chat-pk')) return ['local', '1'];
		if (to && to.value) return ['pk', to.value];
		return null;
	}
	function send(files) {
		var t = target(), input = document.querySelector('[data-attach-input]');
		if (!t || !files || !files.length) return;
		Array.prototype.forEach.call(files, function (file) {
			var fd = new FormData();
			fd.append(t[0], t[1]);
			fd.append('file', file, file.name);
			if (input) toast((input.getAttribute('data-sending') || '#').replace('#', file.name), false);
			write('send-file', fd)
				.then(function () { if (window.htmx) window.htmx.trigger(document.body, 'chat:new'); })
				.catch(function (err) { toast(failed(err.message), true); });
		});
	}
	window.ui2ChatSendFiles = send;
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-attach]');
		if (!b) return;
		var i = b.parentNode.querySelector('[data-attach-input]');
		if (i) i.click();
	});
	document.addEventListener('change', function (e) {
		var i = e.target;
		if (i.matches && i.matches('[data-attach-input]')) {
			send(i.files);
			i.value = '';
		} else if (i.matches && i.matches('[data-import-input]') && i.files.length) {
			i.files[0].text()
				.then(function (body) { return write('import', body, 'application/json'); })
				.then(function () { toast(i.getAttribute('data-done') || 'ok', false); })
				.catch(function (err) { toast(failed(err.message), true); })
				.then(function () { i.value = ''; });
		} else if (i.matches && i.matches('[data-browser-notify]')) {
			notifyToggle(i);
		}
	});
	function dropZone(e) { return e.target.closest && e.target.closest('.tg-main') && target(); }
	document.addEventListener('dragover', function (e) {
		if (!dropZone(e) || !e.dataTransfer || Array.prototype.indexOf.call(e.dataTransfer.types || [], 'Files') < 0) return;
		e.preventDefault();
		e.target.closest('.tg-main').classList.add('tg-drop');
	});
	document.addEventListener('dragleave', function (e) {
		var m = e.target.closest && e.target.closest('.tg-main');
		if (m && !m.contains(e.relatedTarget)) m.classList.remove('tg-drop');
	});
	document.addEventListener('drop', function (e) {
		if (!dropZone(e) || !e.dataTransfer || !e.dataTransfer.files.length) return;
		e.preventDefault();
		e.target.closest('.tg-main').classList.remove('tg-drop');
		send(e.dataTransfer.files);
	});
	document.addEventListener('paste', function (e) {
		var ta = e.target.closest && e.target.closest('#chat-form textarea');
		if (!ta || !e.clipboardData || !e.clipboardData.files.length) return;
		e.preventDefault();
		send(e.clipboardData.files);
	});

	// Browser notifications, kept per visor in this browser.
	function notifyKey() { var r = root(); return 'ui2-chat-notify-' + (r ? r.getAttribute('data-chat-pk') : ''); }
	function notifyOn() {
		try { return localStorage.getItem(notifyKey()) === '1' && window.Notification && Notification.permission === 'granted'; } catch (_) { return false; }
	}
	function notifyToggle(box) {
		var set = function (on) { try { localStorage.setItem(notifyKey(), on ? '1' : '0'); } catch (_) { /* private mode */ } box.checked = on; };
		if (!box.checked || !window.Notification) { set(false); notifyLease(true); return; }
		Notification.requestPermission().then(function (p) {
			set(p === 'granted');
			notifyLease(true);
			if (p !== 'granted') toast(box.getAttribute('data-denied') || p, true);
		});
	}
	function notifyShow() {
		document.querySelectorAll('[data-browser-notify]').forEach(function (b) { b.checked = notifyOn(); });
	}
	// While the browser notifies, skychat holds back its OS notification
	// (cmd/apps/skychat/commands/osnotify.go, a 45 s lease).
	function notifyLease(toggled) {
		var r = root();
		if (!r || (!toggled && !notifyOn())) return;
		write('notify-capable', JSON.stringify({ capable: notifyOn() }), 'application/json').catch(function () { /* an older skychat */ });
	}
	setInterval(function () { notifyLease(false); }, 30000);
	document.addEventListener('htmx:afterSettle', notifyShow);
	document.addEventListener('DOMContentLoaded', notifyShow);
	document.addEventListener('chat:event', function (e) {
		var d = e.detail, r = root();
		if (!r || !notifyOn() || document.visibilityState === 'visible') return;
		var text = d.text || d.message, from = d.sender || d.from || d.peer || '';
		if (d.channel === 'pair-invite') text = r.getAttribute('data-pair-' + d.event);
		if (!text || d.dir === 'out' || from === r.getAttribute('data-chat-pk')) return;
		if (d.channel && ['dm', 'group', 'pair', 'pair-invite'].indexOf(d.channel) < 0) return;
		var id = d.group_id || from, row = document.querySelector('#chat-list [data-conv="' + CSS.escape(id) + '"]');
		if (row && row.hasAttribute('data-muted')) return;
		var name = row && row.querySelector('.tg-name');
		try {
			var n = new Notification(name ? name.textContent.trim() : id, { body: String(text).slice(0, 140), tag: id });
			n.onclick = function () { window.focus(); n.close(); if (row) location.href = row.href; };
		} catch (_) { /* a browser without page notifications */ }
	});
})();

// Chat panels, QR codes, scanning, recorded messages and the ringback
// tone. A panel loads into one dialog. Recordings go out as files through
// the attach path. The ringback plays while a call we placed rings.
(function () {
	'use strict';
	function root() { return document.querySelector('[data-chat]'); }
	function toast(msg, isErr) {
		var t = document.getElementById('toast');
		if (!t) return;
		t.textContent = msg;
		t.className = 'show' + (isErr ? ' err' : '');
		clearTimeout(toast.timer);
		toast.timer = setTimeout(function () { t.className = ''; }, 4000);
	}
	function api(rest) { return 'api/visors/' + root().getAttribute('data-chat-pk') + '/skychat/proxy/' + rest; }
	function write(url, method, body, type) {
		return fetch('api/csrf', { credentials: 'same-origin' })
			.then(function (r) { return r.json(); })
			.then(function (j) {
				var h = { 'X-CSRF-Token': j.csrf_token || '' };
				if (type) h['Content-Type'] = type;
				return fetch(url, { method: method, credentials: 'same-origin', headers: h, body: body });
			})
			.then(function (r) {
				if (r.ok) return r;
				return r.text().then(function (t) {
					var e = new Error(t.trim() || r.statusText);
					e.status = r.status;
					throw e;
				});
			});
	}

	// Panels.
	document.addEventListener('click', function (e) {
		if (!e.target.closest) return;
		var d = document.getElementById('chat-panel');
		if (!d || !d.showModal) return;
		if (e.target.closest('[data-panel-open]')) {
			document.querySelectorAll('.tg details.tg-pop[open]').forEach(function (p) { p.removeAttribute('open'); });
			if (!d.open) d.showModal();
		} else if (e.target.closest('[data-panel-close]') || e.target === d) {
			d.close();
			var j = document.getElementById('chat-join');
			if (j && j.open && e.target.closest('[data-panel-close][hx-post]')) j.close();
		}
	});

	// QR codes: a canvas names its text, and qr.js draws it.
	function qrs() {
		if (!window.ui2QR) return;
		document.querySelectorAll('canvas[data-qr]:not([data-qr-done])').forEach(function (c) {
			c.setAttribute('data-qr-done', '');
			if (!window.ui2QR.draw(c, c.getAttribute('data-qr'))) {
				var p = document.createElement('p');
				p.className = 'small dim';
				p.textContent = c.getAttribute('data-qr-long') || '';
				c.replaceWith(p);
			}
		});
	}
	document.addEventListener('htmx:afterSettle', qrs);
	document.addEventListener('DOMContentLoaded', qrs);
	document.addEventListener('toggle', qrs, true);

	// Scanning: the Android app lends a decoder, Chrome on Android, macOS and
	// ChromeOS has BarcodeDetector, and every other browser posts frames to
	// chat/scan, which the visor decodes.
	function frameDetector(decode) {
		var cv = document.createElement('canvas'), busy = false;
		return { detect: function (src) {
			var w = src.videoWidth || src.width, h = src.videoHeight || src.height;
			if (busy || !w || !h) return Promise.resolve([]);
			var s = Math.min(1, 640 / Math.max(w, h));
			cv.width = Math.round(w * s); cv.height = Math.round(h * s);
			cv.getContext('2d').drawImage(src, 0, 0, cv.width, cv.height);
			busy = true;
			return Promise.resolve(decode(cv)).then(function (text) {
				busy = false;
				return text ? [{ rawValue: text }] : [];
			}, function (err) { busy = false; throw err; });
		} };
	}
	function detector() {
		if (window.SkywireQr && typeof window.SkywireQr.decode === 'function') {
			return frameDetector(function (cv) { return window.SkywireQr.decode(cv.toDataURL('image/jpeg', 0.8)); });
		}
		if (typeof window.BarcodeDetector === 'function') {
			try { return new window.BarcodeDetector({ formats: ['qr_code'] }); } catch (_) { /* no QR support */ }
		}
		var r = root(), base = r && r.getAttribute('data-chat-base');
		if (!base) return null;
		return frameDetector(function (cv) {
			return new Promise(function (ok) { cv.toBlob(ok, 'image/jpeg', 0.8); })
				.then(function (blob) { return write(base + '/scan', 'POST', blob, 'image/jpeg'); })
				.then(function (res) { return res.status === 204 ? '' : res.text(); });
		});
	}
	function scan(btn) {
		var box = btn.closest('form, label, .tg-join-line'), input = box && box.querySelector('[data-scan-target]');
		var det = detector();
		if (!input) return;
		// Browsers hide the camera on plain http to anything but localhost.
		if (window.isSecureContext === false) {
			toast(btn.getAttribute('data-scan-insecure') || '', true);
			return;
		}
		if (!det || !(navigator.mediaDevices && navigator.mediaDevices.getUserMedia)) {
			toast(btn.getAttribute('data-scan-off') || '', true);
			return;
		}
		var dlg = document.createElement('dialog'), video = document.createElement('video'), stop = document.createElement('button');
		dlg.className = 'tg-dialog tg-scan';
		video.setAttribute('playsinline', ''); video.muted = true;
		stop.type = 'button'; stop.className = 'btn sm'; stop.textContent = '×';
		dlg.appendChild(video); dlg.appendChild(stop);
		document.body.appendChild(dlg);
		var stream = null, timer = 0;
		function end() {
			clearInterval(timer);
			if (stream) stream.getTracks().forEach(function (t) { t.stop(); });
			dlg.remove();
		}
		stop.addEventListener('click', end);
		dlg.addEventListener('close', end);
		navigator.mediaDevices.getUserMedia({ video: { facingMode: { ideal: 'environment' } }, audio: false }).then(function (s) {
			stream = s;
			video.srcObject = s;
			video.play();
			dlg.showModal();
			timer = setInterval(function () {
				det.detect(video).then(function (found) {
					if (!found || !found.length) return;
					input.value = found[0].rawValue;
					input.dispatchEvent(new Event('input', { bubbles: true }));
					end();
				}).catch(function (err) {
					if (err && err.status === 501) { end(); toast(btn.getAttribute('data-scan-off') || '', true); }
				});
			}, 300);
		}).catch(function (err) { end(); toast(err.message, true); });
	}
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-scan]');
		if (b) { e.preventDefault(); scan(b); }
	});

	// Recorded messages: a click starts, a second click stops and sends.
	// Voice is Opus in WebM sent as .weba so it plays as audio, as the old
	// page sent it.
	var rec = null;
	function recMime(kind) {
		var want = kind === 'video'
			? [['video/webm;codecs=vp9,opus', 'webm'], ['video/webm;codecs=vp8,opus', 'webm'], ['video/webm', 'webm'], ['video/mp4', 'mp4']]
			: [['audio/webm;codecs=opus', 'weba'], ['audio/webm', 'weba'], ['audio/ogg;codecs=opus', 'oga'], ['audio/ogg', 'oga']];
		for (var i = 0; i < want.length; i++) {
			if (!MediaRecorder.isTypeSupported || MediaRecorder.isTypeSupported(want[i][0])) return { mime: want[i][0], ext: want[i][1] };
		}
		return null;
	}
	function recStop(send) {
		if (!rec) return;
		var r = rec;
		rec = null;
		r.btn.classList.remove('rec');
		r.btn.querySelector('.mi').textContent = r.icon;
		r.send = send;
		if (r.meterStop) r.meterStop();
		if (r.recorder.state !== 'inactive') r.recorder.stop();
	}
	// While it records, the message box gives way to the microphone level and
	// the length so far, as the old skychat page showed them (87b8c8853).
	function recMeterStart(r, stream) {
		var row = r.btn.closest('.tg-compose-row');
		if (!row) return;
		var box = document.createElement('div'), cv = document.createElement('canvas'), time = document.createElement('span');
		box.className = 'rec-meter';
		time.className = 'rec-time';
		time.textContent = '0:00';
		box.appendChild(cv);
		box.appendChild(time);
		var drop = document.createElement('button');
		drop.type = 'button';
		drop.className = 'icon-btn';
		drop.title = r.btn.getAttribute('data-record-cancel') || '';
		drop.setAttribute('aria-label', drop.title);
		drop.innerHTML = '<span class="mi">delete</span>';
		drop.onclick = function () { recStop(false); };
		box.appendChild(drop);
		row.insertBefore(box, row.querySelector('textarea'));
		var ac = null, an = null, buf = null, levels = [], peak = 0, last = 0, started = Date.now(), raf = 0;
		try {
			ac = new (window.AudioContext || window.webkitAudioContext)();
			if (ac.state === 'suspended') ac.resume();
			an = ac.createAnalyser();
			an.fftSize = 1024;
			an.smoothingTimeConstant = 0.4;
			ac.createMediaStreamSource(stream).connect(an);
			buf = new Uint8Array(an.fftSize);
		} catch (err) { an = null; }
		function frame() {
			raf = requestAnimationFrame(frame);
			var s = Math.floor((Date.now() - started) / 1000);
			time.textContent = Math.floor(s / 60) + ':' + ('0' + (s % 60)).slice(-2);
			if (!an) return;
			an.getByteTimeDomainData(buf);
			var sum = 0;
			for (var i = 0; i < buf.length; i++) { var v = (buf[i] - 128) / 128; sum += v * v; }
			peak = Math.max(peak, Math.min(1, Math.pow(Math.sqrt(sum / buf.length) * 3.2, 0.7)));
			var dpr = window.devicePixelRatio || 1, w = Math.round(cv.clientWidth * dpr), h = Math.round(cv.clientHeight * dpr);
			if (!w || !h) return;
			if (cv.width !== w || cv.height !== h) { cv.width = w; cv.height = h; }
			var step = 5 * dpr, bar = 3 * dpr, min = 2 * dpr;
			if (Date.now() - last >= 55) {
				last = Date.now();
				levels.push(peak);
				peak = 0;
				if (levels.length > w / step + 8) levels.shift();
			}
			var g = cv.getContext('2d');
			g.clearRect(0, 0, w, h);
			g.fillStyle = getComputedStyle(cv).color;
			for (var j = levels.length - 1; j >= 0; j--) {
				var x = w - (levels.length - j) * step, bh = Math.max(min, levels[j] * (h - min));
				if (x + bar < 0) break;
				g.fillRect(x, (h - bh) / 2, bar, bh);
			}
		}
		frame();
		r.meterStop = function () {
			r.meterStop = null;
			cancelAnimationFrame(raf);
			box.remove();
			if (ac) ac.close().catch(function () { /* already closed */ });
		};
	}
	function recStart(btn) {
		var kind = btn.getAttribute('data-record');
		if (!(navigator.mediaDevices && navigator.mediaDevices.getUserMedia && window.MediaRecorder)) {
			toast(btn.getAttribute('data-record-off') || '', true);
			return;
		}
		var codec = recMime(kind);
		if (!codec) { toast(btn.getAttribute('data-record-off') || '', true); return; }
		navigator.mediaDevices.getUserMedia(kind === 'video' ? { audio: true, video: true } : { audio: true, video: false }).then(function (stream) {
			var chunks = [], started = new Date();
			var r = { btn: btn, icon: btn.querySelector('.mi').textContent, send: false, recorder: new MediaRecorder(stream, { mimeType: codec.mime }) };
			r.recorder.ondataavailable = function (ev) { if (ev.data && ev.data.size) chunks.push(ev.data); };
			// A video message shows the camera while it records.
			if (kind === 'video') {
				var v = document.createElement('video');
				v.className = 'rec-preview';
				v.muted = true;
				v.autoplay = true;
				v.playsInline = true;
				v.setAttribute('playsinline', '');
				v.srcObject = stream;
				document.body.appendChild(v);
				v.play().catch(function () { /* autoplay of a muted video is allowed */ });
				r.preview = v;
			}
			r.recorder.onstop = function () {
				if (r.meterStop) r.meterStop();
				stream.getTracks().forEach(function (t) { t.stop(); });
				if (r.preview) { r.preview.srcObject = null; r.preview.remove(); }
				if (!r.send || !chunks.length) return;
				var stamp = started.toISOString().replace(/[-:]/g, '').replace(/\..*/, '');
				var name = (kind === 'video' ? 'video-' : 'voice-') + stamp + '.' + codec.ext;
				if (window.ui2ChatSendFiles) window.ui2ChatSendFiles([new File([new Blob(chunks, { type: codec.mime })], name, { type: codec.mime })]);
			};
			r.recorder.start(1000);
			rec = r;
			recMeterStart(r, stream);
			btn.classList.add('rec');
			btn.querySelector('.mi').textContent = 'stop';
			btn.title = btn.getAttribute('data-record-stop') || btn.title;
		}).catch(function (err) { toast(err.message, true); });
	}
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-record]');
		if (!b) return;
		if (rec && rec.btn === b) recStop(true);
		else { recStop(false); recStart(b); }
	});
	window.addEventListener('keydown', function (e) {
		if (!rec || e.key !== 'Escape') return;
		e.preventDefault();
		e.stopPropagation();
		recStop(false);
	}, true);
	document.addEventListener('htmx:beforeSwap', function (e) {
		if (rec && e.detail.target && e.detail.target.contains(rec.btn)) recStop(false);
	});

	// Ringback: the tone this visor's callers hear, in the settings.
	function ringbackShow() {
		document.querySelectorAll('[data-ringback]:not([data-ringback-done])').forEach(function (box) {
			box.setAttribute('data-ringback-done', '');
			fetch(box.getAttribute('data-ringback-url') + '?info=1', { credentials: 'same-origin' })
				.then(function (r) { return r.ok ? r.json() : null; })
				.then(function (j) { ringbackState(box, !!(j && j.set)); })
				.catch(function () { ringbackState(box, false); });
		});
	}
	var rbAudio = null, rbBtn = null;
	function rbReset() {
		if (rbAudio) { rbAudio.pause(); rbAudio.currentTime = 0; rbAudio = null; }
		if (rbBtn) {
			rbBtn.querySelector('.mi').textContent = 'play_arrow';
			rbBtn.querySelector('[data-ringback-label]').textContent = rbBtn.getAttribute('data-play');
			rbBtn = null;
		}
	}
	function rbPlay(box) {
		var btn = box.querySelector('[data-ringback-play]'), a = new Audio(box.getAttribute('data-ringback-url') + '?t=' + Date.now());
		rbReset();
		rbAudio = a; rbBtn = btn;
		btn.querySelector('.mi').textContent = 'stop';
		btn.querySelector('[data-ringback-label]').textContent = btn.getAttribute('data-stop');
		a.addEventListener('ended', function () { if (rbAudio === a) rbReset(); });
		a.play().catch(function (err) { if (rbAudio === a) rbReset(); toast(err.message, true); });
	}
	// The sound stops when the panel closes or the page swaps it out.
	document.addEventListener('toggle', function (e) {
		if (rbBtn && e.target.open === false && e.target.contains(rbBtn)) rbReset();
	}, true);
	['htmx:beforeSwap', 'htmx:afterSettle'].forEach(function (n) {
		document.addEventListener(n, function () { if (rbBtn && !rbBtn.isConnected) rbReset(); });
	});
	function ringbackState(box, set) {
		box.querySelector('[data-ringback-state]').textContent = box.getAttribute(set ? 'data-ringback-set' : 'data-ringback-none');
		box.querySelector('[data-ringback-play]').hidden = !set;
		box.querySelector('[data-ringback-clear]').hidden = !set;
	}
	document.addEventListener('htmx:afterSettle', ringbackShow);
	document.addEventListener('DOMContentLoaded', ringbackShow);
	document.addEventListener('change', function (e) {
		var i = e.target;
		if (!i.matches || !i.matches('[data-ringback-input]') || !i.files.length) return;
		rbReset();
		var box = i.closest('[data-ringback]'), f = i.files[0];
		write(box.getAttribute('data-ringback-url'), 'PUT', f, f.type || 'application/octet-stream')
			.then(function () { ringbackState(box, true); })
			.catch(function (err) { toast(err.message, true); })
			.then(function () { i.value = ''; });
	});
	document.addEventListener('click', function (e) {
		var box = e.target.closest && e.target.closest('[data-ringback]');
		if (!box) return;
		if (e.target.closest('[data-ringback-play]')) {
			if (rbBtn && box.contains(rbBtn)) rbReset(); else rbPlay(box);
		} else if (e.target.closest('[data-ringback-clear]')) {
			rbReset();
			write(box.getAttribute('data-ringback-url'), 'DELETE', null)
				.then(function () { ringbackState(box, false); })
				.catch(function (err) { toast(err.message, true); });
		}
	});

	// While a call we placed rings, play the tone the peer chose, or a
	// plain ring when it chose none (GET /voice/ringback answers 404 then).
	var ring = null;
	function ringSync() {
		var el = document.querySelector('[data-voice-dialing]'), id = el && el.getAttribute('data-voice-dialing-id');
		if (ring && ring.id === id) return;
		if (ring) { ring.stop(); ring = null; }
		if (!id || !root()) return;
		ring = { id: id, stop: function () {} };
		var mine = ring;
		fetch(api('voice/ringback?call=' + encodeURIComponent(id)), { credentials: 'same-origin' })
			.then(function (r) { return r.ok ? r.blob() : null; })
			.then(function (b) {
				if (ring !== mine) return;
				if (b) {
					var a = new Audio(URL.createObjectURL(b));
					a.loop = true;
					a.play().catch(function () { /* autoplay refused */ });
					mine.stop = function () { a.pause(); URL.revokeObjectURL(a.src); };
				} else {
					mine.stop = plainRing();
				}
			})
			.catch(function () { if (ring === mine) mine.stop = plainRing(); });
	}
	// plainRing is a 425 Hz tone, one second on and four off.
	function plainRing() {
		var Ctx = window.AudioContext || window.webkitAudioContext;
		if (!Ctx) return function () {};
		var ac = new Ctx(), on = true;
		function beep() {
			if (!on) return;
			var o = ac.createOscillator(), g = ac.createGain();
			o.frequency.value = 425; g.gain.value = 0.08;
			o.connect(g); g.connect(ac.destination);
			o.start(); o.stop(ac.currentTime + 1);
		}
		beep();
		var t = setInterval(beep, 5000);
		return function () { on = false; clearInterval(t); ac.close(); };
	}
	document.addEventListener('htmx:afterSettle', ringSync);
	document.addEventListener('DOMContentLoaded', ringSync);
})();

// A polled region keeps its open [data-open-key] details open across swaps.
(function () {
	'use strict';
	var open = {};
	document.addEventListener('htmx:beforeSwap', function (e) {
		var t = e.detail.target;
		if (!t || !t.querySelectorAll) return;
		t.querySelectorAll('details[data-open-key]').forEach(function (d) { open[d.getAttribute('data-open-key')] = d.open; });
	});
	document.addEventListener('htmx:afterSettle', function () {
		document.querySelectorAll('details[data-open-key]').forEach(function (d) {
			var k = d.getAttribute('data-open-key');
			if (open[k]) d.open = true;
		});
	});
})();

// A polled [data-keep-checked] list keeps its ticked boxes across swaps.
(function () {
	'use strict';
	var kept = {};
	document.addEventListener('htmx:beforeSwap', function (e) {
		var t = e.detail.target;
		if (!t || !t.hasAttribute || !t.hasAttribute('data-keep-checked')) return;
		var m = {};
		t.querySelectorAll('input[type=checkbox]:checked').forEach(function (c) { m[c.name + '=' + c.value] = 1; });
		kept[t.id] = m;
	});
	document.addEventListener('htmx:afterSettle', function () {
		Object.keys(kept).forEach(function (id) {
			var el = document.getElementById(id);
			if (!el) return;
			el.querySelectorAll('input[type=checkbox]').forEach(function (c) { if (kept[id][c.name + '=' + c.value]) c.checked = true; });
		});
	});
})();

// The apps list's selection bar shows while any app is ticked.
(function () {
	'use strict';
	function sync() {
		var bar = document.getElementById('apps-bulk');
		if (bar) bar.hidden = !document.querySelector('#apps-rows input[name=sel]:checked');
	}
	document.addEventListener('change', function (e) { if (e.target.matches && e.target.matches('#apps-rows input[name=sel]')) sync(); });
	document.addEventListener('htmx:afterSettle', sync);
})();

// History charts: each poll of the element [data-charts] names (#res-live
// when it names none) carries its figures as data-s-* attributes, kept here
// for the last 120 samples and drawn as lines.
(function () {
	'use strict';
	var hist = {}, max = 120, seen = null;
	function fmt(v, unit) {
		if (unit === '%') return v.toFixed(1) + '%';
		if (unit === 'ms') return Math.round(v) + ' ms';
		if (unit === 'bit/s') {
			var b = ['bit', 'kbit', 'Mbit', 'Gbit'], j = 0;
			while (v >= 1000 && j < b.length - 1) { v /= 1000; j++; }
			return v.toFixed(j ? 1 : 0) + ' ' + b[j] + '/s';
		}
		if (unit === 'B' || unit === 'B/s') {
			var u = ['B', 'KiB', 'MiB', 'GiB'], i = 0;
			while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
			return v.toFixed(1) + ' ' + u[i] + (unit === 'B/s' ? '/s' : '');
		}
		return String(Math.round(v));
	}
	function draw() {
		var box = document.querySelector('[data-charts]');
		var live = box && document.getElementById(box.getAttribute('data-charts') || 'res-live');
		if (!live || live === seen) return;
		seen = live;
		document.querySelectorAll('[data-chart]').forEach(function (c) {
			var k = c.getAttribute('data-chart'), raw = live.getAttribute('data-s-' + k);
			if (raw === null) return;
			var h = hist[k] = hist[k] || [];
			h.push(parseFloat(raw));
			if (h.length > max) h.shift();
			var unit = c.getAttribute('data-unit'), top = unit === '%' ? 100 : Math.max.apply(null, h) || 1;
			var pts = h.map(function (v, i) { return (i * 120 / (max - 1)).toFixed(1) + ',' + (40 - v / top * 38).toFixed(1); });
			c.querySelector('polyline').setAttribute('points', pts.join(' '));
			c.querySelector('.chart-now').textContent = fmt(h[h.length - 1], unit);
		});
	}
	document.addEventListener('htmx:afterSettle', draw);
	document.addEventListener('DOMContentLoaded', draw);
})();

// VPN saved servers: the Angular UI kept them in this browser's localStorage
// under <hypervisor pk>VpnServers, VpnGetIp and VpnDataUnits. The VPN pages
// post them to the hypervisor once per change (vpnsaved.go Import).
(function () {
	'use strict';
	function run() {
		var el = document.querySelector('[data-vpn-import]');
		if (!el || !window.htmx) return;
		var hv = document.body.getAttribute('data-hvpk') || '', raw, ip, units, done;
		try {
			raw = localStorage.getItem(hv + 'VpnServers');
			ip = localStorage.getItem(hv + 'VpnGetIp');
			units = localStorage.getItem(hv + 'VpnDataUnits');
			done = localStorage.getItem(hv + 'VpnServersUi2');
		} catch (e) { return; }
		if (!raw && !ip && !units) return;
		var ver = '0';
		try { ver = String(JSON.parse(raw || '{}').version || 0); } catch (e) { /* posted as is, the server reports it */ }
		var mark = ver + '|' + (ip || '') + '|' + (units || '');
		if (done === mark) return;
		htmx.ajax('POST', el.getAttribute('data-vpn-import'), { swap: 'none', values: { servers: raw || '', get_ip: ip || '', units: units || '' } })
			.then(function () { try { localStorage.setItem(hv + 'VpnServersUi2', mark); } catch (e) { /* tried again next load */ } });
	}
	document.addEventListener('DOMContentLoaded', run);
})();

// Voice call: the timer ticks between polls, and the level meter draws the
// call's send and receive levels (you violet, peer green) as the Angular tab.
(function () {
	'use strict';
	var sent = [], recv = [], max = 90, busy = false, clock = null, base = 0, secs = 0;
	function draw(c) {
		var ctx = c.getContext('2d'), w = c.width, h = c.height, bw = w / max;
		ctx.clearRect(0, 0, w, h);
		function bars(hist, color, wf) {
			ctx.fillStyle = color;
			hist.forEach(function (v, i) {
				var bh = Math.max(1, Math.pow(v, 0.6) * h);
				ctx.fillRect(i * bw + bw * (1 - wf) / 2, (h - bh) / 2, Math.max(1, bw * wf - 1), bh);
			});
		}
		bars(sent, 'rgba(157,124,255,0.55)', 1);
		bars(recv, 'rgba(158,206,106,0.95)', 0.6);
	}
	function tick() {
		var t = document.querySelector('[data-voice-secs]');
		if (t !== clock) { clock = t; base = Date.now(); secs = t ? parseInt(t.getAttribute('data-voice-secs'), 10) || 0 : 0; }
		if (t) {
			var s = secs + Math.floor((Date.now() - base) / 1000);
			t.textContent = Math.floor(s / 60) + ':' + ('0' + (s % 60)).slice(-2);
		}
		var c = document.querySelector('canvas[data-voice-levels]');
		if (!c) { sent = []; recv = []; return; }
		if (busy || document.visibilityState !== 'visible') return;
		busy = true;
		fetch(c.getAttribute('data-voice-levels'), { credentials: 'same-origin' })
			.then(function (r) { return r.ok ? r.json() : null; })
			.then(function (l) {
				busy = false;
				if (!l) return;
				sent.push(Math.min(1, l.sent || 0));
				recv.push(Math.min(1, l.recv || 0));
				if (sent.length > max) sent.shift();
				if (recv.length > max) recv.shift();
				var cur = document.querySelector('canvas[data-voice-levels]');
				if (cur) draw(cur);
			})
			.catch(function () { busy = false; });
	}
	setInterval(tick, 150);
	document.addEventListener('htmx:afterSettle', function () {
		var c = document.querySelector('canvas[data-voice-levels]');
		if (c) draw(c);
	});
})();

// Calls ring on every page: #voice-ring polls the visor's ringing calls, plays
// a ring and notifies. While a call is up on a visor whose audio device is the
// page (an Android visor with no host app attached), the page carries the
// call's microphone and speaker through api/voice-audio.
(function () {
	'use strict';
	var Ctx = window.AudioContext || window.webkitAudioContext;
	var ac = null;
	// A context made without a user gesture starts suspended (the autoplay
	// policy), so every gesture resumes it.
	function audioContext() {
		if (!ac && Ctx) ac = new Ctx();
		if (ac && ac.state === 'suspended') ac.resume().catch(function () { /* waits for a gesture */ });
		return ac;
	}
	['pointerdown', 'keydown', 'touchend'].forEach(function (t) {
		document.addEventListener(t, function (e) {
			// Call and Answer make the context inside their gesture.
			if (e.target.closest && e.target.closest('#voice-ring, [hx-post*="chat/voice/"]')) audioContext();
			if (ac && ac.state === 'suspended') ac.resume().catch(function () { /* not allowed yet */ });
		}, true);
	});

	var ringing = null, notes = {};
	function ringStart() {
		if (ringing) return;
		var c = audioContext(), on = true;
		function burst() {
			if (!on || !c) return;
			[0, 0.6].forEach(function (at) {
				var t0 = c.currentTime + at, g = c.createGain();
				g.gain.value = 0.1;
				g.connect(c.destination);
				[400, 450].forEach(function (f) {
					var o = c.createOscillator();
					o.frequency.value = f;
					o.connect(g);
					o.start(t0);
					o.stop(t0 + 0.4);
				});
			});
		}
		burst();
		var t = setInterval(burst, 3000);
		ringing = function () { on = false; clearInterval(t); };
	}
	function ringStop() {
		if (ringing) { ringing(); ringing = null; }
		Object.keys(notes).forEach(function (id) { if (notes[id]) notes[id].close(); delete notes[id]; });
	}
	function notify(row) {
		var id = row.getAttribute('data-voice-ring-id');
		if (id in notes) return;
		notes[id] = null;
		if (!window.Notification || Notification.permission !== 'granted') return;
		try {
			var n = new Notification(row.querySelector('.small').textContent, {
				body: row.getAttribute('data-voice-ring-from') || '', tag: 'voice-' + id, requireInteraction: true
			});
			n.onclick = function () { window.focus(); n.close(); };
			notes[id] = n;
		} catch (_) { /* a browser that notifies only from a service worker */ }
	}
	function settle(box) {
		var rows = box ? box.querySelectorAll('[data-voice-ring-id]') : [];
		if (rows.length) {
			ringStart();
			rows.forEach(notify);
		} else {
			ringStop();
		}
		audioSync();
	}

	var busy = false, idleUntil = 0;
	function poll() {
		var box = document.getElementById('voice-ring');
		if (!box || busy || Date.now() < idleUntil) return;
		busy = true;
		fetch(box.getAttribute('data-voice-ring-url'), { credentials: 'same-origin', headers: { 'HX-Request': 'true' } })
			.then(function (r) { return r.ok ? r.text() : ''; })
			.then(function (html) {
				busy = false;
				var t = document.createElement('div');
				t.innerHTML = html;
				var next = t.querySelector('#voice-ring'), cur = document.getElementById('voice-ring');
				if (!cur) return;
				// No voice, or a page behind a login: ask again later.
				if (!next || next.hasAttribute('data-voice-off')) { idleUntil = Date.now() + 30000; return; }
				if (cur.innerHTML !== next.innerHTML || cur.hidden !== next.hidden) {
					cur.replaceWith(next);
					if (window.htmx) window.htmx.process(next);
					cur = next;
				}
				settle(cur);
			})
			.catch(function () { busy = false; });
	}
	setInterval(poll, 2000);
	document.addEventListener('DOMContentLoaded', poll);
	document.addEventListener('htmx:afterRequest', function (e) {
		var b = e.detail.elt;
		if (!b || !b.closest || !b.closest('#voice-ring')) return;
		// The call stays on this page: a page loaded after the Answer click
		// could not start its sound until another gesture.
		ringStop();
		idleUntil = 0;
		poll();
	});

	// Call audio through the page. The visor streams 48 kHz mono int16 PCM
	// (pkg/skychat/call/bridge.go); the page converts to and from its own rate.
	var bridgeRate = 48000, link = null;
	function audioSync() {
		var el = document.querySelector('[data-voice-audio]'), id = el && el.getAttribute('data-voice-call');
		if (link && link.id === id) return;
		if (link) { link.stop(); link = null; }
		if (id) link = audioLink(id, el.getAttribute('data-voice-audio'));
	}
	document.addEventListener('htmx:afterSettle', audioSync);
	document.addEventListener('DOMContentLoaded', audioSync);
	// A page loaded during a call has no gesture to start its sound with, as
	// Firefox requires, so it offers a button. Any click resumes the context.
	var resume = null;
	setInterval(function () {
		var want = !!(link && window.ui2CallAudio && window.ui2CallAudio.state === 'playing' && ac && ac.state !== 'running');
		if (want && !resume) {
			var box = document.getElementById('voice-ring');
			resume = document.createElement('button');
			resume.type = 'button';
			resume.className = 'btn primary voice-audio-resume';
			resume.textContent = box ? box.getAttribute('data-voice-audio-resume') : '';
			document.body.appendChild(resume);
		} else if (!want && resume) {
			resume.remove();
			resume = null;
		}
	}, 500);

	function resampler(from, to) {
		var step = from / to, pos = 0, prev = 0;
		return function (inp) {
			var out = [], n = inp.length;
			while (pos < n) {
				var i = Math.floor(pos), f = pos - i, a = i === 0 ? prev : inp[i - 1];
				out.push(a + (inp[i] - a) * f);
				pos += step;
			}
			pos -= n;
			if (n) prev = inp[n - 1];
			return out;
		};
	}
	function rms(a) {
		var s = 0;
		for (var i = 0; i < a.length; i++) s += a[i] * a[i];
		return a.length ? Math.sqrt(s / a.length) : 0;
	}

	// window.ui2CallAudio reports the page's side of the call for debugging.
	function audioLink(id, base) {
		var st = window.ui2CallAudio = { call: id, state: 'probing', rx: 0, tx: 0, rxBytes: 0, txBytes: 0, error: '' };
		var live = true, abort = new AbortController(), stream = null, nodes = [];
		function stop() {
			live = false;
			abort.abort();
			if (stream) stream.getTracks().forEach(function (t) { t.stop(); });
			nodes.forEach(function (n) { n.disconnect(); });
			if (st.state !== 'visor-device') st.state = 'stopped';
		}
		fetch(base + '/speaker?page=1', { credentials: 'same-origin', signal: abort.signal })
			.then(function (r) {
				if (!r.ok || !r.body) {
					// 503: the visor opens its own device. 409: an app holds it.
					st.state = 'visor-device';
					st.error = 'speaker ' + r.status;
					return;
				}
				var c = audioContext();
				if (!c) { st.error = 'no Web Audio'; abort.abort(); return; }
				st.state = 'playing';
				play(c, r.body.getReader());
				capture(c);
			})
			.catch(function (err) { if (live) { st.state = 'failed'; st.error = String(err); } });

		function play(c, reader) {
			var queue = [], held = 0, carry = null, toPage = resampler(bridgeRate, c.sampleRate);
			var out = c.createScriptProcessor(2048, 1, 1);
			out.onaudioprocess = function (e) {
				var dst = e.outputBuffer.getChannelData(0), k = 0;
				// More than 0.4 s behind is latency the call never wins back.
				while (held > c.sampleRate * 0.4 && queue.length > 1) held -= queue.shift().length;
				while (k < dst.length && queue.length) {
					var q = queue[0], m = Math.min(q.length, dst.length - k);
					dst.set(q.subarray(0, m), k);
					k += m;
					held -= m;
					if (m === q.length) queue.shift(); else queue[0] = q.subarray(m);
				}
				dst.fill(0, k);
				st.rx = rms(dst);
			};
			out.connect(c.destination);
			nodes.push(out);
			(function read() {
				reader.read().then(function (r) {
					if (r.done || !live) { if (live) { st.state = 'ended'; stop(); } return; }
					var b = r.value;
					st.rxBytes += b.length;
					if (carry !== null) { var j = new Uint8Array(b.length + 1); j[0] = carry; j.set(b, 1); b = j; carry = null; }
					if (b.length % 2) { carry = b[b.length - 1]; b = b.subarray(0, b.length - 1); }
					var dv = new DataView(b.buffer, b.byteOffset, b.length), f = new Float32Array(b.length / 2);
					for (var i = 0; i < f.length; i++) f[i] = dv.getInt16(i * 2, true) / 32768;
					var s = Float32Array.from(toPage(f));
					queue.push(s);
					held += s.length;
					read();
				}).catch(function (err) { if (live) { st.state = 'ended'; st.error = String(err); stop(); } });
			})();
		}

		function capture(c) {
			if (!(navigator.mediaDevices && navigator.mediaDevices.getUserMedia)) { st.error = 'no microphone API (needs https or localhost)'; return; }
			navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true }, video: false })
				.then(function (s) {
					if (!live) { s.getTracks().forEach(function (t) { t.stop(); }); return; }
					stream = s;
					var src = c.createMediaStreamSource(s), proc = c.createScriptProcessor(2048, 1, 1), toVisor = resampler(c.sampleRate, bridgeRate);
					var pending = [], sending = false, token = '', tokenAt = 0;
					proc.onaudioprocess = function (e) {
						var inp = e.inputBuffer.getChannelData(0);
						st.tx = rms(inp);
						e.outputBuffer.getChannelData(0).fill(0);
						pending = pending.concat(toVisor(inp));
						if (pending.length > bridgeRate) pending = pending.slice(pending.length - bridgeRate);
					};
					src.connect(proc);
					proc.connect(c.destination);
					nodes.push(src, proc);
					function csrf() {
						if (token && Date.now() - tokenAt < 20000) return Promise.resolve(token);
						return fetch('api/csrf', { credentials: 'same-origin' })
							.then(function (r) { return r.json(); })
							.then(function (j) { token = j.csrf_token || ''; tokenAt = Date.now(); return token; });
					}
					// A page cannot stream a request body in every browser, so the
					// microphone goes up as a short POST every 100 ms.
					var timer = setInterval(function () {
						if (!live) { clearInterval(timer); return; }
						if (sending || !pending.length) return;
						var b = new ArrayBuffer(pending.length * 2), dv = new DataView(b);
						pending.forEach(function (v, i) { dv.setInt16(i * 2, Math.max(-32768, Math.min(32767, Math.round(v * 32767))), true); });
						pending = [];
						sending = true;
						csrf().then(function (tk) {
							return fetch(base + '/mic?page=1', { method: 'POST', credentials: 'same-origin', signal: abort.signal,
								headers: { 'X-CSRF-Token': tk, 'Content-Type': 'application/octet-stream' }, body: b });
						}).then(function (r) {
							sending = false;
							if (r.ok) st.txBytes += b.byteLength;
							else if (r.status === 409) { st.error = 'mic 409'; stop(); }
						}).catch(function (err) { sending = false; if (live) st.error = String(err); });
					}, 100);
				})
				.catch(function (err) { st.error = 'microphone: ' + err.message; });
		}
		return { id: id, stop: stop };
	}
})();

// Push alerts: "Notify this device" subscribes this browser as the Angular
// panel does (utils/web-push.ts) and posts the subscription in the form.
(function () {
	'use strict';
	var nav = navigator;
	function hint(f) {
		var ios = /iPad|iPhone|iPod/.test(nav.userAgent) || (nav.platform === 'MacIntel' && nav.maxTouchPoints > 1);
		var standalone = nav.standalone === true || window.matchMedia('(display-mode: standalone)').matches;
		if (ios && !standalone) return f.dataset.ios;
		if (!window.isSecureContext) return f.dataset.insecure;
		if (!('serviceWorker' in nav) || !('PushManager' in window)) return f.dataset.unsupported;
		return '';
	}
	function keyBytes(b64url) {
		var raw = atob(b64url.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - b64url.length % 4) % 4));
		var out = new Uint8Array(raw.length);
		for (var i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
		return out;
	}
	function label(ua) {
		var os = /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Android/.test(ua) ? 'Android' :
			/Windows/.test(ua) ? 'Windows' : /Mac OS X|Macintosh/.test(ua) ? 'Mac' : /Linux/.test(ua) ? 'Linux' : 'Device';
		var br = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /(Chrome|CriOS)\//.test(ua) ? 'Chrome' :
			/Safari\//.test(ua) ? 'Safari' : '';
		return br ? os + ' ' + br : os;
	}
	// Under a desk the root worker (pkg/wasmhv/sw.js) carries the push
	// handlers, and registering another would replace it.
	function registration() {
		var sw = nav.serviceWorker;
		return sw.getRegistration('/').then(function (r) {
			return r || sw.register('push-sw.js').then(function () { return sw.ready; });
		});
	}
	function sameKey(a, b) {
		if (!a) return false;
		var x = new Uint8Array(a);
		return x.length === b.length && x.every(function (v, i) { return v === b[i]; });
	}
	// A frame from another origin, such as a desk's browser, cannot ask for
	// notification permission. The desk subscribes for it (pkg/wasmhv/browse-transport.js).
	function viaDesk(op, key) {
		var framed = window.parent !== window;
		try { if (framed && window.parent.location.href) framed = false; } catch (e) { /* cross-origin */ }
		if (!framed) return Promise.resolve(null);
		var id = Math.random().toString(36).slice(2);
		return new Promise(function (resolve, reject) {
			var timer = setTimeout(function () { done(); resolve(null); }, 1500);
			function done() { clearTimeout(timer); window.removeEventListener('message', on); }
			function on(e) {
				var d = e.data || {};
				if (e.source !== window.parent || d.type !== 'skywire-push-reply' || d.id !== id) return;
				if (d.ack) { clearTimeout(timer); return; }
				done();
				if (d.error) reject(new Error(d.error)); else resolve(d);
			}
			window.addEventListener('message', on);
			window.parent.postMessage({ type: 'skywire-push', id: id, op: op, key: key || '' }, '*');
		});
	}
	function subscribe(f) {
		return viaDesk('subscribe', f.dataset.pushKey).then(function (d) {
			return d ? { toJSON: function () { return d.sub; } } : subscribeHere(f);
		});
	}
	function subscribeHere(f) {
		return Notification.requestPermission().then(function (perm) {
			if (perm !== 'granted') throw new Error(f.dataset.blocked);
			return registration();
		}).then(function (reg) {
			var key = keyBytes(f.dataset.pushKey);
			return reg.pushManager.getSubscription().then(function (sub) {
				if (sub && !sameKey(sub.options.applicationServerKey, key)) return sub.unsubscribe().then(function () { return null; });
				return sub;
			}).then(function (sub) {
				return sub || reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
			});
		});
	}
	function endpoint() {
		return viaDesk('endpoint').catch(function () { return null; }).then(function (d) {
			return d ? d.endpoint || '' : endpointHere();
		});
	}
	function endpointHere() {
		if (!('serviceWorker' in nav)) return Promise.resolve('');
		return nav.serviceWorker.getRegistration('/').then(function (reg) {
			return reg && reg.pushManager ? reg.pushManager.getSubscription() : null;
		}).then(function (sub) { return sub ? sub.endpoint : ''; }).catch(function () { return ''; });
	}
	function mark() {
		var f = document.querySelector('form[data-push]');
		if (!f) return;
		var h = hint(f), hb = f.querySelector('[data-push-hint]');
		hb.textContent = h;
		hb.hidden = !h;
		if (h) f.querySelector('[data-push-add]').disabled = true;
		endpoint().then(function (ep) {
			var mine = false;
			document.querySelectorAll('[data-push-endpoint]').forEach(function (row) {
				var me = !!ep && row.getAttribute('data-push-endpoint') === ep;
				row.querySelector('[data-push-this]').hidden = !me;
				mine = mine || me;
			});
			if (mine) f.querySelector('[data-push-label]').textContent = f.dataset.again;
		});
	}
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-push-add]');
		if (!b) return;
		var f = b.form, lab = f.querySelector('[data-push-label]'), was = lab.textContent;
		b.disabled = true;
		lab.textContent = f.dataset.busy;
		subscribe(f).then(function (sub) {
			var j = sub.toJSON();
			j.label = label(nav.userAgent);
			f.querySelector('input[name=sub]').value = JSON.stringify(j);
			f.requestSubmit();
		}).catch(function (err) {
			b.disabled = false;
			lab.textContent = was;
			var hb = f.querySelector('[data-push-hint]');
			hb.textContent = (err && err.message) || String(err);
			hb.hidden = false;
		});
	});
	document.addEventListener('htmx:afterSettle', mark);
	document.addEventListener('DOMContentLoaded', mark);
})();

// A picked picture is cropped to the middle square, scaled to at most 256
// pixels and saved as JPEG at the best quality that fits 32 KiB, the limits
// of pkg/skychat/profile, then its form is sent.
(function () {
	'use strict';
	var dim = 256, maxBytes = 32 * 1024;
	function fail(input, key) {
		var t = document.getElementById('toast');
		if (t) { t.textContent = input.getAttribute(key) || ''; t.className = 'show err'; }
		input.value = '';
	}
	document.addEventListener('change', function (e) {
		var input = e.target;
		if (!input.matches || !input.matches('[data-avatar-pick]') || !input.files || !input.files[0]) return;
		var file = input.files[0];
		if (!/^image\//.test(file.type)) { fail(input, 'data-not-image'); return; }
		var url = URL.createObjectURL(file), img = new Image();
		img.onerror = function () { URL.revokeObjectURL(url); fail(input, 'data-not-image'); };
		img.onload = function () {
			URL.revokeObjectURL(url);
			var side = Math.min(img.naturalWidth, img.naturalHeight), out = Math.min(dim, side);
			var c = document.createElement('canvas');
			c.width = c.height = out;
			c.getContext('2d').drawImage(img, (img.naturalWidth - side) / 2, (img.naturalHeight - side) / 2, side, side, 0, 0, out, out);
			var data = '';
			for (var q = 0.92; q >= 0.3; q -= 0.08) {
				data = c.toDataURL('image/jpeg', q);
				if ((data.length - data.indexOf(',') - 1) * 3 / 4 <= maxBytes) break;
				data = '';
			}
			if (!data) { fail(input, 'data-too-big'); return; }
			var label = input.closest('.tg-pick'), hidden = label.querySelector('input[name="avatar"]');
			hidden.value = data;
			var av = label.querySelector('.tg-av'), pic = av.querySelector('img') || av.appendChild(document.createElement('img'));
			pic.src = data;
			if (input.form) input.form.requestSubmit();
		};
		img.src = url;
	});
})();

// A room's pinned bar and slow mode (pkg/skychat/group message_pin.go and
// permissions.go). A tap on the bar jumps to the pin it shows and steps to
// the next one, as in Telegram. Slow mode holds the send button until the
// member's next window opens; the windows start at the Unix epoch, so the
// page can count down from its own clock.
(function () {
	var pinIdx = {};
	function pinsShow() {
		var bar = document.querySelector('[data-pins]');
		if (!bar) return;
		var pins = bar.querySelectorAll('[data-pin]');
		if (!pins.length) return;
		var i = (pinIdx[location.search] || 0) % pins.length;
		pins.forEach(function (p, j) { p.hidden = j !== i; });
	}
	document.addEventListener('click', function (e) {
		var b = e.target.closest && e.target.closest('[data-pin-jump]');
		if (!b) return;
		var m = document.querySelector('#chat-log .tg-msg[data-ts="' + b.getAttribute('data-pin-jump') + '"]');
		if (m) {
			m.scrollIntoView({ behavior: 'smooth', block: 'center' });
			m.classList.add('flash');
			setTimeout(function () { m.classList.remove('flash'); }, 1200);
		}
		pinIdx[location.search] = (pinIdx[location.search] || 0) + 1;
		pinsShow();
	});
	document.addEventListener('htmx:afterSettle', pinsShow);
	document.addEventListener('DOMContentLoaded', pinsShow);

	var slowEnd = 0, slowTimer = 0;
	function slowForm() { return document.getElementById('chat-form'); }
	function slowTick() {
		var form = slowForm(), r = slowEnd - Date.now();
		if (!form) return;
		var btn = form.querySelector('.tg-send'), note = form.querySelector('[data-slow-note]');
		if (r <= 0) {
			clearInterval(slowTimer);
			if (btn) btn.disabled = false;
			if (note) note.hidden = true;
			return;
		}
		var s = Math.ceil(r / 1000), t = s >= 60 ? Math.floor(s / 60) + ':' + ('0' + (s % 60)).slice(-2) : s + 's';
		if (btn) btn.disabled = true;
		if (note) {
			note.hidden = false;
			note.querySelector('[data-slow-left]').textContent = form.getAttribute('data-slow-fmt').replace('#', t);
		}
	}
	function slowStart(ms) {
		slowEnd = Date.now() + ms;
		clearInterval(slowTimer);
		slowTimer = setInterval(slowTick, 500);
		slowTick();
	}
	function slowInit() {
		var form = slowForm();
		if (!form || form.hasAttribute('data-slow-init')) return;
		form.setAttribute('data-slow-init', '');
		var w = Number(form.getAttribute('data-slow-wait')) || 0;
		if (w > 0) slowStart(w);
	}
	document.addEventListener('htmx:afterSettle', slowInit);
	document.addEventListener('DOMContentLoaded', slowInit);
	document.addEventListener('htmx:beforeRequest', function (e) {
		if (e.detail.elt === slowForm() && slowEnd > Date.now()) e.preventDefault();
	});
	document.addEventListener('htmx:afterRequest', function (e) {
		var form = slowForm();
		if (e.detail.elt !== form || !e.detail.successful) return;
		if (/id="toast"[^>]*class="show err"/.test(e.detail.xhr.responseText || '')) return;
		var sec = Number(form.getAttribute('data-slow-sec')) || 0;
		if (sec > 0) slowStart(sec * 1000 - Date.now() % (sec * 1000));
	});
})();

// A polled [data-hold-on-select] region skips a reload while text in it is
// selected, and keeps each [data-keep-scroll] box's scroll across reloads.
(function () {
	'use strict';
	var kept = {};
	document.addEventListener('htmx:beforeSwap', function (e) {
		var t = e.detail.target;
		if (!t || !t.hasAttribute || !t.hasAttribute('data-hold-on-select')) return;
		var s = window.getSelection && window.getSelection();
		if (s && !s.isCollapsed && t.contains(s.anchorNode)) {
			e.detail.shouldSwap = false;
			return;
		}
		t.querySelectorAll('[data-keep-scroll]').forEach(function (el) {
			kept[el.getAttribute('data-keep-scroll')] = [el.scrollLeft, el.scrollTop];
		});
	});
	// Restored after the swap and again after htmx settles, which can lay
	// the new box out again.
	function restore() {
		document.querySelectorAll('[data-keep-scroll]').forEach(function (el) {
			var p = kept[el.getAttribute('data-keep-scroll')];
			if (p) {
				el.scrollLeft = p[0];
				el.scrollTop = p[1];
			}
		});
	}
	document.addEventListener('htmx:afterSwap', restore);
	document.addEventListener('htmx:afterSettle', function () {
		restore();
		kept = {};
	});
})();

(function () {
	// The on-screen keyboard covers the page and a frame is not told, so the
	// frame being typed in is fitted between the top bar and the keyboard.
	var view = window.visualViewport, fitted, until = 0;
	if (!view) return;
	function frameFit() {
		var frame = document.activeElement;
		var covered = document.documentElement.clientHeight - view.height > 120 && view.scale < 1.01;
		if (!covered || !frame || !frame.matches('iframe[data-keyboard-fit]')) {
			if (fitted) fitted.style.height = fitted.style.minHeight = '';
			fitted = null;
			return;
		}
		fitted = frame;
		var bar = document.querySelector('header.top'), top = (bar ? bar.offsetHeight : 0) + 4;
		frame.style.minHeight = '0';
		frame.style.height = Math.max(view.height - top - 4, 120) + 'px';
		window.scrollBy(0, frame.getBoundingClientRect().top - view.offsetTop - top);
	}
	view.addEventListener('resize', function () {
		until = Date.now() + 2000;
		frameFit();
	});
	// Chrome scrolls the page by itself up to a second after the keyboard.
	window.addEventListener('scroll', function () {
		if (fitted && Date.now() < until) frameFit();
	});
	window.addEventListener('blur', function () { setTimeout(frameFit, 0); });
})();

(function () {
	// The arrow back to the top shows once a whole screen is scrolled away.
	var button;
	function show() {
		button = button || document.querySelector('[data-to-top]');
		if (button) button.hidden = window.scrollY < window.innerHeight;
	}
	window.addEventListener('scroll', show, { passive: true });
	document.addEventListener('htmx:afterSettle', show);
	document.addEventListener('click', function (e) {
		if (!e.target.closest('[data-to-top]')) return;
		var still = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
		window.scrollTo({ top: 0, behavior: still ? 'auto' : 'smooth' });
	});
})();
