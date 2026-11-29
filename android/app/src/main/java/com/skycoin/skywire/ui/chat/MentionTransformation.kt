package com.skycoin.skywire.ui.chat

import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.OffsetMapping
import androidx.compose.ui.text.input.TransformedText
import androidx.compose.ui.text.input.VisualTransformation
import com.skycoin.skywire.chat.mentionsIn

/**
 * Shows each mention in the composer as "@name" while the text keeps the whole key that is sent.
 * A cursor never lands inside a mention: it goes to either end.
 */
internal class MentionTransformation(private val name: (String) -> String) : VisualTransformation {
    override fun filter(text: AnnotatedString): TransformedText {
        val source = text.text
        val mentions = mentionsIn(source)
        if (mentions.isEmpty()) return TransformedText(text, OffsetMapping.Identity)
        val out = AnnotatedString.Builder()
        val toShown = IntArray(source.length + 1)
        val toSource = ArrayList<Int>(source.length)
        var at = 0
        for (m in mentions) {
            for (i in at until m.range.first) {
                toShown[i] = out.length
                toSource.add(i)
                out.append(source[i])
            }
            val label = "@" + name(m.pk)
            val start = out.length
            toShown[m.range.first] = start
            for (i in m.range.first + 1..m.range.last) toShown[i] = start + label.length
            label.indices.forEach { j -> toSource.add(if (j == 0) m.range.first else m.range.last + 1) }
            out.pushStyle(SpanStyle(fontWeight = FontWeight.SemiBold))
            out.append(label)
            out.pop()
            at = m.range.last + 1
        }
        for (i in at until source.length) {
            toShown[i] = out.length
            toSource.add(i)
            out.append(source[i])
        }
        toShown[source.length] = out.length
        toSource.add(source.length)
        return TransformedText(
            out.toAnnotatedString(),
            object : OffsetMapping {
                override fun originalToTransformed(offset: Int) = toShown[offset.coerceIn(0, source.length)]
                override fun transformedToOriginal(offset: Int) = toSource[offset.coerceIn(0, toSource.size - 1)]
            },
        )
    }
}
