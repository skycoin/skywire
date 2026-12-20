package com.skycoin.skywire.ui.ptyfs

import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.ContentPaste
import androidx.compose.material.icons.rounded.QrCodeScanner
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.viewmodel.compose.viewModel
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import com.skycoin.skywire.R
import com.skycoin.skywire.api.PtyWhitelistEntry
import com.skycoin.skywire.core.CoreState
import com.skycoin.skywire.core.StorageAccess
import com.skycoin.skywire.ui.components.HelpTopic
import com.skycoin.skywire.ui.components.SectionCard
import com.skycoin.skywire.ui.components.SkyTopBar
import com.skycoin.skywire.ui.components.showMessages
import kotlinx.coroutines.flow.map

/**
 * Pty access: which visors may open a shell on this phone or browse its
 * files. The same list as ui2's terminal tab and
 * `skywire cli pty whitelist ls|add|rm`.
 */
@Composable
fun PtyWhitelistScreen(
    onBack: () -> Unit,
    viewModel: PtyWhitelistViewModel = viewModel(),
) {
    val state by viewModel.uiState.collectAsState()
    val snackbar = remember { SnackbarHostState() }
    var removing by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(viewModel) {
        snackbar.showMessages(viewModel.uiState.map { it.message }, viewModel::messageShown)
    }

    Scaffold(
        snackbarHost = { SnackbarHost(snackbar) },
        topBar = {
            SkyTopBar(
                title = stringResource(R.string.app_pty_access),
                onBack = onBack,
                help = HelpTopic(R.string.help_ptywl_title, R.string.help_ptywl_body),
            )
        },
    ) { padding ->
        LazyColumn(
            modifier = Modifier.padding(padding),
            contentPadding = PaddingValues(horizontal = 20.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            item { FileAccessCard() }
            if (!state.coreReady) {
                item {
                    WhitelistNote(
                        stringResource(
                            if (state.coreState is CoreState.Stopped || state.coreState is CoreState.Failed) {
                                R.string.ptyfs_core_offline
                            } else {
                                R.string.ptyfs_core_starting
                            },
                        ),
                    )
                }
                return@LazyColumn
            }
            item { WhitelistAddCard(busy = state.busy, onAdd = viewModel::add) }
            state.error?.let { error -> item { WhitelistNote(error, error = true) } }
            item { Text(stringResource(R.string.ptywl_list_title), style = MaterialTheme.typography.titleMedium) }
            if (state.loaded && state.entries.none { !it.implicit }) {
                item { WhitelistNote(stringResource(R.string.ptywl_none)) }
            }
            items(state.entries, key = { it.pk }) { entry ->
                WhitelistEntryCard(entry, onRemove = { removing = entry.pk })
            }
        }
    }

    removing?.let { pk ->
        AlertDialog(
            onDismissRequest = { removing = null },
            title = { Text(stringResource(R.string.ptywl_remove_title)) },
            text = {
                Text(
                    stringResource(R.string.ptywl_remove_body, pk),
                    style = MaterialTheme.typography.bodyMedium,
                )
            },
            confirmButton = {
                TextButton(onClick = {
                    viewModel.remove(pk)
                    removing = null
                }) { Text(stringResource(R.string.ptyfs_remove)) }
            },
            dismissButton = { TextButton(onClick = { removing = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }
}


@Composable
private fun FileAccessCard() {
    val context = LocalContext.current
    var granted by remember { mutableStateOf(StorageAccess.granted(context)) }
    LifecycleResumeEffect(Unit) {
        granted = StorageAccess.granted(context)
        onPauseOrDispose {}
    }
    val noSettings = stringResource(R.string.ptywl_files_no_settings)
    val request = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        granted = StorageAccess.granted(context)
    }

    SectionCard {
        Text(stringResource(R.string.ptywl_files_title), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(if (granted) R.string.ptywl_files_granted else R.string.ptywl_files_denied),
            style = MaterialTheme.typography.bodyMedium,
            color = if (granted) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error,
        )
        if (!granted) {
            Spacer(Modifier.height(8.dp))
            Button(
                onClick = {
                    if (StorageAccess.legacyPermission) {
                        request.launch(StorageAccess.legacyPermissions)
                    } else if (!StorageAccess.openAllFilesSettings(context)) {
                        Toast.makeText(context, noSettings, Toast.LENGTH_LONG).show()
                    }
                },
                modifier = Modifier.fillMaxWidth(),
            ) { Text(stringResource(R.string.ptywl_files_action)) }
        }
    }
}

@Composable
private fun WhitelistNote(text: String, error: Boolean = false) {
    SectionCard {
        Text(
            text,
            style = MaterialTheme.typography.bodyMedium,
            color = if (error) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

@Composable
private fun WhitelistAddCard(busy: Boolean, onAdd: (String) -> Unit) {
    val context = LocalContext.current
    val clipboard = LocalClipboardManager.current
    var raw by rememberSaveable { mutableStateOf("") }
    val cleaned = PtyWhitelistKeys.clean(raw)
    val valid = PtyWhitelistKeys.valid(raw)
    val scanned = stringResource(R.string.chat_code_scanned)
    val scan = rememberLauncherForActivityResult(ScanContract()) { result ->
        result.contents?.let {
            raw = PtyWhitelistKeys.clean(it)
            Toast.makeText(context, scanned, Toast.LENGTH_SHORT).show()
        }
    }

    SectionCard {
        Text(stringResource(R.string.ptywl_add_title), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            stringResource(R.string.ptywl_add_body),
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(8.dp))
        OutlinedTextField(
            value = raw,
            onValueChange = { raw = it },
            label = { Text(stringResource(R.string.ptyfs_field_pk)) },
            isError = cleaned.isNotEmpty() && !valid,
            supportingText = if (cleaned.isNotEmpty() && !valid) {
                { Text(stringResource(R.string.ptyfs_bad_pk)) }
            } else {
                null
            },
            textStyle = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
            modifier = Modifier.fillMaxWidth(),
        )
        Spacer(Modifier.height(8.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(onClick = {
                clipboard.getText()?.text?.let { raw = PtyWhitelistKeys.clean(it) }
            }) {
                Icon(Icons.Rounded.ContentPaste, null, Modifier.size(18.dp))
                Spacer(Modifier.width(6.dp))
                Text(stringResource(R.string.ptywl_paste))
            }
            OutlinedButton(onClick = {
                scan.launch(
                    ScanOptions().setDesiredBarcodeFormats(ScanOptions.QR_CODE).setBeepEnabled(false).setOrientationLocked(true),
                )
            }) {
                Icon(Icons.Rounded.QrCodeScanner, null, Modifier.size(18.dp))
                Spacer(Modifier.width(6.dp))
                Text(stringResource(R.string.chat_scan_qr))
            }
        }
        Spacer(Modifier.height(8.dp))
        Button(
            onClick = {
                onAdd(raw)
                raw = ""
            },
            enabled = !busy && valid,
            modifier = Modifier.fillMaxWidth(),
        ) { Text(stringResource(R.string.ptywl_add_action)) }
    }
}

@Composable
private fun WhitelistEntryCard(entry: PtyWhitelistEntry, onRemove: () -> Unit) {
    SectionCard {
        Text(
            entry.pk,
            style = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
        )
        Spacer(Modifier.height(4.dp))
        val sources = entry.sources.map { sourceLabel(it) }.distinct().joinToString(", ")
        Text(
            sources,
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        if (entry.implicit) {
            Spacer(Modifier.height(4.dp))
            Text(
                stringResource(R.string.ptywl_implicit),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        } else {
            TextButton(onClick = onRemove) {
                Text(stringResource(R.string.ptyfs_remove), color = MaterialTheme.colorScheme.error)
            }
        }
    }
}

@Composable
private fun sourceLabel(source: String): String = when (source) {
    "visor" -> stringResource(R.string.ptywl_source_visor)
    "hypervisor" -> stringResource(R.string.ptywl_source_hypervisor)
    "transitive" -> stringResource(R.string.ptywl_source_transitive)
    else -> stringResource(R.string.ptywl_source_whitelist)
}
