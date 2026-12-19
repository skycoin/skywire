package com.skycoin.skywire.ui.ptyfs

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import com.skycoin.skywire.R
import com.skycoin.skywire.api.PtyWhitelistEntry
import com.skycoin.skywire.api.VisorApi
import com.skycoin.skywire.core.CoreServiceState
import com.skycoin.skywire.core.CoreState
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class PtyWhitelistUiState(
    val coreState: CoreState = CoreState.Stopped,
    val apiUp: Boolean = false,
    val loaded: Boolean = false,
    val entries: List<PtyWhitelistEntry> = emptyList(),
    val busy: Boolean = false,
    val error: String? = null,
    val message: String? = null,
) {
    val coreReady: Boolean get() = coreState is CoreState.Running && apiUp
}

/**
 * Drives the Pty access screen: the keys allowed to open a shell on this
 * phone's visor or browse its files, the list `skywire cli pty whitelist ls`
 * shows. Keys allowed by the hypervisor config or the visor's own key are
 * listed but cannot be removed here.
 */
class PtyWhitelistViewModel(app: Application) : AndroidViewModel(app) {

    private val api = VisorApi.get(app)

    private val mutable = MutableStateFlow(PtyWhitelistUiState())
    val uiState: StateFlow<PtyWhitelistUiState> = mutable.asStateFlow()

    init {
        viewModelScope.launch {
            CoreServiceState.state.collectLatest { core ->
                mutable.update { it.copy(coreState = core, apiUp = false, loaded = false, entries = emptyList()) }
                if (core !is CoreState.Running) return@collectLatest
                while (!api.ping()) delay(PING_INTERVAL_MS)
                mutable.update { it.copy(apiUp = true) }
                load()
            }
        }
    }

    fun add(raw: String) = edit("add", PtyWhitelistKeys.clean(raw), R.string.ptywl_added)

    fun remove(pk: String) = edit("rm", pk, R.string.ptywl_removed)

    fun refresh() {
        viewModelScope.launch { load() }
    }

    fun messageShown() {
        mutable.update { it.copy(message = null) }
    }

    private suspend fun load() {
        try {
            val wl = api.ptyWhitelist()
            mutable.update { it.copy(entries = sorted(wl.entries), loaded = true, error = null) }
        } catch (e: Exception) {
            mutable.update { it.copy(error = e.message, loaded = true) }
        }
    }

    private fun edit(op: String, pk: String, done: Int) {
        viewModelScope.launch {
            mutable.update { it.copy(busy = true, error = null) }
            try {
                val wl = api.ptyWhitelistEdit(op, listOf(pk))
                val text = getApplication<Application>().getString(done, pk)
                mutable.update { it.copy(entries = sorted(wl.entries), message = text) }
            } catch (e: Exception) {
                mutable.update { it.copy(error = e.message) }
            } finally {
                mutable.update { it.copy(busy = false) }
            }
        }
    }

    /** Removable keys first, in the order they were added; the fixed ones after. */
    private fun sorted(entries: List<PtyWhitelistEntry>) = entries.sortedBy { it.implicit }

    private companion object {
        const val PING_INTERVAL_MS = 700L
    }
}

/** Turns what a person pastes or scans into the key the visor takes. */
object PtyWhitelistKeys {
    private val PK = Regex("^0[23][0-9a-f]{64}$")

    // Spaces, line breaks and the zero-width characters chat apps add when
    // they wrap a long key (U+200B..U+200D, U+2060, U+FEFF).
    private val NOISE = Regex("[\\s\\u200B-\\u200D\\u2060\\uFEFF\"'`]")

    fun clean(raw: String): String = raw.replace(NOISE, "").lowercase()

    fun valid(raw: String): Boolean = PK.matches(clean(raw))
}
