package com.skycoin.skywire

import com.skycoin.skywire.api.PtyFsDocument
import com.skycoin.skywire.core.PtyFsListings
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotSame
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors

class PtyFsListingsTest {

    private val doc = PtyFsDocument(id = "r/a", name = "a")

    @Test
    fun slowListingIsKeptForTheNextCall() {
        var now = 0L
        val listings = PtyFsListings(Executors.newSingleThreadExecutor(), now = { now })
        val release = CountDownLatch(1)
        var told = false
        val ran = CountDownLatch(1)
        val first = listings.start("r/") { l ->
            release.await()
            told = l.finish(Result.success(listOf(doc)))
            ran.countDown()
        }
        assertNull("a slow listing answers loading", first.await(50))

        val again = listings.start("r/") { error("a running listing is joined, not started again") }
        assertSame(first, again)

        release.countDown()
        ran.await()
        assertTrue("the caller gave up, so Files is told to ask again", told)

        now += 10_000
        val kept = listings.start("r/") { error("a fresh result is reused") }
        assertEquals(listOf(doc), kept.await(0)!!.getOrThrow())
        listings.taken("r/", kept)

        val next = listings.start("r/") { it.finish(Result.success(emptyList())) }
        assertNotSame(kept, next)
    }

    @Test
    fun quickListingNeedsNoNotice() {
        val listings = PtyFsListings(Executors.newSingleThreadExecutor())
        var told = true
        val l = listings.start("r/") { told = it.finish(Result.success(listOf(doc))) }
        assertEquals(listOf(doc), l.await(5_000)!!.getOrThrow())
        assertFalse(told)
    }

    @Test
    fun staleResultIsListedAgain() {
        var now = 0L
        val listings = PtyFsListings(Executors.newSingleThreadExecutor(), now = { now })
        val old = listings.start("r/") { it.finish(Result.success(emptyList())) }
        old.await(5_000)
        now += 120_000
        val fresh = listings.start("r/") { it.finish(Result.success(listOf(doc))) }
        assertNotSame(old, fresh)
        assertEquals(listOf(doc), fresh.await(5_000)!!.getOrThrow())
    }
}
