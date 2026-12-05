package com.skycoin.skywire.chat

import com.skycoin.skywire.R
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/** Member rights in the order the group settings list them (pkg/skychat/group PermissionNames). */
val GROUP_PERMISSIONS = listOf(
    "send_messages", "photos", "videos", "video_messages", "music", "voice_messages",
    "files", "links", "add_members", "pin_messages", "change_info",
)

/** The rights that limit what a member may attach or embed. */
val GROUP_MEDIA_PERMISSIONS = listOf("photos", "videos", "video_messages", "music", "voice_messages", "files", "links")

/** Slow mode intervals the visor accepts, with their length in seconds. */
val SLOW_MODES = listOf("off" to 0L, "10s" to 10L, "30s" to 30L, "1m" to 60L, "5m" to 300L, "15m" to 900L, "1h" to 3600L)

/** The member rights that bind this visor in [g], or null for an admin or a visor too old to send them. */
fun ChatRepository.memberRules(g: GroupInfo?): Map<String, Boolean>? {
    if (g == null || isAdmin(g)) return null
    return g.permissions
}

/** The right a file needs, from its name, as the group package decides it (index.html _fileKind). */
fun groupFileKind(name: String): String {
    val f = ChatFile(name = name.substringAfterLast('/'))
    return when {
        f.isImage() -> "photos"
        f.isVideo() -> if (f.isVideoMessage()) "video_messages" else "videos"
        f.isAudio() -> if (f.isVoiceMessage()) "voice_messages" else "music"
        else -> "files"
    }
}

/** The right a member lacks to send [name] into [gid], or null when it may go. */
fun ChatRepository.groupFileRefused(gid: String, name: String): String? {
    val rules = memberRules(groupInfo(gid)) ?: return null
    val kind = groupFileKind(name)
    return kind.takeIf { rules[it] == false }
}

/** Fetch one group's pins and rules, which the group list does not carry. */
suspend fun ChatRepository.loadGroupPins(gid: String) {
    val info = runCatching { api.group(gid) }.getOrNull() ?: return
    if (info.id.isEmpty()) return
    groupPins.update { it + (gid to info.pins) }
    groups.update { list ->
        list.map { g ->
            if (g.id != gid) g else g.copy(permissions = info.permissions, slowModeSec = info.slowModeSec, canPin = info.canPin)
        }
    }
    if (info.slowModeWaitMs > 0 && memberRules(info) != null) {
        val until = System.currentTimeMillis() + info.slowModeWaitMs
        groupSlowUntil.update { m -> if ((m[gid] ?: 0L) >= until) m else m + (gid to until) }
    }
}

/** Whether [m] is one of [gid]'s pinned messages. */
fun ChatRepository.pinned(gid: String, m: ChatMessage): Boolean =
    m.tsNano.isNotEmpty() && groupPins.value[gid].orEmpty().any { it.ts.toString() == m.tsNano }

/** Whether this visor may pin [m] in [gid]: a feed message, and the group lets it pin. */
fun ChatRepository.canPin(gid: String, m: ChatMessage): Boolean =
    isGroupKey(gid) && m.tsNano.isNotEmpty() && m.notice.isEmpty() && groupInfo(gid)?.canPin == true

fun ChatRepository.setPinned(gid: String, sender: String, tsNano: String, pin: Boolean) {
    val who = if (sender == ChatMessage.ME) myPk.value else sender
    scope.launch {
        runCatching { api.groupPin(gid, who, tsNano, pin) }
            .onSuccess { info ->
                groupPins.update { it + (gid to info.pins) }
                note(if (pin) R.string.chat_note_message_pinned else R.string.chat_note_message_unpinned)
            }
            .onFailure { fail(R.string.chat_note_failed, it) }
    }
}

/** Change one member right ([key]) or the slow mode ([slowMode]); admins only. */
fun ChatRepository.setGroupPermission(gid: String, key: String? = null, on: Boolean = false, slowMode: String? = null) {
    scope.launch {
        runCatching { api.groupPermissions(gid, key?.let { mapOf(it to on) }, slowMode) }
            .onSuccess { info ->
                groups.update { list ->
                    list.map { g -> if (g.id != gid) g else g.copy(permissions = info.permissions, slowModeSec = info.slowModeSec) }
                }
                note(R.string.chat_note_permissions_saved)
            }
            .onFailure {
                groupChanged.tryEmit(gid)
                fail(R.string.chat_note_failed, it)
            }
    }
}

/** Starts the slow mode wait after a member's post. The windows start at the Unix epoch (permissions.go). */
internal fun ChatRepository.slowModeSent(gid: String) {
    val g = groupInfo(gid) ?: return
    if (memberRules(g) == null || g.slowModeSec <= 0) return
    val until = slowModeWindowEnd(System.currentTimeMillis(), g.slowModeSec)
    groupSlowUntil.update { it + (gid to until) }
}

/** When the slow mode window holding [nowMs] ends, for an interval of [seconds]. */
fun slowModeWindowEnd(nowMs: Long, seconds: Long): Long {
    val window = seconds * 1000
    return nowMs + window - nowMs % window
}

/** Milliseconds until this visor may post in [gid] again, or 0. */
fun ChatRepository.slowModeLeft(gid: String, now: Long = System.currentTimeMillis()): Long =
    ((groupSlowUntil.value[gid] ?: 0L) - now).coerceAtLeast(0L)

/**
 * Whether this visor, as a group admin, may delete [m], another member's message, for
 * everyone. Only the founder may delete the founder's messages (index.html _groupRemoveAllowed).
 */
fun ChatRepository.adminMayRemove(gid: String, m: ChatMessage): Boolean =
    isGroupKey(gid) && groupRemoveAllowed(groupInfo(gid), myPk.value, m)

fun groupRemoveAllowed(g: GroupInfo?, me: String, m: ChatMessage): Boolean {
    if (g == null || m.mine || m.notice.isNotEmpty() || m.tsNano.isEmpty() || !isPk(m.from)) return false
    val founder = g.ownerPk.equals(me, ignoreCase = true)
    if (!founder && g.admins.none { it.equals(me, ignoreCase = true) }) return false
    return founder || !m.from.equals(g.ownerPk, ignoreCase = true)
}

internal fun ChatRepository.removeForEveryone(gid: String, m: ChatMessage) {
    store.update { s -> s.copy(hiddenGroup = s.hiddenGroup + "$gid:${m.tsNano}") }
    mutate(gid) { list -> list.filterNot { it.key == m.key } }
    scope.launch {
        runCatching { api.groupRemoveMessage(gid, m.tsNano, m.from) }.onFailure { fail(R.string.chat_note_delete_failed, it) }
    }
}

/** The settings label of a member right. */
fun permissionLabel(key: String): Int = when (key) {
    "send_messages" -> R.string.chat_perm_send_messages
    "photos" -> R.string.chat_perm_photos
    "videos" -> R.string.chat_perm_videos
    "video_messages" -> R.string.chat_perm_video_messages
    "music" -> R.string.chat_perm_music
    "voice_messages" -> R.string.chat_perm_voice_messages
    "files" -> R.string.chat_perm_files
    "links" -> R.string.chat_perm_links
    "add_members" -> R.string.chat_perm_add_members
    "pin_messages" -> R.string.chat_perm_pin_messages
    else -> R.string.chat_perm_change_info
}
