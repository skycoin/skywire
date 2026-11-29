package com.skycoin.skywire

import com.skycoin.skywire.chat.mentionQueryAt
import com.skycoin.skywire.chat.mentionsIn
import com.skycoin.skywire.chat.mentionsKey
import com.skycoin.skywire.chat.mentionsNamed
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Group mentions as desktop visors write them since #6367: "@" and a whole key in hex. */
class ChatMentionsTest {

    private val me = "02" + "a".repeat(64)
    private val bob = "03" + "b".repeat(64)

    @Test
    fun mentionsAreFoundAndNamed() {
        val body = "hi @$bob and @${me.uppercase()}!"
        assertEquals(listOf(bob, me), mentionsIn(body).map { it.pk })
        assertTrue(mentionsKey(body, me))
        assertEquals("hi @Bob and @Me!", mentionsNamed(body) { if (it == bob) "Bob" else "Me" })
    }

    @Test
    fun notAMentionWithoutAWholeKey() {
        assertTrue(mentionsIn("@${bob}c is longer, @02abc is short, mail@$bob").let { it.size == 1 && it[0].pk == bob })
        assertFalse(mentionsKey("@04" + "a".repeat(64), "04" + "a".repeat(64)))
    }

    @Test
    fun theQueryTypedAfterAnAt() {
        assertEquals("bo" to 3, mentionQueryAt("hi @bo", 6))
        assertEquals("" to 0, mentionQueryAt("@", 1))
        assertNull(mentionQueryAt("mail@bo", 7))
        assertNull(mentionQueryAt("hi @bob there", 13))
        assertNull(mentionQueryAt("@$bob", 67))
    }
}
