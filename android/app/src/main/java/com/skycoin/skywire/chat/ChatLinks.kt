package com.skycoin.skywire.chat

/** A run of message text; [url] is set when the run is a link, and [text] is then its label. */
data class TextPart(val text: String, val url: String = "")

/**
 * `[text](url)` and bare URLs. Only http and https match, so a javascript: or data:
 * target stays plain text (pkg/visor/ui2/chat_text.go chatLinkRE).
 */
private val LINK = Regex(
    "\\[([^\\[\\]\\n]{1,300})\\]\\(((?i:https?)://[^\\s()<>]+(?:\\([^\\s()<>]*\\)[^\\s()<>]*)*)\\)|(?i:https?)://[^\\s<>\"'`]+",
)

/** [text] split into plain runs and links; a `[text](url)` link keeps its label. */
fun linkParts(text: String): List<TextPart> {
    val out = ArrayList<TextPart>()
    var at = 0
    for (m in LINK.findAll(text)) {
        val start = m.range.first
        var end = m.range.last + 1
        val labelled = m.groups[1]
        val label: String
        val target: String
        if (labelled != null) {
            label = labelled.value
            target = m.groupValues[2]
        } else {
            target = linkTrim(m.value)
            end = start + target.length
            label = target
        }
        if (!linkAllowed(target)) continue
        if (start > at) out += TextPart(text.substring(at, start))
        out += TextPart(label, target)
        at = end
    }
    if (at < text.length) out += TextPart(text.substring(at))
    return out
}

/** Drops sentence punctuation after a bare URL, and a closing parenthesis with no opening one inside it. */
private fun linkTrim(url: String): String {
    var s = url
    while (s.isNotEmpty()) {
        val last = s.last()
        s = when {
            last in ".,;:!?" -> s.dropLast(1)
            last == ')' && s.count { it == ')' } > s.count { it == '(' } -> s.dropLast(1)
            else -> return s
        }
    }
    return s
}

/** A link needs a host after the scheme, as the skychat page checks (index.html _richText). */
private fun linkAllowed(url: String): Boolean = LINK_HOST.containsMatchIn(url)

private val LINK_HOST = Regex("^(?i)https?://[^/?#&]")

/** A line the Telegram bridge relayed: the Telegram sender, the bridge's reply note, and the text. */
data class BridgedLine(val name: String, val reply: String, val body: String)

/** "[TG] Name: text" or "[TG] Name (reply to Who: quote): text" (pkg/skychat/bridge TelegramPrefix). */
private val BRIDGED = Regex("^\\[TG\\] (.+?)(?: \\(reply to (.*?)\\)|): (.*)$", RegexOption.DOT_MATCHES_ALL)

fun bridgeSplit(text: String): BridgedLine? {
    val m = BRIDGED.find(text) ?: return null
    return BridgedLine(m.groupValues[1].take(BRIDGE_NAME_MAX), m.groupValues[2], m.groupValues[3])
}

private const val BRIDGE_NAME_MAX = 64
