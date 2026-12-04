// sw.js — service worker for the desk PWA.
//
// Goal: make the served desk installable + offline-capable WITHOUT ever
// serving a stale wasm/UI to an online user (autoupdate.js polls /wasm-version
// and self-reloads, so freshness when online is mandatory).
//
// Strategy:
//   - content-hashed Angular bundles (…/main.<hash>.js, styles.<hash>.css, lazy
//     chunks) are immutable → cache-first (fast, never stale by construction).
//   - everything else (index, /skywire.wasm, /wasm-version, desk-boot.js, …) is
//     network-first: fresh when online, falls back to the last cached copy only
//     when the network is unavailable (offline launch).
//
// The cache name embeds the build fingerprint (the placeholder below is
// substituted by hv serve with the same /wasm-version hash the page boots with).
// So every new
// skywire build ships a byte-different sw.js → the browser detects a new worker →
// install() re-precaches the fresh shell and activate() purges the prior build's
// cache. Routine deploys need no manual edit here.

const CACHE_PREFIX = 'skywire-wasm-visor-';
const CACHE_VERSION = CACHE_PREFIX + '__BUILD__';
// The shell to precache is per serving context — the standalone wasm-visor
// page and the hypervisor-served desk load different files — so the server
// substitutes the list (a JSON array) along with the build fingerprint.
const PRECACHE = __PRECACHE__;

// Content-hashed (immutable) build assets: Angular emits main.<hash>.js,
// styles.<hash>.css, <chunk>.<hash>.js — an 8+ hex-char segment between dots.
const IMMUTABLE = /\.[0-9a-f]{8,}\.(js|css)$/i;

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(CACHE_VERSION)
      .then((cache) => cache.addAll(PRECACHE).catch(() => undefined))
      .then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    // Only this worker's own older caches: the page keeps others beside it
    // (bottle's program store, "bottle-programs", holds installed programs),
    // and a deploy must not clear them.
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k.startsWith(CACHE_PREFIX) && k !== CACHE_VERSION).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  const req = event.request;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) { return; } // never touch cross-origin
  if (req.method !== 'GET') { return; }

  // The auto-updater's build-version poll MUST always reach the real server — a
  // cached value would mask a new build forever. Don't intercept it at all
  // (return without respondWith() → the browser does its normal network fetch).
  if (url.pathname === '/wasm-version') { return; }

  // API calls are live data: never cached, and never answered with the shell,
  // which the dashboard read as JSON ("Unexpected token '<'") when the
  // hypervisor was not there. Under a desk prefix the path is /vnet/<port>/api/.
  if (/(^|\/)api\//.test(url.pathname)) { return; }

  if (IMMUTABLE.test(url.pathname)) {
    // cache-first: hashed bundles can't change under a fixed URL.
    event.respondWith(
      caches.match(req).then((hit) => hit || fetch(req).then((res) => putInCache(event, req, res)))
    );
    return;
  }

  // network-first: online → fresh (autoupdate stays correct); offline → cache.
  event.respondWith(
    fetch(req)
      .then((res) => putInCache(event, req, res))
      .catch((err) => caches.match(req).then((hit) => {
        if (hit) return hit;
        // Only a page load falls back to the shell; anything else fails.
        if (req.mode === 'navigate') return caches.match('./').then((shell) => shell || Promise.reject(err));
        return Promise.reject(err);
      }))
  );
});

function putInCache(event, req, res) {
  // Only cache complete, basic (same-origin) 200s; clone before the body is used.
  if (res && res.status === 200 && res.type === 'basic') {
    const copy = res.clone();
    // Two things this must survive, both of which happen with the wasm blob
    // because it is tens of megabytes and takes real time to arrive:
    //
    // waitUntil — without it the worker may be shut down while the body is
    // still streaming into the cache, and the write dies half-done.
    //
    // catch — cache.put() rejects if the body cannot be read to the end (the
    // server restarted mid-download, the tab went away, storage is full). That
    // is a failed optimisation, not a failed request: the response has already
    // been returned to the page. Unhandled, it surfaced as "Uncaught (in
    // promise) NetworkError: Failed to execute 'put' on 'Cache'", which reads
    // like a broken page and is not one.
    const write = caches
      .open(CACHE_VERSION)
      .then((cache) => cache.put(req, copy))
      .catch(() => {});
    if (event && typeof event.waitUntil === 'function') { event.waitUntil(write); }
  }
  return res;
}
