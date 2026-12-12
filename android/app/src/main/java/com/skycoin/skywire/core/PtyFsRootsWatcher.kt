package com.skycoin.skywire.core

import android.content.Context
import com.skycoin.skywire.api.VisorApi
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * Tells the Files app when a pty fs mount appears or goes, while the visor
 * runs. The visor counts root changes; this polls the count, since saved
 * mounts come up on their own a moment after the visor does. When the job
 * ends with the visor, the roots are announced gone.
 */
class PtyFsRootsWatcher(private val context: Context) {

    fun watch(scope: CoroutineScope): Job = scope.launch(Dispatchers.IO) {
        val api = VisorApi.get(context)
        var seen: Long? = null
        try {
            while (true) {
                val generation = runCatching { api.ptyFsRoots().generation }.getOrNull()
                if (generation != null && generation != seen) {
                    seen = generation
                    PtyFsDocumentsProvider.rootsChanged(context)
                }
                delay(POLL_MS)
            }
        } finally {
            PtyFsDocumentsProvider.rootsChanged(context)
        }
    }

    private companion object {
        const val POLL_MS = 5_000L
    }
}
