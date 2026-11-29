package com.skycoin.skywire.chat

/** A mention in a message: the at sign and a whole public key in hex (pkg/skychat/group/mention.go). */
private val MENTION = Regex("@((?:02|03)[0-9a-fA-F]{64})(?![0-9a-fA-F])")

/** One mention in a body: where it is and the key it names, in lower case. */
data class Mention(val range: IntRange, val pk: String)

fun mentionsIn(text: String): List<Mention> =
    MENTION.findAll(text).map { Mention(it.range, it.groupValues[1].lowercase()) }.toList()

fun mentionsKey(text: String, pk: String): Boolean =
    pk.isNotEmpty() && mentionsIn(text).any { it.pk == pk.lowercase() }

/** The mention of [pk] to put in a message body. */
fun mentionText(pk: String): String = "@" + pk.lowercase()

/** [text] with each mention written as "@name". */
fun mentionsNamed(text: String, name: (String) -> String): String {
    val mentions = mentionsIn(text)
    if (mentions.isEmpty()) return text
    val out = StringBuilder()
    var at = 0
    for (m in mentions) {
        out.append(text, at, m.range.first).append('@').append(name(m.pk))
        at = m.range.last + 1
    }
    return out.append(text, at, text.length).toString()
}

/**
 * The "@query" being typed right before [cursor], for the member picker: the query and where its "@"
 * is. Null when the cursor is not in one, or the "@" already starts a whole mention.
 */
fun mentionQueryAt(text: String, cursor: Int): Pair<String, Int>? {
    if (cursor < 1 || cursor > text.length) return null
    val at = text.lastIndexOf('@', cursor - 1)
    if (at < 0 || (at > 0 && !text[at - 1].isWhitespace())) return null
    val query = text.substring(at + 1, cursor)
    if (query.any { it.isWhitespace() } || query.length > MENTION_QUERY_MAX) return null
    if (mentionsIn(text).any { it.range.first == at }) return null
    return query to at
}

private const val MENTION_QUERY_MAX = 40
