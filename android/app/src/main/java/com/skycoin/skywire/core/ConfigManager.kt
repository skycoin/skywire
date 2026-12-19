package com.skycoin.skywire.core

import android.content.Context
import android.util.Log
import com.skycoin.skywire.R
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.supervisorScope
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.util.concurrent.TimeUnit
import java.util.zip.ZipEntry
import java.util.zip.ZipFile
import java.util.zip.ZipInputStream
import java.util.zip.ZipOutputStream

/**
 * Generates and maintains the visor config, on-device, with the same binary
 * that runs the visor. Nothing is hand-written: `config gen` produces the
 * file, then [applyPhoneProfile] enforces the phone constraints the
 * generator has no flags for.
 *
 * [context] is for the failures alone: every one of them is rendered to the
 * user — the red caption under Connect, or a Settings snackbar — so the prose
 * comes from the string resources, with the exit code, the binary path and the
 * captured output passed in as arguments.
 */
class ConfigManager(
    private val paths: SkywirePaths,
    private val secrets: SecretStore,
    private val context: Context,
) {

    /**
     * Opens the config when it is sealed at rest. Held here rather than passed
     * in because *every* path that touches the config has to go through it:
     * [ensureConfig] treats a missing file as first-run and would generate a
     * fresh identity over a sealed one, which is the single worst thing this
     * class could do.
     */
    private val vault = ConfigVault(paths, context)

    data class CommandResult(val exitCode: Int, val output: String, val timedOut: Boolean) {
        val ok get() = exitCode == 0 && !timedOut
    }

    private val json = Json { prettyPrint = true }

    /**
     * Make sure a phone-profile config exists. Generation runs only when the
     * file is missing; the profile edits are re-applied every time (cheap,
     * idempotent) so the security-relevant pins survive any config rewrite
     * the visor itself performs at runtime.
     */
    suspend fun ensureConfig(
        transportPrimary: String,
        fleetEnabled: Boolean,
        publicAutoconnect: Boolean,
        logLevel: String,
        remoteManagementPk: String?,
        skyDnsStandalone: Boolean,
        skyDnsInVpn: Boolean,
        dnsServer: String,
        useMobileData: Boolean,
    ): Result<File> = withContext(Dispatchers.IO) {
        paths.ensureDirs()
        // Before the existence check below, which is what decides whether to
        // generate a new identity.
        vault.unseal().getOrElse { return@withContext Result.failure(it) }
        if (!paths.visorBinary.canExecute()) {
            return@withContext Result.failure(
                IllegalStateException(
                    context.getString(R.string.core_binary_missing, paths.visorBinary.toString()),
                ),
            )
        }
        restoreInterruptedRegen()
        if (!paths.configFile.exists()) {
            val gen = runGen()
            if (!gen.ok) {
                // Two sentences rather than one with an optional clause: a
                // timeout is a different answer to "why", and it has to read
                // as one in every language.
                val sentence =
                    if (gen.timedOut) R.string.core_config_gen_timed_out
                    else R.string.core_config_gen_failed
                return@withContext Result.failure(
                    IllegalStateException(
                        context.getString(sentence, gen.exitCode, gen.output.takeLast(4000)),
                    ),
                )
            }
            markGenerated()
        } else if (updatedSinceGenerated()) {
            regenerateAfterUpdate()
        }
        try {
            applyPhoneProfile(
                transportPrimary,
                fleetEnabled,
                publicAutoconnect,
                logLevel,
                remoteManagementPk,
                skyDnsStandalone,
                skyDnsInVpn,
                dnsServer,
                useMobileData,
                skychatPasswordFile = ensureGatePassword(
                    SkychatProfile.passwordFile(paths),
                    secrets.skychatPassword(),
                ),
                skydexPasswordFile = ensureGatePassword(
                    SkydexProfile.passwordFile(paths),
                    secrets.skydexPassword(),
                ),
            )
            Result.success(paths.configFile)
        } catch (e: Exception) {
            // A file that exists but does not parse would otherwise crash-loop
            // the visor with an opaque fatal — fail here with a usable message.
            Result.failure(
                IllegalStateException(
                    context.getString(R.string.core_config_unreadable, e.message.orEmpty()),
                    e,
                ),
            )
        }
    }

    /**
     * `config gen` argv. `-r` retains the secret key across regens (and is
     * safe on first run); `--hvaddr` pins the API to loopback — the compiled
     * default `":8000"` binds every interface; the autostart-off and
     * disableapps flags leave exactly the four in-proc apps, all
     * user-initiated; `--nofetch` keeps first-run generation offline (the
     * visor refreshes service endpoints in-memory at runtime anyway).
     */
    private fun genArgs(): List<String> = listOf(
        paths.visorBinary.absolutePath, "config", "gen",
        "-r",
        "-o", paths.configFile.absolutePath,
        "-w",
        "-i", "--auth",
        "--hvaddr", "127.0.0.1:8000",
        "--autoconn",
        "--servechat=false", "--serveproxy=false", "--servevpn=false",
        "--disableapps", "skysocks,vpn-server,vpn-router,skydex-market,skycoin-web",
        "--binpath", paths.binDir.absolutePath,
        "--nofetch",
        // The mesh browse proxy is gen's default and nothing on the phone
        // uses it; [applyPhoneProfile] removes the block as well, so the
        // flag keeps even the generated copy off.
        "--no-browse-origin",
    )

    private suspend fun runGen(): CommandResult = runCommand(genArgs(), timeoutSeconds = 90)

    // --- app updates ---

    /** When this package was last installed or updated; an update ships a new core. */
    private fun installedAt(): Long = runCatching {
        context.packageManager.getPackageInfo(context.packageName, 0).lastUpdateTime
    }.getOrDefault(0L)

    private fun updatedSinceGenerated(): Boolean =
        paths.configStampFile.takeIf { it.exists() }?.readText()?.trim()?.toLongOrNull() != installedAt()

    private fun markGenerated() {
        runCatching { paths.configStampFile.writeText(installedAt().toString()) }
    }

    /**
     * Regenerate the config for the core an update installed, so it runs on
     * that core's defaults. `-r` keeps the secret key, the apps' argv and the
     * routing choices; [applyPhoneProfile] then re-applies the phone's own
     * settings, remote management and Fleet among them. A failed regenerate,
     * or one that would change the key, puts the old config back. Tried once
     * per update, so a failing generator cannot slow every start.
     */
    private suspend fun regenerateAfterUpdate() {
        markGenerated()
        val before = publicKey() ?: return
        paths.configFile.copyTo(paths.configBackupFile, overwrite = true)
        val gen = runGen()
        if (!gen.ok || publicKey() != before) {
            Log.w(TAG, "config regenerate after update failed (exit ${gen.exitCode}), keeping the old config")
            paths.configBackupFile.copyTo(paths.configFile, overwrite = true)
        }
        paths.configBackupFile.delete()
    }

    /** A backup still on disk means a regenerate never finished; its config is the good one. */
    private fun restoreInterruptedRegen() {
        val backup = paths.configBackupFile
        if (!backup.exists()) return
        backup.copyTo(paths.configFile, overwrite = true)
        backup.delete()
    }

    /**
     * The edits `config gen` cannot express:
     *  - `cli_addr: ""` — no RPC listener (an empty flag value falls back to
     *    localhost:3435, so this must be a post-edit);
     *  - `pty` with its control socket in the app's private dir (the
     *    default is an unwritable system temp dir), see [phonePty];
     *  - drop `hypervisor.lan_dmsg_server` — force-enabled by `-i`, opens a
     *    LAN-reachable listener;
     *  - `hypervisor.dmsg_ingest` — the Fleet opt-in (see [Fleet]), written
     *    from the app's preference on every launch for the same reason the
     *    transport order is: the phone, not the file, decides;
     *  - absolute `local_path` (+ the transport log location derived from
     *    it) and `hypervisor.db_path`, so nothing depends on the cwd the
     *    visor happens to get;
     *  - `launcher.bin_path` pinned to an app-private writable dir, and the
     *    per-app flags the phone owns (see [pinAppArgs]);
     *  - the `skydns` app and vpn-client's SkyDNS flag, from the app's two
     *    SkyDNS switches (see [SkyDns]);
     *  - drop `skywire-tcp` — skips the `:7777` STCP listener;
     *  - `dmsgscp.disabled` — on by default when absent, writes scp-root;
     *  - `tp_viz.enable=false` — cosmetic (field is never read) but keeps
     *    the config honest about what the phone uses;
     *  - `routing.transport_preference` — the primary transport the app
     *    owns (see [TransportPreference]). Written on every launch because
     *    the app, not the config file, is the source of truth: the visor
     *    persists its own copy when the setting is changed live, and this
     *    keeps the two from drifting apart.
     *  - `routing.mux_routes` — client apps (SkyVPN, SkySOCKS) dial over
     *    [MUX_ROUTES] parallel routes by default. Same every-launch pin,
     *    same reason: the phone owns the policy, and the visor rewrites
     *    the field whenever the router settings are saved live.
     *  - `log_level` — the same arrangement, for the same reason (see
     *    [CoreLogLevel]).
     *  - `transport.network.metered` — the mode on mobile data (see
     *    [MobileData]), pinned every launch like the others.
     *  - `hypervisors` — the remote-management grant (see
     *    [RemoteManagement]). Pinned to exactly the granted key, or empty:
     *    this list is what admits another machine to the visor's RPC
     *    surfaces, so a key planted by anything other than the setting —
     *    a hand edit, a runtime `hv add` the visor persisted — must not
     *    outlive the user's answer.
     *  - no `browse_origin`, `log_server.local_disabled`, and
     *    `hypervisor_rpc_restricted` — the loopback surfaces a granted
     *    key or a local app reaches must not hand out the log server or
     *    the full RPC set (security review of mobile 0.0.16, findings
     *    2, 4 and 6). Written on every launch with the rest of the
     *    profile.
     */
    private fun applyPhoneProfile(
        transportPrimary: String,
        fleetEnabled: Boolean,
        publicAutoconnect: Boolean,
        logLevel: String,
        remoteManagementPk: String?,
        skyDnsStandalone: Boolean,
        skyDnsInVpn: Boolean,
        dnsServer: String,
        useMobileData: Boolean,
        skychatPasswordFile: File,
        skydexPasswordFile: File,
    ) {
        val root = json.parseToJsonElement(paths.configFile.readText()).jsonObject
        val edited = buildJsonObject {
            for ((key, value) in root) {
                when (key) {
                    "pty", "skywire-tcp" -> Unit // pty is written below, skywire-tcp dropped
                    "cli_addr" -> put(key, JsonPrimitive(""))
                    "hypervisors" -> put(
                        key,
                        JsonArray(listOfNotNull(remoteManagementPk).map(::JsonPrimitive)),
                    )
                    "log_level" -> put(key, JsonPrimitive(CoreLogLevel.sanitize(logLevel)))
                    "local_path" -> put(key, JsonPrimitive(paths.localDir.absolutePath))
                    "transport" -> put(
                        key,
                        value.jsonObject.edit {
                            // Re-pinned every launch like the transport order:
                            // the phone owns this choice, and `config gen`
                            // wrote its own answer (--autoconn) at generation.
                            put(
                                PublicAutoconnect.CONFIG_KEY,
                                JsonPrimitive(publicAutoconnect),
                            )
                            putObject("log_store") {
                                put(
                                    "location",
                                    JsonPrimitive(File(paths.localDir, "transport_logs").absolutePath),
                                )
                            }
                            // Unset leaves the core its own default, lean.
                            putObject("network") {
                                if (useMobileData) remove(MobileData.CONFIG_KEY)
                                else put(MobileData.CONFIG_KEY, JsonPrimitive(MobileData.METERED_OFFLINE))
                            }
                            if ((this["network"] as? JsonObject)?.isEmpty() == true) remove("network")
                        },
                    )
                    "hypervisor" -> put(
                        key,
                        value.jsonObject.edit {
                            remove("lan_dmsg_server")
                            put("db_path", JsonPrimitive(File(paths.dataDir, "users.db").absolutePath))
                            put(Fleet.CONFIG_KEY, JsonPrimitive(fleetEnabled))
                            putObject("tp_viz") { put("enable", JsonPrimitive(false)) }
                        },
                    )
                    // Re-pinned on every launch, not just at generation: the
                    // launcher creates this directory at startup, so a path
                    // that stopped existing (as the native-library dir does
                    // on every app update) aborts the visor.
                    "launcher" -> put(
                        key,
                        value.jsonObject.edit {
                            put("bin_path", JsonPrimitive(paths.binDir.absolutePath))
                            this["apps"]?.let { apps ->
                                this["apps"] = withSkyDnsApp(
                                    pinAppArgs(apps, skychatPasswordFile, skydexPasswordFile, skyDnsInVpn, dnsServer),
                                    skyDnsStandalone,
                                    dnsServer,
                                )
                            }
                        },
                    )
                    "routing" -> put(
                        key,
                        value.jsonObject.edit {
                            this["transport_preference"] = JsonArray(
                                TransportPreference.order(transportPrimary).map(::JsonPrimitive),
                            )
                            // Client apps dial over multiplexed routes by
                            // default — the phone's policy, not a setting, so
                            // there is deliberately no switch for it: min_hops
                            // stays the one routing control the user sees.
                            // Every leg beyond the first is best-effort (a
                            // dial never fails for lack of a second path, and
                            // extra legs are skipped outright when the route
                            // rides dmsg — carrier NAT), so on a phone that
                            // has only the relay this quietly changes nothing.
                            this["mux_routes"] = JsonPrimitive(MUX_ROUTES)
                        },
                    )
                    else -> put(key, value)
                }
            }
            // The pty host is what lets another visor mount this phone's files
            // or open a shell on it, gated by pty.whitelist. Its control socket
            // goes in the app's private dir; the default is an unwritable temp dir.
            put("pty", phonePty(root["pty"] as? JsonObject))
            putObject("dmsgscp") { put("disabled", JsonPrimitive(true)) }
            // The wallet reaches nodes named <pk>.dmsg through the visor's own
            // resolver. Any app on the phone can reach a loopback port, so it
            // relays .dmsg only and shows the visor's own page as a stranger would.
            putObject("dmsg_web") {
                put("enable", JsonPrimitive(true))
                put("proxy_port", JsonPrimitive(DmsgWeb.PORT))
                put("upstream_socks", JsonPrimitive("none"))
                put("self_loopback_authenticated", JsonPrimitive(false))
            }
            // The mesh browse proxy forwards this visor's log server routes
            // to any app that can reach loopback, and the localhost log
            // server answers without a password: the phone exposes neither
            // (security review of mobile 0.0.16, findings 4 and 6). A
            // granted key drives the reduced RPC set (finding 2).
            put("browse_origin", buildJsonObject { put("enable", JsonPrimitive(false)) })
            putObject("log_server") { put("local_disabled", JsonPrimitive(true)) }
            put("hypervisor_rpc_restricted", JsonPrimitive(true))
        }
        paths.configFile.writeText(json.encodeToString(JsonObject.serializer(), edited))
    }

    /**
     * The pty section as the phone runs it. The whitelist and key limits
     * the visor saved are kept; the control socket is app-private, and the
     * direct-TCP ssh listener stays off.
     */
    private fun phonePty(current: JsonObject?): JsonObject = (current ?: JsonObject(emptyMap())).edit {
        if (this["dmsg_port"] == null) put("dmsg_port", JsonPrimitive(PTY_DMSG_PORT))
        if (this["whitelist"] !is JsonArray) put("whitelist", JsonArray(emptyList()))
        put("cli_network", JsonPrimitive("unix"))
        put("cli_address", JsonPrimitive(File(paths.dataDir, "dmsgpty.sock").absolutePath))
        remove("ssh_listen")
    }

    /**
     * The app flags the phone must own, re-applied on every launch.
     * Everything else in each argv — the server key the SkySOCKS screen
     * writes, above all — passes through untouched, so this never undoes a
     * user's choice.
     */
    private fun pinAppArgs(
        apps: JsonElement,
        skychatPasswordFile: File,
        skydexPasswordFile: File,
        skyDnsInVpn: Boolean,
        dnsServer: String,
    ): JsonElement {
        val list = apps as? JsonArray ?: return apps
        return JsonArray(
            list.map { entry ->
                val app = entry as? JsonObject ?: return@map entry
                // On disk the argv is one space-joined string, not an array.
                val args = (app["args"] as? JsonPrimitive)?.content.orEmpty().split(" ")
                    .filter { it.isNotEmpty() }
                val name = (app["name"] as? JsonPrimitive)?.content
                val pinned = when (name) {
                    SOCKS_APP -> phoneSocksArgs(args)
                    VPN_APP -> DnsServer.args(SkyDns.vpnArgs(args, skyDnsInVpn), dnsServer)
                    SkydexProfile.APP -> SkydexProfile.phoneArgs(args, skydexPasswordFile)
                    SkychatProfile.APP -> SkychatProfile.phoneArgs(
                        args,
                        skychatPasswordFile,
                        SkychatProfile.historyFile(paths),
                    )
                    else -> return@map entry
                }
                app.edit {
                    this["args"] = JsonPrimitive(pinned.joinToString(" "))
                    // skychat is the ONE app that must run whether or not the
                    // user is looking at it. Everything else here is started by
                    // opening its screen, but a chat app that only runs while
                    // its tab is open cannot receive anything: no message
                    // notification, no ringing call, no missed call recorded —
                    // the phone would simply be offline for chat until tapped.
                    if (name == SkychatProfile.APP) {
                        this["auto_start"] = JsonPrimitive(true)
                    }
                }
            },
        )
    }

    /**
     * The `skydns` app, added to a config made before it existed, autostarting
     * as the switch says and asking [dnsServer] for other names.
     */
    private fun withSkyDnsApp(apps: JsonElement, autoStart: Boolean, dnsServer: String): JsonElement {
        val list = apps as? JsonArray ?: return apps
        fun isSkyDns(entry: JsonElement) =
            ((entry as? JsonObject)?.get("name") as? JsonPrimitive)?.content == SkyDns.APP
        val entries = if (list.any(::isSkyDns)) list else list + buildJsonObject {
            put("name", JsonPrimitive(SkyDns.APP))
            put("port", JsonPrimitive(SkyDns.APP_PORT))
        }
        return JsonArray(
            entries.map { entry ->
                if (!isSkyDns(entry)) return@map entry
                val app = entry as JsonObject
                val args = (app["args"] as? JsonPrimitive)?.content.orEmpty().split(" ")
                    .filter { it.isNotEmpty() }
                app.edit {
                    this["auto_start"] = JsonPrimitive(autoStart)
                    this["args"] = JsonPrimitive(DnsServer.args(args, dnsServer).joinToString(" "))
                }
            },
        )
    }

    /**
     * A gated app's password file, kept in step with the stored secret.
     * Written here rather than through any API route because it has to be in
     * place *before* the app is first started — setting it afterwards leaves a
     * window in which that app's surface is open to every app on the phone
     * (see [SkychatProfile], [SkydexProfile]).
     *
     * Rewritten only when it does not already stand for [password], so a
     * normal launch leaves it alone and a rotated secret (a wiped keystore)
     * does not leave the app 401-ing against its own gate.
     */
    private fun ensureGatePassword(file: File, password: String): File {
        val current = runCatching { file.readText() }.getOrNull()
        if (current == null || !PasswordFile.matches(current, password)) {
            file.writeText(PasswordFile.record(password))
        }
        return file
    }

    /**
     * - `--addr` host forced to loopback: the generated `:1080` listens on
     *   every interface, i.e. a SOCKS5 proxy any device on the same Wi-Fi
     *   could use. Only the host is rewritten — the port is the one knob
     *   the SkySOCKS screen exposes.
     * - `--reconnect` always on: a phone loses mesh routes routinely (a
     *   cell handover is enough), and without it the app *exits* the
     *   moment its route group dies, leaving a dead proxy until the user
     *   notices. With it, the client re-dials in place.
     */
    private fun phoneSocksArgs(args: List<String>): List<String> {
        val pinned = args.toMutableList()
        pinned.pinValue(ADDR) { current -> loopbackAddr(current, DEFAULT_SOCKS_PORT) }
        if (pinned.none { it == "--reconnect" || it.startsWith("--reconnect=") }) {
            pinned += "--reconnect"
        }
        return pinned
    }

    /**
     * Auth bootstrap dead-end recovery: the visor's account DB survives an
     * app reinstall of keystore-lost devices; deleting it lets create-account
     * run again with the current password. Only call with the visor stopped.
     */
    fun deleteUsersDb() {
        File(paths.dataDir, "users.db").delete()
    }

    // --- identity ---

    /**
     * This visor's public key, read from the config on disk.
     *
     * The API answers the same question, but only while the core runs — and
     * the identity screen has to be able to show you who you are before you
     * connect, and right after an operation that took the core down.
     */
    fun publicKey(): String? = runCatching {
        (readConfig()["pk"] as? JsonPrimitive)?.content?.takeIf { it.isNotEmpty() }
    }.getOrNull()

    /**
     * Derive the public key of [secretKey] — and, in doing so, validate it.
     *
     * Runs the CLI's own `config pk`, which is the point: key handling stays
     * where the key code is. It also has to happen *before* anything is
     * touched, because `config gen` will not report a bad key — handed an SK
     * whose public half will not derive, it silently generates a fresh random
     * keypair (gen.go:674-677), so a mistyped paste would land the user on a
     * brand-new identity instead of an error message.
     *
     * The key travels as an argv element, visible in this child's `/proc`
     * entry for the length of the call. That is our own uid on a modern
     * Android, where no other app may read it, and the alternative — parsing
     * hex and doing secp256k1 in Kotlin — is exactly the hand-rolled key
     * handling this design refuses.
     */
    suspend fun derivePublicKey(secretKey: String): Result<String> {
        val sk = secretKey.trim()
        // A shape check first, so an obvious paste error costs no process.
        if (sk.length != SK_HEX_LENGTH || !sk.all { it.isDigit() || it.lowercaseChar() in 'a'..'f' }) {
            return Result.failure(
                IllegalArgumentException(
                    context.getString(R.string.settings_sk_invalid, SK_HEX_LENGTH),
                ),
            )
        }
        val result = runCommand(
            listOf(paths.visorBinary.absolutePath, "config", "pk", sk),
            timeoutSeconds = 30,
        )
        // stdout and stderr are merged, and cobra may add its own lines, so
        // take the one line that looks like an answer rather than the last.
        val pk = result.output.lineSequence()
            .map { it.trim() }
            .lastOrNull { it.length == PK_HEX_LENGTH && it.all { c -> c.isDigit() || c.lowercaseChar() in 'a'..'f' } }
        return when {
            result.ok && pk != null -> Result.success(pk)
            // The CLI's own last line is shown as it printed it — it is the
            // core's answer, and it is what a search or an issue report is
            // matched against. Only the fallback, when it printed nothing at
            // all, is ours to write.
            else -> Result.failure(
                IllegalArgumentException(
                    result.output.lineSequence()
                        .map { it.trim() }
                        .lastOrNull { it.isNotEmpty() }
                        ?: context.getString(R.string.settings_sk_unreadable),
                ),
            )
        }
    }

    /**
     * Rebuild the config around [secretKey], returning the new public key.
     * **Call with the core stopped.**
     *
     * There is no `--sk` flag: `config gen -r` takes the secret key from the
     * config it is about to overwrite (gen.go:933-947), so installing a key
     * means writing it into that file first and letting the regenerate read it
     * back. Everything else about the regenerate is the first-run pipeline —
     * same argv, and [applyPhoneProfile] re-applies the phone's pins at the
     * next start — with one addition the generator makes for free: the launcher
     * apps are merged rather than rebuilt, so per-app argv survives.
     */
    suspend fun replaceSecretKey(secretKey: String): Result<String> {
        val pk = derivePublicKey(secretKey).getOrElse { return Result.failure(it) }
        vault.unseal().getOrElse { return Result.failure(it) }
        return withContext(Dispatchers.IO) {
            runCatching {
                paths.ensureDirs()
                val existing = runCatching { readConfig() }.getOrDefault(JsonObject(emptyMap()))
                val seeded = JsonObject(
                    existing.toMutableMap().apply {
                        this["sk"] = JsonPrimitive(secretKey.trim())
                        // Dropped rather than corrected: the generator derives
                        // it, and a stale pk sitting next to a new sk for the
                        // length of one command is a lie waiting to be read.
                        remove("pk")
                    },
                )
                paths.configFile.writeText(json.encodeToString(JsonObject.serializer(), seeded))
                val gen = runGen()
                if (!gen.ok) {
                    error(
                        context.getString(
                            R.string.core_config_regen_failed,
                            gen.exitCode,
                            gen.output.takeLast(2000),
                        ),
                    )
                }
                clearIdentityData()
                pk
            }
        }
    }

    /**
     * Throw the identity away. **Call with the core stopped.**
     *
     * Deletes the config instead of regenerating one, so the next start runs
     * the untouched first-run path — one pipeline for a new identity, not two.
     */
    fun resetIdentity() {
        paths.configFile.delete()
        // Both forms go: a sealed config left behind would be adopted by the
        // next start as the identity the user just threw away.
        paths.sealedConfigFile.delete()
        clearIdentityData()
    }

    /**
     * Everything on this phone that belonged to the identity being replaced.
     *
     * A visor's key *is* its identity: chat history is a conversation with
     * peers who addressed a key that is about to stop existing, and the app
     * work dirs and transport logs under `local_path` are the same story, as
     * are the mail and the contact book beside it and the book's copy in the
     * phone's contacts. They are cleared rather than carried over, so that
     * what the confirmation dialog promises is what happens — a phone that
     * keeps a previous identity's messages under a new one is showing a
     * conversation nobody can continue.
     *
     * `users.db` deliberately stays: the local API account is this app's own
     * device credential ([SecretStore]), not part of the visor's identity.
     */
    private fun clearIdentityData() {
        paths.localDir.deleteRecursively()
        paths.contactsDir.deleteRecursively()
        // The mail goes, the mailbox's settings and whitelist stay: they are the
        // user's choices (pkg/visor/skymail.go, pkg/skymail/mailbox.go).
        paths.mailDir.listFiles()?.filterNot { it.name in MAILBOX_CHOICES }?.forEach { it.deleteRecursively() }
        PhoneContacts.forget(context)
        paths.processLogFile.delete()
        File(paths.processLogFile.parentFile, paths.processLogFile.name + ".1").delete()
        paths.ensureDirs()
    }

    // --- export ---

    /** The config exactly as the visor reads it — secret key included. */
    /**
     * The config as text for export. Reads the sealed form when that is what
     * exists, decrypting into this string alone — exporting a config the user
     * asked to keep encrypted must not put a plaintext copy back on the disk.
     */
    suspend fun configJson(): String = vault.readText()

    // --- backup ---

    /**
     * The config and this visor's group state as one zip in [target]. The
     * state is `local/skychat`: the group store with its sealed keys, the
     * feeds and their history, which a key alone cannot bring back. **Call
     * with the core stopped**, because those are open databases while it runs.
     * The zip is read back before this returns, so a bad one fails here.
     */
    suspend fun writeBackup(target: File) {
        val config = configJson()
        withContext(Dispatchers.IO) {
            ZipOutputStream(target.outputStream()).use { zip ->
                zip.putNextEntry(ZipEntry(BACKUP_CONFIG))
                zip.write(config.toByteArray(Charsets.UTF_8))
                zip.closeEntry()
                val dir = File(paths.localDir, BACKUP_GROUPS)
                dir.walkTopDown().filter { it.isFile }.forEach { f ->
                    zip.putNextEntry(ZipEntry("$BACKUP_GROUPS/${f.relativeTo(dir).invariantSeparatorsPath}"))
                    f.inputStream().use { it.copyTo(zip) }
                    zip.closeEntry()
                }
            }
            // Reading every entry to its end checks each CRC.
            val buf = ByteArray(BUFFER)
            ZipFile(target).use { zip ->
                zip.entries().asSequence().forEach { e -> zip.getInputStream(e).use { while (it.read(buf) >= 0) {} } }
            }
            checkNotNull(target.inputStream().use(::backupSecretKey)) { context.getString(R.string.settings_backup_unreadable) }
        }
    }

    /** The secret key in a backup, or null when [input] is not one. */
    fun backupSecretKey(input: InputStream): String? = runCatching {
        ZipInputStream(input).use { zip ->
            generateSequence { zip.nextEntry }.firstOrNull { it.name == BACKUP_CONFIG }?.let {
                val config = ByteArrayOutputStream()
                copyCapped(zip, config, BACKUP_MAX_CONFIG_BYTES, 0)
                secretKeyOf(config.toByteArray())
            }
        }
    }.getOrNull()

    /**
     * Copies [input] into [out] until EOF, failing the restore once [cap]
     * bytes have passed — [already] counts what earlier entries wrote. A
     * crafted zip must not spend memory or disk without bound (security
     * review of mobile 0.0.16, L4). Returns the new total.
     */
    private fun copyCapped(input: InputStream, out: OutputStream, cap: Long, already: Long): Long {
        val buf = ByteArray(BUFFER)
        var written = already
        while (true) {
            val n = input.read(buf)
            if (n == -1) return written
            written += n
            require(written <= cap) { context.getString(R.string.settings_backup_too_large) }
            out.write(buf, 0, n)
        }
    }

    /**
     * Install a backup's identity, then its group state, and return the
     * public key. **Call with the core stopped.**
     */
    suspend fun restoreBackup(input: InputStream): Result<String> = withContext(Dispatchers.IO) {
        runCatching {
            val staged = File(context.cacheDir, "restore").apply {
                deleteRecursively()
                mkdirs()
            }
            try {
                var sk: String? = null
                var written = 0L
                var entries = 0
                ZipInputStream(input).use { zip ->
                    generateSequence { zip.nextEntry }.forEach { e ->
                        require(++entries <= BACKUP_MAX_ENTRIES) { context.getString(R.string.settings_backup_too_large) }
                        if (e.name == BACKUP_CONFIG) {
                            val config = ByteArrayOutputStream()
                            copyCapped(zip, config, BACKUP_MAX_CONFIG_BYTES, 0)
                            sk = secretKeyOf(config.toByteArray())
                        } else if (e.name.startsWith("$BACKUP_GROUPS/") && !e.isDirectory) {
                            val target = File(staged, e.name).canonicalFile
                            // An entry naming ../ must not land outside the staging dir.
                            require(target.path.startsWith(staged.canonicalPath + File.separator)) { context.getString(R.string.settings_backup_unreadable) }
                            target.parentFile?.mkdirs()
                            target.outputStream().use { written = copyCapped(zip, it, BACKUP_MAX_TOTAL_BYTES, written) }
                        }
                    }
                }
                val pk = replaceSecretKey(sk ?: error(context.getString(R.string.settings_backup_unreadable))).getOrThrow()
                File(staged, BACKUP_GROUPS).takeIf { it.isDirectory }
                    ?.copyRecursively(File(paths.localDir, BACKUP_GROUPS), overwrite = true)
                pk
            } finally {
                staged.deleteRecursively()
            }
        }
    }

    private fun secretKeyOf(config: ByteArray): String? = runCatching {
        json.parseToJsonElement(config.toString(Charsets.UTF_8)).jsonObject["sk"]?.jsonPrimitive?.content
    }.getOrNull()?.takeIf { it.isNotBlank() }

    /**
     * The config with the secret key removed, for the diagnostics bundle.
     *
     * Everything else in the file is either public (the visor's own key, the
     * service endpoints) or a path, and the app passwords live in files under
     * `local_path` that the argv only points at. The one secret in the
     * document is `sk`, and a log bundle is a thing people attach to issues.
     */
    fun redactedConfigJson(): String {
        val redacted = JsonObject(readConfig().toMutableMap().apply { remove("sk") })
        return json.encodeToString(JsonObject.serializer(), redacted)
    }

    /**
     * Reads whichever form is on disk. Through the vault, so the identity
     * screen still shows a public key — and a diagnostics bundle still carries
     * a redacted config — while the config is sealed and the core is down.
     */
    private fun readConfig(): JsonObject =
        json.parseToJsonElement(vault.readTextSync()).jsonObject

    private suspend fun runCommand(argv: List<String>, timeoutSeconds: Long): CommandResult =
        withContext(Dispatchers.IO) {
            // The command runs in dataDir, which a fresh install has not made
            // until Connect, so "Replace secret key" before it could not spawn.
            paths.ensureDirs()
            val process = try {
                ProcessBuilder(argv)
                    .directory(paths.dataDir)
                    .redirectErrorStream(true)
                    .apply { environment().putAll(coreEnv(paths)) }
                    .start()
            } catch (e: IOException) {
                // Named by the binary: the last argument of `config pk` is the secret key.
                return@withContext CommandResult(
                    exitCode = -1,
                    output = "${File(argv.first()).name}: ${e.message}",
                    timedOut = false,
                )
            }
            supervisorScope {
                val output = StringBuilder()
                val reader = launch {
                    process.inputStream.bufferedReader().forEachLine { line ->
                        if (output.length < MAX_CAPTURE) output.appendLine(line)
                    }
                }
                val finished = try {
                    runInterruptible { process.waitFor(timeoutSeconds, TimeUnit.SECONDS) }
                } catch (e: kotlinx.coroutines.CancellationException) {
                    // Don't leave an orphan config-gen child behind when the
                    // service scope is torn down mid-run.
                    process.destroyForcibly()
                    throw e
                }
                if (!finished) process.destroyForcibly().waitFor()
                reader.join()
                CommandResult(
                    exitCode = if (finished) process.exitValue() else -1,
                    output = output.toString(),
                    timedOut = !finished,
                )
            }
        }

    private companion object {
        const val TAG = "SkywireConfig"

        // skyenv.DmsgPtyPort, the port a peer's `pty fs mount` and `cli pty` dial.
        const val PTY_DMSG_PORT = 22
        const val BACKUP_CONFIG = "skywire-config.json"
        const val BACKUP_GROUPS = "skychat"

        // Caps for reading a backup back in: a crafted zip must not spend
        // memory or disk without bound (security review of mobile 0.0.16,
        // L4). Group state from our own writer stays far below these.
        const val BACKUP_MAX_ENTRIES = 2_000
        const val BACKUP_MAX_CONFIG_BYTES = 16L * 1024 * 1024
        const val BACKUP_MAX_TOTAL_BYTES = 512L * 1024 * 1024

        private const val BUFFER = 64 * 1024
        val MAILBOX_CHOICES = setOf("settings.json", "whitelist")
        const val MAX_CAPTURE = 256 * 1024
        const val SOCKS_APP = "skysocks-client"
        const val VPN_APP = "vpn-client"
        const val DEFAULT_SOCKS_PORT = 1080

        /**
         * How many parallel routes a client app's dial asks for. Two, not
         * more: the second leg is what buys the bandwidth aggregation (a
         * disjoint physical path — say sudph next to stcpr), it stays
         * within the route-finder's stock candidate set, and each further
         * leg would cost another background setup dial on every connect
         * for a return a single-radio phone can't use.
         */
        const val MUX_ROUTES = 2
        val ADDR = listOf("--addr", "-addr")

        /** 32 bytes of secp256k1 secret, 33 of compressed public — as hex. */
        const val SK_HEX_LENGTH = 64
        const val PK_HEX_LENGTH = 66
    }
}

// --- small JsonObject editing helpers ---

private inline fun JsonObject.edit(block: MutableMap<String, kotlinx.serialization.json.JsonElement>.() -> Unit): JsonObject {
    val map = toMutableMap()
    map.block()
    return JsonObject(map)
}

/** The visor's .dmsg resolver as the phone runs it: a SOCKS5 listener on loopback. */
object DmsgWeb {
    const val PORT = 4445
}

private inline fun MutableMap<String, kotlinx.serialization.json.JsonElement>.putObject(
    key: String,
    block: MutableMap<String, kotlinx.serialization.json.JsonElement>.() -> Unit,
) {
    val nested = (this[key] as? JsonObject)?.toMutableMap() ?: mutableMapOf()
    nested.block()
    this[key] = JsonObject(nested)
}

private inline fun kotlinx.serialization.json.JsonObjectBuilder.putObject(
    key: String,
    block: MutableMap<String, kotlinx.serialization.json.JsonElement>.() -> Unit,
) {
    val nested = mutableMapOf<String, kotlinx.serialization.json.JsonElement>()
    nested.block()
    put(key, JsonObject(nested))
}

private suspend fun <T> runInterruptible(block: () -> T): T =
    kotlinx.coroutines.runInterruptible(Dispatchers.IO, block)
