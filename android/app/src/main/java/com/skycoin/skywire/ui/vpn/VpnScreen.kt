package com.skycoin.skywire.ui.vpn

import android.app.Activity
import android.content.Intent
import android.net.VpnService
import android.provider.Settings
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.KeyboardArrowRight
import androidx.compose.material.icons.outlined.KeyboardArrowDown
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.lifecycle.viewmodel.compose.viewModel
import com.skycoin.skywire.R
import com.skycoin.skywire.core.CoreState
import com.skycoin.skywire.core.VpnAppMode
import com.skycoin.skywire.ui.logs.LogSources
import com.skycoin.skywire.ui.components.CONNECTED_GREEN
import com.skycoin.skywire.ui.components.FavoriteStar
import com.skycoin.skywire.ui.components.FavoritesHeader
import com.skycoin.skywire.ui.components.InfoRow
import com.skycoin.skywire.ui.components.PENDING_AMBER
import com.skycoin.skywire.ui.components.SavedServer
import com.skycoin.skywire.ui.components.SectionCard
import com.skycoin.skywire.ui.components.ServerRow
import com.skycoin.skywire.ui.components.HelpTopic
import com.skycoin.skywire.ui.components.SkyTopBar
import com.skycoin.skywire.ui.components.MinHopsCard
import com.skycoin.skywire.ui.components.NetworkAddressCard
import com.skycoin.skywire.ui.components.TransportPreferenceCard
import com.skycoin.skywire.ui.components.TransportPreferenceSheet
import com.skycoin.skywire.ui.components.flagEmoji
import com.skycoin.skywire.ui.components.formatBytes
import com.skycoin.skywire.ui.components.AppStatus
import com.skycoin.skywire.ui.components.appStatusText
import com.skycoin.skywire.ui.components.formatDuration
import com.skycoin.skywire.ui.components.shortPk
import kotlinx.coroutines.delay

/**
 * SkyVPN: pick an exit, route the whole phone through it.
 *
 * The same list-and-connect shape as SkySOCKS, with the two things a
 * whole-phone tunnel adds — the killswitch, and stats worth watching while it
 * carries your traffic. What makes it whole-phone is not on this screen: it
 * is [com.skycoin.skywire.core.SkyVpnService], which owns the network
 * interface and hands its descriptor to the visor.
 */
@Composable
fun VpnScreen(
    onBack: () -> Unit,
    onOpenLogs: (String) -> Unit = {},
    viewModel: VpnViewModel = viewModel(),
) {
    val state by viewModel.uiState.collectAsState()
    val context = LocalContext.current
    var transportSheetOpen by remember { mutableStateOf(false) }
    var appPickerOpen by remember { mutableStateOf(false) }

    // Android will not create a TUN until the user has agreed to it, in the
    // system's own dialog. prepare() returns the intent that asks; a null
    // means consent is already given and we can go straight to connecting.
    var pendingServer by remember { mutableStateOf<SavedServer?>(null) }
    val consentDenied = stringResource(R.string.vpn_error_consent_denied)
    val consent = rememberLauncherForActivityResult(
        ActivityResultContracts.StartActivityForResult(),
    ) { result ->
        val server = pendingServer
        pendingServer = null
        if (result.resultCode == Activity.RESULT_OK && server != null) {
            viewModel.connect(server)
        } else {
            viewModel.fail(consentDenied)
        }
    }
    val connect: (SavedServer) -> Unit = { server ->
        val ask = VpnService.prepare(context)
        if (ask == null) {
            viewModel.connect(server)
        } else {
            pendingServer = server
            consent.launch(ask)
        }
    }

    Scaffold(
        topBar = {
            SkyTopBar(
                title = stringResource(R.string.app_skyvpn),
                onBack = onBack,
                help = HelpTopic(R.string.help_vpn_title, R.string.help_vpn_body),
            )
        },
    ) { padding ->
        LazyColumn(
            modifier = Modifier.padding(padding),
            contentPadding = PaddingValues(horizontal = 20.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            item { StatusCard(state, viewModel, connect, onOpenLogs) }
            if (state.tunnel.established || state.running) {
                item { StatsCard(state) }
            }
            item {
                NetworkAddressCard(
                    overview = state.overview,
                    exitCountry = state.selectedCountry,
                    connected = state.carrying,
                )
            }
            item {
                KillswitchCard(
                    on = state.killswitch,
                    // Changeable with the core down too — it is stored on the
                    // phone and applied when the visor next starts.
                    enabled = !state.busy,
                    onChange = viewModel::setKillswitch,
                )
            }
            item {
                SkyDnsCard(on = state.skyDns, enabled = !state.busy, onChange = viewModel::setSkyDns)
            }
            item {
                AppRoutingCard(
                    routing = state.appRouting,
                    // A phone preference, like the killswitch: changeable with
                    // the core down, applied the next time the tunnel is built.
                    enabled = !state.busy,
                    onMode = { mode ->
                        viewModel.setAppMode(mode)
                        // Choosing "only these" or "all but these" with
                        // nothing chosen yet goes straight to choosing.
                        val chosen = if (mode == VpnAppMode.ONLY) state.appRouting.only else state.appRouting.except
                        if (mode != VpnAppMode.ALL && chosen.isEmpty()) {
                            viewModel.loadInstalledApps()
                            appPickerOpen = true
                        }
                    },
                    onChooseApps = {
                        viewModel.loadInstalledApps()
                        appPickerOpen = true
                    },
                )
            }
            item {
                HotspotCard(
                    on = state.hotspot,
                    hotspot = state.hotspotState,
                    serviceUp = state.tunnel.serviceUp,
                    carrying = state.carrying,
                    onChange = viewModel::setHotspot,
                )
            }
            item {
                TransportPreferenceCard(
                    primary = state.transportPrimary,
                    enabled = !state.busy,
                    onClick = { transportSheetOpen = true },
                )
            }
            item {
                MinHopsCard(
                    hops = state.minHops,
                    // 2 and 3 need transports to route through, which on this
                    // phone come from Connect to public visors.
                    multiHopAvailable = state.publicAutoconnect,
                    // Needs the core: unlike the killswitch and the transport
                    // order, this is not a phone preference applied later —
                    // it is a live PUT to the visor's router settings.
                    enabled = state.coreReady && !state.busy,
                    onSelect = viewModel::setMinHops,
                )
            }

            if (state.coreReady) {
                // Starred exits first, where they can be found again without
                // scrolling or searching — see FavoriteServers.
                val favorites = state.favoriteRows
                if (favorites.isNotEmpty()) {
                    item { FavoritesHeader(favorites.size) }
                    items(favorites, key = { "fav:" + it.entry.pk }) { row ->
                        ServerRow(
                            server = row.entry,
                            selected = row.entry.pk == state.selectedPk,
                            enabled = !state.busy,
                            onClick = { connect(SavedServer.of(row.entry)) },
                            favorite = true,
                            onToggleFavorite = { viewModel.toggleFavorite(SavedServer.of(row.entry)) },
                            unlisted = !row.listed,
                        )
                    }
                }
                item { ServersHeader(state, viewModel) }
                items(state.filteredServers, key = { it.address }) { server ->
                    ServerRow(
                        server = server,
                        selected = server.pk == state.selectedPk,
                        enabled = !state.busy,
                        onClick = { connect(SavedServer.of(server)) },
                        favorite = state.isFavorite(server.pk),
                        onToggleFavorite = { viewModel.toggleFavorite(SavedServer.of(server)) },
                    )
                }
                item { ServersFooter(state, viewModel) }
            }
        }
    }

    if (appPickerOpen && state.appRouting.mode != VpnAppMode.ALL) {
        val mode = state.appRouting.mode
        AppPickerSheet(
            mode = mode,
            apps = state.installedApps,
            initial = state.appRouting.selected,
            onDismiss = { appPickerOpen = false },
            onDone = { apps ->
                viewModel.setApps(mode, apps)
                appPickerOpen = false
            },
        )
    }

    if (transportSheetOpen) {
        TransportPreferenceSheet(
            current = state.transportPrimary,
            onDismiss = { transportSheetOpen = false },
            onSelect = { type ->
                viewModel.setTransportPrimary(type)
                transportSheetOpen = false
            },
        )
    }
}

// --- status ---

@Composable
private fun StatusCard(
    state: VpnUiState,
    viewModel: VpnViewModel,
    onConnect: (SavedServer) -> Unit,
    onOpenLogs: (String) -> Unit,
) {
    val clipboard = LocalClipboardManager.current
    val context = LocalContext.current
    val copied = stringResource(R.string.copied_to_clipboard)

    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically) {
            val (label, color) = statusLabel(state)
            Box(
                Modifier
                    .size(10.dp)
                    .clip(CircleShape)
                    .background(color),
            )
            Spacer(Modifier.width(8.dp))
            Text(label, style = MaterialTheme.typography.titleMedium)
            if (state.busy) {
                Spacer(Modifier.width(10.dp))
                CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
            }
        }

        // The visor's own wording for what the app is doing ("Connecting",
        // "Connection failed, reconnecting") — more useful than the numeric
        // status whenever it disagrees with the label above. Translated by
        // appStatusText, which passes through anything it does not know.
        state.app?.detailedStatus
            ?.takeIf { it.isNotEmpty() && !it.equals(AppStatus.RUNNING, ignoreCase = true) }
            ?.let { detail ->
                Spacer(Modifier.height(4.dp))
                Text(
                    appStatusText(detail),
                    style = MaterialTheme.typography.bodySmall,
                    color = if (state.errored) {
                        MaterialTheme.colorScheme.error
                    } else {
                        MaterialTheme.colorScheme.onSurfaceVariant
                    },
                )
            }

        state.selectedPk?.let { pk ->
            Spacer(Modifier.height(12.dp))
            // The star is here as well as on the list: the moment a server
            // turns out to be fast is while connected to it.
            Row(verticalAlignment = Alignment.CenterVertically) {
                InfoRow(
                    label = stringResource(R.string.vpn_server),
                    value = listOfNotNull(
                        state.selectedCountry?.let(::flagEmoji),
                        shortPk(pk),
                    ).joinToString(" "),
                    mono = true,
                    modifier = Modifier
                        .weight(1f)
                        .clickable {
                            clipboard.setText(AnnotatedString(pk))
                            Toast.makeText(context, copied, Toast.LENGTH_SHORT).show()
                        },
                )
                FavoriteStar(
                    favorite = state.isFavorite(pk),
                    onToggle = { state.selectedServer?.let(viewModel::toggleFavorite) },
                )
            }
        }

        if (state.blocked && state.killswitch) {
            Spacer(Modifier.height(8.dp))
            Text(
                stringResource(R.string.vpn_hint_blocked),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }

        state.connection?.error?.takeIf { it.isNotEmpty() }?.let {
            Spacer(Modifier.height(8.dp))
            Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
        }

        listOfNotNull(state.error, state.tunnel.error).forEach { error ->
            Spacer(Modifier.height(8.dp))
            Text(
                error,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.error,
            )
        }

        Spacer(Modifier.height(16.dp))
        ConnectControl(state, viewModel, onConnect, onOpenLogs)

        AttemptLog(state)
    }
}

/**
 * What the visor did during the last connection attempt, next to the control
 * that started it.
 *
 * Folded away by default and opened on a tap. The reason a connection failed
 * is already above this in one line; this is the sequence behind it — the
 * events `skywire cli proxy start --verbose` prints, which until now were
 * reachable only from a desktop CLI attached to the same visor. That gap is
 * why "it doesn't connect" reports arrived with nothing to act on.
 *
 * Copy rather than a share sheet: the destination is a chat message to
 * whoever is helping, and every one of those apps takes a paste.
 */
@Composable
private fun AttemptLog(state: VpnUiState) {
    if (state.attemptLog.isEmpty() && !state.attemptLive) return

    var open by rememberSaveable { mutableStateOf(false) }
    val clipboard = LocalClipboardManager.current
    val context = LocalContext.current
    val copied = stringResource(R.string.copied_to_clipboard)

    Spacer(Modifier.height(12.dp))
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .clickable { open = !open }
            .padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            if (open) Icons.Outlined.KeyboardArrowDown else Icons.AutoMirrored.Outlined.KeyboardArrowRight,
            contentDescription = null,
            modifier = Modifier.size(18.dp),
            tint = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.width(6.dp))
        Text(
            if (state.attemptLive) {
                stringResource(R.string.vpn_attempt_log_live)
            } else {
                stringResource(R.string.vpn_attempt_log, state.attemptLog.size)
            },
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }

    if (!open) return

    if (state.attemptLog.isEmpty()) {
        Text(
            stringResource(R.string.vpn_attempt_log_empty),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        return
    }

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(max = 220.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(MaterialTheme.colorScheme.surfaceContainerHighest)
            .padding(10.dp),
    ) {
        // Horizontal scroll as well: these lines are long and wrapping a
        // route-setup entry into five rows makes a sequence unreadable.
        Column(
            Modifier
                .verticalScroll(rememberScrollState())
                .horizontalScroll(rememberScrollState()),
        ) {
            state.attemptLog.forEach { line ->
                Text(
                    line,
                    style = MaterialTheme.typography.bodySmall,
                    fontFamily = FontFamily.Monospace,
                    maxLines = 1,
                )
            }
        }
    }
    Spacer(Modifier.height(6.dp))
    TextButton(onClick = {
        clipboard.setText(AnnotatedString(state.attemptLog.joinToString("\n")))
        Toast.makeText(context, copied, Toast.LENGTH_SHORT).show()
    }) {
        Text(stringResource(R.string.vpn_attempt_log_copy))
    }
}

@Composable
private fun ConnectControl(
    state: VpnUiState,
    viewModel: VpnViewModel,
    onConnect: (SavedServer) -> Unit,
    onOpenLogs: (String) -> Unit,
) {
    if (!state.coreReady) {
        // A running core that never answers left testers on "waiting" with nothing to send us.
        val now by produceState(System.currentTimeMillis(), state.apiWaitSinceMs) {
            while (state.apiWaitSinceMs > 0) {
                value = System.currentTimeMillis()
                delay(API_WAIT_TICK_MS)
            }
        }
        val stuck = state.apiWaitSinceMs > 0 && now - state.apiWaitSinceMs > API_WAIT_STUCK_MS
        Text(
            stringResource(
                when {
                    state.coreState is CoreState.Stopped -> R.string.vpn_core_offline
                    stuck -> R.string.vpn_core_not_answering
                    else -> R.string.vpn_core_starting
                },
            ),
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        if (stuck) {
            FilledTonalButton(onClick = { onOpenLogs(LogSources.PROCESS) }) {
                Text(stringResource(R.string.view_logs))
            }
        }
        return
    }

    val active = state.running || state.starting || state.tunnel.established
    val pk = state.selectedPk
    Button(
        onClick = {
            if (active) {
                viewModel.disconnect()
            } else if (pk != null) {
                onConnect(state.lastServer?.takeIf { it.pk == pk } ?: SavedServer(pk))
            }
        },
        enabled = !state.busy && (active || pk != null),
        modifier = Modifier.fillMaxWidth(),
        colors = if (active) {
            ButtonDefaults.buttonColors(
                containerColor = MaterialTheme.colorScheme.secondaryContainer,
                contentColor = MaterialTheme.colorScheme.onSecondaryContainer,
            )
        } else {
            ButtonDefaults.buttonColors()
        },
    ) {
        Text(
            stringResource(
                when {
                    active -> R.string.disconnect
                    pk != null -> R.string.vpn_reconnect
                    else -> R.string.connect
                },
            ),
        )
    }
    if (!active && pk == null) {
        Spacer(Modifier.height(8.dp))
        Text(
            stringResource(R.string.vpn_pick_server),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

// --- stats ---

@Composable
private fun StatsCard(state: VpnUiState) {
    val connection = state.connection

    SectionCard {
        Text(
            stringResource(R.string.vpn_stats_title),
            style = MaterialTheme.typography.labelMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(6.dp))

        // Round-trip to the exit, as the route group measures it. Zero until
        // the first measurement lands, and showing "0 ms" would be a claim.
        connection?.latencyMs?.takeIf { it > 0 }?.let { latency ->
            InfoRow(label = stringResource(R.string.vpn_stats_ping), value = "$latency ms")
        }
        InfoRow(
            label = stringResource(R.string.vpn_stats_transferred),
            value = "↑ ${formatBytes(connection?.bandwidthSent ?: 0)}" +
                "  ↓ ${formatBytes(connection?.bandwidthReceived ?: 0)}",
        )
        connection?.takeIf { it.uploadSpeed > 0 || it.downloadSpeed > 0 }?.let {
            InfoRow(
                label = stringResource(R.string.vpn_stats_speed),
                value = "↑ ${formatBytes(it.uploadSpeed)}/s  ↓ ${formatBytes(it.downloadSpeed)}/s",
            )
        }
        connection?.connectionSeconds?.takeIf { it > 0 }?.let { seconds ->
            InfoRow(
                label = stringResource(R.string.vpn_stats_session),
                value = formatDuration(seconds),
            )
        }
        InfoRow(
            label = stringResource(R.string.vpn_stats_total),
            value = formatBytes(state.lifetimeBytes),
        )
        state.tunnel.address.takeIf { it.isNotEmpty() }?.let { address ->
            InfoRow(
                label = stringResource(R.string.vpn_stats_interface),
                value = address,
                mono = true,
            )
        }

        Spacer(Modifier.height(8.dp))
        Text(
            stringResource(R.string.vpn_hint_excluded),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

// --- killswitch ---

@Composable
private fun KillswitchCard(on: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    val context = LocalContext.current
    val noSettings = stringResource(R.string.vpn_error_settings)

    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Text(
                stringResource(R.string.vpn_killswitch_title),
                style = MaterialTheme.typography.titleMedium,
                modifier = Modifier.weight(1f),
            )
            Switch(checked = on, onCheckedChange = onChange, enabled = enabled)
        }
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(R.string.vpn_killswitch_hint),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(8.dp))
        Text(
            stringResource(R.string.vpn_killswitch_always_on_hint),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        FilledTonalButton(
            onClick = {
                // Not every build ships the VPN settings screen; a phone
                // without it says so instead of crashing.
                val opened = runCatching {
                    context.startActivity(
                        Intent(Settings.ACTION_VPN_SETTINGS)
                            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                    )
                }.isSuccess
                if (!opened) Toast.makeText(context, noSettings, Toast.LENGTH_SHORT).show()
            },
        ) {
            Text(stringResource(R.string.vpn_killswitch_always_on))
        }
    }
}

@Composable
private fun SkyDnsCard(on: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Text(
                stringResource(R.string.app_skydns),
                style = MaterialTheme.typography.titleMedium,
                modifier = Modifier.weight(1f),
            )
            Switch(checked = on, onCheckedChange = onChange, enabled = enabled)
        }
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(R.string.vpn_skydns_hint),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

// --- exit list ---

@Composable
private fun ServersHeader(state: VpnUiState, viewModel: VpnViewModel) {
    Column {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
            modifier = Modifier.fillMaxWidth(),
        ) {
            Text(
                stringResource(R.string.vpn_servers, state.servers.size),
                style = MaterialTheme.typography.titleMedium,
            )
            if (state.serversLoading) {
                CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp)
            } else {
                IconButton(onClick = viewModel::refreshServers) {
                    Icon(
                        Icons.Default.Refresh,
                        contentDescription = stringResource(R.string.socks_refresh),
                    )
                }
            }
        }
        OutlinedTextField(
            value = state.query,
            onValueChange = viewModel::setQuery,
            singleLine = true,
            placeholder = { Text(stringResource(R.string.vpn_search_hint)) },
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

@Composable
private fun ServersFooter(state: VpnUiState, viewModel: VpnViewModel) {
    val serversError = state.serversError
    when {
        serversError != null -> Column {
            Text(
                serversError,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.error,
            )
            FilledTonalButton(onClick = viewModel::refreshServers) {
                Text(stringResource(R.string.socks_retry))
            }
        }
        state.serversLoading && state.servers.isEmpty() -> Unit
        state.filteredServers.isEmpty() -> Text(
            stringResource(
                if (state.servers.isEmpty()) R.string.vpn_servers_none else R.string.vpn_servers_empty,
            ),
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            textAlign = TextAlign.Center,
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

@Composable
private fun statusLabel(state: VpnUiState): Pair<String, Color> = when {
    !state.coreReady -> stringResource(R.string.state_disconnected) to
        MaterialTheme.colorScheme.onSurfaceVariant
    // Named only when the setting is what is holding it — the same state with
    // the killswitch off is a tunnel about to come back, not a block.
    state.blocked && state.killswitch ->
        stringResource(R.string.vpn_state_blocked) to PENDING_AMBER
    state.carrying -> stringResource(R.string.state_connected) to CONNECTED_GREEN
    state.running || state.starting ->
        stringResource(R.string.vpn_state_connecting) to PENDING_AMBER
    state.errored -> stringResource(R.string.vpn_state_error) to MaterialTheme.colorScheme.error
    else -> stringResource(R.string.state_disconnected) to
        MaterialTheme.colorScheme.onSurfaceVariant
}

private const val API_WAIT_TICK_MS = 5_000L
private const val API_WAIT_STUCK_MS = 60_000L
