package com.skycoin.skywire

import androidx.compose.ui.text.AnnotatedString
import com.skycoin.skywire.ui.chat.MentionTransformation
import org.junit.Assert.assertEquals
import org.junit.Test

/** The composer shows a mention by name and keeps the key, with the cursor kept out of it. */
class ChatMentionTransformationTest {

    private val bob = "03" + "b".repeat(64)

    @Test
    fun aMentionShowsAsItsNameAndTheCursorStaysOutside() {
        val text = "hi @$bob ok"
        val shown = MentionTransformation { "Bob" }.filter(AnnotatedString(text))
        assertEquals("hi @Bob ok", shown.text.text)
        val map = shown.offsetMapping
        assertEquals(3, map.originalToTransformed(3)) // before the "@"
        assertEquals(7, map.originalToTransformed(3 + 67)) // just after the key
        assertEquals(7, map.originalToTransformed(10)) // inside the key: its end
        assertEquals(3 + 67, map.transformedToOriginal(5)) // inside the name: after the key
        assertEquals(text.length, map.transformedToOriginal(shown.text.length))
        assertEquals(shown.text.length, map.originalToTransformed(text.length))
    }
}
