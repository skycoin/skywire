package com.skycoin.skywire.ui.settings

import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.dp
import androidx.lifecycle.viewmodel.compose.viewModel
import com.skycoin.skywire.BuildConfig
import com.skycoin.skywire.R
import com.skycoin.skywire.core.AppPreferences
import com.skycoin.skywire.core.AppUpdates
import com.skycoin.skywire.core.AppLanguage
import com.skycoin.skywire.core.CoreState
import com.skycoin.skywire.core.DnsServer
import com.skycoin.skywire.core.PhoneContacts
import com.skycoin.skywire.core.RewardXpub
import com.skycoin.skywire.core.ThemeMode
import com.skycoin.skywire.ui.components.Biometrics
import com.skycoin.skywire.ui.components.InfoRow
import com.skycoin.skywire.ui.components.SecureWindow
import com.skycoin.skywire.ui.components.SectionCard
import com.skycoin.skywire.ui.components.HelpTopic
import com.skycoin.skywire.ui.components.SkyTopBar
import com.skycoin.skywire.ui.components.findFragmentActivity
import com.skycoin.skywire.ui.components.shortPk
import com.skycoin.skywire.ui.components.showMessages
import com.skycoin.skywire.wallet.WalletPrices
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

/**
 * Settings: who this visor is, how to get its config off the phone, what
 * guards the app, and where the logs are collected.
 *
 * The identity operations are the reason this screen is careful. Both of them
 * end the identity this phone has — replacing the key is not "editing a
 * setting", it is becoming a different visor — so both are asked twice, with
 * the consequence spelled out rather than implied by the word *destructive*.
 * The key handling itself is never done here: the core binary validates the
 * key and derives its public half, and the confirmation quotes what it said.
 *
 * One rule for the buttons, so a card's actions never look like two different
 * kinds of thing: everything a card offers is a [FilledTonalButton], whatever
 * its emphasis, and [TextButton] is left to the dialogs, where the platform
 * expects it. A text button inside a card reads as a hyperlink in a paragraph,
 * which is not what "Open security settings" or "Not now" are.
 */
@Composable
fun SettingsScreen(
    onBack: () -> Unit,
    onOpenDiagnostics: () -> Unit,
    viewModel: SettingsViewModel = viewModel(),
) {
    val state by viewModel.uiState.collectAsState()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val snackbar = remember { SnackbarHostState() }
    var dialog by remember { mutableStateOf<SettingsDialog?>(null) }

    // What the phone can actually check against. Re-read on every composition
    // of this screen, because the answer changes outside the app: enrolling a
    // fingerprint or setting a PIN happens in system settings.
    LaunchedEffect(Unit) {
        viewModel.setBiometricsAvailable(Biometrics.canAuthenticate(context))
    }

    // Asked on the way in, not on a button nobody presses. Throttled inside
    // the view model, and silent about a failure — see checkForUpdate.
    LaunchedEffect(Unit) { viewModel.checkForUpdate(manual = false) }

    // The update banner's Update lands here, and the card is far below the
    // fold. It is second from the end, above About. The wait is for the first
    // layout, before which the list has no items to count.
    val listState = rememberLazyListState()
    LaunchedEffect(state.revealUpdate) {
        if (!state.revealUpdate) return@LaunchedEffect
        val count = snapshotFlow { listState.layoutInfo.totalItemsCount }.first { it >= 2 }
        listState.animateScrollToItem(count - 2)
        viewModel.updateRevealed()
    }

    LaunchedEffect(viewModel) {
        snackbar.showMessages(viewModel.uiState.map { it.message }, viewModel::messageShown)
    }

    val exportPicker = rememberLauncherForActivityResult(
        ActivityResultContracts.CreateDocument("application/json"),
    ) { uri -> uri?.let(viewModel::exportConfig) }
    val backupPicker = rememberLauncherForActivityResult(
        ActivityResultContracts.CreateDocument("application/zip"),
    ) { uri -> uri?.let(viewModel::backup) }
    val restorePicker = rememberLauncherForActivityResult(
        ActivityResultContracts.OpenDocument(),
    ) { uri ->
        if (uri != null) {
            scope.launch {
                val pk = viewModel.backupPublicKey(uri) ?: return@launch
                dialog = if (state.hasIdentity) SettingsDialog.RestoreWarning(uri, pk) else SettingsDialog.RestoreFinal(uri, pk)
            }
        }
    }

    /** Ask, then run — or run anyway on a phone with nothing to ask with. */
    val confirmBiometrically: (Int, () -> Unit) -> Unit = { titleRes, onConfirmed ->
        val activity = context.findFragmentActivity()
        if (activity == null || !Biometrics.canAuthenticate(context)) {
            // A device with no screen lock and no enrolled biometric has no
            // check to offer. Refusing the action would be a lockout with no
            // security gained — the warning that precedes it is the gate.
            onConfirmed()
        } else {
            Biometrics.prompt(
                activity,
                title = context.getString(titleRes),
                subtitle = context.getString(R.string.settings_biometric_subtitle),
            ) { success, error ->
                if (success) onConfirmed() else error?.let(viewModel::report)
            }
        }
    }

    Scaffold(
        snackbarHost = { SnackbarHost(snackbar) },
        topBar = {
            SkyTopBar(
                title = stringResource(R.string.tab_settings),
                onBack = onBack,
                help = HelpTopic(R.string.help_settings_title, R.string.help_settings_body),
            )
        },
    ) { padding ->
        LazyColumn(
            state = listState,
            modifier = Modifier.padding(padding),
            contentPadding = PaddingValues(horizontal = 20.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            item {
                IdentityCard(
                    state = state,
                    onReplace = { dialog = SettingsDialog.EnterSecretKey },
                    onReset = { dialog = SettingsDialog.NewIdentityWarning },
                )
            }
            item {
                ConfigCard(
                    state = state,
                    onExport = { dialog = SettingsDialog.ExportWarning },
                    onBackup = { dialog = SettingsDialog.BackupWarning },
                    onRestore = { restorePicker.launch(arrayOf("application/zip", "application/octet-stream")) },
                    onToggleEncryption = { wanted ->
                        // Turning it ON is not destructive and needs no
                        // ceremony. Turning it OFF puts the secret key back on
                        // the disk in the clear, which is a security decision
                        // being reversed — so it is confirmed the same way the
                        // app lock's own reversal is.
                        if (wanted) {
                            viewModel.setConfigEncrypted(true)
                        } else {
                            confirmBiometrically(R.string.settings_encrypt_disable_prompt) {
                                viewModel.setConfigEncrypted(false)
                            }
                        }
                    },
                )
            }
            item {
                PublicAutoconnectCard(
                    state = state,
                    onToggle = viewModel::setPublicAutoconnect,
                )
            }
            item { MobileDataCard(state, viewModel::setUseMobileData) }
            item { DnsCard(state, viewModel::setDnsServer) }
            item { RewardCard(state, viewModel::setRewardAddress) }
            item {
                RemoteManagementCard(
                    state = state,
                    onGrant = { dialog = SettingsDialog.EnterRemotePk },
                    onRevoke = viewModel::revokeRemoteManagement,
                )
            }
            item {
                AppLockCard(
                    state = state,
                    onToggle = { wanted ->
                        confirmBiometrically(
                            if (wanted) R.string.settings_lock_enable_prompt
                            else R.string.settings_lock_disable_prompt,
                        ) { viewModel.setAppLock(wanted) }
                    },
                    onOpenSecuritySettings = {
                        runCatching {
                            context.startActivity(Intent(Settings.ACTION_SECURITY_SETTINGS))
                        }.onFailure { viewModel.report(context.getString(R.string.settings_no_security_screen)) }
                    },
                )
            }
            // A card of its own: two in one item are stacked with no spacing
            // between them. Below API 34 there is no item at all, not an empty one.
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                item {
                    CallScreenCard(
                        state = state,
                        onGrant = viewModel::requestFullScreenCalls,
                        onDismiss = viewModel::dismissFullScreenCallsPrompt,
                    )
                }
            }
            item {
                BatteryCard(
                    state = state,
                    onGrant = viewModel::requestBatteryExemption,
                    onDismiss = viewModel::dismissBatteryPrompt,
                )
            }
            item { WalletPricesCard() }
            item { PhoneContactsCard() }
            item { ThemeCard(state, viewModel::setThemeMode) }
            item {
                LanguageCard(state) { language ->
                    // Below API 33 nothing applies the choice on its own — the
                    // Activity has to be built again on it. See AppLocale.
                    if (viewModel.setLanguage(language)) {
                        context.findFragmentActivity()?.recreate()
                    }
                }
            }
            item { DiagnosticsRow(onOpenDiagnostics) }
            item {
                UpdateCard(
                    state = state,
                    onCheck = { viewModel.checkForUpdate(manual = true) },
                    onDownload = viewModel::downloadUpdate,
                    onCancel = viewModel::cancelDownload,
                    onInstall = viewModel::installUpdate,
                    onOpenPage = viewModel::openReleasePage,
                    onRetry = {
                        viewModel.dismissUpdateFailure()
                        viewModel.checkForUpdate(manual = true)
                    },
                )
            }
            item { AboutCard(state, onOpenSource = viewModel::openSourceCode) }
        }
    }

    // --- the dialogs, in the order each flow walks them ---

    when (val open = dialog) {
        null -> Unit

        SettingsDialog.EnterSecretKey -> SecretKeyDialog(
            busy = state.busy,
            onDismiss = { dialog = null },
            onSubmit = { entered ->
                scope.launch {
                    val pk = viewModel.publicKeyOf(entered)
                    when {
                        pk == null -> Unit // the failure is already on its way to the snackbar
                        viewModel.isCurrentKey(pk) -> {
                            viewModel.report(context.getString(R.string.settings_sk_unchanged))
                            dialog = null
                        }
                        // Nothing to lose yet: with no config on disk this is
                        // not replacing an identity, it is choosing the first
                        // one. The final confirmation still stands.
                        !state.hasIdentity -> dialog = SettingsDialog.ReplaceFinal(entered, pk)
                        else -> dialog = SettingsDialog.ReplaceWarning(entered, pk)
                    }
                }
            },
        )

        SettingsDialog.EnterRemotePk -> RemotePkDialog(
            onDismiss = { dialog = null },
            onSubmit = { entered ->
                viewModel.grantRemoteManagement(entered)
                dialog = null
            },
        )

        is SettingsDialog.ReplaceWarning -> DestructiveDialog(
            title = stringResource(R.string.settings_replace_title),
            body = stringResource(R.string.settings_identity_loss, shortPk(state.publicKey)),
            extra = stringResource(R.string.settings_replace_new_pk, shortPk(open.publicKey)),
            confirm = stringResource(R.string.settings_continue),
            onDismiss = { dialog = null },
            onConfirm = { dialog = SettingsDialog.ReplaceFinal(open.secretKey, open.publicKey) },
        )

        is SettingsDialog.ReplaceFinal -> DestructiveDialog(
            title = stringResource(R.string.settings_replace_final_title),
            body = stringResource(R.string.settings_replace_final_body, shortPk(open.publicKey)),
            confirm = stringResource(R.string.settings_replace_action),
            onDismiss = { dialog = null },
            onConfirm = {
                viewModel.replaceSecretKey(open.secretKey)
                dialog = null
            },
        )

        SettingsDialog.NewIdentityWarning -> DestructiveDialog(
            title = stringResource(R.string.settings_new_title),
            body = stringResource(R.string.settings_identity_loss, shortPk(state.publicKey)),
            extra = stringResource(R.string.settings_new_extra),
            confirm = stringResource(R.string.settings_continue),
            onDismiss = { dialog = null },
            onConfirm = { dialog = SettingsDialog.NewIdentityFinal },
        )

        SettingsDialog.NewIdentityFinal -> DestructiveDialog(
            title = stringResource(R.string.settings_new_final_title),
            body = stringResource(R.string.settings_new_final_body),
            confirm = stringResource(R.string.settings_new_action),
            onDismiss = { dialog = null },
            onConfirm = {
                viewModel.newIdentity()
                dialog = null
            },
        )

        SettingsDialog.BackupWarning -> DestructiveDialog(
            title = stringResource(R.string.settings_backup_title),
            body = stringResource(R.string.settings_backup_warning),
            confirm = stringResource(R.string.settings_continue),
            onDismiss = { dialog = null },
            onConfirm = {
                dialog = null
                confirmBiometrically(R.string.settings_backup_prompt) {
                    backupPicker.launch(BACKUP_FILE_NAME)
                }
            },
        )

        is SettingsDialog.RestoreWarning -> DestructiveDialog(
            title = stringResource(R.string.settings_restore),
            body = stringResource(R.string.settings_identity_loss, shortPk(state.publicKey)),
            extra = stringResource(R.string.settings_restore_extra, shortPk(open.publicKey)),
            confirm = stringResource(R.string.settings_continue),
            onDismiss = { dialog = null },
            onConfirm = { dialog = SettingsDialog.RestoreFinal(open.uri, open.publicKey) },
        )

        is SettingsDialog.RestoreFinal -> DestructiveDialog(
            title = stringResource(R.string.settings_restore),
            body = stringResource(R.string.settings_restore_extra, shortPk(open.publicKey)),
            confirm = stringResource(R.string.settings_restore),
            onDismiss = { dialog = null },
            onConfirm = {
                viewModel.restoreBackup(open.uri)
                dialog = null
            },
        )

        SettingsDialog.ExportWarning -> DestructiveDialog(
            title = stringResource(R.string.settings_export_title),
            body = stringResource(R.string.settings_export_warning),
            confirm = stringResource(R.string.settings_continue),
            onDismiss = { dialog = null },
            onConfirm = {
                dialog = null
                confirmBiometrically(R.string.settings_export_prompt) {
                    exportPicker.launch(EXPORT_FILE_NAME)
                }
            },
        )
    }
}

/** Which dialog is open, and what it is carrying. */
private sealed interface SettingsDialog {
    data object EnterSecretKey : SettingsDialog
    data object EnterRemotePk : SettingsDialog
    data class ReplaceWarning(val secretKey: String, val publicKey: String) : SettingsDialog
    data class ReplaceFinal(val secretKey: String, val publicKey: String) : SettingsDialog
    data object NewIdentityWarning : SettingsDialog
    data object NewIdentityFinal : SettingsDialog
    data object ExportWarning : SettingsDialog
    data object BackupWarning : SettingsDialog
    data class RestoreWarning(val uri: Uri, val publicKey: String) : SettingsDialog
    data class RestoreFinal(val uri: Uri, val publicKey: String) : SettingsDialog
}

// --- cards ---

@Composable
private fun IdentityCard(
    state: SettingsUiState,
    onReplace: () -> Unit,
    onReset: () -> Unit,
) {
    val clipboard = LocalClipboardManager.current
    val context = LocalContext.current
    val copied = stringResource(R.string.copied_to_clipboard)

    SectionCard {
        Text(stringResource(R.string.settings_identity), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(R.string.settings_identity_hint),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(12.dp))

        if (state.hasIdentity) {
            InfoRow(
                label = stringResource(R.string.visor_public_key),
                value = shortPk(state.publicKey),
                mono = true,
                modifier = Modifier.clickable {
                    clipboard.setText(AnnotatedString(state.publicKey))
                    Toast.makeText(context, copied, Toast.LENGTH_SHORT).show()
                },
            )
        } else {
            Text(
                stringResource(R.string.settings_identity_none),
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }

        Spacer(Modifier.height(12.dp))
        if (state.busy) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                CircularProgressIndicator(Modifier.size(14.dp), strokeWidth = 2.dp)
                Spacer(Modifier.width(10.dp))
                val working = when (state.busyWork) {
                    SettingsBusyWork.Backup -> R.string.settings_backup_working
                    else -> R.string.settings_identity_working
                }
                Text(
                    stringResource(working),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        } else {
            val replaceLabel = stringResource(R.string.settings_replace_sk)
            val resetLabel = stringResource(R.string.settings_new_config)
            // Equal halves gave the longer label half a row to sit in, which is
            // less than it needs — it wrapped to two lines and left its
            // neighbour a short button beside a tall one. Weighting by the
            // measured label widths instead gives each one the share of the row
            // its text actually asks for: both stay on one line, and the two
            // together still fill the width with only the gutter between them.
            val measurer = rememberTextMeasurer()
            val labelStyle = MaterialTheme.typography.labelLarge
            val replaceWidth = remember(replaceLabel, labelStyle) {
                measurer.measure(replaceLabel, labelStyle).size.width.toFloat()
            }
            val resetWidth = remember(resetLabel, labelStyle) {
                measurer.measure(resetLabel, labelStyle).size.width.toFloat()
            }
            Row(
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                modifier = Modifier.fillMaxWidth(),
            ) {
                // Trimmed from the 24dp default: the padding is what decides
                // whether a proportional share is wide enough for its label.
                val padding = PaddingValues(horizontal = 12.dp, vertical = 8.dp)
                FilledTonalButton(
                    onClick = onReplace,
                    contentPadding = padding,
                    modifier = Modifier.weight(replaceWidth),
                ) {
                    Text(replaceLabel, maxLines = 1)
                }
                FilledTonalButton(
                    onClick = onReset,
                    enabled = state.hasIdentity,
                    contentPadding = padding,
                    modifier = Modifier.weight(resetWidth),
                ) {
                    Text(resetLabel, maxLines = 1)
                }
            }
        }
    }
}

@Composable
private fun ConfigCard(
    state: SettingsUiState,
    onExport: () -> Unit,
    onBackup: () -> Unit,
    onRestore: () -> Unit,
    onToggleEncryption: (Boolean) -> Unit,
) {
    SectionCard {
        Text(stringResource(R.string.settings_config), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(R.string.settings_config_hint),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(12.dp))
        FilledTonalButton(onClick = onExport, enabled = state.hasIdentity && !state.busy) {
            Text(stringResource(R.string.settings_export))
        }
        // The key alone brings back the identity, not the channels and groups it runs.
        Spacer(Modifier.height(8.dp))
        FilledTonalButton(onClick = onBackup, enabled = state.hasIdentity && !state.busy) {
            Text(stringResource(R.string.settings_backup))
        }
        Spacer(Modifier.height(8.dp))
        FilledTonalButton(onClick = onRestore, enabled = !state.busy) {
            Text(stringResource(R.string.settings_restore))
        }

        // Encryption at rest sits in this card rather than its own, because it
        // is a property of the file the card is already about.
        Spacer(Modifier.height(16.dp))
        HorizontalDivider()
        Spacer(Modifier.height(16.dp))
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Column(Modifier.weight(1f)) {
                Text(
                    stringResource(R.string.settings_encrypt),
                    style = MaterialTheme.typography.titleSmall,
                )
                Spacer(Modifier.height(4.dp))
                Text(
                    stringResource(R.string.settings_encrypt_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Spacer(Modifier.width(12.dp))
            Switch(
                checked = state.configEncrypted,
                onCheckedChange = onToggleEncryption,
                enabled = !state.busy,
            )
        }
        if (state.configEncrypted) {
            Spacer(Modifier.height(10.dp))
            Text(
                stringResource(R.string.settings_encrypt_warning),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

/**
 * Automatic transports to public visors.
 *
 * Off on this build — see [com.skycoin.skywire.core.PublicAutoconnect] for
 * why a phone opts out by default. Worth surfacing rather than leaving buried
 * in the config: it is the switch that decides whether this visor holds any
 * transports of its own, and a visor holding none cannot dial a route through
 * intermediates at all, which is what a route length above one hop asks for.
 */
@Composable
private fun PublicAutoconnectCard(
    state: SettingsUiState,
    onToggle: (Boolean) -> Unit,
) {
    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Column(Modifier.weight(1f)) {
                Text(
                    stringResource(R.string.settings_autoconnect),
                    style = MaterialTheme.typography.titleMedium,
                )
                Spacer(Modifier.height(4.dp))
                Text(
                    stringResource(R.string.settings_autoconnect_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Spacer(Modifier.width(12.dp))
            Switch(checked = state.publicAutoconnect, onCheckedChange = onToggle)
        }
        Spacer(Modifier.height(10.dp))
        Text(
            stringResource(R.string.settings_autoconnect_restart),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

/** Mobile data on or off, see [com.skycoin.skywire.core.MobileData]. */
@Composable
private fun MobileDataCard(state: SettingsUiState, onToggle: (Boolean) -> Unit) {
    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Column(Modifier.weight(1f)) {
                Text(
                    stringResource(R.string.settings_mobile_data),
                    style = MaterialTheme.typography.titleMedium,
                )
                Spacer(Modifier.height(4.dp))
                Text(
                    stringResource(R.string.settings_mobile_data_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Spacer(Modifier.width(12.dp))
            Switch(checked = state.useMobileData, onCheckedChange = onToggle)
        }
        Spacer(Modifier.height(10.dp))
        Text(
            stringResource(R.string.settings_mobile_data_restart),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

/** The resolver SkyVPN and SkyDNS ask for ordinary names — see [DnsServer]. */
@Composable
private fun DnsCard(state: SettingsUiState, onSave: (String) -> Unit) {
    var address by remember(state.dnsServer) { mutableStateOf(state.dnsServer) }
    val typed = address.trim()
    val valid = typed.isEmpty() || DnsServer.isValid(typed)
    SectionCard {
        Text(stringResource(R.string.settings_dns), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(R.string.settings_dns_hint),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(12.dp))
        OutlinedTextField(
            value = address,
            onValueChange = { address = it },
            placeholder = { Text(stringResource(R.string.settings_dns_placeholder)) },
            singleLine = true,
            isError = !valid,
            supportingText = if (valid) null else {
                { Text(stringResource(R.string.settings_dns_invalid)) }
            },
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri),
            modifier = Modifier.fillMaxWidth(),
        )
        Spacer(Modifier.height(12.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            FilledTonalButton(
                onClick = { onSave(typed) },
                enabled = valid && DnsServer.sanitize(typed) != state.dnsServer,
            ) {
                Text(stringResource(R.string.settings_dns_save))
            }
            if (state.dnsServer.isNotEmpty()) {
                TextButton(onClick = { onSave("") }) {
                    Text(stringResource(R.string.settings_dns_default))
                }
            }
        }
    }
}

/** The reward address, an account xpub, kept by the visor — see [RewardXpub]. */
@Composable
private fun RewardCard(state: SettingsUiState, onSave: (String) -> Unit) {
    var xpub by remember(state.rewardAddress) { mutableStateOf(state.rewardAddress) }
    val typed = xpub.trim()
    val valid = typed.isEmpty() || RewardXpub.looksValid(typed)
    val running = state.coreState is CoreState.Running
    SectionCard {
        Text(stringResource(R.string.settings_reward), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(if (running) R.string.settings_reward_hint else R.string.settings_reward_needs_core),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        if (state.rewardAddress.isNotEmpty() && !RewardXpub.looksValid(state.rewardAddress)) {
            Spacer(Modifier.height(4.dp))
            Text(
                stringResource(R.string.settings_reward_legacy),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.error,
            )
        }
        Spacer(Modifier.height(12.dp))
        OutlinedTextField(
            value = xpub,
            onValueChange = { xpub = it },
            placeholder = { Text(stringResource(R.string.settings_reward_placeholder)) },
            singleLine = true,
            enabled = running,
            isError = !valid,
            supportingText = if (valid) null else {
                { Text(stringResource(R.string.settings_reward_invalid)) }
            },
            modifier = Modifier.fillMaxWidth(),
        )
        Spacer(Modifier.height(12.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            FilledTonalButton(
                onClick = { onSave(typed) },
                enabled = running && valid && typed.isNotEmpty() && typed != state.rewardAddress,
            ) {
                Text(stringResource(R.string.settings_reward_save))
            }
            if (running && state.rewardAddress.isNotEmpty()) {
                TextButton(onClick = { onSave("") }) {
                    Text(stringResource(R.string.settings_reward_clear))
                }
            }
        }
    }
}

/**
 * The remote-management grant — see [com.skycoin.skywire.core.RemoteManagement].
 *
 * Rendered as a grant rather than a toggle: what is being switched on is not
 * a feature of this phone but another machine's full control of it, so the
 * card always shows *which* key holds that control, and revoking it is one
 * tap with no key to retype.
 */
@Composable
private fun RemoteManagementCard(
    state: SettingsUiState,
    onGrant: () -> Unit,
    onRevoke: () -> Unit,
) {
    SectionCard {
        Text(
            stringResource(R.string.settings_remote),
            style = MaterialTheme.typography.titleMedium,
        )
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(R.string.settings_remote_hint),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(12.dp))
        // Both of these are buttons, not text links. Handing another machine
        // control of this one — and taking it back — is the same weight of
        // action as exporting the config or allowing background work, and it
        // is styled like them rather than like a hyperlink in a paragraph.
        if (state.remoteManagementPk.isEmpty()) {
            FilledTonalButton(onClick = onGrant) {
                Text(stringResource(R.string.settings_remote_grant))
            }
        } else {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.fillMaxWidth(),
            ) {
                Text(
                    shortPk(state.remoteManagementPk),
                    style = MaterialTheme.typography.bodyMedium.copy(
                        fontFamily = FontFamily.Monospace,
                    ),
                    modifier = Modifier.weight(1f),
                )
                Spacer(Modifier.width(12.dp))
                FilledTonalButton(onClick = onRevoke) {
                    Text(stringResource(R.string.settings_remote_revoke))
                }
            }
        }
        Spacer(Modifier.height(6.dp))
        Text(
            stringResource(R.string.settings_remote_restart),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

/** Paste-a-key dialog for [RemoteManagementCard]. A public key, so no [SecureWindow]. */
@Composable
private fun RemotePkDialog(
    onDismiss: () -> Unit,
    onSubmit: (String) -> Unit,
) {
    var text by remember { mutableStateOf("") }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.settings_remote_dialog_title)) },
        text = {
            Column {
                Text(
                    stringResource(R.string.settings_remote_dialog_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Spacer(Modifier.height(12.dp))
                OutlinedTextField(
                    value = text,
                    onValueChange = { text = it.trim() },
                    singleLine = false,
                    maxLines = 3,
                    label = { Text(stringResource(R.string.settings_remote_label)) },
                    textStyle = MaterialTheme.typography.bodyMedium.copy(
                        fontFamily = FontFamily.Monospace,
                    ),
                    keyboardOptions = KeyboardOptions(
                        imeAction = ImeAction.Done,
                    ),
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        },
        confirmButton = {
            TextButton(
                onClick = { onSubmit(text) },
                enabled = text.isNotEmpty(),
            ) {
                Text(stringResource(R.string.settings_remote_grant_confirm))
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) }
        },
    )
}

@Composable
private fun AppLockCard(
    state: SettingsUiState,
    onToggle: (Boolean) -> Unit,
    onOpenSecuritySettings: () -> Unit,
) {
    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Column(Modifier.weight(1f)) {
                Text(
                    stringResource(R.string.settings_app_lock),
                    style = MaterialTheme.typography.titleMedium,
                )
                Spacer(Modifier.height(4.dp))
                Text(
                    stringResource(R.string.settings_app_lock_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Spacer(Modifier.width(12.dp))
            Switch(
                checked = state.appLockEnabled,
                onCheckedChange = onToggle,
                enabled = state.biometricsAvailable,
            )
        }
        if (!state.biometricsAvailable) {
            Spacer(Modifier.height(10.dp))
            Text(
                stringResource(R.string.settings_app_lock_unavailable),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            Spacer(Modifier.height(12.dp))
            FilledTonalButton(onClick = onOpenSecuritySettings) {
                Text(stringResource(R.string.settings_open_security))
            }
        }
    }
}

/**
 * USD prices in the wallet, as skycoin-web shows them, off until asked for:
 * fetching them tells the price service this device's address and which
 * coins it looks at.
 */
@Composable
private fun WalletPricesCard() {
    val context = LocalContext.current
    val prefs = remember(context) { AppPreferences(context) }
    val on by prefs.boolean(WalletPrices.PREF_KEY).collectAsState(initial = false)
    val scope = rememberCoroutineScope()
    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Column(Modifier.weight(1f)) {
                Text(stringResource(R.string.settings_wallet_prices), style = MaterialTheme.typography.titleMedium)
                Spacer(Modifier.height(4.dp))
                Text(
                    stringResource(R.string.settings_wallet_prices_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Spacer(Modifier.width(12.dp))
            Switch(checked = on, onCheckedChange = { wanted -> scope.launch { prefs.putBoolean(WalletPrices.PREF_KEY, wanted) } })
        }
    }
}

/**
 * The visor's contact book in the phone's own contacts, off until asked for:
 * any app that may read contacts can read the copy. See [PhoneContacts].
 */
@Composable
private fun PhoneContactsCard() {
    val context = LocalContext.current
    val prefs = remember(context) { AppPreferences(context) }
    val wanted by prefs.boolean(PhoneContacts.PREF_KEY).collectAsState(initial = false)
    var granted by remember { mutableStateOf(PhoneContacts.granted(context)) }
    var denied by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        granted = PhoneContacts.granted(context)
        denied = !granted
        if (granted) scope.launch { PhoneContacts.enable(context) }
    }
    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Column(Modifier.weight(1f)) {
                Text(stringResource(R.string.settings_phone_contacts), style = MaterialTheme.typography.titleMedium)
                Spacer(Modifier.height(4.dp))
                Text(
                    stringResource(R.string.settings_phone_contacts_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Spacer(Modifier.width(12.dp))
            Switch(
                checked = wanted && granted,
                onCheckedChange = { on ->
                    granted = PhoneContacts.granted(context)
                    when {
                        !on -> scope.launch { PhoneContacts.disable(context) }
                        granted -> scope.launch { PhoneContacts.enable(context) }
                        else -> ask.launch(PhoneContacts.PERMISSIONS)
                    }
                },
            )
        }
        if (denied) {
            Spacer(Modifier.height(10.dp))
            Text(
                stringResource(R.string.settings_phone_contacts_denied),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.error,
            )
        }
    }
}

@Composable
private fun ThemeCard(state: SettingsUiState, onPick: (ThemeMode) -> Unit) {
    SectionCard {
        Text(stringResource(R.string.settings_theme), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(12.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            ThemeMode.entries.forEach { mode ->
                FilterChip(
                    selected = state.themeMode == mode,
                    onClick = { onPick(mode) },
                    label = { Text(stringResource(themeLabel(mode))) },
                )
            }
        }
    }
}

private fun themeLabel(mode: ThemeMode): Int = when (mode) {
    ThemeMode.SYSTEM -> R.string.settings_theme_system
    ThemeMode.LIGHT -> R.string.settings_theme_light
    ThemeMode.DARK -> R.string.settings_theme_dark
}

/**
 * The interface language, built from [AppLanguage.entries] so that shipping a
 * translation is a resource folder and an enum constant — this screen needs no
 * edit for the second one.
 *
 * Each language is labelled in its own script. The user most likely to come
 * looking is the one who cannot read the language currently on screen.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun LanguageCard(state: SettingsUiState, onPick: (AppLanguage) -> Unit) {
    SectionCard {
        Text(stringResource(R.string.settings_language), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(R.string.settings_language_hint),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(12.dp))
        // Wrapping: language names are as long as their own script makes them,
        // and the list grows with every translation added.
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AppLanguage.entries.forEach { language ->
                FilterChip(
                    selected = state.language == language,
                    onClick = { onPick(language) },
                    label = { Text(stringResource(languageLabel(language))) },
                )
            }
        }
    }
}

private fun languageLabel(language: AppLanguage): Int = when (language) {
    AppLanguage.SYSTEM -> R.string.settings_language_system
    AppLanguage.ENGLISH -> R.string.settings_language_en
    AppLanguage.CHINESE_SIMPLIFIED -> R.string.settings_language_zh_cn
    AppLanguage.SPANISH -> R.string.settings_language_es
    AppLanguage.FRENCH -> R.string.settings_language_fr
}

@Composable
private fun DiagnosticsRow(onOpen: () -> Unit) {
    SectionCard {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier
                .fillMaxWidth()
                .clickable(onClick = onOpen),
        ) {
            Column(Modifier.weight(1f)) {
                Text(
                    stringResource(R.string.settings_diagnostics),
                    style = MaterialTheme.typography.titleMedium,
                )
                Spacer(Modifier.height(4.dp))
                Text(
                    stringResource(R.string.settings_diagnostics_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Icon(
                Icons.AutoMirrored.Filled.KeyboardArrowRight,
                contentDescription = null,
                tint = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

/**
 * The update, and everything it can be in the middle of.
 *
 * Skywire is installed from an APK on GitHub Releases, not from a store, so
 * nothing on this phone will ever tell its owner that a newer build exists —
 * they hear it on Telegram or they keep running what they have. This card is
 * the part that was missing, and it is deliberately the whole path: find,
 * fetch, install. A card that only said "a new version is out" would leave
 * the user at the same manual download it was trying to save them from.
 *
 * Exclusive states, one card each, because they are not modifiers of one
 * another — see [UpdateStatus]. The version in hand is always shown, at the
 * top, in every one of them: it is the fact the user came here for, and the
 * answer to "did the update actually take" after the app restarts.
 */
@Composable
private fun UpdateCard(
    state: SettingsUiState,
    onCheck: () -> Unit,
    onDownload: () -> Unit,
    onCancel: () -> Unit,
    onInstall: () -> Unit,
    onOpenPage: () -> Unit,
    onRetry: () -> Unit,
) {
    val context = LocalContext.current
    SectionCard {
        Text(stringResource(R.string.settings_updates), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(8.dp))
        InfoRow(
            label = stringResource(R.string.settings_update_installed),
            value = state.appVersion.ifEmpty { "—" },
        )
        Spacer(Modifier.height(10.dp))

        // The F-Droid build: nothing to find, fetch or install — the F-Droid
        // client does all three, and checkForUpdate never leaves Idle.
        if (!BuildConfig.SELF_UPDATE) {
            UpdateHint(stringResource(R.string.settings_update_fdroid))
            return@SectionCard
        }

        when (val update = state.update) {
            is UpdateStatus.Idle -> {
                UpdateActions { FilledTonalButton(onClick = onCheck) { Text(stringResource(R.string.settings_update_check)) } }
            }

            is UpdateStatus.Checking -> {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
                    UpdateHint(stringResource(R.string.settings_update_checking))
                }
            }

            is UpdateStatus.UpToDate -> {
                UpdateHint(
                    stringResource(R.string.settings_update_uptodate, state.appVersion.ifEmpty { "—" }),
                )
                UpdateActions { FilledTonalButton(onClick = onCheck) { Text(stringResource(R.string.settings_update_check)) } }
            }

            is UpdateStatus.Available -> {
                UpdateHint(
                    stringResource(R.string.settings_update_available, update.release.version.toString()),
                )
                ReleaseNotes(update.release.notes)
                UpdateActions {
                    FilledTonalButton(onClick = onDownload) {
                        Text(stringResource(R.string.settings_update_size, megabytes(update.release.apkSize)))
                    }
                    FilledTonalButton(onClick = onOpenPage) {
                        Text(stringResource(R.string.settings_update_open_page))
                    }
                }
            }

            is UpdateStatus.Downloading -> {
                UpdateHint(
                    if (update.progress >= 0f) {
                        stringResource(
                            R.string.settings_update_downloading,
                            (update.progress * 100).toInt(),
                        )
                    } else {
                        stringResource(R.string.settings_update_downloading_unknown)
                    },
                )
                Spacer(Modifier.height(10.dp))
                // Indeterminate only when the server withheld a length —
                // a bar sitting at zero for a 56 MB file reads as stuck.
                if (update.progress >= 0f) {
                    LinearProgressIndicator(
                        progress = { update.progress },
                        modifier = Modifier.fillMaxWidth(),
                    )
                } else {
                    LinearProgressIndicator(Modifier.fillMaxWidth())
                }
                UpdateActions {
                    FilledTonalButton(onClick = onCancel) {
                        Text(stringResource(R.string.settings_update_cancel))
                    }
                }
            }

            is UpdateStatus.Ready -> {
                UpdateHint(
                    stringResource(R.string.settings_update_ready, update.release.version.toString()),
                )
                Spacer(Modifier.height(6.dp))
                // Which of the two notes applies is a fact about this phone,
                // and it changes while the user is looking at the card — they
                // leave to grant it and come back. Read here rather than held
                // in state for that reason.
                UpdateHint(
                    stringResource(
                        if (AppUpdates.canInstall(context)) R.string.settings_update_install_note
                        else R.string.settings_update_permission_note,
                    ),
                )
                UpdateActions {
                    FilledTonalButton(onClick = onInstall) {
                        Text(stringResource(R.string.settings_update_install))
                    }
                    FilledTonalButton(onClick = onOpenPage) {
                        Text(stringResource(R.string.settings_update_open_page))
                    }
                }
            }

            is UpdateStatus.Failed -> {
                Text(
                    update.reason,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.error,
                )
                UpdateActions {
                    FilledTonalButton(onClick = onRetry) {
                        Text(stringResource(R.string.settings_update_retry))
                    }
                    FilledTonalButton(onClick = onOpenPage) {
                        Text(stringResource(R.string.settings_update_open_page))
                    }
                }
            }
        }
    }
}

@Composable
private fun UpdateHint(text: String) {
    Text(
        text,
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
}

/** FlowRow, so two buttons wrap instead of clipping on a narrow phone. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun UpdateActions(content: @Composable () -> Unit) {
    Spacer(Modifier.height(12.dp))
    FlowRow(
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) { content() }
}

/**
 * The release body, trimmed to something a card can hold.
 *
 * GitHub release notes run to screenfuls of markdown, and this renders none of
 * it — the point is a line or two of "what changed" beside the version number,
 * with "Open on GitHub" for anyone who wants the rest. Bullets keep their
 * dashes; headings and links read as the plain text they are.
 */
@Composable
private fun ReleaseNotes(notes: String) {
    if (notes.isBlank()) return
    val shown = remember(notes) {
        notes.lineSequence()
            .map { line ->
                line.trim()
                    .trimStart('#').trim()
                    // Emphasis markers only — the text between them is the
                    // content and is kept. Left in, a release note reads
                    // "**Skywire Mobile v0.0.2** is now available".
                    .replace("**", "")
                    // A markdown bullet, as a bullet. Same line, one glyph
                    // that does not also mean emphasis.
                    .replaceFirst(Regex("""^[*-]\s+"""), "• ")
            }
            .filter { it.isNotEmpty() }
            .take(NOTES_LINES)
            .joinToString("\n")
            .take(NOTES_CHARS)
    }
    if (shown.isBlank()) return
    Spacer(Modifier.height(10.dp))
    Text(
        stringResource(R.string.settings_update_notes),
        style = MaterialTheme.typography.labelMedium,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    Spacer(Modifier.height(2.dp))
    Text(
        shown,
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
}

// Enough to say what the release is, never enough to push the buttons
// below the fold — "Open on GitHub" is what the rest of it is for.
private const val NOTES_LINES = 4
private const val NOTES_CHARS = 300

/** APK size as a number the card can put in "Download · %s MB". */
private fun megabytes(bytes: Long): String =
    if (bytes <= 0L) "?" else "%.1f".format(bytes / 1_048_576.0)

/**
 * Versions, and the license with the way to the source. The AGPL asks an
 * interactive program to show its license notice, and "source code" is the
 * promise the license makes — so it is a button here, not a line in a README.
 */
@Composable
private fun AboutCard(state: SettingsUiState, onOpenSource: () -> Unit) {
    SectionCard {
        Text(stringResource(R.string.settings_about), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(8.dp))
        InfoRow(
            label = stringResource(R.string.settings_app_version),
            value = state.appVersion.ifEmpty { "—" },
        )
        InfoRow(
            label = stringResource(R.string.settings_core_version),
            value = state.coreVersion.ifEmpty { "—" },
        )
        // The SPDX id, the same in every language.
        InfoRow(
            label = stringResource(R.string.settings_license),
            value = "AGPL-3.0",
        )
        Spacer(Modifier.height(12.dp))
        FilledTonalButton(onClick = onOpenSource) {
            Text(stringResource(R.string.settings_source_code))
        }
    }
}

// --- dialogs ---

/** Paste the key. Nothing is validated here — the core binary is asked. */
/**
 * Doze, and what to do about it. Shown in both states rather than only when
 * something is wrong: "the system may pause Skywire in the background" is
 * worth knowing even once it has been dealt with, and a card that vanishes on
 * success leaves a user who granted it wondering whether it took.
 *
 * The "Not now" button is what stops this being a nag — it silences the Home
 * prompt too. The card itself stays, because Settings is where you go looking.
 */
/**
 * Whether a ringing call may take over the screen.
 *
 * Android 14 made this a permission of its own, granted by default only to
 * apps whose core function is calling. Without it the platform quietly drops
 * the full-screen intent and an incoming call arrives as a banner to notice
 * rather than a phone that rings — see [FullScreenCalls] for what that looks
 * like from the platform's side.
 *
 * Shown only where it can be acted on: below API 34 there is nothing to grant
 * and nothing to say, so the card is simply absent.
 */
@Composable
private fun CallScreenCard(
    state: SettingsUiState,
    onGrant: () -> Unit,
    onDismiss: () -> Unit,
) {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) return
    SectionCard {
        Text(stringResource(R.string.settings_calls), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(
                if (state.fullScreenCalls) R.string.settings_calls_granted_hint
                else R.string.settings_calls_hint,
            ),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        if (!state.fullScreenCalls) {
            Spacer(Modifier.height(12.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                FilledTonalButton(onClick = onGrant) {
                    Text(stringResource(R.string.settings_calls_allow))
                }
                if (!state.fullScreenCallsDismissed) {
                    FilledTonalButton(onClick = onDismiss) {
                        Text(stringResource(R.string.settings_battery_not_now))
                    }
                }
            }
        }
    }
}

@Composable
private fun BatteryCard(
    state: SettingsUiState,
    onGrant: () -> Unit,
    onDismiss: () -> Unit,
) {
    SectionCard {
        Text(stringResource(R.string.settings_battery), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(
                if (state.batteryExempt) R.string.settings_battery_exempt_hint
                else R.string.settings_battery_hint,
            ),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        if (!state.batteryExempt) {
            Spacer(Modifier.height(12.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                FilledTonalButton(onClick = onGrant) {
                    Text(stringResource(R.string.settings_battery_allow))
                }
                if (!state.batteryPromptDismissed) {
                    FilledTonalButton(onClick = onDismiss) {
                        Text(stringResource(R.string.settings_battery_not_now))
                    }
                }
            }
        }
    }
}

@Composable
private fun SecretKeyDialog(
    busy: Boolean,
    onDismiss: () -> Unit,
    onSubmit: (String) -> Unit,
) {
    // The field below holds a visor secret key in the clear. That is the same
    // class of secret as the wallet's twelve words — it *is* the identity,
    // it cannot be reissued, and anyone who reads it owns this visor — so it
    // gets the same screenshot and recents-thumbnail block the seed screens
    // have always had. It did not, until this audit.
    SecureWindow()
    var text by remember { mutableStateOf("") }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.settings_replace_sk)) },
        text = {
            Column {
                Text(
                    stringResource(R.string.settings_sk_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Spacer(Modifier.height(12.dp))
                OutlinedTextField(
                    value = text,
                    onValueChange = { text = it.trim() },
                    singleLine = false,
                    maxLines = 3,
                    label = { Text(stringResource(R.string.settings_sk_label)) },
                    textStyle = MaterialTheme.typography.bodyMedium.copy(
                        fontFamily = FontFamily.Monospace,
                    ),
                    keyboardOptions = KeyboardOptions(
                        imeAction = ImeAction.Done,
                    ),
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        },
        confirmButton = {
            TextButton(
                onClick = { onSubmit(text) },
                enabled = text.isNotEmpty() && !busy,
            ) {
                Text(stringResource(R.string.settings_continue))
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) }
        },
    )
}

/**
 * One step of a two-step confirmation. Both steps look the same on purpose —
 * the second is not a formality to click through, it is the same question
 * asked once the user has read what the first one said.
 */
@Composable
private fun DestructiveDialog(
    title: String,
    body: String,
    confirm: String,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit,
    extra: String? = null,
) {
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = {
            Column {
                Text(body, style = MaterialTheme.typography.bodyMedium)
                extra?.let {
                    Spacer(Modifier.height(12.dp))
                    Text(
                        it,
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
        },
        confirmButton = {
            TextButton(onClick = onConfirm) {
                Text(confirm, color = MaterialTheme.colorScheme.error)
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) }
        },
    )
}

private const val EXPORT_FILE_NAME = "skywire-config.json"
private const val BACKUP_FILE_NAME = "skywire-backup.zip"
