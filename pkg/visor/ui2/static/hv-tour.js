/*
 * hv-tour.js is the guided walk through the dashboard. Layout loads it on
 * every page. It dims the page, lights up one element at a time and shows a
 * callout with Back, Next and Skip. The words are in hv-tour.md beside it.
 *
 * Each ui2 page is a full page load, so the running tour keeps its step in
 * sessionStorage and picks it up on the page a step opened. docs/tours.md
 * describes both tours and the desk's hand-off to this one.
 */
(function () {
  "use strict";

  var SEEN_KEY = "skywire-hv-tour-seen";
  var RUN_KEY = "skywire-hv-tour-run";
  var HL_ID = "skywire-hv-tour-hl";
  var script = document.currentScript;
  var running = false;

  function textURL() {
    var t = script && script.getAttribute("data-text");
    return new URL(t || "static/hv-tour.md", document.baseURI).href;
  }


  // label is a button's text in the page's language, from the script tag's
  // data-label-<name>, else English.
  function label(name, english) {
    return (script && script.getAttribute("data-label-" + name)) || english;
  }

  // The script tag says whether the hypervisor runs in a browser tab.
  function detectMode() {
    return script && script.hasAttribute("data-wasm") ? "wasm" : "native";
  }

  // The login page is the one page with no session behind it.
  function insideApp() {
    return !document.querySelector('form[action="login"]');
  }

  // ------------------------------------------------------------------- steps

  // route is a page relative to the document base. sel is a comma list in
  // priority order (see pickTarget). nativeOnly steps are skipped on a browser
  // visor, which hides those pages. short marks the steps of the short path.
  function wiring(tab) {
    var list = "./";
    return {
      "visor-list": { short: true, route: list, sel: "section.card[data-nodes]" },
      "key": { short: true, route: list, sel: "table.nodes td.pk" },
      "label": { route: list, sel: "table.nodes td.name" },
      "dmsg": { route: list, sel: "table.nodes td.num.small" },
      "transport-counts": { short: true, route: list, sel: "table.nodes td.num" },
      "info": { route: tab("info"), sel: "main section.card" },
      "transports": { short: true, route: tab("transports"), sel: "main section.card" },
      "routing": { short: true, route: tab("routing"), sel: "main section.card" },
      "bandwidth": { nativeOnly: true, route: tab("bandwidth"), sel: "main section.card" },
      "apps": { short: true, route: tab("apps"), sel: "main section.card" },
      "mail": { route: tab("mail"), sel: "main section.card" },
      "terminal": { route: tab("terminal"), sel: "main section.card" },
      "uptime": { nativeOnly: true, route: tab("uptime"), sel: "main section.card" },
      "logs": { route: tab("logs"), sel: "main section.card" },
      "visor-settings": { nativeOnly: true, route: tab("settings"), sel: "main section.card" },
      "mesh-visors": { short: true, route: "network", sel: "main section.card" },
      "mesh-transports": { route: "transports", sel: "main section.card" },
      "visualizer": { route: "transports", sel: 'header.top a[href="tp-viz/"], header.top a[href="route-viz"]' },
      "services": { route: "services", sel: "main section.card" },
      "mesh-uptime": { route: "uptime", sel: "main section.card" },
      "rewards": { nativeOnly: true, route: "rewards", sel: "main section.card" },
      "resources": { nativeOnly: true, route: "resources", sel: "main section.card" },
      "hv-settings": { route: "settings", sel: "main section.card" },
      "close": { short: true }
    };
  }

  // mdInline renders `code`, **bold** and *italic*.
  function mdInline(s) {
    var codes = [];
    s = s.replace(/`([^`]+)`/g, function (_, c) {
      codes.push("<code>" + c.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;") + "</code>");
      return "\u0000" + (codes.length - 1) + "\u0000";
    });
    s = s.replace(/\*\*([^*]+)\*\*/g, "<b>$1</b>").replace(/\*([^*]+)\*/g, "<i>$1</i>");
    return s.replace(/\u0000(\d+)\u0000/g, function (_, n) { return codes[+n]; });
  }

  // mdBlock renders a field. Blank lines separate paragraphs and a run of
  // "- " lines is a list.
  function mdBlock(text) {
    var out = "", para = [], items = [], prev = "";
    function flush() {
      if (para.length) {
        if (prev === "p") { out += "<br><br>"; }
        out += mdInline(para.join(" "));
        para = []; prev = "p";
      }
      if (items.length) {
        out += "<ul>" + items.map(function (i) { return "<li>" + mdInline(i) + "</li>"; }).join("") + "</ul>";
        items = []; prev = "ul";
      }
    }
    text.split("\n").forEach(function (line) {
      var t = line.trim();
      if (!t) { flush(); return; }
      if (t.indexOf("- ") === 0) {
        if (para.length) { flush(); }
        items.push(t.slice(2));
        return;
      }
      if (items.length) { flush(); }
      para.push(t);
    });
    flush();
    return out;
  }

  // parseTour reads hv-tour.md into steps. Text before the first "## " is the
  // file's own notes.
  function parseTour(md) {
    var steps = [], step = null, field = null;
    var fieldRE = /^(Title|Body)(?: \((wasm|native)\))?:\s*(.*)$/;
    var panelRE = /^(More|Notice):\s*(.+)$/;
    function close() {
      if (!field) { return; }
      var text = field.lines.join("\n");
      if (field.kind === "Title") { step.title[field.mode] = mdInline(text.trim()); }
      if (field.kind === "Body") { step.body[field.mode] = mdBlock(text); }
      if (field.kind === "More") { step.more = { summary: mdInline(field.label), panel: mdBlock(text) }; }
      if (field.kind === "Notice") { step.disc = { summary: mdInline(field.label), details: mdBlock(text) }; }
      field = null;
    }
    md.split("\n").forEach(function (line) {
      var h = line.match(/^## (\S+)\s*$/);
      if (h) {
        close();
        step = { id: h[1], title: {}, body: {} };
        steps.push(step);
        return;
      }
      if (!step) { return; }
      var m = line.match(fieldRE);
      if (m) {
        close();
        field = { kind: m[1], mode: m[2] || "both", lines: m[3] ? [m[3]] : [] };
        return;
      }
      var p = line.match(panelRE);
      if (p) {
        close();
        field = { kind: p[1], label: p[2], lines: [] };
        return;
      }
      if (field) { field.lines.push(line); }
    });
    close();
    return steps;
  }

  function buildSteps(text, tab) {
    var wire = wiring(tab);
    var out = [];
    parseTour(text).forEach(function (s) {
      var w = wire[s.id];
      if (!w) { console.error("hv-tour: step '" + s.id + "' in hv-tour.md has no wiring in hv-tour.js"); return; }
      Object.keys(w).forEach(function (k) { s[k] = w[k]; });
      out.push(s);
    });
    return out;
  }

  // ------------------------------------------------------------------- state

  function runSave(st) {
    try { sessionStorage.setItem(RUN_KEY, JSON.stringify(st)); } catch (e) { /* storage off */ }
  }
  function runLoad() {
    try { return JSON.parse(sessionStorage.getItem(RUN_KEY) || "null"); } catch (e) { return null; }
  }
  function runClear() {
    try { sessionStorage.removeItem(RUN_KEY); } catch (e) { /* storage off */ }
  }

  // pageURL is route resolved against the base. A framed page keeps embed=1.
  function pageURL(route) {
    var u = new URL(route, document.baseURI);
    if (new URL(location.href).searchParams.get("embed") === "1") { u.searchParams.set("embed", "1"); }
    return u;
  }

  // ------------------------------------------------------------------ engine

  // start runs the tour. path is "short", "full", or "" to offer the choice.
  // at is the step to resume on, already on its page.
  function start(path, at) {
    if (running || document.getElementById(HL_ID)) { return; }
    running = true;
    fetch(textURL()).then(function (r) {
      if (!r.ok) { throw new Error("HTTP " + r.status); }
      return r.text();
    }).then(function (text) { run(text, path || "", at); }, function (err) {
      running = false;
      runClear();
      console.error("hv-tour: could not load " + textURL() + ": " + err.message);
    });
  }

  function run(text, path, at) {
    var mode = detectMode();
    function pick(v) {
      if (v && typeof v === "object") { return v[mode] != null ? v[mode] : (v.both != null ? v.both : ""); }
      return v == null ? "" : v;
    }

    // The visor steps open this hypervisor's own visor, by key when the page
    // names it, else through the nodes/local alias.
    var hvpk = document.body.getAttribute("data-hvpk") || "";
    function tab(name) { return hvpk ? "visors/" + hvpk + "/" + name : "nodes/local/" + name; }

    var all = buildSteps(text, tab).filter(function (s) { return !(s.nativeOnly && mode !== "native"); });
    function stepsOnPath(p) { return all.filter(function (s) { return p !== "short" || s.short; }); }
    var steps = stepsOnPath(path);

    injectStyles();
    var hl = document.createElement("div");
    hl.id = HL_ID;
    hl.className = "skywire-tour-hl";
    document.body.appendChild(hl);
    var call = document.createElement("div");
    call.className = "skywire-tour-call";
    document.body.appendChild(call);

    var i = 0, pending = null, current = null, step = null;

    function cleanup() {
      if (pending) { clearTimeout(pending); pending = null; }
      clearInterval(follow);
      hl.remove();
      call.remove();
      window.removeEventListener("resize", reposition);
      window.removeEventListener("scroll", reposition, true);
      running = false;
      runClear();
      try { localStorage.setItem(SEEN_KEY, "1"); } catch (e) { /* private mode */ }
    }

    // pickTarget takes the first selector of the list that matches a visible
    // element, rather than whichever comes first in the document.
    function pickTarget(sel) {
      if (!sel) { return null; }
      var parts = sel.split(",");
      for (var p = 0; p < parts.length; p++) {
        var nodes = document.querySelectorAll(parts[p].trim());
        for (var n = 0; n < nodes.length; n++) {
          if (nodes[n].getClientRects().length) { return nodes[n]; }
        }
      }
      return null;
    }

    function reposition() {
      if (!current) {
        hl.style.opacity = "0";
        call.style.top = "50%";
        call.style.left = "50%";
        call.style.transform = "translate(-50%,-50%)";
        return;
      }
      var r = current.getBoundingClientRect(), pad = 6;
      hl.style.opacity = "1";
      hl.style.top = (r.top - pad) + "px";
      hl.style.left = (r.left - pad) + "px";
      hl.style.width = (r.width + pad * 2) + "px";
      hl.style.height = (r.height + pad * 2) + "px";
      // The callout goes under the target, above it, or in the middle.
      var ch = call.offsetHeight || 220, below = r.bottom + 14;
      call.style.transform = "none";
      if (below + ch < window.innerHeight - 10) {
        call.style.top = below + "px";
      } else if (r.top - ch - 14 > 10) {
        call.style.top = (r.top - ch - 14) + "px";
      } else {
        call.style.top = Math.max(10, (window.innerHeight - ch) / 2) + "px";
      }
      var cw = call.offsetWidth || 420;
      call.style.left = Math.min(Math.max(10, r.left), window.innerWidth - cw - 10) + "px";
    }

    // htmx swaps a polled list for a new one, so a target that left the
    // document is found again.
    var follow = setInterval(function () {
      if (current && !current.isConnected && step) {
        current = pickTarget(step.sel);
        reposition();
      }
    }, 1000);
    window.addEventListener("resize", reposition);
    window.addEventListener("scroll", reposition, true);

    function render() {
      var total = steps.length, parts = [];
      if (path) { parts.push('<div class="skywire-tour-count">' + (i + 1) + " / " + total + "</div>"); }
      parts.push("<h3>" + pick(step.title) + "</h3>");
      parts.push('<div class="skywire-tour-body">' + pick(step.body) + "</div>");
      if (step.more) {
        parts.push('<details class="skywire-tour-more"><summary>' + step.more.summary + "</summary><div>" + step.more.panel + "</div></details>");
      }
      if (step.disc) {
        parts.push('<details class="skywire-tour-more"><summary>' + step.disc.summary + "</summary><div>" + step.disc.details + "</div></details>");
      }
      var forward = path
        ? '<button data-act="next" class="skywire-tour-next">' + (i === total - 1 ? label("done", "Done") : label("next", "Next")) + "</button>"
        : '<button data-act="short" class="skywire-tour-next">' + label("short", "Short tour") + ' (' + stepsOnPath("short").length + ")</button>" +
          '<button data-act="full">' + label("all", "All steps") + ' (' + total + ")</button>";
      parts.push('<div class="skywire-tour-btns"><button data-act="skip" class="skywire-tour-skip">' + label("skip", "Skip") + "</button>" +
        '<span class="skywire-tour-spacer"></span><button data-act="back"' + (i === 0 ? " disabled" : "") + ">" + label("back", "Back") + "</button>" +
        forward + "</div>");
      call.innerHTML = parts.join("");
      call.querySelector('[data-act="skip"]').onclick = cleanup;
      call.querySelector('[data-act="back"]').onclick = function () { go(i - 1); };
      if (path) {
        call.querySelector('[data-act="next"]').onclick = function () {
          if (i === steps.length - 1) { cleanup(); } else { go(i + 1); }
        };
        return;
      }
      call.querySelector('[data-act="short"]').onclick = function () { path = "short"; steps = stepsOnPath(path); go(1); };
      call.querySelector('[data-act="full"]').onclick = function () { path = "full"; steps = stepsOnPath(path); go(1); };
    }

    // go opens step n. A step on another page saves the step and loads that
    // page, where the tour resumes. landed means the page is already the
    // step's, which is how a resumed tour avoids following a redirect again.
    // A target that never shows up leaves the callout in the middle.
    function go(n, landed) {
      if (n < 0 || n >= steps.length) { return; }
      if (pending) { clearTimeout(pending); pending = null; }
      i = n;
      step = steps[i];
      current = null;
      runSave({ path: path, i: i });
      if (step.route && !landed) {
        var u = pageURL(step.route);
        if (u.pathname !== location.pathname) {
          call.style.visibility = "hidden";
          location.assign(u.href);
          return;
        }
      }
      call.style.visibility = "";
      render();
      if (!step.sel) { reposition(); return; }
      var deadline = Date.now() + 8000;
      (function wait() {
        var el = pickTarget(step.sel);
        if (el) {
          current = el;
          try { el.scrollIntoView({ block: "center", behavior: "smooth" }); } catch (e) { /* old browser */ }
          pending = setTimeout(function () { pending = null; reposition(); }, 260);
          return;
        }
        if (Date.now() > deadline) { reposition(); return; }
        pending = setTimeout(wait, 160);
      })();
    }

    go(Math.min(at || 0, steps.length - 1), at != null);
  }

  // ------------------------------------------------------------------ styles

  function injectStyles() {
    if (document.getElementById("skywire-tour-css")) { return; }
    var css = [
      // The dim is the spotlight's own shadow, so the cutout cannot drift.
      ".skywire-tour-hl{position:fixed;z-index:2147483646;border-radius:6px;",
      "box-shadow:0 0 0 9999px rgba(0,0,0,.62),0 0 0 2px #0072FF inset;",
      "pointer-events:none;transition:top .18s,left .18s,width .18s,height .18s,opacity .18s;opacity:0}",
      ".skywire-tour-call{position:fixed;z-index:2147483647;width:min(440px,calc(100vw - 20px));",
      "background:#12161c;color:#e8eef7;border:1px solid #2a3442;border-radius:10px;",
      "padding:16px 18px;box-shadow:0 12px 40px rgba(0,0,0,.55);",
      "font:14px/1.5 Skycoin,Roboto,system-ui,-apple-system,sans-serif;",
      "letter-spacing:normal;text-transform:none;transition:top .18s,left .18s}",
      ".skywire-tour-call h3{margin:.1em 0 .5em;font-size:17px;color:#fff}",
      ".skywire-tour-call code{background:#1e2530;padding:.08em .35em;border-radius:3px;font-size:.92em}",
      ".skywire-tour-call ul{margin:.55em 0;padding-left:1.15em;list-style:disc}",
      ".skywire-tour-call li{margin:.3em 0}",
      ".skywire-tour-count{float:right;opacity:.5;font-size:12px}",
      ".skywire-tour-more{margin-top:.8em;border-top:1px solid #222b36;padding-top:.6em}",
      ".skywire-tour-more summary{cursor:pointer;opacity:.72;font-size:13px}",
      ".skywire-tour-more div{margin-top:.55em;opacity:.85;font-size:13px}",
      ".skywire-tour-btns{display:flex;align-items:center;gap:8px;margin-top:1em}",
      ".skywire-tour-spacer{flex:1}",
      ".skywire-tour-call button{background:#1d2632;color:#dbe6f3;border:1px solid #33404f;",
      "border-radius:6px;padding:.42em .95em;cursor:pointer;font-size:13px}",
      ".skywire-tour-call button:hover:not(:disabled){background:#27323f}",
      ".skywire-tour-call button:disabled{opacity:.38;cursor:default}",
      ".skywire-tour-next{background:#0072FF !important;border-color:#0072FF !important;color:#fff !important}",
      ".skywire-tour-skip{opacity:.6}",
      "#skywire-tour-launch{position:fixed;right:14px;bottom:14px;z-index:2147483645;",
      "width:34px;height:34px;border-radius:50%;border:1px solid rgba(var(--fg),.6);",
      "background:var(--bg-2);color:rgb(var(--fg));font:16px/1 system-ui,sans-serif;cursor:pointer;",
      "box-shadow:0 1px 4px rgba(0,0,0,.35)}",
      "#skywire-tour-launch:hover,#skywire-tour-launch:focus-visible{border-color:var(--accent)}",
      "@media (max-width:767.98px){#skywire-tour-launch{width:40px;height:40px}}"
    ].join("");
    var el = document.createElement("style");
    el.id = "skywire-tour-css";
    el.textContent = css;
    document.head.appendChild(el);
  }

  // ------------------------------------------------------------------- boot

  function addLauncher() {
    if (document.getElementById("skywire-tour-launch")) { return; }
    injectStyles();
    var b = document.createElement("button");
    b.id = "skywire-tour-launch";
    b.type = "button";
    b.textContent = "?";
    b.title = label("launch", "Take the dashboard tour");
    b.setAttribute("aria-label", b.title);
    b.onclick = function () { start(""); };
    document.body.appendChild(b);
  }

  globalThis.skywireStartHvTour = function (path) { start(path || ""); };

  function boot() {
    if (!insideApp()) { return; }
    addLauncher();

    // ?tour=1 or ?tour=full starts every step and ?tour=short the short path,
    // even when the tour was seen. The desk tour hands off this way. The
    // parameter is dropped so a reload does not start over.
    var u = new URL(location.href);
    var m = /^(1|full|short)$/.exec(u.searchParams.get("tour") || "");
    if (m) {
      u.searchParams.delete("tour");
      try { history.replaceState(history.state, "", u.href); } catch (e) { /* sandboxed */ }
      runClear();
      setTimeout(function () { start(m[1] === "short" ? "short" : "full"); }, 300);
      return;
    }

    var st = runLoad();
    if (st && typeof st.i === "number") {
      start(st.path || "", st.i);
      return;
    }

    // A first visit is offered the tour once. A framed page, such as a desk
    // window, waits to be asked.
    var seen = true, framed = true;
    try { seen = !!localStorage.getItem(SEEN_KEY); } catch (e) { /* private mode: do not nag */ }
    try { framed = window.self !== window.top; } catch (e) { /* cross-origin parent */ }
    if (!seen && !framed) { setTimeout(function () { start(""); }, 1200); }
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot);
  } else {
    boot();
  }
})();
