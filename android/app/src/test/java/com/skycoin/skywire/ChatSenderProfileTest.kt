package com.skycoin.skywire

import com.skycoin.skywire.ui.chat.ChatPage
import com.skycoin.skywire.ui.chat.senderProfilePage
import org.junit.Assert.assertEquals
import org.junit.Test

/** The profile a group sender line opens, as desktop #6383 does it. */
class ChatSenderProfileTest {

    private val pk = "02" + "a".repeat(64)

    @Test
    fun memberLineOpensTheSender() {
        assertEquals(ChatPage.ContactSettings(pk), senderProfilePage(pk, "hello [TG] not a prefix"))
    }

    @Test
    fun bridgedLineOpensTheBridgeVisor() {
        assertEquals(ChatPage.ContactSettings(pk, viaTelegram = true), senderProfilePage(pk, "[TG] Alice: hi"))
        assertEquals(ChatPage.ContactSettings(pk), senderProfilePage(pk, "[TG]Alice: hi"))
    }
}
