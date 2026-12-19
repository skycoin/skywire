package com.skycoin.skywire

import com.skycoin.skywire.chat.BridgedLine
import com.skycoin.skywire.chat.TextPart
import com.skycoin.skywire.chat.bridgeSplit
import com.skycoin.skywire.chat.linkParts
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** Telegram bridge lines and links, as pkg/visor/ui2/chat_text_test.go has them. */
class ChatLinksTest {

    @Test
    fun bareUrlsLoseSentencePunctuation() {
        assertEquals(
            listOf(TextPart("see "), TextPart("https://skycoin.com/a", "https://skycoin.com/a"), TextPart(".")),
            linkParts("see https://skycoin.com/a."),
        )
        assertEquals(
            listOf(TextPart("("), TextPart("http://x.io/b", "http://x.io/b"), TextPart(")")),
            linkParts("(http://x.io/b)"),
        )
        val wiki = "https://en.wikipedia.org/wiki/Go_(language)"
        assertEquals(listOf(TextPart(wiki, wiki)), linkParts(wiki))
    }

    @Test
    fun labelledLinksKeepTheirLabel() {
        assertEquals(
            listOf(TextPart("read "), TextPart("the docs", "https://example.com/docs"), TextPart(" now")),
            linkParts("read [the docs](https://example.com/docs) now"),
        )
    }

    @Test
    fun otherSchemesStayText() {
        assertEquals(listOf(TextPart("[x](javascript:alert(1))")), linkParts("[x](javascript:alert(1))"))
        assertEquals(listOf(TextPart("data:text/html,hi ftp://a.b")), linkParts("data:text/html,hi ftp://a.b"))
        assertEquals(listOf(TextPart("https:///nohost")), linkParts("https:///nohost"))
        assertEquals(listOf(TextPart("plain")), linkParts("plain"))
    }

    @Test
    fun bridgedLinesSplitIntoSenderReplyAndBody() {
        assertEquals(BridgedLine("Alice", "", "hello: there"), bridgeSplit("[TG] Alice: hello: there"))
        assertEquals(
            BridgedLine("Bob", "Alice: hi", "yes\nindeed"),
            bridgeSplit("[TG] Bob (reply to Alice: hi): yes\nindeed"),
        )
        assertEquals(64, bridgeSplit("[TG] " + "n".repeat(80) + ": x")!!.name.length)
        assertNull(bridgeSplit("Alice: hello"))
        assertNull(bridgeSplit("[TG] no colon"))
    }
}
