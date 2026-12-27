// fsbridge.js — jsfs, callable synchronously from a worker.
//
// proc.js runs every child on the one JS thread: its _resume wrapper swaps the
// active stdio set and jsfs's cwd around each synchronous execution slice, and
// that is only correct because nothing else can run. It also means a long
// compile freezes the page — `go install` of a real module graph pins the main
// thread for minutes.
//
// Moving a child to a Worker breaks the sharing proc.js depends on: a worker
// has its own global scope, so the parent's writes to $WORK are invisible to a
// compiler child. Rebuilding jsfs inside a SharedArrayBuffer would fix that and
// rewrite 700 lines of working filesystem.
//
// This does neither. jsfs stays exactly where it is, on the thread that already
// owns it, and workers reach it through a blocking channel:
//
//   owner (main thread)          worker (a child process)
//   ------------------           ------------------------
//   serve(sab)                   fs.readFile(path)
//     waitAsync on REQ             write args into sab
//     run the real jsfs call       Atomics.notify(REQ)
//     await its callback           Atomics.wait(RES)   <- blocks, sync to Go
//     write the reply              read reply, return
//     Atomics.notify(RES)
//
// Atomics.wait is forbidden on the main thread and allowed in workers, which is
// exactly the right way round: the owner never blocks, and the caller — whose
// Go runtime demands synchronous syscalls — does.
//
// Four things about jsfs shape this, and getting any of them wrong looks like a
// hang rather than an error:
//
//   1. Callbacks are delivered on a MICROTASK, on purpose (jsfs.js ~line 290):
//      synchronous delivery re-enters the wasm mid-syscall and overflows Go's
//      fixed g0 stack. So the owner AWAITS the callback, and the client hands
//      its own callback back on queueMicrotask — the deferral is preserved
//      end to end, and the worker's program must still hold a pending Go timer.
//   2. fs.read(fd, buf, ...) fills a caller-supplied buffer. The buffer cannot
//      cross as an argument; the owner reads into scratch and returns the bytes,
//      and the client copies them into the caller's buf at offset.
//   3. TextDecoder.decode() REFUSES a view onto a SharedArrayBuffer, so every
//      read out of the shared region copies first (copyOut below).
//   4. stat() returns is*() methods that JSON drops. They are pure functions of
//      mode, so the client rebuilds them exactly.
//
// One SAB serves one worker: the control slots are a single ping-pong slot, not
// a queue. Call serve() once per worker with its own buffer.
//
// serve and client require cross-origin isolation (COOP/COEP) for
// SharedArrayBuffer. serveAsync and clientAsync do the same over a MessagePort
// without it, for Go programs only, since their runtime can wait on a callback.
(function () {
	'use strict';
	if (globalThis.fsbridge) return;

	// Control slots (Int32Array over the head of the buffer).
	const REQ = 0;   // bumped by the caller when a request is ready
	const RES = 1;   // bumped by the owner when the reply is ready
	const JLEN = 2;  // byte length of the JSON header
	const ERR = 3;   // non-zero when the reply is an error
	const BLEN = 4;  // byte length of the binary tail that follows the header
	const HEAD = 32; // bytes reserved for control

	const enc = new TextEncoder();
	const dec = new TextDecoder();

	// Reads out of the shared region always copy: TextDecoder and several other
	// built-ins reject views backed by a SharedArrayBuffer.
	function copyOut(src, off, n) {
		const b = new Uint8Array(n);
		b.set(src.subarray(off, off + n));
		return b;
	}
	function decodeShared(src, off, n) { return dec.decode(copyOut(src, off, n)); }

	// Methods whose last argument is a Node-style callback.
	const CALLBACK_METHODS = [
		'open', 'close', 'read', 'write', 'fsync', 'stat', 'lstat', 'fstat',
		'mkdir', 'rmdir', 'unlink', 'rename', 'readdir', 'readlink', 'symlink',
		'link', 'truncate', 'ftruncate', 'chmod', 'fchmod', 'chown', 'fchown',
		'lchown', 'utimes',
	];
	// Methods that return their value directly rather than through a callback.
	// The client defines each one explicitly, since cwd is tracked per client.
	const DIRECT_METHODS = ['getCwd', 'setCwd', 'chdir', 'mkdirp'];

	const S_IFMT = 0o170000, S_IFDIR = 0o040000, S_IFREG = 0o100000;
	const S_IFLNK = 0o120000, S_IFCHR = 0o020000;

	// Marks the one argument carried in the binary tail instead of the JSON.
	const BIN = { __bin: true };

	// Which arguments of each method are paths, and so need absolutizing before
	// they leave the client. symlink's first argument is the link TARGET, which
	// is allowed to be relative and must be stored as written.
	const PATH_ARGS = {
		open: [0], stat: [0], lstat: [0], mkdir: [0], rmdir: [0], unlink: [0],
		rename: [0, 1], readdir: [0], readlink: [0], symlink: [1], link: [0, 1],
		truncate: [0], chmod: [0], chown: [0], lchown: [0], utimes: [0],
	};

	globalThis.fsbridge = {
		installed: true,
		HEAD: HEAD,

		// serve installs the owner side on the realm that holds the real jsfs.
		// Returns a stop function. The owner never blocks.
		serve(sab, targets) {
			// jsfs is split across three globals and the split is not cosmetic:
			// globalThis.fs holds the Node-style callback API, globalThis.jsfs the
			// seeding helpers (readFile/writeFile/mkdirp/getCwd/setCwd), and
			// globalThis.process holds chdir. Dispatch searches all three and
			// invokes each method on the object that actually owns it.
			const owners = (targets && targets.fs)
				? [targets.fs, targets.jsfs, targets.process]
				: [globalThis.fs, globalThis.jsfs, globalThis.process];
			const lookup = (m) => {
				for (const o of owners) if (o && typeof o[m] === 'function') return o;
				return null;
			};
			const ctl = new Int32Array(sab, 0, 8);
			const bytes = new Uint8Array(sab, HEAD);
			let stopped = false;
			let pendingOut = null;  // a reply tail too big for one message
			let pendingIn = [];     // request tail chunks pushed ahead of the call

			const reply = (out, tail) => {
				// A throw in here strands the client in Atomics.wait forever, so
				// every failure becomes an error reply instead.
				let j;
				try {
					j = enc.encode(JSON.stringify(out));
				} catch (e) {
					j = enc.encode(JSON.stringify({ err: 'fsbridge: unserializable reply: ' + ((e && e.message) || e), code: 'EIO' }));
				}
				if (j.length > bytes.length) {
					j = enc.encode(JSON.stringify({ err: 'fsbridge: reply header too large (' + j.length + ' bytes)', code: 'EIO' }));
					tail = null;
				}
				bytes.set(j, 0);
				let bn = 0;
				if (tail && tail.length) {
					bn = Math.min(bytes.length - j.length, tail.length);
					bytes.set(tail.subarray(0, bn), j.length);
				}
				Atomics.store(ctl, JLEN, j.length);
				Atomics.store(ctl, BLEN, bn);
				Atomics.store(ctl, ERR, out && out.err ? 1 : 0);
				Atomics.add(ctl, RES, 1);
				Atomics.notify(ctl, RES);
			};

			// served counts requests this owner has HANDLED. Re-reading REQ here
			// instead would lose a wakeup: between reply() and the next load, the
			// client can wake, send, and bump REQ, and the owner would then wait
			// for a bump that already happened while the client waits for a reply
			// that never comes. Single calls hide this — the owner almost always
			// wins the race — so it only appears under back-to-back traffic, which
			// is exactly what a compile produces.
			let served = Atomics.load(ctl, REQ);

			const pump = async () => {
				while (!stopped) {
					if (Atomics.load(ctl, REQ) === served) {
						const w = Atomics.waitAsync(ctl, REQ, served);
						if (w.async) {
							const r = await w.value;
							if (r === 'timed-out' || Atomics.load(ctl, REQ) === served) continue; // a late notify of a request already served
						}
					}
					if (stopped) return;
					served++;

					let out, tail = null;
					try {
						const jn = Atomics.load(ctl, JLEN);
						const bn = Atomics.load(ctl, BLEN);
						const req = JSON.parse(decodeShared(bytes, 0, jn));
						if (globalThis.fsbridge.debug) globalThis.fsbridge.debug('req', req.m, jn, bn);
						const inTail = bn ? copyOut(bytes, jn, bn) : null;
						const r = await handle(req, inTail);
						out = r.out;
						tail = r.tail || null;
					} catch (e) {
						out = { err: String((e && e.message) || e), code: errnoOf(e) };
					}

					if (globalThis.fsbridge.debug) globalThis.fsbridge.debug('reply', out && out.err ? out.err : 'ok', tail ? tail.length : 0);
					reply(out, tail);
				}
			};

			// big marks a reply whose tail does not fit in one message. pendingOut
			// holds the whole blob and is never rebased, so __pull offsets remain
			// absolute until the client has drained it.
			const big = (out, tail) => {
				if (tail && tail.length > bytes.length - 4096) {
					pendingOut = tail;
					out.total = tail.length;
				}
				return { out: out, tail: tail };
			};

			const handle = async (req, inTail) => {
				const m = req.m;
				if (m === '__init') {
					const g = lookup('getCwd');
					return { out: { v: { constants: owners[0].constants, cwd: g ? g.getCwd() : '/' } } };
				}
				if (m === '__ping') return { out: { v: 1 } };
				if (m === '__pull') {
					const off = req.a[0];
					return { out: { v: 1 }, tail: pendingOut.subarray(off) };
				}
				if (m === '__push') {
					pendingIn.push(inTail);
					return { out: { v: 1 } };
				}

				// Resolve the binary argument: either staged by earlier __push
				// calls, or riding along in this message's tail.
				const args = (req.a || []).map((a) => {
					if (a && a.__b) {
						if (a.staged) { const b = concat(pendingIn); pendingIn = []; return b; }
						return inTail || new Uint8Array(0);
					}
					return a;
				});

				// read() fills a caller-supplied buffer, which cannot cross as an
				// argument. Read into scratch and send the bytes back instead.
				if (m === 'read') {
					const [fd, , , length, position] = args;
					const scratch = new Uint8Array(length);
					const n = await cbCall(lookup('read'), 'read', [fd, scratch, 0, length, position]);
					return big({ v: { n: n } }, n > 0 ? scratch.subarray(0, n) : null);
				}
				// write() takes its bytes already sliced to [offset, offset+length).
				if (m === 'write') {
					const [fd, buf, , , position] = args;
					const n = await cbCall(lookup('write'), 'write', [fd, buf, 0, buf.length, position]);
					return { out: { v: { n: n } } };
				}

				if (CALLBACK_METHODS.indexOf(m) !== -1) {
					const v = await cbCall(lookup(m), m, args);
					return v instanceof Uint8Array
						? big({ v: { __b: true } }, v)
						: { out: { v: safeValue(v) } };
				}

				const owner = lookup(m);
				if (!owner) throw new Error('fsbridge: no method ' + m);
				const v = owner[m].apply(owner, args);
				return v instanceof Uint8Array
					? big({ v: { __b: true } }, v)
					: { out: { v: safeValue(v) } };
			};

			pump();
			return () => { stopped = true; Atomics.add(ctl, REQ, 1); Atomics.notify(ctl, REQ); };
		},

		// client returns an fs-shaped object for a worker. Every call blocks
		// until the owner answers, which is what makes it usable from a Go
		// runtime that expects synchronous syscalls.
		client(sab, opts) {
			opts = opts || {};
			const ctl = new Int32Array(sab, 0, 8);
			const bytes = new Uint8Array(sab, HEAD);
			const CHUNK = bytes.length - 4096; // headroom for the JSON header

			// One blocking round trip.
			const raw = (m, a, tail) => {
				const j = enc.encode(JSON.stringify({ m: m, a: a }));
				if (j.length > bytes.length) throw new Error('fsbridge: request header too large');
				bytes.set(j, 0);
				let bn = 0;
				if (tail && tail.length) {
					bn = Math.min(bytes.length - j.length, tail.length);
					bytes.set(tail.subarray(0, bn), j.length);
				}
				Atomics.store(ctl, JLEN, j.length);
				Atomics.store(ctl, BLEN, bn);
				const before = Atomics.load(ctl, RES);
				Atomics.add(ctl, REQ, 1);
				Atomics.notify(ctl, REQ);
				// Blocking is the point. The owner is on the main thread and never
				// blocks back, so this cannot deadlock on it.
				while (Atomics.load(ctl, RES) === before) {
					Atomics.wait(ctl, RES, before, 30000);
				}
				const jn = Atomics.load(ctl, JLEN);
				const tn = Atomics.load(ctl, BLEN);
				const out = JSON.parse(decodeShared(bytes, 0, jn));
				const rtail = tn ? copyOut(bytes, jn, tn) : null;
				if (out && out.err) throw Object.assign(new Error(out.err), { code: errnoOf({ code: out.code, message: out.err }) });
				return { v: out.v, tail: rtail, total: out.total };
			};

			// send stages an oversized binary argument ahead of the call.
			const send = (m, a, tail) => {
				if (tail && tail.length > CHUNK) {
					for (let off = 0; off < tail.length; off += CHUNK) {
						raw('__push', [], tail.subarray(off, Math.min(off + CHUNK, tail.length)));
					}
					return raw(m, a.map((x) => (x === BIN ? { __b: true, staged: true } : x)), null);
				}
				return raw(m, a.map((x) => (x === BIN ? { __b: true } : x)), tail);
			};

			// recvTail reassembles a reply too big for one message.
			const recvTail = (r) => {
				if (r.total == null) return r.tail || new Uint8Array(0);
				const out = new Uint8Array(r.total);
				let off = 0;
				if (r.tail) { out.set(r.tail, 0); off = r.tail.length; }
				while (off < r.total) {
					const p = raw('__pull', [off], null);
					if (!p.tail || !p.tail.length) throw new Error('fsbridge: short pull at ' + off + '/' + r.total);
					out.set(p.tail, off);
					off += p.tail.length;
				}
				return out;
			};

			const init = raw('__init', [], null).v;

			// Every path argument is made absolute HERE, on the client, because
			// jsfs resolves relative paths against one module-global cwd. proc.js
			// gets away with that on the main thread by swapping the cwd around
			// each synchronous slice — correct only because nothing else can run.
			// A worker runs concurrently, so a shared cwd would let one process's
			// chdir silently change another's path resolution mid-call. Each
			// client carries its own cwd and sends absolute paths, and the owner's
			// cwd stops mattering.
			let cwd = opts.cwd || init.cwd || '/';

			const absPath = (p) => absolute(cwd, p);
			const fix = (m, args) => absolutePaths(cwd, m, args);

			const shim = { __bridged: true, constants: init.constants };

			shim.getCwd = function () { return cwd; };
			// chdir validates before committing, so a failed chdir leaves the
			// process where it was rather than silently pointing at nothing.
			const goTo = function (dir) {
				const p = absPath(dir);
				const st = send('stat', [p], null).v;
				if (!st || (st.mode & 0o170000) !== 0o040000) {
					throw Object.assign(new Error('ENOTDIR: ' + p), { code: 'ENOTDIR' });
				}
				cwd = p;
			};
			shim.chdir = goTo;
			shim.setCwd = goTo;
			shim.mkdirp = function (path, mode) { return send('mkdirp', [absPath(path), mode], null).v; };
			shim.writeSync = function (fd, buf) { return send('writeSync', [fd, BIN], buf).v; };
			shim.writeFile = function (path, data) { return send('writeFile', [absPath(path), BIN], data).v; };
			shim.readFile = function (path) {
				const r = send('readFile', [absPath(path)], null);
				if (!r.v) return null;
				return recvTail(r);
			};

			for (const m of CALLBACK_METHODS) {
				shim[m] = function (...args) {
					const cb = args.pop();
					let v;
					try {
						const r = send(m, fix(m, args), null);
						v = r.v && r.v.__b ? recvTail(r) : reviveStat(r.v);
					} catch (e) { queueMicrotask(() => cb(e)); return; }
					// The microtask deferral is jsfs's contract, not an accident:
					// calling back inline would re-enter the wasm mid-syscall.
					queueMicrotask(() => cb(null, v));
				};
			}

			shim.read = function (fd, buf, offset, length, position, cb) {
				let n;
				try {
					const r = send('read', [fd, null, 0, length, position], null);
					n = r.v.n;
					if (n > 0) buf.set(recvTail(r).subarray(0, n), offset);
				} catch (e) { queueMicrotask(() => cb(e)); return; }
				queueMicrotask(() => cb(null, n));
			};
			shim.write = function (fd, buf, offset, length, position, cb) {
				let n;
				try {
					const sub = buf.subarray(offset, offset + length);
					n = send('write', [fd, BIN, 0, length, position], sub).v.n;
				} catch (e) { queueMicrotask(() => cb(e)); return; }
				queueMicrotask(() => cb(null, n));
			};

			return shim;
		},

		// install wires a worker's globals to the owner's filesystem, matching the
		// three-object layout jsfs publishes on the main thread. A child running
		// here sees the same paths, the same cwd and the same bytes as its parent.
		// stdio is deliberately absent: a worker child's streams are routed by
		// proc.js, not by the filesystem bridge.
		install(sab, opts) {
			return installGlobals(globalThis.fsbridge.client(sab, opts));
		},

		// serveAsync answers clientAsync over a MessagePort. It needs no
		// SharedArrayBuffer, so it works on a page that is not cross-origin
		// isolated. Returns a stop function.
		serveAsync(port, targets) {
			const owners = (targets && targets.fs)
				? [targets.fs, targets.jsfs, targets.process]
				: [globalThis.fs, globalThis.jsfs, globalThis.process];
			const lookup = (m) => {
				for (const o of owners) if (o && typeof o[m] === 'function') return o;
				return null;
			};
			const handle = async (m, a) => {
				if (m === '__init') {
					const g = lookup('getCwd');
					return { constants: owners[0].constants, cwd: g ? g.getCwd() : '/' };
				}
				if (m === 'read') {
					const [fd, , , length, position] = a;
					const scratch = new Uint8Array(length);
					const n = await cbCall(lookup('read'), 'read', [fd, scratch, 0, length, position]);
					return { n: n, b: n > 0 ? scratch.subarray(0, n) : null };
				}
				if (m === 'write') {
					const [fd, buf, , , position] = a;
					return { n: await cbCall(lookup('write'), 'write', [fd, buf, 0, buf.length, position]) };
				}
				if (CALLBACK_METHODS.indexOf(m) === -1) throw new Error('fsbridge: no async method ' + m);
				const v = await cbCall(lookup(m), m, a);
				return v instanceof Uint8Array ? v : safeValue(v);
			};
			port.onmessage = async (ev) => {
				const { id, m, a } = ev.data;
				try {
					port.postMessage({ id: id, v: await handle(m, a) });
				} catch (e) {
					port.postMessage({ id: id, err: String((e && e.message) || e), code: errnoOf(e) });
				}
			};
			return () => { port.onmessage = null; port.close(); };
		},

		// clientAsync is client without blocking. Each call posts a request and
		// answers its callback when the reply arrives, which suits Go's js
		// runtime: its file calls wait on a callback and let the event loop run.
		// TinyGo's runtime calls the filesystem synchronously, so it needs client.
		async clientAsync(port, opts) {
			opts = opts || {};
			let seq = 0;
			const waiting = new Map();
			port.onmessage = (ev) => {
				const r = ev.data;
				const w = waiting.get(r.id);
				if (!w) return;
				waiting.delete(r.id);
				if (r.err) w.rej(Object.assign(new Error(r.err), { code: errnoOf({ code: r.code, message: r.err }) }));
				else w.res(r.v);
			};
			const call = (m, a) => new Promise((res, rej) => {
				const id = ++seq;
				waiting.set(id, { res: res, rej: rej });
				port.postMessage({ id: id, m: m, a: a });
			});

			const init = await call('__init', []);
			let cwd = opts.cwd || init.cwd || '/';
			const fix = (m, args) => absolutePaths(cwd, m, args);
			const notHere = (name) => () => {
				throw Object.assign(new Error('ENOSYS: ' + name + ' is synchronous, which the async bridge cannot do'), { code: 'ENOSYS' });
			};

			const shim = { __bridged: true, __async: true, constants: init.constants };
			shim.getCwd = function () { return cwd; };
			// chdir cannot ask the owner whether the directory exists without
			// blocking, so it moves at once and a missing directory shows on the
			// next call that uses it.
			shim.chdir = function (dir) { cwd = absolute(cwd, dir); };
			shim.setCwd = shim.chdir;
			shim.writeSync = notHere('writeSync');
			shim.readFile = notHere('readFile');
			shim.writeFile = notHere('writeFile');
			shim.mkdirp = notHere('mkdirp');

			for (const m of CALLBACK_METHODS) {
				shim[m] = function (...args) {
					const cb = args.pop();
					call(m, fix(m, args)).then((v) => cb(null, reviveStat(v)), (e) => cb(e));
				};
			}
			// Pipes stay on this thread: fs.pipe is synchronous, which a call to
			// the owner cannot be, and a pipe here joins the program to the
			// children it starts, whose output proc posts back to this thread.
			const pipes = localPipes();
			shim.pipe = pipes.make;
			shim.pipeRetain = pipes.retain;
			shim.pipeRelease = pipes.close;
			shim.isPipe = pipes.has;
			shim.writeSync = function (fd, buf) {
				if (pipes.has(fd)) return pipes.write(fd, buf);
				return notHere('writeSync')();
			};
			const rawClose = shim.close, rawFstat = shim.fstat;
			shim.close = function (fd, cb) {
				if (pipes.close(fd)) { queueMicrotask(() => cb(null)); return; }
				rawClose(fd, cb);
			};
			shim.fstat = function (fd, cb) {
				if (pipes.has(fd)) { queueMicrotask(() => cb(null, pipeStat())); return; }
				rawFstat(fd, cb);
			};

			shim.read = function (fd, buf, offset, length, position, cb) {
				if (pipes.has(fd)) { pipes.read(fd, buf, offset, length, cb); return; }
				call('read', [fd, null, 0, length, position]).then((r) => {
					if (r.n > 0) buf.set(r.b.subarray(0, r.n), offset);
					cb(null, r.n);
				}, (e) => cb(e));
			};
			shim.write = function (fd, buf, offset, length, position, cb) {
				if (pipes.has(fd)) {
					let n;
					try { n = pipes.write(fd, buf.subarray(offset, offset + length)); } catch (e) { queueMicrotask(() => cb(e)); return; }
					queueMicrotask(() => cb(null, n));
					return;
				}
				// slice copies: posting a view would clone the whole wasm memory.
				call('write', [fd, buf.slice(offset, offset + length), 0, length, position])
					.then((r) => cb(null, r.n), (e) => cb(e));
			};
			return shim;
		},

		// installAsync is install over serveAsync's port.
		async installAsync(port, opts) {
			return installGlobals(await globalThis.fsbridge.clientAsync(port, opts));
		},
	};

	// installGlobals wires a worker's globals to a bridged filesystem, matching
	// the three-object layout jsfs publishes on the main thread.
	function installGlobals(shim) {
		globalThis.fs = shim;
		globalThis.jsfs = {
			installed: true,
			bridged: true,
			readFile: shim.readFile,
			writeFile: shim.writeFile,
			mkdirp: shim.mkdirp,
			getCwd: shim.getCwd,
			setCwd: shim.setCwd,
		};
		// jsfs's identity on the main thread, for what is not already there:
		// installed before a loader, this process is the one Go's wasm_exec.js
		// keeps instead of making its own, and os.Getpid reads its pid.
		globalThis.process = Object.assign({
			getuid() { return 0; }, getgid() { return 0; },
			geteuid() { return 0; }, getegid() { return 0; },
			getgroups() { return [0]; },
			pid: 1, ppid: 0,
			umask() { return 0o22; },
		}, globalThis.process || {}, {
			chdir: shim.chdir,
			cwd: () => shim.getCwd(),
		});
		return shim;
	}

	// localPipes keeps an async client's pipes on its own thread, with jsfs's
	// semantics (jsfs.js, pipes). Their fds start at PIPE_FD so they never
	// meet one of the owner's.
	const PIPE_FD = 1 << 24;
	function localPipes() {
		const ends = new Map(); // fd -> {p, write}
		let next = PIPE_FD;
		const fail = (code, msg) => Object.assign(new Error(code + ': ' + msg), { code: code });
		const deliver = (p) => {
			while (p.readers.length) {
				if (!p.chunks.length) {
					if (p.wRefs > 0) break;
					const r = p.readers.shift();
					queueMicrotask(() => r.cb(null, 0));
					continue;
				}
				const r = p.readers.shift();
				let got = 0;
				while (got < r.length && p.chunks.length) {
					const c = p.chunks[0];
					const take = Math.min(r.length - got, c.length);
					r.buf.set(c.subarray(0, take), r.offset + got);
					got += take;
					if (take === c.length) p.chunks.shift();
					else p.chunks[0] = c.subarray(take);
				}
				queueMicrotask(() => r.cb(null, got));
			}
		};
		return {
			has: (fd) => ends.has(fd),
			make() {
				const p = { chunks: [], readers: [], wRefs: 1, rRefs: 1 };
				const r = next++, w = next++;
				ends.set(r, { p: p, write: false });
				ends.set(w, { p: p, write: true });
				return [r, w];
			},
			retain(fd) {
				const e = ends.get(fd);
				if (e) { if (e.write) e.p.wRefs++; else e.p.rRefs++; }
				return fd;
			},
			close(fd) {
				const e = ends.get(fd);
				if (!e) return false;
				if (e.write) { if (--e.p.wRefs <= 0) ends.delete(fd); }
				else if (--e.p.rRefs <= 0) ends.delete(fd);
				deliver(e.p);
				return true;
			},
			read(fd, buf, offset, length, cb) {
				const e = ends.get(fd);
				if (!e || e.write) { queueMicrotask(() => cb(fail('EBADF', 'pipe read fd ' + fd))); return; }
				e.p.readers.push({ buf: buf, offset: offset, length: length, cb: cb });
				deliver(e.p);
			},
			write(fd, b) {
				const e = ends.get(fd);
				if (!e || !e.write) throw fail('EBADF', 'pipe write fd ' + fd);
				if (e.p.rRefs <= 0) throw fail('EPIPE', 'pipe read end closed');
				e.p.chunks.push(b.slice());
				deliver(e.p);
				return b.length;
			},
		};
	}
	function pipeStat() {
		return reviveStat({
			__stat: true, dev: 0, ino: 0, mode: 0o010600, nlink: 1, uid: 0, gid: 0, rdev: 0,
			size: 0, blksize: 4096, blocks: 0, atimeMs: 0, mtimeMs: 0, ctimeMs: 0,
		});
	}

	// absolute resolves p against cwd. Paths leave a client absolute because
	// jsfs resolves relative ones against its one module-global cwd.
	function absolute(cwd, p) {
		if (typeof p !== 'string') return p;
		const joined = p.charAt(0) === '/' ? p : cwd + '/' + p;
		const out = [];
		for (const part of joined.split('/')) {
			if (!part || part === '.') continue;
			if (part === '..') { out.pop(); continue; }
			out.push(part);
		}
		return '/' + out.join('/');
	}

	function absolutePaths(cwd, m, args) {
		const idx = PATH_ARGS[m];
		if (!idx) return args;
		const a = args.slice();
		for (const i of idx) a[i] = absolute(cwd, a[i]);
		return a;
	}

	function concat(chunks) {
		let n = 0;
		for (const c of chunks) n += c.length;
		const out = new Uint8Array(n);
		let off = 0;
		for (const c of chunks) { out.set(c, off); off += c.length; }
		return out;
	}

	function cbCall(owner, m, args) {
		return new Promise((res, rej) => {
			if (!owner || typeof owner[m] !== 'function') { rej(Object.assign(new Error('fsbridge: no method ' + m), { code: 'ENOSYS' })); return; }
			owner[m].apply(owner, args.concat([(err, v) => (err ? rej(err) : res(v))]));
		});
	}

	// errnoOf names e's errno for a reply. Go's syscall mapJSError panics on a
	// code it does not know (src/syscall/fs_js.go), so anything else is EIO.
	const ERRNOS = new Set(['ENOENT', 'EEXIST', 'ENOTDIR', 'EISDIR', 'EACCES', 'EPERM',
		'EBADF', 'EINVAL', 'ENOTEMPTY', 'EPIPE', 'ENOSYS', 'EIO', 'ENOSPC', 'EROFS', 'EMFILE',
		'EXDEV', 'ELOOP', 'ENAMETOOLONG', 'EAGAIN', 'ENOTSUP', 'ETIMEDOUT', 'ECONNREFUSED',
		'EINTR', 'ESPIPE', 'EFBIG', 'ENXIO', 'EBUSY']);
	function errnoOf(e) {
		const c = e && e.code;
		if (typeof c === 'string' && ERRNOS.has(c)) return c;
		const m = /\b(E[A-Z]+)\b/.exec(String((e && e.message) || e || ''));
		return m && ERRNOS.has(m[1]) ? m[1] : 'EIO';
	}

	// stat objects carry is*() methods that JSON drops; strip them on the way
	// out and rebuild them from mode on the way in. They are pure functions of
	// mode, so the reconstruction is exact.
	function safeValue(v) {
		if (v === undefined || v === null) return null;
		const t = typeof v;
		if (t === 'string' || t === 'number' || t === 'boolean') return v;
		if (Array.isArray(v)) return v.map((x) => (x && typeof x === 'object' ? safeValue(x) : x));
		if (t === 'object') {
			if (typeof v.isDirectory === 'function') return plainStat(v);
			// A jsfs node or anything else internal: not meaningful here.
			return null;
		}
		return null;
	}

	function plainStat(v) {
		if (!v || typeof v !== 'object' || typeof v.isDirectory !== 'function') return v === undefined ? null : v;
		const o = {};
		for (const k of Object.keys(v)) if (typeof v[k] !== 'function') o[k] = v[k];
		o.__stat = true;
		return o;
	}
	function reviveStat(v) {
		if (!v || typeof v !== 'object' || !v.__stat) return v;
		const mode = v.mode;
		v.isBlockDevice = () => false;
		v.isCharacterDevice = () => (mode & S_IFMT) === S_IFCHR;
		v.isDirectory = () => (mode & S_IFMT) === S_IFDIR;
		v.isFIFO = () => false;
		v.isFile = () => (mode & S_IFMT) === S_IFREG;
		v.isSocket = () => false;
		v.isSymbolicLink = () => (mode & S_IFMT) === S_IFLNK;
		return v;
	}
})();
