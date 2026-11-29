package com.skycoin.skywire

import com.skycoin.skywire.chat.NotifPrefs
import com.skycoin.skywire.chat.NotifySettings
import com.skycoin.skywire.chat.mutesToMove
import org.junit.Assert.assertEquals
import org.junit.Test

/** The phone's mutes move to the visor once (#6357); after that the visor's list is the list. */
class ChatMuteSyncTest {

    @Test
    fun localMutesMoveOnceFillingGaps() {
        val local = NotifPrefs(muted = setOf("g1", "02aa", "g2"))
        assertEquals(listOf("02aa", "g2"), mutesToMove(local, NotifySettings(muted = listOf("g1", "g9"))))
        assertEquals(emptyList<String>(), mutesToMove(local.copy(inVisor = true), NotifySettings()))
    }
}
