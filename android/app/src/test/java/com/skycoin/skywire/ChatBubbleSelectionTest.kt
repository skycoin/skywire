package com.skycoin.skywire

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.graphics.luminance
import com.skycoin.skywire.ui.chat.bubbleSelectionHighlight
import org.junit.Assert.assertTrue
import org.junit.Test

/** Selected text on the own bubble: the theme's light blue highlight was hard to see on the blue bubble. */
class ChatBubbleSelectionTest {

    private fun contrast(a: Color, b: Color): Float {
        val (hi, lo) = listOf(a.luminance(), b.luminance()).sortedDescending()
        return (hi + 0.05f) / (lo + 0.05f)
    }

    private fun check(bubble: Color, text: Color) {
        val selected = bubbleSelectionHighlight(text).compositeOver(bubble)
        assertTrue("selected text readable", contrast(text, selected) >= 4.5f)
        assertTrue("selection visible on the bubble", contrast(selected, bubble) >= 1.5f)
    }

    @Test
    fun lightThemeWhiteTextOnBlue() = check(bubble = Color(0xFF1677FF), text = Color.White)

    @Test
    fun darkThemeNavyTextOnLightBlue() = check(bubble = Color(0xFF4AA3FF), text = Color(0xFF04264D))
}
