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

console.log(failed ? `\n${failed} FAILED` : '\nephemeral detection and boot log formatting hold');
process.exit(failed ? 1 : 0);
