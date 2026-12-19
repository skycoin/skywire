package com.skycoin.skywire.ui.ptyfs

import android.content.Intent
import android.provider.DocumentsContract
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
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
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.lifecycle.viewmodel.compose.viewModel
import com.skycoin.skywire.R
import com.skycoin.skywire.api.PtyFsMountState
import com.skycoin.skywire.core.CoreState
import com.skycoin.skywire.core.PtyFsDocumentsProvider
import com.skycoin.skywire.ui.components.CONNECTED_GREEN
import com.skycoin.skywire.ui.components.HelpTopic
import com.skycoin.skywire.ui.components.InfoRow
import com.skycoin.skywire.ui.components.SectionCard
import com.skycoin.skywire.ui.components.SkyTopBar
import com.skycoin.skywire.ui.components.showMessages
import kotlinx.coroutines.flow.map

/**
 * Remote folders: another visor's filesystem in the Files app, over pty fs.
 *
 * Add one with the peer's key and a folder on it; the visor saves it and
 * keeps it mounted, and Files lists it as a storage location. The peer
 * decides who may: it has to whitelist this phone's key first, which is why
 * the key and the command sit at the top.
 */
@Composable
fun PtyFsScreen(
    onBack: () -> Unit,
    viewModel: PtyFsViewModel = viewModel(),
) {
    val state by viewModel.uiState.collectAsState()
    val snackbar = remember { SnackbarHostState() }
    var removing by remember { mutableStateOf<PtyFsMountState?>(null) }

    LaunchedEffect(viewModel) {
        snackbar.showMessages(viewModel.uiState.map { it.message }, viewModel::messageShown)
    }

    Scaffold(
        snackbarHost = { SnackbarHost(snackbar) },
        topBar = {
            SkyTopBar(
                title = stringResource(R.string.app_remote_folders),
                onBack = onBack,
                help = HelpTopic(R.string.help_ptyfs_title, R.string.help_ptyfs_body),
            )
        },
    ) { padding ->
        LazyColumn(
            modifier = Modifier.padding(padding),
            contentPadding = PaddingValues(horizontal = 20.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            if (!state.coreReady) {
                item { CoreNote(state.coreState) }
                return@LazyColumn
            }
            if (!state.documents) {
                item { Note(stringResource(R.string.ptyfs_unsupported)) }
                return@LazyColumn
            }
            item { ThisPhoneCard(state) }
            item { AddCard(busy = state.busy, onAdd = viewModel::add) }
            state.error?.let { error -> item { Note(error, error = true) } }
            item {
                Text(stringResource(R.string.ptyfs_saved_title), style = MaterialTheme.typography.titleMedium)
            }
            if (state.mounts.isEmpty()) item { Note(stringResource(R.string.ptyfs_none)) }
            items(state.mounts, key = { it.dir }) { mount ->
                MountCard(mount, state.reach[mount.rootId], onRemove = { removing = mount })
            }
        }
    }

    removing?.let { mount ->
        AlertDialog(
            onDismissRequest = { removing = null },
            title = { Text(stringResource(R.string.ptyfs_remove_title, PtyFsViewModel.nameOf(mount))) },
            text = { Text(stringResource(R.string.ptyfs_remove_body)) },
            confirmButton = {
                TextButton(onClick = {
                    viewModel.remove(mount)
                    removing = null
                }) { Text(stringResource(R.string.ptyfs_remove)) }
            },
            dismissButton = { TextButton(onClick = { removing = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }
}

@Composable
private fun CoreNote(core: CoreState) {
    Note(
        stringResource(
            if (core is CoreState.Stopped || core is CoreState.Failed) R.string.ptyfs_core_offline
            else R.string.ptyfs_core_starting,
        ),
    )
}

@Composable
private fun Note(text: String, error: Boolean = false) {
    SectionCard {
        Text(
            text,
            style = MaterialTheme.typography.bodyMedium,
            color = if (error) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

/** The key the other visor must allow, and the command that allows it. */
@Composable
private fun ThisPhoneCard(state: PtyFsUiState) {
    val clipboard = LocalClipboardManager.current
    val context = LocalContext.current
    val copied = stringResource(R.string.copied_to_clipboard)
    SectionCard {
        Text(stringResource(R.string.ptyfs_this_phone), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(8.dp))
        CopyBox(state.localPk) {
            clipboard.setText(AnnotatedString(state.localPk))
            Toast.makeText(context, copied, Toast.LENGTH_SHORT).show()
        }
        Spacer(Modifier.height(12.dp))
        Text(
            stringResource(R.string.ptyfs_whitelist_body),
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(8.dp))
        CopyBox(state.whitelistCommand) {
            clipboard.setText(AnnotatedString(state.whitelistCommand))
            Toast.makeText(context, copied, Toast.LENGTH_SHORT).show()
        }
        Spacer(Modifier.height(6.dp))
        Text(
            stringResource(R.string.fleet_add_tap_to_copy),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

@Composable
private fun CopyBox(text: String, onClick: () -> Unit) {
    Text(
        text,
        style = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(MaterialTheme.colorScheme.surface)
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 10.dp),
    )
}

@Composable
private fun AddCard(
    busy: Boolean,
    onAdd: (pk: String, remoteRoot: String, name: String, readOnly: Boolean, transport: String) -> Unit,
) {
    var pk by rememberSaveable { mutableStateOf("") }
    var remoteRoot by rememberSaveable { mutableStateOf("/") }
    var name by rememberSaveable { mutableStateOf("") }
    var readOnly by rememberSaveable { mutableStateOf(false) }
    var transport by rememberSaveable { mutableStateOf(PtyFsViewModel.TRANSPORTS.first()) }

    val pkValid = PK_PATTERN.matches(pk.trim())
    val nameValid = name.isNotBlank() && '/' !in name && name.trim() != "." && name.trim() != ".."

    SectionCard {
        Text(stringResource(R.string.ptyfs_add_title), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(8.dp))
        OutlinedTextField(
            value = pk,
            onValueChange = { pk = it },
            label = { Text(stringResource(R.string.ptyfs_field_pk)) },
            isError = pk.isNotEmpty() && !pkValid,
            supportingText = if (pk.isNotEmpty() && !pkValid) {
                { Text(stringResource(R.string.ptyfs_bad_pk)) }
            } else null,
            textStyle = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
            modifier = Modifier.fillMaxWidth(),
        )
        OutlinedTextField(
            value = remoteRoot,
            onValueChange = { remoteRoot = it },
            label = { Text(stringResource(R.string.ptyfs_field_remote_root)) },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
        )
        OutlinedTextField(
            value = name,
            onValueChange = { name = it },
            label = { Text(stringResource(R.string.ptyfs_field_name)) },
            isError = name.isNotEmpty() && !nameValid,
            supportingText = if (name.isNotEmpty() && !nameValid) {
                { Text(stringResource(R.string.ptyfs_bad_name)) }
            } else null,
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
        )
        Spacer(Modifier.height(8.dp))
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            Text(stringResource(R.string.ptyfs_read_only), modifier = Modifier.weight(1f))
            Switch(checked = readOnly, onCheckedChange = { readOnly = it })
        }
        Spacer(Modifier.height(4.dp))
        Text(stringResource(R.string.ptyfs_transport), style = MaterialTheme.typography.bodyMedium)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            for (t in PtyFsViewModel.TRANSPORTS) {
                FilterChip(
                    selected = transport == t,
                    onClick = { transport = t },
                    label = { Text(if (t == "auto") stringResource(R.string.ptyfs_transport_auto) else t) },
                )
            }
        }
        Spacer(Modifier.height(8.dp))
        Button(
            onClick = {
                onAdd(pk, remoteRoot, name, readOnly, transport)
                pk = ""
                name = ""
                remoteRoot = "/"
                readOnly = false
            },
            enabled = !busy && pkValid && nameValid,
            modifier = Modifier.fillMaxWidth(),
        ) { Text(stringResource(R.string.ptyfs_add_action)) }
    }
}

@Composable
private fun MountCard(mount: PtyFsMountState, reach: PtyFsReach?, onRemove: () -> Unit) {
    val context = LocalContext.current
    SectionCard {
        Text(PtyFsViewModel.nameOf(mount), style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(4.dp))
        Text(
            mount.pk,
            style = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(8.dp))
        InfoRow(stringResource(R.string.ptyfs_field_remote_root), mount.remoteRoot.ifEmpty { "/" }, mono = true)
        InfoRow(
            stringResource(R.string.ptyfs_mode),
            stringResource(if (mount.readOnly) R.string.ptyfs_mode_ro else R.string.ptyfs_mode_rw),
        )
        InfoRow(stringResource(R.string.ptyfs_transport), mount.transport.ifEmpty { stringResource(R.string.ptyfs_transport_auto) })
        val (label, color) = when {
            !mount.served -> stringResource(R.string.ptyfs_state_waiting) to MaterialTheme.colorScheme.onSurfaceVariant
            reach is PtyFsReach.Reachable -> stringResource(R.string.ptyfs_state_reachable) to CONNECTED_GREEN
            reach is PtyFsReach.Unreachable ->
                stringResource(R.string.ptyfs_state_unreachable, reach.error) to MaterialTheme.colorScheme.error
            else -> stringResource(R.string.ptyfs_state_checking) to MaterialTheme.colorScheme.onSurfaceVariant
        }
        InfoRow(stringResource(R.string.ptyfs_state), label, valueColor = color)
        Spacer(Modifier.height(8.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(
                enabled = mount.served,
                onClick = {
                    val uri = DocumentsContract.buildRootUri(PtyFsDocumentsProvider.authority(context), mount.rootId)
                    val open = Intent(Intent.ACTION_VIEW)
                        .setDataAndType(uri, DocumentsContract.Root.MIME_TYPE_ITEM)
                        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                    runCatching { context.startActivity(open) }.onFailure {
                        Toast.makeText(context, R.string.ptyfs_no_files_app, Toast.LENGTH_SHORT).show()
                    }
                },
            ) { Text(stringResource(R.string.ptyfs_open_files)) }
            TextButton(onClick = onRemove) {
                Text(stringResource(R.string.ptyfs_remove), color = MaterialTheme.colorScheme.error)
            }
        }
    }
}

/** A compressed secp256k1 public key, as the visor prints it. */
private val PK_PATTERN = Regex("^0[23][0-9a-fA-F]{64}$")
