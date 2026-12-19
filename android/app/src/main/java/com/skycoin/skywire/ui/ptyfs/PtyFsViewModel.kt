package com.skycoin.skywire.ui.ptyfs

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import com.skycoin.skywire.R
import com.skycoin.skywire.api.PtyFsMount
import com.skycoin.skywire.api.PtyFsMountState
import com.skycoin.skywire.api.VisorApi
import com.skycoin.skywire.core.CoreServiceState
import com.skycoin.skywire.core.CoreState
import com.skycoin.skywire.core.PtyFsDocumentsProvider
import com.skycoin.skywire.core.SkywirePaths
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File

/** Whether a saved folder's peer answered, by root ID. */
sealed interface PtyFsReach {
    data object Checking : PtyFsReach
    data object Reachable : PtyFsReach
    data class Unreachable(val error: String) : PtyFsReach
}

data class PtyFsUiState(
    val coreState: CoreState = CoreState.Stopped,
    val apiUp: Boolean = false,
    /** The visor serves its mounts as documents; false on an unexpected build. */
    val documents: Boolean = true,
    val localPk: String = "",
    val whitelistCommand: String = "",
    val mounts: List<PtyFsMountState> = emptyList(),
    val reach: Map<String, PtyFsReach> = emptyMap(),
    val busy: Boolean = false,
    val error: String? = null,
    val message: String? = null,
) {
    val coreReady: Boolean get() = coreState is CoreState.Running && apiUp
}

/**
 * Drives the Remote folders screen: the saved pty fs mounts of this phone's
 * visor, adding and removing them, and the key the other visor has to allow.
 *
 * A mount is saved in the visor config (`pty_fs_mounts`), the same list
 * `skywire cli pty fs mount --persist` writes, so the visor brings it back at
 * every start. The visor serves each one as a root of [PtyFsDocumentsProvider].
 */
class PtyFsViewModel(app: Application) : AndroidViewModel(app) {

    private val api = VisorApi.get(app)
    private val paths = SkywirePaths(app)

    private val mutable = MutableStateFlow(PtyFsUiState())
    val uiState: StateFlow<PtyFsUiState> = mutable.asStateFlow()

    init {
        viewModelScope.launch {
            CoreServiceState.state.collectLatest { core ->
                mutable.update { it.copy(coreState = core, apiUp = false, mounts = emptyList(), reach = emptyMap()) }
                if (core !is CoreState.Running) return@collectLatest
                while (!api.ping()) delay(PING_INTERVAL_MS)
                mutable.update { it.copy(apiUp = true) }
                runCatching { api.localPk() to api.ptyFsStatus() }.onSuccess { (pk, status) ->
                    mutable.update {
                        it.copy(localPk = pk, documents = status.documents, whitelistCommand = status.whitelistCommand)
                    }
                }
                while (true) {
                    load()
                    delay(POLL_INTERVAL_MS)
                }
            }
        }
    }

    /**
     * Saves a mount named [name]. The dir only names it in Files, so it is
     * made under the app's own data dir, where nothing else is.
     */
    fun add(pk: String, remoteRoot: String, name: String, readOnly: Boolean, transport: String) = action {
        val mount = PtyFsMount(
            pk = pk.trim(),
            dir = File(File(paths.dataDir, MOUNTS_DIR), name.trim()).absolutePath,
            remoteRoot = remoteRoot.trim().ifEmpty { "/" },
            readOnly = readOnly,
            transport = transport,
        )
        api.ptyFsMountAdd(mount)
        message(R.string.ptyfs_added, name.trim())
    }

    fun remove(mount: PtyFsMountState) = action {
        api.ptyFsMountRemove(mount.dir)
        message(R.string.ptyfs_removed, nameOf(mount))
    }

    fun messageShown() {
        mutable.update { it.copy(message = null) }
    }

    private fun message(res: Int, arg: String) {
        mutable.update { it.copy(message = getApplication<Application>().getString(res, arg)) }
    }

    private suspend fun load() {
        try {
            val mounts = api.ptyFsMounts()
            mutable.update { it.copy(mounts = mounts, error = null) }
            for (m in mounts.filter { it.served }) checkReach(m.rootId)
        } catch (e: Exception) {
            mutable.update { it.copy(error = e.message) }
        }
    }

    /**
     * Lists the root's top directory, which is what Files does first. The
     * root's own entry answers without the peer, so only a listing says the
     * peer serves it. A listing still on its way keeps the state Checking.
     */
    private suspend fun checkReach(rootId: String) {
        if (mutable.value.reach[rootId] == null) {
            mutable.update { it.copy(reach = it.reach + (rootId to PtyFsReach.Checking)) }
        }
        val reach = withContext(Dispatchers.IO) {
            runCatching { api.ptyFsChildren("$rootId/") }
                .fold({ if (it == null) PtyFsReach.Checking else PtyFsReach.Reachable }, { PtyFsReach.Unreachable(it.message.orEmpty()) })
        }
        mutable.update { it.copy(reach = it.reach + (rootId to reach)) }
    }

    private fun action(block: suspend () -> Unit) {
        viewModelScope.launch {
            mutable.update { it.copy(busy = true, error = null) }
            try {
                block()
                PtyFsDocumentsProvider.rootsChanged(getApplication())
                load()
            } catch (e: Exception) {
                mutable.update { it.copy(error = e.message) }
            } finally {
                mutable.update { it.copy(busy = false) }
            }
        }
    }

    companion object {
        private const val PING_INTERVAL_MS = 700L
        private const val POLL_INTERVAL_MS = 10_000L
        private const val MOUNTS_DIR = "mounts"

        /** What Files calls the mount: the last element of its dir. */
        fun nameOf(mount: PtyFsMountState): String = mount.dir.substringAfterLast('/')

        val TRANSPORTS = listOf("auto", "dmsg", "skynet")
    }
}
