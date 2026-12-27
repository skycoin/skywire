// proc.js — the third leg of bottle: processes for wasm tabs.
//
// jsfs fakes the filesystem and vnet fakes the network; a Unix-shaped
// orchestrator — a shell, `go build`, make — also needs fork/exec. A tab has
// an exact analog: instantiating another wasm module IS spawning a process.
// proc makes that a primitive.
//
//   globalThis.proc.spawn({argv, env, cwd, stdout, stderr, stdin, tty})
//     -> { pid, id, exited: Promise<exitCode>, kill(force), stdin, resize(c, r) }
//
// - argv[0] is resolved against jsfs (absolute, cwd-relative, or PATH-walked),
//   or opts.path in its place, which runs a program whose argv[0] names it
//   otherwise; the file's bytes ARE the program, read asynchronously under a mount.
//   Compiled modules are cached by path so repeat spawns skip the compile.
//   A program too big to hold as bytes is bound to its path with
//   registerModule / registerURL instead, and a caller
//   that keeps programs elsewhere passes opts.bytes or opts.module. Bytes
//   with opts.stamp are compiled once per path and stamp: proc.cached(path,
//   stamp) says when a spawn needs no bytes at all.
// - An installed program lives in the program store, Cache Storage beside
//   jsfs, under a key: proc.storePut(key, body, gz), storeHas, storeRemove,
//   storeRename.
//   opts.store names the key to run; its module is compiled once per key.
// - The child shares globalThis.fs (jsfs) and globalThis.vnet — that sharing
//   is the whole point: a parent writes $WORK, the child compiler reads it.
//   When it exits, the vnet claims it could not unlisten are released for it.
// - stdio is per-process. fds 1/2 route to the caller's stdout/stderr sinks
//   and fd 0 pulls from stdin; unset streams inherit those of the process
//   that spawned the child, or the page defaults when no process did. The
//   active set is swapped around each wasm execution slice (each _resume is
//   synchronous and atomic on the one JS thread), so interleaved processes
//   never cross streams. Pipe them together with proc.pipe().
// - opts.stdin "pipe" gives the child a stdin it can wait on, as a program
//   reading a terminal does: the handle's stdin.write(bytes) feeds it and
//   stdin.close() ends it. A function there is a synchronous puller instead.
//   opts.stdinFd names a jsfs pipe read fd that fd 0 reads instead, one the
//   child shares and does not close: a worker child's stdin, for its children.
// - opts.tty {cols, rows, onRaw} makes the child a terminal program: it finds
//   its size, sets raw mode and hears of resizes through proc.tty(its id), and
//   the parent resizes it with proc.resize(id, cols, rows). Its fds 0-2 stat
//   as the terminal, a character device, except stdin with tty.stdinPiped,
//   which stats as a pipe; without a tty all three stat as pipes.
// - kill() interrupts through the child's own handler when it registered one,
//   and otherwise, or with kill(true), stops it where it stands: exit 130.
// - wait is the child's exit promise; the Go runtime's wasmExit resolves it.
// - every process has an id (opts.id, else "p<pid>"), handed to the child in
//   the env vars named by opts.idEnv (default ["BOTTLE_PID"]). It keys kill()
//   (proc.signals), the vnet claim release, and the post-mortem stderr ring
//   (proc.tails, opted into with opts.tail).
//
// Requires jsfs.js (globalThis.fs, jsfs.stdio). Go's wasm_exec.js may be
// loaded ahead of proc.js or left to the first spawn, which fetches
// proc.assets.wasmExec — importScripts in a worker, a <script> in a page.
// A program TinyGo built runs under TinyGo's loader, proc.assets.wasmExecTinyGo,
// and either kind runs on a page built with the other.
(function () {
	if (globalThis.proc && globalThis.proc.installed) return;
	if (!globalThis.fs || !globalThis.jsfs) throw new Error("proc.js: load jsfs.js first");

	const jsfs = globalThis.jsfs;
	const stdio = jsfs.stdio;

	// The stdio set of the process whose execution slice is currently running.
	// jsfs.stdio's methods delegate here so a child's fd writes reach its own
	// sinks with no per-call fd bookkeeping. Installed lazily at the first
	// spawn — capturing whatever stdio the page has set by then as the page
	// defaults — and re-asserted each spawn, so a page that assigns
	// jsfs.stdio.* after proc.js loads is respected, not clobbered.
	let active = null;
	let pageDefaults = null;

	// deliver hands one write to a sink on a MICROTASK, never synchronously,
	// and always as a COPY.
	//
	// The copy is not optional: the buffer handed to a write is a view onto the
	// writing instance's linear memory, which the instance reuses the moment it
	// resumes. A sink that keeps it (a ring, a postMessage, a terminal that
	// batches) otherwise sees whatever the child wrote next.
	//
	// The deferral is not optional either: a sink that writes into ANOTHER wasm
	// instance — a terminal emulator that is itself a Go program — would, if
	// called inline, nest that instance's frames on top of the writing
	// instance's still-running wasm stack. Two Go runtimes deep on one JS stack
	// overflows it, and the RangeError lands in whichever runtime happens to be
	// executing, corrupting it. A microtask runs once the writer yields, on a
	// clean stack, and microtasks are FIFO so byte order is preserved.
	function deliver(sink, b) {
		if (!sink) return;
		const copy = b.slice();
		queueMicrotask(() => { try { sink(copy); } catch (e) { /* sink gone */ } });
	}

	function installDelegator() {
		if (stdio.stdout && stdio.stdout.__procDelegator) return;
		pageDefaults = { stdout: stdio.stdout, stderr: stdio.stderr, stdin: stdio.stdin, terminal: stdio.terminal };
		const out = (b) => deliver(active ? active.stdout : pageDefaults.stdout, b);
		const err = (b) => deliver(active ? active.stderr : pageDefaults.stderr, b);
		// stdin stays synchronous: it is a PULL the runtime makes mid-slice and
		// must answer from the caller's own stack.
		const inp = () => (active ? active.stdin : pageDefaults.stdin)();
		out.__procDelegator = err.__procDelegator = inp.__procDelegator = true;
		stdio.stdout = out;
		stdio.stderr = err;
		stdio.stdin = inp;
		// A child with a stdin pipe has its fd 0 reads wait on it (jsfs).
		stdio.stdinPipe = () => (active && active.stdinPipe >= 0 ? active.stdinPipe : -1);
		stdio.terminal = (fd) => (active ? active.terminal(fd) : pageDefaults.terminal(fd));
	}

	const moduleCache = new Map(); // path -> WebAssembly.Module
	const registered = new Set(); // paths bound to a module with no jsfs bytes

	// registerModule pre-binds a compiled module to a path, so spawn can run a
	// program whose bytes were never materialized in jsfs.
	//
	// The normal path — bytes in jsfs, compiled on first spawn — assumes a
	// program small enough to hold twice (once as bytes, once compiled). A large
	// module served over HTTP does not fit that: WebAssembly.compileStreaming
	// compiles it as it downloads and never holds the whole thing, and writing
	// the bytes into jsfs purely to satisfy resolution would give back exactly
	// the buffer streaming avoided (skywire.wasm is ~158MB raw, ~40MB gzipped).
	// Register the compiled module under the path it would have occupied and
	// spawn resolves it without ever reading bytes.
	function registerModule(path, mod) {
		if (!path || !mod) return false;
		moduleCache.set(path, mod);
		registered.add(path);
		return true;
	}

	const loaders = new Map(); // path -> () => Promise<WebAssembly.Module>

	// compileURL fetches and compiles a module by URL, streaming: the bytes are
	// compiled as they arrive and the whole file is never held. A ".gz" URL is
	// inflated through DecompressionStream on the way past — static hosting
	// that cannot set Content-Encoding (GitHub Pages, where a 158MB raw module
	// is over the file cap but the ~40MB gzip is not) is otherwise unusable.
	async function compileURL(url) {
		const resp = await fetch(url);
		if (!resp.ok) throw new Error("fetch " + url + ": HTTP " + resp.status);
		let src = resp;
		if (/\.gz(\?|$)/.test(url)) {
			const inflated = resp.body.pipeThrough(new DecompressionStream("gzip"));
			src = new Response(inflated, { headers: { "Content-Type": "application/wasm" } });
		}
		if (WebAssembly.compileStreaming) return WebAssembly.compileStreaming(Promise.resolve(src));
		return WebAssembly.compile(await src.arrayBuffer());
	}

	// registerURL binds a path to a module SERVED at url, compiled on the first
	// spawn that resolves it and cached from then on. registerModule with the
	// fetch deferred: nothing is downloaded by a page that never runs the
	// program, and the compile is shared by concurrent spawns.
	function registerURL(path, url) {
		if (!path || !url) return false;
		registered.add(path);
		moduleCache.delete(path);
		let p = null;
		loaders.set(path, () => (p || (p = compileURL(url).catch((e) => { p = null; throw e; }))));
		return true;
	}

	// A program is run by the loader of the toolchain that built it: Go's
	// wasm_exec.js or TinyGo's, which import different functions and both name
	// their class globalThis.Go. A page built with one can run children built
	// with either: the page's own class serves its kind, and the other is
	// loaded on first need from proc.assets — wasmExecGo or wasmExecTinyGo —
	// taken from globalThis without replacing the page's.

	// kindOf tells a TinyGo module (it imports WASI) from a Go one.
	function kindOf(mod) {
		try {
			return WebAssembly.Module.imports(mod).some((i) => i.module === "wasi_snapshot_preview1") ? "tinygo" : "go";
		} catch (e) { return "go"; }
	}

	// classKind tells which toolchain a loader class serves, by the imports it offers.
	function classKind(cls) {
		try { return new cls().importObject.wasi_snapshot_preview1 ? "tinygo" : "go"; } catch (e) { return "go"; }
	}

	const goClasses = Object.create(null); // kind -> Promise<class>
	let loading = Promise.resolve(); // one loader script at a time: each sets globalThis.Go

	// goClass resolves the loader class for kind. Lazy because a loader is only
	// needed once a program of its kind runs, and realm-aware: a worker has no
	// document to append a <script> to, and importScripts is not defined in a page.
	function goClass(kind) {
		const page = typeof globalThis.Go === "function" ? globalThis.Go : null;
		if (page && classKind(page) === kind) return Promise.resolve(page);
		if (goClasses[kind]) return goClasses[kind];
		const url = kind === "tinygo" ? assets.wasmExecTinyGo : (assets.wasmExecGo || assets.wasmExec);
		const p = loading.then(() => {
			const before = globalThis.Go;
			return (typeof importScripts === "function"
				? new Promise((res) => { importScripts(url); res(); })
				: new Promise((res, rej) => {
					const s = document.createElement("script");
					s.src = url;
					s.onload = res;
					s.onerror = () => rej(new Error("failed to load " + url));
					document.head.appendChild(s);
				})
			).then(() => {
				const cls = globalThis.Go;
				if (before) globalThis.Go = before; // the page keeps its own
				if (typeof cls !== "function" || cls === before) throw new Error(url + " loaded but defines no Go class");
				if (classKind(cls) !== kind) throw new Error(url + " is not a " + kind + " loader");
				return cls;
			});
		});
		loading = p.catch(() => {});
		goClasses[kind] = p.catch((e) => { delete goClasses[kind]; throw e; });
		return goClasses[kind];
	}

	function readProgram(argv0, cwd, env) {
		// A registered module has no bytes to read; resolve it by path alone,
		// honoring the same absolute / cwd-relative / PATH-walk order.
		const reg = (p) => registered.has(p) ? { path: p, bytes: null } : null;
		if (argv0.startsWith("/")) { const r = reg(argv0); if (r) return r; }
		else if (argv0.includes("/")) { const r = reg(join(cwd || jsfs.getCwd(), argv0)); if (r) return r; }
		else for (const dir of ((env && env.PATH) || "/bin").split(":")) {
			const r = reg(join(dir, argv0)); if (r) return r;
		}

		// Resolve argv[0] to bytes in jsfs. Absolute or cwd-relative first,
		// then a PATH walk (env.PATH, colon-separated) as a shell would. A
		// candidate under a mount can only be read asynchronously, so from
		// there on the walk is a promise, which spawn waits for.
		const candidates = argv0.startsWith("/") ? [argv0]
			: argv0.includes("/") ? [join(cwd || jsfs.getCwd(), argv0)]
			: ((env && env.PATH) || "/bin").split(":").map((dir) => join(dir, argv0));
		for (let i = 0; i < candidates.length; i++) {
			if (jsfs.mounted && jsfs.mounted(candidates[i])) return findLater(candidates.slice(i));
			let bytes = null;
			try { bytes = jsfs.readFile(candidates[i]); } catch (e) { /* a missing directory on the way */ }
			if (bytes) return { path: candidates[i], bytes };
		}
		return null;
	}

	async function findLater(candidates) {
		for (const p of candidates) {
			const bytes = await jsfs.readFileAsync(p);
			if (bytes) return { path: p, bytes };
		}
		return null;
	}

	// setCwd enters a directory a process holds. A process may remove its own
	// working directory, which jsfs cannot enter, so that slice keeps the old one.
	function setCwd(d) {
		try { jsfs.setCwd(d); } catch (e) { /* removed since */ }
	}

	function join(a, b) {
		if (b.startsWith("/")) return b;
		return (a.endsWith("/") ? a : a + "/") + b;
	}

	let nextPID = 2; // 1 is the page's own root program by convention

	// ---- signals, tails, and staying collectable ---------------------------
	//
	// Two registries outlive the processes they describe, and BOTH are built by
	// module-scope factories, never inline in spawn.
	//
	// Why that matters: a closure created inside spawn captures spawn's whole
	// scope, which holds `go` — and `go` holds the WebAssembly.Instance, and the
	// instance holds its entire linear memory. Store such a closure in a
	// page-lifetime registry and an exited program's heap is pinned for the life
	// of the page. Measured on a real page: a one-shot command cost ~93MB that
	// never came back. Close over a small plain record instead and the frame
	// dies when the call returns.
	//
	// signals: id -> handler. A child registers its own interrupt here (a Go
	// program from its signal package, keyed by the id it was handed in
	// opts.idEnv); kill() invokes it. Cleared on exit — never call into an
	// instance that is gone.
	const signals = Object.create(null);

	// tails: id -> { argv, tail, filtered, exitInfo }. A plain record, no
	// closures at all. Opt in with opts.tail (bytes); opts.tailFilter (a RegExp)
	// additionally keeps matching LINES in a second, slower-churning ring, for
	// the rare line that explains a failure and would otherwise scroll out of
	// the main ring in seconds under debug spam.
	const tails = Object.create(null);

	// stoppers: id -> the hard kill of a running main-thread child. Set by
	// spawn and deleted at reap, so it pins the program only while it runs.
	const stoppers = Object.create(null);

	// ttys: id -> the terminal record of a child spawned with opts.tty.
	const ttys = Object.create(null);

	function makeKill(id) {
		return function (force) {
			try {
				const h = signals[id];
				if (h && !force) { h(); return true; }
			} catch (e) { /* instance already gone */ }
			const stop = stoppers[id];
			return stop ? stop() : false;
		};
	}

	// makeTTY builds a child's terminal: its size, its raw flag, and the
	// methods the child calls through proc.tty(id). Module scope, closing over
	// the plain record only.
	//
	// Every call that crosses to the other side goes through a microtask. The
	// parent's onRaw is usually a Go function in the PARENT's runtime, and a
	// resize listener is one in the CHILD's; called inline, either would run a
	// second Go runtime on top of the first one's stack (see deliver).
	//
	// The terminal also carries the process's own keys and screen — read waits
	// on its stdin pipe, write goes to its stdout sink — so a program that has
	// no working os.Stdin, such as one stock TinyGo built, still has a tty.
	function makeTTY(o, io) {
		const t = {
			cols: Math.max(1, o.cols | 0) || 80,
			rows: Math.max(1, o.rows | 0) || 24,
			raw: false,
			onRaw: typeof o.onRaw === "function" ? o.onRaw : null,
			listeners: [],
		};
		t.api = {
			size: () => [t.cols, t.rows],
			raw: () => t.raw,
			setRaw(on) {
				on = !!on;
				if (t.raw === on) return;
				t.raw = on;
				const f = t.onRaw;
				if (f) queueMicrotask(() => { try { f(on); } catch (e) { /* parent gone */ } });
			},
			onResize(fn) { if (typeof fn === "function") t.listeners.push(fn); },
			// read(buf, cb) fills buf with what is typed, waiting for it, and
			// calls cb(err, n); n is 0 at the end of the input.
			read(buf, cb) {
				if (io.stdinPipe < 0 || !jsfs.isPipe(io.stdinPipe)) { queueMicrotask(() => cb(null, 0)); return; }
				globalThis.fs.read(io.stdinPipe, buf, 0, buf.length, null, cb);
			},
			write(buf) { deliver(io.stdout, buf); return buf.length; },
		};
		return t;
	}

	// resize changes a child terminal's size and tells the child, later.
	function resize(id, cols, rows) {
		const t = ttys[id];
		if (!t) return false;
		cols = Math.max(1, cols | 0);
		rows = Math.max(1, rows | 0);
		if (t.cols === cols && t.rows === rows) return true;
		t.cols = cols;
		t.rows = rows;
		for (const fn of t.listeners) {
			queueMicrotask(() => { if (ttys[id] === t) { try { fn(cols, rows); } catch (e) { /* child gone */ } } });
		}
		return true;
	}

	// self is the id of the process whose slice is running, or null on the
	// page's own time: how a child that was handed no environment finds itself.
	function self() {
		return active && active.id ? active.id : null;
	}

	// environ is the environment of the process whose slice is running — a
	// copy, with its id under the idEnv names — or null on the page's own time.
	// A program stock TinyGo built is handed none any other way.
	function environ() {
		return active && active.env ? Object.assign({}, active.env) : null;
	}

	// argv is the arguments of the process whose slice is running — a copy —
	// or null on the page's own time. A program TinyGo built is handed none
	// any other way: its os.Args is only a placeholder.
	function argvOf() {
		return active && active.argv ? active.argv.slice() : null;
	}

	// ttyOf is the child's side: its terminal, or null when it has none.
	function ttyOf(id) {
		const t = ttys[id];
		return t ? t.api : null;
	}

	// tailSink wraps a stderr sink so the bytes are also kept in rec. Built HERE
	// so it closes over rec (plain), the caller's sink, and two primitives —
	// nothing that can reach a spawn frame.
	function tailSink(rec, sink, limit, filter) {
		const dec = new TextDecoder();
		let lineBuf = "";
		return function (buf) {
			try {
				const s = dec.decode(buf, { stream: true });
				rec.tail = (rec.tail + s).slice(-limit);
				if (filter) {
					// Capped the same as the ring: a program that writes a lot
					// of stderr with no newline in it must not grow this without
					// bound while it waits for one.
					lineBuf = (lineBuf + s).slice(-limit);
					let nl;
					while ((nl = lineBuf.indexOf("\n")) >= 0) {
						const line = lineBuf.slice(0, nl);
						lineBuf = lineBuf.slice(nl + 1);
						if (filter.test(line)) rec.filtered = (rec.filtered + line + "\n").slice(-limit);
					}
				}
			} catch (e) { /* never let bookkeeping break the write */ }
			if (sink) sink(buf);
		};
	}

	// reap runs the page-side cleanup every exiting process needs: drop its
	// signal handler and release the vnet claims it could not unlisten itself.
	// A dead program's listener entry otherwise fakes liveness forever and holds
	// the port against a rebind. Module scope, and takes only the id.
	function reap(id) {
		try { delete signals[id]; } catch (e) { /* ignore */ }
		delete stoppers[id];
		delete ttys[id];
		try {
			const v = globalThis.vnet;
			if (v && v.releaseOwner) {
				const n = v.releaseOwner(id);
				// Worth saying out loud: a program that exits still holding
				// ports was killed, or crashed, or forgot to close them.
				if (n > 0) console.warn("[proc " + id + "] released " + n + " vnet claim(s) on exit");
				return n;
			}
		} catch (e) { /* ignore */ }
		return 0;
	}

	function spawn(opts) {
		installDelegator();
		opts = opts || {};
		const argv = opts.argv || [];
		if (!argv.length) throw new Error("proc.spawn: empty argv");
		let cwd = opts.cwd || jsfs.getCwd();
		const env = opts.env || {};

		let prog = programOf(opts, opts.path || argv[0], cwd, env);
		const pid = nextPID++;
		const id = opts.id || ("p" + pid);
		if (!prog) {
			// No such file: a real ENOENT, surfaced as a nonzero exit so a
			// shell prints "not found" rather than hanging.
			(opts.stderr || pageDefaults.stderr)(new TextEncoder().encode(argv[0] + ": not found\n"));
			return { pid, id, exited: Promise.resolve(127), kill: makeKill(id), stdin: closedStdin, resize: makeResize(id) };
		}

		// The post-mortem ring, when asked for. Registered BEFORE the program
		// starts so a crash in its first slice is still readable afterwards.
		let rec = null;
		if (opts.tail) {
			rec = { argv: argv.slice(), tail: "", filtered: "", exitInfo: null };
			tails[id] = rec;
		}

		// A stdin pipe: the child holds the read end through stdio.stdinPipe,
		// the caller the write end through the handle's stdin.
		let stdinR = -1, stdinW = -1;
		if (opts.stdin === "pipe") [stdinR, stdinW] = jsfs.pipe();
		// A stream the caller leaves unset is inherited, as across exec: from
		// the process spawning it when a process is (go run's program prints
		// where go prints), from the page otherwise.
		const parent = active || pageDefaults;
		const myStdio = {
			stdout: opts.stdout || parent.stdout,
			stderr: opts.stderr || parent.stderr,
			stdin: typeof opts.stdin === "function" ? opts.stdin : parent.stdin,
			stdinPipe: opts.stdinFd >= 0 && stdinR < 0 ? opts.stdinFd
				: stdinR >= 0 || opts.stdin !== undefined || !active ? stdinR : active.stdinPipe,
			// A child with a tty has its fds on that terminal, except a stdin
			// its parent said is piped from elsewhere.
			terminal: (fd) => !!opts.tty && !(fd === 0 && opts.tty.stdinPiped),
			id,
			env: Object.assign({}, env),
			argv: argv.slice(),
		};
		if (rec) myStdio.stderr = tailSink(rec, myStdio.stderr, opts.tail, opts.tailFilter || null);
		for (const k of idEnvNames(opts)) myStdio.env[k] = id;
		if (opts.tty) ttys[id] = makeTTY(opts.tty, myStdio);

		let exitCode = 0;
		let crashed = false;
		// The hard kill. Until the program is running it only marks the spawn
		// cancelled; once it is, it ends the run where it stands (below).
		let cancelled = false;
		let stopRun = null;
		stoppers[id] = () => {
			if (cancelled) return false;
			cancelled = true;
			exitCode = 130;
			if (stopRun) stopRun();
			return true;
		};
		const exited = (async () => {
			if (typeof prog.then === "function") {
				prog = await prog;
				if (!prog) {
					myStdio.stderr(new TextEncoder().encode(argv[0] + ": not found\n"));
					reap(id);
					closeStdin(stdinR, stdinW);
					if (rec) rec.exitInfo = { code: 127, crashed: false };
					return 127;
				}
			}
			// The Go loader and the program compile in parallel; both may be a
			// network fetch on the first spawn.
			const mod = await resolveModule(prog);
			const Go = await goClass(kindOf(mod));
			if (cancelled) return 130;

			const go = new Go();
			go.argv = argv.slice();
			go.env = Object.assign({}, env);
			// Tell the child its process id, under whatever names it looks for.
			// It is the key it registers its interrupt handler under and the
			// owner tag its vnet claims carry, so kill() and reap() find them.
			for (const k of idEnvNames(opts)) go.env[k] = id;
			let exitHooked = false;
			go.exit = (c) => { exitCode = c; exitHooked = true; };
			// Stock TinyGo writes fds 1 and 2 through WASI straight to the console,
			// past jsfs and so past this process's sinks. Send them through jsfs.
			let memory = null;
			const wasi = go.importObject.wasi_snapshot_preview1;
			if (wasi && wasi.fd_write) {
				const raw = wasi.fd_write;
				wasi.fd_write = function (fd, iovs, n, nwritten) {
					if ((fd !== 1 && fd !== 2) || !memory) return raw.apply(this, arguments);
					const dv = new DataView(memory.buffer);
					let total = 0;
					for (let i = 0; i < n; i++) {
						const p = dv.getUint32((iovs >>> 0) + i * 8, true);
						const len = dv.getUint32((iovs >>> 0) + i * 8 + 4, true);
						if (len) globalThis.fs.writeSync(fd, new Uint8Array(memory.buffer, p, len));
						total += len;
					}
					dv.setUint32(nwritten >>> 0, total, true);
					return 0;
				};
			}

			// enter and leave bracket one execution slice. The process gets its
			// stdio and directory, the caller gets its own back, and a chdir sticks.
			const enter = () => {
				const t = { active, cwd: jsfs.getCwd() };
				active = myStdio;
				setCwd(cwd);
				t.entered = jsfs.getCwd();
				return t;
			};
			const leave = (t) => {
				const now = jsfs.getCwd();
				if (now !== t.entered) cwd = now;
				active = t.active;
				setCwd(t.cwd);
			};

			// Wrap _resume so this process's stdio is the active set for the
			// exact span of each synchronous execution slice, then restored.
			// Covers the initial run and every timer/promise-driven re-entry.
			// TinyGo's loader runs a timer wakeup through _wake rather than
			// _resume, so that entry gets the same wrapper.
			for (const name of ["_resume", "_wake"]) {
				if (typeof go[name] !== "function") continue;
				const raw = go[name].bind(go);
				go[name] = function () {
					// A child's Go runtime schedules timer callbacks (sysmon, the
					// scheduler); one can fire AFTER the program exits, and stock
					// wasm_exec throws "already exited" from _resume, uncaught,
					// which would take the page down. Swallow those late resumes.
					if (go.exited) return;
					const t = enter();
					try {
						return raw();
					} finally {
						leave(t);
					}
				};
			}

			const real = await WebAssembly.instantiate(mod, go.importObject);
			if (cancelled) return 130;
			memory = real.exports.memory || real.exports.mem || null;
			// TinyGo's loader runs a timer wakeup by calling the instance's
			// go_scheduler export straight from setTimeout, past every wrapper on
			// go. Hand run an instance whose export is wrapped too: one whose
			// prototype is the real one, so it is still a WebAssembly.Instance.
			let inst = real;
			let sched = real.exports.go_scheduler;
			if (typeof sched === "function") {
				const ex = Object.assign({}, real.exports);
				ex.go_scheduler = function () {
					if (go.exited || !sched) return;
					const t = enter();
					try { return sched(); } finally { leave(t); }
				};
				inst = Object.create(real, { exports: { value: ex } });
			}
			// A hard kill marks the program exited — the _resume guard above then
			// turns every later callback into it into a no-op — cancels its
			// timers, and ends the wait for it. Called from the caller's stack,
			// never from inside the child's own slice, since one thread runs
			// one of them at a time.
			const killed = new Promise((res) => {
				stopRun = () => {
					go.exited = true;
					clearTimers(go);
					res();
				};
			});
			// run executes the first slice before it returns its promise, so the
			// page's stdio and directory come back as soon as that slice ends.
			const t = enter();
			let running;
			try { running = go.run(inst); } finally { leave(t); }
			try {
				// The program exits, or is killed. TinyGo's loader reports the
				// exit code as run's result rather than through go.exit.
				const ran = await Promise.race([running.then((c) => ({ c })), killed.then(() => null)]);
				if (ran && typeof ran.c === "number" && !exitHooked) exitCode = ran.c;
			} catch (e) {
				crashed = true;
				throw e;
			} finally {
				reap(id);
				stopRun = null;
				closeStdin(stdinR, stdinW);
				if (rec) rec.exitInfo = { code: exitCode, crashed: crashed };
				// Cancel any timer callbacks the child's Go runtime still had
				// pending. Stock wasm_exec never clears _scheduledTimeouts on
				// exit, and its setTimeout handler spins
				//   while (this._scheduledTimeouts.has(id)) this._resume()
				// — which, once the program has exited, loops forever calling a
				// _resume that returns immediately (see the guard above),
				// pegging the thread and hanging the page. A short-lived child
				// (compile -V=full) rarely has one pending; a real compile
				// does, which is why it hung and version queries did not.
				clearTimers(go);
				// JS callbacks the program registered can outlive it and keep go
				// reachable, and go.mem alone pins the whole wasm memory.
				go.mem = null;
				delete go._inst;
				// The wrappers above share this frame, so a surviving callback pins these too.
				memory = null;
				sched = null;
			}
			return exitCode;
		})().catch((e) => {
			// A failure to fetch, compile or instantiate never reaches the run
			// phase's cleanup, so do it here: the ring must still record how
			// this process ended, and nothing should be left registered.
			reap(id);
			closeStdin(stdinR, stdinW);
			if (rec && !rec.exitInfo) rec.exitInfo = { code: exitCode || 1, crashed: true };
			throw e;
		});
		return { pid, id, exited, kill: makeKill(id), stdin: stdinW >= 0 ? stdinOf(stdinW) : closedStdin, resize: makeResize(id) };
	}

	// makeResize is the handle's resize, built here so the handle a caller keeps
	// closes over the id alone and never over a spawn frame.
	function makeResize(id) {
		return (cols, rows) => resize(id, cols, rows);
	}

	// closedStdin is the stdin of a child spawned without a pipe.
	const closedStdin = Object.freeze({ write: () => false, close: () => {} });

	// stdinOf is the caller's end of a child's stdin pipe. A write after the
	// child has gone reports false rather than throwing.
	function stdinOf(w) {
		let open = true;
		return {
			write(b) {
				if (!open) return false;
				try { globalThis.fs.writeSync(w, b); return true; } catch (e) { return false; }
			},
			close() {
				if (!open) return;
				open = false;
				try { globalThis.fs.pipeRelease(w); } catch (e) { /* gone */ }
			},
		};
	}

	// closeStdin drops a finished child's stdin pipe. A read it was still
	// waiting in is forgotten, not answered: there is no program to answer.
	function closeStdin(r, w) {
		if (r >= 0) jsfs.pipeDrop(r);
		else if (w >= 0) jsfs.pipeDrop(w);
	}

	// clearTimers cancels the timer callbacks a Go runtime still had pending.
	function clearTimers(go) {
		if (!go._scheduledTimeouts) return;
		for (const h of go._scheduledTimeouts.values()) {
			try { clearTimeout(h); } catch (e) { /* ignore */ }
		}
		go._scheduledTimeouts.clear();
	}

	// idEnvNames normalises opts.idEnv: a string, a list, or the default.
	function idEnvNames(opts) {
		const v = opts.idEnv;
		if (!v) return ["BOTTLE_PID"];
		return typeof v === "string" ? [v] : v;
	}

	// resolveModule turns a resolved program into a compiled module: the cache
	// first, then a registered URL loader, then the bytes from jsfs.
	// Programs a caller keeps outside jsfs, compiled and kept by path for as
	// long as their stamp (whatever tells one version from the next: a size and
	// a time, say) stays the same. path -> { stamp, mod }
	const stamped = new Map();

	// cached reports whether path's program, as of stamp, is compiled and
	// kept, so a caller can spawn it with no bytes at all.
	function cached(path, stamp) {
		const e = stamped.get(path);
		return !!(e && e.stamp === stamp);
	}

	// storeCompiles shares one compile of a stored program among the spawns
	// that ask for it before it is done. key -> Promise<WebAssembly.Module>
	const storeCompiles = new Map();

	// programOf is what spawn runs: a compiled module given, a program in the
	// store, a program kept by stamp, bytes given, or argv[0] resolved in jsfs.
	function programOf(opts, argv0, cwd, env) {
		if (opts.module) return { path: argv0, module: opts.module };
		if (opts.store) return { path: argv0, store: String(opts.store) };
		const stamp = opts.stamp === undefined || opts.stamp === null ? null : String(opts.stamp);
		if (stamp !== null && cached(argv0, stamp)) return { path: argv0, module: stamped.get(argv0).mod };
		if (opts.bytes) return { path: argv0, bytes: opts.bytes, stamp };
		return readProgram(argv0, cwd, env);
	}

	async function resolveModule(prog) {
		if (prog.module) return prog.module;
		if (prog.store !== undefined) {
			const k = "store:" + prog.store;
			const hit = moduleCache.get(k);
			if (hit) return hit;
			if (!storeCompiles.has(prog.store)) {
				storeCompiles.set(prog.store, compileStored(prog.store)
					.then((mod) => { moduleCache.set(k, mod); return mod; })
					.finally(() => storeCompiles.delete(prog.store)));
			}
			return storeCompiles.get(prog.store);
		}
		if (prog.stamp !== undefined) {
			const mod = await WebAssembly.compile(prog.bytes);
			if (prog.stamp !== null) stamped.set(prog.path, { stamp: prog.stamp, mod });
			return mod;
		}
		const hit = moduleCache.get(prog.path);
		if (hit) return hit;
		const load = loaders.get(prog.path);
		if (load) {
			const mod = await load();
			moduleCache.set(prog.path, mod);
			return mod;
		}
		if (!prog.bytes) throw new Error("proc: no module registered for " + prog.path);
		const mod = await WebAssembly.compile(prog.bytes);
		moduleCache.set(prog.path, mod);
		return mod;
	}

	// pipeSink(fd) returns a plain stdout/stderr sink that writes a child's
	// output into a jsfs pipe (whose read end the parent holds). It is an
	// ordinary JS function, NOT a Go callback, so a child writing its stdout
	// never re-enters the parent's Go runtime — the bytes cross in jsfs.
	function pipeSink(fd) {
		return function (chunk) {
			try { globalThis.fs.writeSync(fd, chunk); } catch (e) { /* read end gone */ }
		};
	}

	// pipeSource(fd) returns a stdin puller draining a jsfs pipe. jsfs pipe
	// reads are async (they block until data), but proc's stdin puller is
	// synchronous, so this returns only what is already queued and never
	// blocks — enough for the toolchain, whose children do not read stdin.
	function pipeSource(fd) {
		return function () {
			return null; // best-effort: no synchronous drain of a blocking pipe
		};
	}

	// ---- off-thread children ----------------------------------------------
	//
	// spawn() above runs a child on the page's one JS thread, which is what makes
	// its stdio and cwd juggling correct — and what makes a long compile freeze
	// the tab for the length of the build. spawnWorker runs the same child in a
	// Worker instead. The child keeps the parent's filesystem: fsbridge hands it
	// a blocking, synchronous view of the page's jsfs, so `go build` in a worker
	// still sees the files the shell wrote a moment ago on the main thread. That
	// view needs a SharedArrayBuffer. On a page without cross-origin isolation a
	// Go child gets fsbridge's MessagePort view instead, and a TinyGo child,
	// whose runtime cannot wait on a callback, is refused.
	//
	// Two things do NOT cross the bridge:
	//   - stdout/stderr, which post back as messages and are handed to this
	//     process's sinks on the page. Routing them through the filesystem would
	//     land them in the OWNER's active stdio, which belongs to whatever the
	//     main thread happens to be running.
	//   - stdin, which reads EOF unless opts.stdin is "pipe". Then fd 0 reads a
	//     jsfs pipe through the bridge, waiting for bytes as a read of a
	//     terminal does, and the handle's stdin writes the other end.
	//
	// The compiled module is posted rather than the program bytes: a
	// WebAssembly.Module is structured-cloneable, so the page's compile cache is
	// reused and a spawn costs an instantiate rather than a recompile.

	// Asset URLs default to the directory proc.js itself was loaded from, so a
	// page that serves bottle's files together needs no configuration.
	const BASE = (typeof document !== 'undefined' && document.currentScript && document.currentScript.src)
		? document.currentScript.src.replace(/[^/]*$/, '')
		: (globalThis.location ? globalThis.location.origin + '/' : '/');
	// wasmExec is Go's loader, for a page that has none yet; wasmExecGo, when
	// set, takes its place, and wasmExecTinyGo is TinyGo's.
	const assets = {
		fsbridge: BASE + 'fsbridge.js',
		wasmExec: BASE + 'wasm_exec.js',
		wasmExecGo: '',
		wasmExecTinyGo: BASE + 'wasm_exec_tinygo.js',
	};

	const WORKER_SRC = `
self.onmessage = async (ev) => {
  const m = ev.data;
  try {
    // The filesystem before the loader: TinyGo's decides when it loads whether
    // there is a globalThis.fs, and without one answers every file call ENOSYS.
    importScripts(m.assets.fsbridge);
    if (m.sab) fsbridge.install(m.sab, { cwd: m.cwd });
    else await fsbridge.installAsync(m.fsPort, { cwd: m.cwd });
    importScripts(m.assets.wasmExec);

    // stdout/stderr go home as messages, not through the filesystem. The buffer
    // is copied first: it is a view onto the wasm instance's memory, and
    // posting a view clones the WHOLE memory behind it.
    const bridged = globalThis.fs;
    const rawWriteSync = bridged.writeSync.bind(bridged);
    const rawWrite = bridged.write.bind(bridged);
    const rawRead = bridged.read.bind(bridged);
    const say = (fd, b) => postMessage(fd === 1 ? { out: b.slice() } : { err: b.slice() });

    bridged.writeSync = (fd, buf) => {
      if (fd === 1 || fd === 2) { say(fd, buf); return buf.length; }
      return rawWriteSync(fd, buf);
    };
    bridged.write = (fd, buf, offset, length, position, cb) => {
      if (fd === 1 || fd === 2) {
        say(fd, buf.subarray(offset, offset + length));
        queueMicrotask(() => cb(null, length));
        return;
      }
      return rawWrite(fd, buf, offset, length, position, cb);
    };
    bridged.read = (fd, buf, offset, length, position, cb) => {
      if (fd === 0) {
        // The parent's stdin pipe when it asked for one, otherwise EOF.
        if (m.stdinFd >= 0) return rawRead(m.stdinFd, buf, offset, length, null, cb);
        queueMicrotask(() => cb(null, 0)); return;
      }
      return rawRead(fd, buf, offset, length, position, cb);
    };
    // A vnet that the loader brought stays: it can listen, the dialer cannot.
    if (m.procPort) installProc(m.procPort, m.vnet && !globalThis.vnet);

    const go = new Go();
    go.argv = m.argv.slice();
    go.env = Object.assign({}, m.env);
    let code = 0;
    go.exit = (c) => { code = c; };

    // Same late-resume guard as the main-thread path: a timer callback can fire
    // after the program exits, and stock wasm_exec throws "already exited".
    const rawResume = go._resume.bind(go);
    go._resume = function () { if (go.exited) return; return rawResume(); };

    const inst = await WebAssembly.instantiate(m.mod, go.importObject);
    await go.run(inst);

    if (go._scheduledTimeouts) {
      for (const h of go._scheduledTimeouts.values()) { try { clearTimeout(h); } catch (e) {} }
      go._scheduledTimeouts.clear();
    }
    postMessage({ exit: code });
  } catch (e) {
    postMessage({ err: new TextEncoder().encode('proc: ' + ((e && e.stack) || e) + '\\n') });
    postMessage({ exit: 1 });
  }
};

// installProc gives the program a proc whose children the spawning thread
// starts, as cmd/go starts compile and link. A stream that is a function here
// gets the child's output posted back; an unset one goes where this
// program's own output goes. A pipe stdin is pumped across. With withVnet
// the program also dials the spawning thread's vnet, as cmd/go does to fetch
// modules through ALL_PROXY; it cannot listen.
function installProc(port, withVnet) {
  const kids = new Map();
  let seq = 0;
  const conns = withVnet ? installVnetDialer(port) : null;
  port.onmessage = (ev) => {
    const r = ev.data;
    if (r.cid !== undefined) { if (conns) conns.deliver(r); return; }
    const k = kids.get(r.sid);
    if (!k) return;
    if (r.fd) { if (k.sinks[r.fd]) k.sinks[r.fd](r.b); return; }
    if (r.exit !== undefined) { kids.delete(r.sid); k.resolve(r.exit); }
  };
  const tagged = (fd, f) => { f.pipeFd = fd; return f; };
  const pump = (sid, fd) => {
    const buf = new Uint8Array(32768);
    const next = () => fs.read(fd, buf, 0, buf.length, null, (err, n) => {
      if (err || !n) { port.postMessage({ sid: sid, inEnd: true }); return; }
      port.postMessage({ sid: sid, in: buf.slice(0, n) });
      next();
    });
    next();
  };
  const start = (method, o) => {
    o = o || {};
    const sid = ++seq, sinks = {};
    const req = {};
    for (const k of ['argv', 'env', 'cwd', 'path', 'stamp', 'store', 'bytes', 'id', 'idEnv']) {
      if (o[k] !== undefined) req[k] = o[k];
    }
    if (typeof o.stdout === 'function') { sinks[1] = o.stdout; req.stdout = true; }
    if (typeof o.stderr === 'function') { sinks[2] = o.stderr; req.stderr = true; }
    const fromPipe = typeof o.stdin === 'function' && o.stdin.pipeFd !== undefined;
    if (o.stdin === 'pipe' || fromPipe) req.stdin = 'pipe';
    const exited = new Promise((resolve) => kids.set(sid, { sinks: sinks, resolve: resolve }));
    port.postMessage({ sid: sid, method: method, opts: req });
    if (fromPipe) pump(sid, o.stdin.pipeFd);
    return {
      pid: sid, id: 'c' + sid, exited: exited,
      kill: (force) => { port.postMessage({ sid: sid, kill: true, force: !!force }); return kids.has(sid); },
      stdin: {
        write: (b) => { port.postMessage({ sid: sid, in: b.slice() }); return kids.has(sid); },
        close: () => port.postMessage({ sid: sid, inEnd: true }),
      },
      resize: () => {},
    };
  };
  globalThis.proc = {
    installed: true,
    spawn: (o) => start('spawn', o),
    spawnWorker: (o) => start('spawnWorker', o),
    pipeSink: (fd) => tagged(fd, (b) => { try { fs.writeSync(fd, b); } catch (e) { /* read end gone */ } }),
    pipeSource: (fd) => tagged(fd, () => null),
  };
}

// installVnetDialer is the dialing half of vnet.js over port: a dial returns
// at once and a refused one reads as EOF. The thread that spawned this one
// holds the real conn (serveChildren).
function installVnetDialer(port) {
  const conns = new Map();
  let next = 1;
  const wake = (c) => { const f = c.wake; c.wake = null; if (f) queueMicrotask(f); };
  globalThis.vnet = {
    installed: true,
    dial(p, owner) {
      const id = next++;
      conns.set(id, { q: [], eof: false, wake: null });
      port.postMessage({ cid: id, dial: p, owner: owner || '' });
      return id;
    },
    send(id, side, b) {
      if (!conns.has(id)) return false;
      port.postMessage({ cid: id, send: b.slice() });
      return true;
    },
    recv(id) { const c = conns.get(id); return c && c.q.length ? c.q.shift() : null; },
    eof(id) { const c = conns.get(id); return !c || (c.eof && !c.q.length); },
    onReadable(id, side, cb) {
      const c = conns.get(id);
      if (!c || c.q.length || c.eof) { queueMicrotask(cb); return; }
      c.wake = cb;
    },
    close(id) { if (conns.delete(id)) port.postMessage({ cid: id, close: true }); },
    listen() { return false; },
    unlisten() {},
    listening() { return false; },
    releaseOwner() { return 0; },
  };
  return {
    deliver(r) {
      const c = conns.get(r.cid);
      if (!c) return;
      if (r.data) c.q.push(r.data);
      if (r.eof) c.eof = true;
      wake(c);
    },
  };
}
`;

	let workerURL = null;
	function workerBlobURL() {
		if (!workerURL) workerURL = URL.createObjectURL(new Blob([WORKER_SRC], { type: 'text/javascript' }));
		return workerURL;
	}

	// spawnWorker mirrors spawn's contract — {pid, exited} — so a caller swaps
	// one for the other without knowing which thread the child landed on.
	function spawnWorker(opts) {
		installDelegator();
		opts = opts || {};
		const argv = opts.argv || [];
		if (!argv.length) throw new Error('proc.spawnWorker: empty argv');
		if (!globalThis.fsbridge) throw new Error('proc.spawnWorker: fsbridge.js not loaded');
		// Without cross-origin isolation there is no SharedArrayBuffer, so the
		// child reaches jsfs over a MessagePort instead. Only Go's runtime can
		// use that, see fsbridge.clientAsync.
		const shared = typeof SharedArrayBuffer !== 'undefined' && !!globalThis.crossOriginIsolated;

		const cwd = opts.cwd || jsfs.getCwd();
		const env = Object.assign({}, opts.env || {});
		let prog = programOf(opts, opts.path || argv[0], cwd, env);
		const pid = nextPID++;
		const id = opts.id || ('p' + pid);
		for (const k of idEnvNames(opts)) env[k] = id;
		let rec = null;
		if (opts.tail) {
			rec = { argv: argv.slice(), tail: '', filtered: '', exitInfo: null };
			tails[id] = rec;
		}
		const myStdio = {
			stdout: opts.stdout || pageDefaults.stdout,
			stderr: opts.stderr || pageDefaults.stderr,
		};
		if (rec) myStdio.stderr = tailSink(rec, myStdio.stderr, opts.tail, opts.tailFilter || null);
		if (!prog) {
			myStdio.stderr(new TextEncoder().encode(argv[0] + ': not found\n'));
			if (rec) rec.exitInfo = { code: 127, crashed: false };
			return { pid, id, exited: Promise.resolve(127), kill: () => false, stdin: closedStdin };
		}

		// A stdin pipe: the worker reads its read end through the bridge, the
		// caller writes the other end through the handle's stdin.
		let stdinR = -1, stdinW = -1;
		if (opts.stdin === "pipe") [stdinR, stdinW] = jsfs.pipe();

		let sab = null, fsPort = null, stopServing;
		if (shared) {
			sab = new SharedArrayBuffer(opts.sabBytes || (1 << 20));
			stopServing = globalThis.fsbridge.serve(sab);
		} else {
			const ch = new MessageChannel();
			stopServing = globalThis.fsbridge.serveAsync(ch.port1);
			fsPort = ch.port2;
		}
		const w = new Worker(workerBlobURL());
		let settled = false;
		const kidCh = new MessageChannel();
		const kids = serveChildren(kidCh.port1, myStdio, stdinR >= 0 ? stdinR : (opts.stdinFd >= 0 ? opts.stdinFd : -1));

		let terminate = null;
		let notFound = null;
		const exited = new Promise((resolve) => {
			const finish = (code, wasCrash) => {
				if (settled) return;
				settled = true;
				stopServing();
				w.terminate();
				kids.stop();
				closeStdin(stdinR, stdinW);
				reap(id);
				if (rec) rec.exitInfo = { code: code, crashed: !!wasCrash };
				resolve(code);
			};
			// A worker child cannot be signaled — it is off-thread and its Go
			// runtime is busy — so kill() terminates it. 130 is what a shell
			// reports for a program killed by an interrupt.
			terminate = () => { if (settled) return false; finish(130, false); return true; };
			notFound = () => finish(127, false);
			w.onmessage = (ev) => {
				const m = ev.data;
				if (m.out) { myStdio.stdout(m.out); return; }
				if (m.err) { myStdio.stderr(m.err); return; }
				if (m.exit !== undefined) finish(m.exit);
			};
			w.onerror = (e) => {
				myStdio.stderr(new TextEncoder().encode('proc: worker: ' + (e.message || e) + '\n'));
				finish(1, true);
			};
		});

		// Compile once per program and reuse the page's cache; a Module clones
		// across to the worker, so a spawn costs an instantiate, not a compile.
		(async () => {
			try {
				if (typeof prog.then === 'function') {
					prog = await prog;
					if (!prog) {
						myStdio.stderr(new TextEncoder().encode(argv[0] + ': not found\n'));
						notFound();
						return;
					}
				}
				const mod = await resolveModule(prog);
				const kind = kindOf(mod);
				if (kind === 'tinygo' && !sab) {
					throw new Error(argv[0] + ': a TinyGo program needs cross-origin isolation to run in a worker');
				}
				const loader = kind === 'tinygo' ? assets.wasmExecTinyGo : (assets.wasmExecGo || assets.wasmExec);
				// The worker runs from a blob: URL, which cannot resolve a relative path.
				const absolute = (u) => (u && globalThis.location ? new URL(u, globalThis.location.href).href : u);
				const msg = { sab, fsPort, mod, argv: argv.slice(), env, cwd, procPort: kidCh.port2, vnet: !!globalThis.vnet,
					stdinFd: stdinR >= 0 ? stdinR : (opts.stdinFd >= 0 ? opts.stdinFd : -1),
					assets: { fsbridge: absolute(assets.fsbridge), wasmExec: absolute(loader) } };
				w.postMessage(msg, fsPort ? [fsPort, kidCh.port2] : [kidCh.port2]);
			} catch (e) {
				myStdio.stderr(new TextEncoder().encode('proc: ' + ((e && e.message) || e) + '\n'));
				w.dispatchEvent(new ErrorEvent('error', { message: String((e && e.message) || e) }));
			}
		})();

		return { pid, id, exited, kill: () => terminate(), stdin: stdinW >= 0 ? stdinOf(stdinW) : closedStdin };
	}

	// serveChildren starts, on this thread, the children a worker child asks
	// for over port (see installProc in WORKER_SRC). A child's stream the
	// worker asked for is posted back to it; an unset one goes to parentStdio,
	// and an unset stdin reads parentStdin, the worker's own stdin pipe. stop
	// kills every child still running, as the worker that started them is gone.
	function serveChildren(port, parentStdio, parentStdin) {
		const kids = new Map();
		const conns = new Map(); // the worker's conn id -> this thread's vnet conn id
		const enc = new TextEncoder();
		const post = (m, transfer) => { try { port.postMessage(m, transfer || []); } catch (e) { /* worker gone */ } };
		const back = (sid, fd) => (b) => {
			const c = b.slice();
			post({ sid: sid, fd: fd, b: c }, [c.buffer]);
		};
		// pumpConn posts what the dialed listener writes until it closes.
		const pumpConn = (cid) => {
			const id = conns.get(cid);
			if (id === undefined) return;
			for (;;) {
				const b = globalThis.vnet.recv(id, 'a');
				if (!b) break;
				post({ cid: cid, data: b });
			}
			if (globalThis.vnet.eof(id, 'a')) { post({ cid: cid, eof: true }); return; }
			globalThis.vnet.onReadable(id, 'a', () => pumpConn(cid));
		};
		port.onmessage = (ev) => {
			const r = ev.data;
			if (r.cid !== undefined) {
				const v = globalThis.vnet;
				if (r.dial !== undefined) {
					const id = v ? v.dial(r.dial, r.owner) : -1;
					if (id < 0) { post({ cid: r.cid, eof: true }); return; }
					conns.set(r.cid, id);
					pumpConn(r.cid);
				} else if (r.send) {
					if (conns.has(r.cid)) v.send(conns.get(r.cid), 'a', r.send);
				} else if (r.close && conns.has(r.cid)) {
					v.close(conns.get(r.cid), 'a');
					conns.delete(r.cid);
				}
				return;
			}
			if (r.method) {
				const o = Object.assign({}, r.opts);
				o.stdout = o.stdout ? back(r.sid, 1) : parentStdio.stdout;
				o.stderr = o.stderr ? back(r.sid, 2) : parentStdio.stderr;
				if (o.stdin === undefined && parentStdin >= 0) o.stdinFd = parentStdin;
				let h;
				try {
					h = (r.method === 'spawnWorker' ? spawnWorker : spawn)(o);
				} catch (e) {
					parentStdio.stderr(enc.encode('proc: ' + ((e && e.message) || e) + '\n'));
					port.postMessage({ sid: r.sid, exit: 127 });
					return;
				}
				kids.set(r.sid, h);
				h.exited.then((code) => {
					kids.delete(r.sid);
					try { port.postMessage({ sid: r.sid, exit: code }); } catch (e) { /* worker gone */ }
				});
				return;
			}
			const h = kids.get(r.sid);
			if (!h) return;
			if (r.kill) h.kill(r.force);
			else if (r.in) h.stdin.write(r.in);
			else if (r.inEnd) h.stdin.close();
		};
		return {
			stop() {
				port.onmessage = null;
				for (const h of kids.values()) { try { h.kill(true); } catch (e) { /* gone */ } }
				kids.clear();
				for (const id of conns.values()) globalThis.vnet.close(id, 'a');
				conns.clear();
				port.close();
			},
		};
	}

	// ---- the program store ------------------------------------------------
	// Installed programs, kept by key (an installer uses the program's
	// sha256) in the browser's Cache Storage, beside jsfs rather than in it:
	// a filesystem snapshot then carries only the small file that names the
	// key, and a reload compiles the program from disk with no download.
	// Where Cache Storage is missing (node, an insecure page) the store is
	// this page's memory. Bytes may be gzip, which is inflated as they stream
	// into the compiler.
	const storeName = "bottle-programs";
	const storeMem = new Map(); // key -> { blob, gz }
	const storeRequest = (key) => "https://bottle.invalid/program/" + encodeURIComponent(key);
	async function storeCache() {
		if (!globalThis.caches || !globalThis.caches.open) return null;
		try { return await globalThis.caches.open(storeName); } catch (e) { return null; }
	}
	// storePut keeps body (a Blob, a Uint8Array, or an array of them) under key.
	async function storePut(key, body, gz) {
		const blob = body instanceof Blob ? body : new Blob(Array.isArray(body) ? body : [body]);
		const c = await storeCache();
		if (c) {
			await c.put(storeRequest(key), new Response(blob, { headers: { "Content-Type": gz ? "application/gzip" : "application/wasm" } }));
			return true;
		}
		storeMem.set(key, { blob, gz: !!gz });
		return true;
	}
	// storeGet returns key's program as a wasm Response, inflated, or null.
	async function storeGet(key) {
		let body = null, gz = false;
		const c = await storeCache();
		if (c) {
			const r = await c.match(storeRequest(key));
			if (r) { body = r.body; gz = r.headers.get("Content-Type") === "application/gzip"; }
		} else if (storeMem.has(key)) {
			const e = storeMem.get(key);
			body = e.blob.stream(); gz = e.gz;
		}
		if (!body) return null;
		if (gz) body = body.pipeThrough(new DecompressionStream("gzip"));
		return new Response(body, { headers: { "Content-Type": "application/wasm" } });
	}
	async function storeHas(key) {
		const c = await storeCache();
		if (c) return !!(await c.match(storeRequest(key)));
		return storeMem.has(key);
	}
	async function storeRemove(key) {
		moduleCache.delete("store:" + key);
		const c = await storeCache();
		if (c) return c.delete(storeRequest(key));
		return storeMem.delete(key);
	}
	// storeRename moves a stored program to another key, as an installer does
	// once the hash of what it stored is known. It reports whether from held one.
	async function storeRename(from, to) {
		const c = await storeCache();
		if (c) {
			const r = await c.match(storeRequest(from));
			if (!r) return false;
			await c.put(storeRequest(to), r);
			await c.delete(storeRequest(from));
		} else {
			if (!storeMem.has(from)) return false;
			storeMem.set(to, storeMem.get(from));
			storeMem.delete(from);
		}
		moduleCache.delete("store:" + from);
		return true;
	}
	async function compileStored(key) {
		const r = await storeGet(key);
		if (!r) throw new Error("proc: no stored program " + key);
		if (WebAssembly.compileStreaming) return WebAssembly.compileStreaming(Promise.resolve(r));
		return WebAssembly.compile(await r.arrayBuffer());
	}
	// storeRaw returns key's bytes as they were stored, gzip and all, or null:
	// what a check of their hash reads.
	async function storeRaw(key) {
		const c = await storeCache();
		if (c) return (await c.match(storeRequest(key))) || null;
		if (!storeMem.has(key)) return null;
		return new Response(storeMem.get(key).blob);
	}
	// storePersist asks the browser to keep the store through storage
	// pressure, which it otherwise may clear, and reports whether it will.
	// A browser decides on its own (Chrome by how the site is used, Firefox by
	// asking), and one with no StorageManager keeps nothing.
	async function storePersist() {
		const sm = globalThis.navigator && globalThis.navigator.storage;
		if (!sm || !sm.persist) return false;
		try {
			if (sm.persisted && await sm.persisted()) return true;
			return !!(await sm.persist());
		} catch (e) { return false; }
	}

	// ---- the store's index and its mount -----------------------------------
	// The index names the programs in the store: name -> { key, url, size,
	// wasm, mtimeMs }, size being the stored bytes and wasm the module's. It
	// lives in the store, so it is cleared with the programs it names.
	const storeIndexRequest = "https://bottle.invalid/index";
	let storeIndexMem = {};
	let storeIndexLoaded = null;
	let storeIndexWrites = Promise.resolve();
	function storeIndexLoad() {
		if (!storeIndexLoaded) {
			storeIndexLoaded = (async () => {
				const c = await storeCache();
				if (!c) return;
				const r = await c.match(storeIndexRequest);
				if (r) { try { storeIndexMem = await r.json(); } catch (e) { storeIndexMem = {}; } }
			})();
		}
		return storeIndexLoaded;
	}
	// storeIndexList returns a copy of the index.
	async function storeIndexList() {
		await storeIndexLoad();
		return JSON.parse(JSON.stringify(storeIndexMem));
	}
	// storeIndexSet names entry as name in the index, or with null forgets name.
	function storeIndexSet(name, entry) {
		storeIndexWrites = storeIndexWrites.then(async () => {
			await storeIndexLoad();
			if (entry) storeIndexMem[name] = Object.assign({ mtimeMs: Date.now() }, entry);
			else delete storeIndexMem[name];
			const c = await storeCache();
			if (c) await c.put(storeIndexRequest, new Response(JSON.stringify(storeIndexMem), { headers: { "Content-Type": "application/json" } }));
			return true;
		});
		return storeIndexWrites;
	}

	// storeMount shows the store at prefix as a read-only directory: one file
	// per indexed program whose bytes are in the store, at the module's size,
	// reading as the module. It lists only what is there to run, and a shell
	// that finds a program in it runs it from the store by key (storeKeyOf)
	// instead of reading it.
	const storeMounts = [];
	function storeMount(prefix) {
		jsfs.mount(prefix, storeProvider());
		storeMounts.push(prefix.replace(/\/+$/, "") || "/");
		return storeIndexLoad().then(() => true);
	}
	// storeKeyOf returns the store key of the program at path, when path is a
	// file under a store mount whose program is indexed, or null.
	function storeKeyOf(path) {
		for (const m of storeMounts) {
			if (!path.startsWith(m + "/")) continue;
			const e = storeIndexMem[path.slice(m.length + 1)];
			if (e) return e.key;
		}
		return null;
	}
	function storeProvider() {
		const rofs = (cb) => cb({ code: "EROFS", message: "read-only file system" });
		const enoent = (cb, p) => cb({ code: "ENOENT", message: "no such file: " + p });
		const statOf = (mode, size, mtimeMs) => ({
			dev: 0, ino: 0, mode, nlink: 1, uid: 0, gid: 0, rdev: 0, size, blksize: 4096,
			blocks: Math.ceil(size / 512), atimeMs: mtimeMs, mtimeMs, ctimeMs: mtimeMs,
		});
		// entryOf answers with name's index entry when its bytes are stored.
		const entryOf = async (rel) => {
			await storeIndexLoad();
			const name = rel.replace(/^\/+/, "");
			if (!name || name.includes("/")) return null;
			const e = storeIndexMem[name];
			if (!e || !(await storeHas(e.key))) return null;
			return e;
		};
		const handles = new Map();
		let nextHandle = 1;
		// bytesOf reads length bytes at position of a handle's module. The
		// first 64 KiB (headers, a magic check) come off the front of the
		// stream; anything further inflates the whole module once, as a Blob.
		const headSize = 64 << 10;
		const bytesOf = async (h, length, position) => {
			if (position + length <= headSize && !h.blob) {
				if (!h.head) {
					const r = await storeGet(h.e.key);
					if (!r) throw new Error("program left the store");
					const rd = r.body.getReader();
					const parts = []; let n = 0;
					while (n < headSize) {
						const { value, done } = await rd.read();
						if (done) break;
						parts.push(value); n += value.length;
					}
					rd.cancel().catch(() => {});
					h.head = new Uint8Array(n);
					let o = 0;
					for (const p of parts) { h.head.set(p, o); o += p.length; }
				}
				return h.head.subarray(position, Math.min(h.head.length, position + length));
			}
			if (!h.blob) {
				const r = await storeGet(h.e.key);
				if (!r) throw new Error("program left the store");
				h.blob = await r.blob();
			}
			return new Uint8Array(await h.blob.slice(position, position + length).arrayBuffer());
		};
		return {
			stat(rel, cb) {
				if (rel === "/") { cb(null, statOf(0o40555, 0, Date.now())); return; }
				entryOf(rel).then((e) => e ? cb(null, statOf(0o100555, e.wasm, e.mtimeMs)) : enoent(cb, rel), (err) => cb(err));
			},
			lstat(rel, cb) { this.stat(rel, cb); },
			readdir(rel, cb) {
				if (rel !== "/") { enoent(cb, rel); return; }
				storeIndexLoad().then(async () => {
					const names = [];
					for (const [name, e] of Object.entries(storeIndexMem)) if (await storeHas(e.key)) names.push(name);
					cb(null, names.sort());
				}, (err) => cb(err));
			},
			open(rel, flags, mode, cb) {
				if ((flags & 3) !== 0) { rofs(cb); return; }
				if (rel === "/") { const id = nextHandle++; handles.set(id, { dir: true }); cb(null, id); return; }
				entryOf(rel).then((e) => {
					if (!e) { enoent(cb, rel); return; }
					const id = nextHandle++;
					handles.set(id, { e, pos: 0, head: null, blob: null });
					cb(null, id);
				}, (err) => cb(err));
			},
			read(id, length, position, cb) {
				const h = handles.get(id);
				if (!h) { cb({ code: "EBADF", message: "bad handle" }); return; }
				if (h.dir) { cb({ code: "EISDIR", message: "is a directory" }); return; }
				const at = position === null ? h.pos : position;
				if (at >= h.e.wasm) { cb(null, new Uint8Array(0)); return; }
				bytesOf(h, Math.min(length, h.e.wasm - at), at).then((b) => {
					if (position === null) h.pos = at + b.length;
					cb(null, b);
				}, (err) => cb(err));
			},
			fstat(id, cb) {
				const h = handles.get(id);
				if (!h) { cb({ code: "EBADF", message: "bad handle" }); return; }
				if (h.dir) { cb(null, statOf(0o40555, 0, Date.now())); return; }
				cb(null, statOf(0o100555, h.e.wasm, h.e.mtimeMs));
			},
			close(id, cb) { handles.delete(id); cb(null); },
			write(id, bytes, position, cb) { rofs(cb); },
			mkdir(rel, mode, cb) { rofs(cb); },
			rmdir(rel, cb) { rofs(cb); },
			unlink(rel, cb) { rofs(cb); },
			rename(from, to, cb) { rofs(cb); },
			truncate(rel, len, cb) { rofs(cb); },
			ftruncate(id, len, cb) { rofs(cb); },
			chmod(rel, mode, cb) { rofs(cb); },
			fchmod(id, mode, cb) { rofs(cb); },
			utimes(rel, atime, mtime, cb) { rofs(cb); },
			fsync(id, cb) { cb(null); },
		};
	}

	// ---- a package tree served from the store ------------------------------
	// storeTreeMount shows a stored, uncompressed tar as a read-only directory
	// at prefix. entries (a JSON string or an array) name each member: {p, t,
	// m, s, o, l, x}, its path in the tree, type "f", "d" or "l", mode, size,
	// the offset of its bytes in the tar, a link's target, and x for a wasm
	// program. A read slices the stored blob, so the tree is never copied into
	// jsfs, and a program is registered by its path: spawn compiles it from
	// the blob once, never reading it into memory as bytes.
	const treeMounts = new Map(); // prefix -> [registered program paths]
	async function storeBlob(key) {
		const c = await storeCache();
		if (c) {
			const r = await c.match(storeRequest(key));
			return r ? r.blob() : null;
		}
		const e = storeMem.get(key);
		return e && !e.gz ? e.blob : null;
	}
	function storeTreeMount(prefix, key, entries) {
		const p = (prefix || "").replace(/\/+$/, "");
		if (!p.startsWith("/")) throw new Error("proc.storeTreeMount: prefix must be absolute: " + prefix);
		if (typeof entries === "string") entries = JSON.parse(entries);
		const nodes = new Map();
		const dir = (m) => ({ t: "d", m: m || 0o755, s: 0, mt: Date.now(), kids: new Set() });
		nodes.set("/", dir());
		const parentOf = (rel) => {
			const i = rel.lastIndexOf("/");
			const up = i <= 0 ? "/" : rel.slice(0, i);
			if (!nodes.has(up)) {
				nodes.set(up, dir());
				parentOf(up).kids.add(up.slice(up.lastIndexOf("/") + 1));
			}
			return nodes.get(up);
		};
		for (const e of entries) {
			const rel = "/" + String(e.p).replace(/^\/+|\/+$/g, "");
			if (rel === "/") continue;
			const have = nodes.get(rel);
			const n = { t: e.t || "f", m: e.m || 0o644, s: e.s || 0, o: e.o || 0, l: e.l || "", x: !!e.x, mt: e.mt || Date.now() };
			if (n.t === "d") n.kids = have && have.kids ? have.kids : new Set();
			nodes.set(rel, n);
			parentOf(rel).kids.add(rel.slice(rel.lastIndexOf("/") + 1));
		}
		let blobP = null;
		const blobOf = () => blobP || (blobP = storeBlob(key).then((b) => {
			if (!b) { blobP = null; throw { code: "ENOENT", message: "package left the store: " + key }; }
			return b;
		}));
		// find follows links inside the tree, as stat does; lstat does not.
		const find = (rel, follow) => {
			let at = rel === "/" ? "/" : "/" + rel.replace(/^\/+|\/+$/g, "");
			for (let hops = 0; hops < 16; hops++) {
				const n = nodes.get(at);
				if (!n || n.t !== "l" || !follow) return n || null;
				const base = at.slice(0, at.lastIndexOf("/")) || "/";
				const parts = (n.l.startsWith("/") ? n.l : base + "/" + n.l).split("/");
				const out = [];
				for (const s of parts) {
					if (!s || s === ".") continue;
					if (s === "..") out.pop(); else out.push(s);
				}
				at = "/" + out.join("/");
			}
			return null;
		};
		const typeBits = { d: 0o40000, f: 0o100000, l: 0o120000 };
		const statOf = (n) => ({
			dev: 0, ino: 0, mode: typeBits[n.t] | (n.m & 0o7777), nlink: 1, uid: 0, gid: 0, rdev: 0,
			size: n.t === "f" ? n.s : 0, blksize: 4096, blocks: Math.ceil(n.s / 512),
			atimeMs: n.mt, mtimeMs: n.mt, ctimeMs: n.mt,
		});
		const rofs = (cb) => cb({ code: "EROFS", message: "read-only file system" });
		const enoent = (cb, rel) => cb({ code: "ENOENT", message: "no such file: " + p + rel });
		const handles = new Map();
		let nextHandle = 1;
		const provider = {
			stat(rel, cb) { const n = find(rel, true); n ? cb(null, statOf(n)) : enoent(cb, rel); },
			lstat(rel, cb) { const n = find(rel, false); n ? cb(null, statOf(n)) : enoent(cb, rel); },
			readlink(rel, cb) {
				const n = find(rel, false);
				if (!n) { enoent(cb, rel); return; }
				if (n.t !== "l") { cb({ code: "EINVAL", message: "not a link" }); return; }
				cb(null, n.l);
			},
			readdir(rel, cb) {
				const n = find(rel, true);
				if (!n) { enoent(cb, rel); return; }
				if (n.t !== "d") { cb({ code: "ENOTDIR", message: "not a directory" }); return; }
				cb(null, [...n.kids].sort());
			},
			open(rel, flags, mode, cb) {
				if ((flags & 3) !== 0) { rofs(cb); return; }
				const n = find(rel, true);
				if (!n) { enoent(cb, rel); return; }
				const id = nextHandle++;
				handles.set(id, { n, pos: 0 });
				cb(null, id);
			},
			read(id, length, position, cb) {
				const h = handles.get(id);
				if (!h) { cb({ code: "EBADF", message: "bad handle" }); return; }
				if (h.n.t === "d") { cb({ code: "EISDIR", message: "is a directory" }); return; }
				const at = position === null ? h.pos : position;
				const end = Math.min(h.n.s, at + length);
				if (at >= end) { cb(null, new Uint8Array(0)); return; }
				blobOf().then((b) => b.slice(h.n.o + at, h.n.o + end).arrayBuffer()).then((buf) => {
					if (position === null) h.pos = end;
					cb(null, new Uint8Array(buf));
				}, (err) => cb(err));
			},
			fstat(id, cb) {
				const h = handles.get(id);
				h ? cb(null, statOf(h.n)) : cb({ code: "EBADF", message: "bad handle" });
			},
			close(id, cb) { handles.delete(id); cb(null); },
			fsync(id, cb) { cb(null); },
			write(id, bytes, position, cb) { rofs(cb); },
			mkdir(rel, mode, cb) { rofs(cb); },
			rmdir(rel, cb) { rofs(cb); },
			unlink(rel, cb) { rofs(cb); },
			rename(from, to, cb) { rofs(cb); },
			truncate(rel, len, cb) { rofs(cb); },
			ftruncate(id, len, cb) { rofs(cb); },
			chmod(rel, mode, cb) { rofs(cb); },
			fchmod(id, mode, cb) { rofs(cb); },
			utimes(rel, atime, mtime, cb) { rofs(cb); },
			symlink(target, rel, cb) { rofs(cb); },
			link(from, to, cb) { rofs(cb); },
		};
		if (treeMounts.has(p)) storeTreeUnmount(p);
		jsfs.mount(p, provider);
		const programs = [];
		for (const [rel, n] of nodes) {
			if (!n.x || n.t !== "f") continue;
			const path = p + rel;
			let compiling = null;
			registered.add(path);
			moduleCache.delete(path);
			loaders.set(path, () => compiling || (compiling = blobOf().then((b) => {
				const r = new Response(b.slice(n.o, n.o + n.s), { headers: { "Content-Type": "application/wasm" } });
				return WebAssembly.compileStreaming ? WebAssembly.compileStreaming(Promise.resolve(r)) : r.arrayBuffer().then((a) => WebAssembly.compile(a));
			}).catch((e) => { compiling = null; throw e; })));
			programs.push(path);
		}
		treeMounts.set(p, programs);
		return true;
	}
	// storeTreeUnmount takes away a tree storeTreeMount showed, and its programs.
	function storeTreeUnmount(prefix) {
		const p = (prefix || "").replace(/\/+$/, "");
		const programs = treeMounts.get(p);
		if (!programs) return false;
		treeMounts.delete(p);
		for (const path of programs) {
			registered.delete(path);
			loaders.delete(path);
			moduleCache.delete(path);
		}
		try { jsfs.unmount(p); } catch (e) { /* already gone */ }
		return true;
	}

	globalThis.proc = {
		installed: true,
		spawn, spawnWorker, pipeSink, pipeSource, assets,
		resize, tty: ttyOf, self, environ, argv: argvOf, cached,
		registerModule, registerURL, compileURL,
		storePut, storeGet, storeHas, storeRemove, storeRename, storeRaw, storePersist,
		storeIndexList, storeIndexSet, storeMount, storeKeyOf,
		storeTreeMount, storeTreeUnmount,
		// The two page-lifetime registries. Exposed so a page can name them
		// under its own globals (a child's Go signal handler registers into
		// proc.signals by whatever alias the page gave it) and so an operator
		// or a probe can read a dead process's last words from proc.tails.
		signals, tails,
	};
})();
