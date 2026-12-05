package com.skycoin.skywire

import com.skycoin.skywire.chat.ChatMessage
import com.skycoin.skywire.chat.GroupInfo
import com.skycoin.skywire.chat.SkychatClient
import com.skycoin.skywire.chat.groupFileKind
import com.skycoin.skywire.chat.groupRemoveAllowed
import com.skycoin.skywire.chat.slowModeWindowEnd
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Group pins, member permissions, slow mode and admin delete, against the rules in pkg/skychat/group. */
class ChatModerationTest {

    private val founder = "02" + "a".repeat(64)
    private val admin = "03" + "b".repeat(64)
    private val member = "02" + "c".repeat(64)
    private val group = GroupInfo(id = "g", ownerPk = founder, admins = listOf(founder, admin))

    private fun post(from: String) = ChatMessage(from = from, text = "hi", tsNano = "1764000000123456789")

    @Test
    fun adminsDeleteOthersButOnlyTheFounderDeletesTheFounder() {
        assertTrue(groupRemoveAllowed(group, admin, post(member)))
        assertTrue(groupRemoveAllowed(group, founder, post(admin)))
        assertTrue(groupRemoveAllowed(group, founder.uppercase(), post(member)))
        assertFalse(groupRemoveAllowed(group, admin, post(founder)))
        assertFalse(groupRemoveAllowed(group, member, post(admin)))
    }

    @Test
    fun adminDeleteNeedsAFeedMessageFromAMember() {
        assertFalse(groupRemoveAllowed(group, admin, post(member).copy(tsNano = "")))
        assertFalse(groupRemoveAllowed(group, admin, post(member).copy(notice = "joined")))
        assertFalse(groupRemoveAllowed(group, admin, post(ChatMessage.ME)))
        assertFalse(groupRemoveAllowed(null, admin, post(member)))
    }

    @Test
    fun fileKindsMatchTheGroupPackage() {
        assertEquals("photos", groupFileKind("cat.JPG"))
        assertEquals("videos", groupFileKind("clip.mp4"))
        assertEquals("video_messages", groupFileKind("video-1764000000.mp4"))
        assertEquals("video_messages", groupFileKind("video-sq-1764000000.mp4"))
        assertEquals("music", groupFileKind("song.mp3"))
        assertEquals("voice_messages", groupFileKind("voice-1764000000.oga"))
        assertEquals("files", groupFileKind("notes.pdf"))
    }

    @Test
    fun slowModeWindowsStartAtTheEpoch() {
        assertEquals(60_000L, slowModeWindowEnd(1L, 60))
        assertEquals(120_000L, slowModeWindowEnd(60_000L, 60))
        assertEquals(30_000L, slowModeWindowEnd(29_999L, 30))
    }

    @Test
    fun groupInfoKeepsRulesAndExactPinTimes() {
        val body = """{"id":"g","permissions":{"send_messages":true,"photos":false},"slow_mode_sec":30,
            "slow_mode_wait_ms":1200,"can_pin":true,
            "pins":[{"sender_pk":"$member","ts":1764000000123456789,"text":"hello","at":"2026-12-01T00:00:00Z","by":"$admin"}]}"""
        val g = SkychatClient.json.decodeFromString(GroupInfo.serializer(), body)
        assertEquals(false, g.permissions?.get("photos"))
        assertEquals(30L, g.slowModeSec)
        assertEquals(1200L, g.slowModeWaitMs)
        assertTrue(g.canPin)
        assertEquals("1764000000123456789", g.pins.single().ts.toString())
        assertEquals(member, g.pins.single().senderPk)
    }

    @Test
    fun anOlderVisorSendsNoRules() {
        val g = SkychatClient.json.decodeFromString(GroupInfo.serializer(), """{"id":"g"}""")
        assertNull(g.permissions)
        assertTrue(g.pins.isEmpty())
        assertFalse(g.canPin)
    }
}
