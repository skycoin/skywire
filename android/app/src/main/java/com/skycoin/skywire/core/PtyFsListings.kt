package com.skycoin.skywire.core

import com.skycoin.skywire.api.PtyFsDocument
import java.util.concurrent.CountDownLatch
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

/**
 * One folder listing that runs on its own thread, so the Files app's
 * provider call can give up waiting without the listing being lost.
 */
internal class PtyFsListing(private val now: () -> Long) {
    private val done = CountDownLatch(1)

    @Volatile private var result: Result<List<PtyFsDocument>>? = null

    @Volatile private var late = false

    @Volatile var finishedAt = 0L
        private set

    /** The result, or null when it did not come within [ms]. */
    fun await(ms: Long): Result<List<PtyFsDocument>>? {
        if (!done.await(ms, TimeUnit.MILLISECONDS)) {
            late = true
            // The listing may have finished between the wait and the mark.
            return if (done.count == 0L) result else null
        }
        return result
    }

    /** Stores [r] and reports whether a caller gave up waiting, so Files must be told to ask again. */
    fun finish(r: Result<List<PtyFsDocument>>): Boolean {
        result = r
        finishedAt = now()
        done.countDown()
        return late
    }

    val finished: Boolean get() = done.count == 0L
}

/**
 * The folder listings in progress, by document ID. A second call for the
 * same folder joins the running listing; one that finished after its caller
 * gave up is kept for [KEEP_MS] for the call Files makes when told.
 */
internal class PtyFsListings(
    private val executor: ExecutorService = Executors.newFixedThreadPool(THREADS) { r ->
        Thread(r, "ptyfs-listing").apply { isDaemon = true }
    },
    private val now: () -> Long = System::currentTimeMillis,
) {
    private val running = HashMap<String, PtyFsListing>()

    @Synchronized
    fun start(id: String, run: (PtyFsListing) -> Unit): PtyFsListing {
        running[id]?.let { l ->
            if (!l.finished || now() - l.finishedAt < KEEP_MS) return l
            running.remove(id)
        }
        val l = PtyFsListing(now)
        running[id] = l
        executor.execute { run(l) }
        return l
    }

    /** The caller has [l]'s result; the next call lists the folder afresh. */
    @Synchronized
    fun taken(id: String, l: PtyFsListing) {
        if (running[id] === l) running.remove(id)
    }

    private companion object {
        const val THREADS = 4
        const val KEEP_MS = 60_000L
    }
}
