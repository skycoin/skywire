// desk-boot.test.js — run by `make check-browseui`. Plain node, no framework.
// Pins when the desk runs ephemeral: on a shared-origin host it must never
// persist the visor's key, whatever the page asks for. Also pins the boot
// log's line formatting.
globalThis.window = globalThis;
require(process.argv[2]);
const isEphemeral = globalThis.skywireDeskBoot.isEphemeral;
let failed = 0;
const ok = (name, cond) => { console.log((cond ? '  ok  ' : '  FAIL ') + name); if (!cond) failed++; };
const at = (hostname, search) => ({ hostname, search: search || '' });

ok('itch.io game host is ephemeral', isEphemeral({}, at('html-classic.itch.zone')));
ok('any itch.zone subdomain is ephemeral', isEphemeral({}, at('v6p9d9t4.itch.zone')));
ok('host match ignores case and a trailing dot', isEphemeral({}, at('HTML-Classic.Itch.Zone.')));
ok('a shared host ignores ephemeral:false', isEphemeral({ ephemeral: false, persistDB: 'x' }, at('html-classic.itch.zone')));
ok('a look-alike host is not shared', !isEphemeral({}, at('notitch.zone')));
ok('a look-alike suffix is not shared', !isEphemeral({}, at('itch.zone.example.com')));
ok('default persists', !isEphemeral({}, at('127.0.0.1')));
ok('ephemeral:true', isEphemeral({ ephemeral: true }, at('127.0.0.1')));
ok('persistDB:false', isEphemeral({ persistDB: false }, at('127.0.0.1')));
ok('?ephemeral=1', isEphemeral({}, at('127.0.0.1', '?ephemeral=1')));
ok('?ephemeral=0 persists', !isEphemeral({}, at('127.0.0.1', '?ephemeral=0')));

const boot = globalThis.skywireDeskBoot;
ok('boot log stamp is seconds since load', boot.bootLogStamp(1234) === '[  1.234]');
ok('boot log stamp widens past 999 s', boot.bootLogStamp(1234567) === '[1234.567]');
ok('boot log fetch shows a percent with a known size',
	boot.bootLogFetchText('/skywire.wasm', 3 * 1048576, 40 * 1048576) === 'fetching /skywire.wasm: 3.0 MiB of 40.0 MiB, 7%');
ok('boot log fetch shows bytes only with no size', boot.bootLogFetchText('/skywire.wasm', 5120, 0) === 'fetching /skywire.wasm: 5.0 KiB');
ok('boot log fetch drops a size the body outgrew', boot.bootLogFetchText('/skywire.wasm', 2048, 1024) === 'fetching /skywire.wasm: 2.0 KiB');

const permanent = boot.bootErrorPermanent;
const flagged = Object.assign(new Error('fetched /skywire.wasm and got an HTML page'), { permanent: true });
ok('a compile error is permanent', permanent(new WebAssembly.CompileError('expected magic word 00 61 73 6d, found 62 74 e4 3e @+0')));
ok('a compile error by name is permanent', permanent(Object.assign(new Error('x'), { name: 'CompileError' })));
ok('a link error is permanent', permanent(new WebAssembly.LinkError('import missing')));
ok('a module flagged by the fetch check is permanent', permanent(flagged));
ok('an HTTP 404 from bottle is permanent', permanent(new Error('fetch /skywire.wasm: HTTP 404')));
ok('a wrong MIME type is permanent', permanent(new TypeError("Incorrect response MIME type. Expected 'application/wasm'.")));
ok('an HTTP 503 is retryable', !permanent(new Error('fetch /skywire.wasm: HTTP 503')));
ok('an HTTP 429 is retryable', !permanent(new Error('fetch /skywire.wasm: HTTP 429')));
ok('an HTTP 408 is retryable', !permanent(new Error('fetch /skywire.wasm: HTTP 408')));
ok('an HTTP 403 is permanent', permanent(new Error('fetch /skywire.wasm: HTTP 403')));
ok('a network error is retryable', !permanent(new TypeError('Failed to fetch')));
ok('a cut download is retryable', !permanent(new TypeError('network error')));
ok('a timeout is retryable', !permanent(new Error('the shell and the desk panel are not up, and nothing happened for 30 s')));
ok('no error is not permanent', !permanent(null));

const problem = boot.bootLogModuleProblem;
const wasm = [0x00, 0x61, 0x73, 0x6d];
ok('a wasm module served as wasm is fine', problem(wasm, false, 'application/wasm', '') === '');
ok('a decoded gzip transfer is fine', problem(wasm, false, 'application/wasm', 'gzip') === '');
ok('a .gz URL expects gzip bytes', problem([0x1f, 0x8b, 8, 0], true, 'application/gzip', '') === '');
ok('gzip without Content-Encoding is named',
	problem([0x1f, 0x8b, 8, 0], false, 'application/wasm', '') ===
	'a gzip body without Content-Encoding: gzip, not a wasm module (Content-Type application/wasm, Content-Encoding none)');
ok('an HTML page is named', /^an HTML page, not a wasm module \(Content-Type text\/html/.test(problem([0x3c, 0x21, 0x64, 0x6f], false, 'text/html', '')));
ok('HTML after whitespace is named', /^an HTML page/.test(problem([0x0a, 0x20, 0x3c, 0x68], false, 'text/html', '')));
ok('text is named', /^text, not a wasm module/.test(problem([0x34, 0x30, 0x34, 0x20], false, 'text/plain', '')));
ok('other bytes are shown in hex',
	problem([0x62, 0x74, 0xe4, 0x3e], false, 'application/wasm', '') ===
	'bytes 62 74 e4 3e, not the wasm magic 00 61 73 6d (Content-Type application/wasm, Content-Encoding none)');
ok('an empty body is named', /^an empty body/.test(problem([], false, '', '')));
ok('wasm under the wrong Content-Type is named', /^a wasm module served as application\/octet-stream/.test(problem(wasm, false, 'application/octet-stream', '')));

console.log(failed ? `\n${failed} FAILED` : '\nephemeral detection, boot log formatting and boot error classification hold');
process.exit(failed ? 1 : 0);
