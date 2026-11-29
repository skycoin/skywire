package com.skycoin.skywire

import com.skycoin.skywire.chat.contactsFromBook
import org.junit.Assert.assertEquals
import org.junit.Test

/** Once the visor's contact book is the list, SkyChat's saved contacts follow it both ways. */
class ChatContactsBookTest {

    private val a = "02" + "a".repeat(64)
    private val b = "03" + "b".repeat(64)
    private val c = "02" + "c".repeat(64)

    @Test
    fun aContactSavedOnTheDashboardShowsInChat() {
        assertEquals(listOf(a, b), contactsFromBook(listOf(a), listOf(a, b)))
    }

    @Test
    fun aContactRemovedOnTheDashboardLeavesChat() {
        assertEquals(listOf(b), contactsFromBook(listOf(a, b), listOf(b)))
    }

    @Test
    fun keysAreLowerCasedAndAnythingElseIsSkipped() {
        assertEquals(listOf(c), contactsFromBook(emptyList(), listOf(c.uppercase(), "not a key", "")))
    }
}
