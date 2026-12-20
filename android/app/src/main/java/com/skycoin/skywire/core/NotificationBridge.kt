package com.skycoin.skywire.core

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import com.skycoin.skywire.MainActivity
import com.skycoin.skywire.R
import com.skycoin.skywire.api.VisorApi
import com.skycoin.skywire.chat.ChatRepository
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import java.io.BufferedReader
import java.io.IOException
import kotlin.coroutines.coroutineContext

private const val FILE_ICON = "\uD83D\uDCCE"
private val FILE_KIND = Regex("$FILE_ICON (?:Image|Video|Audio|PDF|Archive|Document|File): ")
private val CLIP = Regex("$FILE_ICON (?:Audio: |Video: |File: )?(voice|video)-(?:sq-)?\\d\\S*", RegexOption.IGNORE_CASE)

/**
 * A notification body with its file named the way the chat names it. SkyChat writes "📎 <name>" in a
 * group and "📎 <Kind>: <name>" in a chat (osnotify.go fileKindLabel); a recorded clip is voice-<stamp> or video-<stamp>.
 */
internal fun localizeFileBody(body: String, voice: String, video: String): String =
    FILE_KIND.replace(
        CLIP.replace(body) { m ->
            if (m.groupValues[1].equals("voice", ignoreCase = true)) "\uD83C\uDFA4 $voice" else "\uD83D\uDCF9 $video"
        },
        "$FILE_ICON ",
    )

private val INVITE_NAMED = Regex("\uD83D\uDD17 Invite to \u201C([^\u201D]*)\u201D")
private const val INVITE_UNNAMED = "\uD83D\uDD17 Group invite"

/**
 * A notification body with a group invite in the app's language. SkyChat names an invite link by its
 * group before it cuts the body (osnotify.go inviteNotice): "🔗 Invite to “<name>”", or "🔗 Group invite".
 */
internal fun localizeInviteBody(body: String, named: (String) -> String, unnamed: String): String =
    INVITE_NAMED.replace(body) { m -> "\uD83D\uDD17 " + named(m.groupValues[1]) }
        .replace(INVITE_UNNAMED, "\uD83D\uDD17 $unnamed")

/**
 * A missed call in the app's language. skychat writes "📞 Missed call", and "<name>: 📞 Missed call"
 * for a caller approval holds back (voice_missed.go recordCall). Null for anything else.
 */
internal fun localizeMissedCall(body: String, missed: String): String? {
    if (!body.endsWith(MISSED_CALL_TEXT)) return null
    return body.removeSuffix(MISSED_CALL_TEXT) + "\uD83D\uDCDE " + missed
}

private const val MISSED_CALL_TEXT = "\uD83D\uDCDE Missed call"

private val DEX_UNREACHABLE = Regex("Could not reach market (.+)")
private val DEX_CONNECTED = Regex("Connected to market (.+)")
private const val DEX_STOPPED = "Trading client stopped unexpectedly"

/** A SkyDEX notification in the app's language. skydex-client writes it in English (skydex-client.go Dial). */
internal fun localizeDexBody(body: String, unreachable: (String) -> String, connected: (String) -> String, stopped: String): String {
    DEX_UNREACHABLE.matchEntire(body)?.let { return unreachable(it.groupValues[1]) }
    DEX_CONNECTED.matchEntire(body)?.let { return connected(it.groupValues[1]) }
    return if (body == DEX_STOPPED) stopped else body
}

/** One notification, exactly as the visor's hub publishes it. */
@Serializable
internal data class NotifyEvent(
    /** The publishing app, stamped by the visor — an app cannot forge it. */
    @SerialName("app") val app: String = "",
    @SerialName("title") val title: String = "",
    @SerialName("body") val body: String = "",
    /** Groups related notifications so a new one REPLACES its predecessor. */
    @SerialName("tag") val tag: String = "",
)

/**
 * This phone as a sink for the visor's notification hub.
 *
 * The hub is the visor's, not any one app's: an app — or the visor itself —
 * publishes a NotifyReq and stops caring, and the hub picks the tier that can
 * actually reach the user (an attached UI, a subscribed host app, the desktop
 * notification center, or nowhere at all on a headless box). This class is that
 * subscribed host app. Everything it knows about a notification is what the hub
 * sends: an app name, a title, a body, an optional tag.
 *
 * **Nothing here is per-feature, and that is the point.** A notification that
 * does not exist yet — a market alert, a transport going down, a visor coming
 * back online — needs one Publish call on the Go side and NO change in this
 * file: an app nobody has heard of gets a channel named after itself at default
 * importance, and the user gets a real switch for it in system settings the day
 * it first appears. [CHANNELS] exists only to give the apps we DO know a better
 * label and a deliberate importance, so tuning one is a single row.
 *
 * Runs off the core service, so a notification never depends on a screen being
 * open — which is the only version of the feature worth having.
 */
internal class NotificationBridge(context: Context) {

    private val app = context.applicationContext
    private val notifications = NotificationManagerCompat.from(app)
    private val manager =
        app.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    private val api = VisorApi.get(app)
    private val prefs = AppPreferences(app)
    private val json = Json { ignoreUnknownKeys = true; isLenient = true }

    /** Channels registered this session, so each is created once. */
    private val ensured = mutableSetOf<String>()

    /** Untagged notifications stack, so each needs an id of its own. */
    private var untagged = UNTAGGED_ID_BASE

    fun watch(scope: CoroutineScope): Job = scope.launch(Dispatchers.IO) {
        while (coroutineContext.isActive) {
            try {
                api.notificationStream().use { resp ->
                    if (!resp.isSuccessful) {
                        Log.w(TAG, "notification stream rejected: ${resp.code}")
                        return@use
                    }
                    consume(resp.body.charStream().buffered())
                }
            } catch (e: IOException) {
                Log.d(TAG, "notification stream ended: ${e.message}")
            }
            // The visor restarting, the phone waking — reconnect rather than
            // going quiet for the rest of the session. The hub is live-only
            // (it keeps no backlog), so anything published while this is down
            // is gone; reconnecting promptly is the whole mitigation.
            coroutineContext.ensureActive()
            delay(RETRY_MS)
        }
    }

    /** Minimal SSE: `data: {json}` lines, blank-line separated, `:` = ping. */
    private suspend fun consume(reader: BufferedReader) {
        while (coroutineContext.isActive) {
            val line = reader.readLine() ?: return
            val payload = line.removePrefix(DATA_PREFIX).takeIf { it != line } ?: continue
            val event = runCatching { json.decodeFromString(NotifyEvent.serializer(), payload) }
                .getOrNull() ?: continue
            if (event.title.isEmpty() && event.body.isEmpty()) continue
            show(event)
        }
    }

    private suspend fun show(event: NotifyEvent) {
        if (event.app == SKYCHAT && !chatAllows(event)) return
        val channel = channelFor(event.app)
        // SkyChat's tag names the conversation, so its notification opens it.
        // One request code per tag, or every chat would share one intent.
        val open = if (event.app == SKYCHAT && event.tag.isNotEmpty()) {
            PendingIntent.getActivity(
                app,
                event.tag.hashCode(),
                Intent(app, MainActivity::class.java)
                    .setAction(DeepLinks.ACTION_OPEN_THREAD)
                    .putExtra(DeepLinks.EXTRA_THREAD, event.tag),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
        } else if (event.app == SKYMAIL && event.tag.isNotEmpty()) {
            // The visor tags a mail notification with the message id.
            PendingIntent.getActivity(
                app,
                event.tag.hashCode(),
                Intent(app, MainActivity::class.java)
                    .setAction(DeepLinks.ACTION_OPEN_MAIL)
                    .putExtra(DeepLinks.EXTRA_MAIL_ID, event.tag),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
        } else {
            PendingIntent.getActivity(
                app,
                0,
                Intent(app, MainActivity::class.java).setAction(Intent.ACTION_MAIN),
                PendingIntent.FLAG_IMMUTABLE,
            )
        }
        // A locked phone shows whatever lands in the shade. While the app
        // lock holds, the content stays behind it: the label names the app
        // and nothing else is readable (security review of mobile 0.0.16,
        // L2). AppLock starts locked in every process, so the preference
        // decides whether that state means anything.
        val locked = AppLock.isLocked.value &&
            prefs.boolean(AppLock.PREF_KEY, AppLock.DEFAULT).first()
        val body = if (locked) "" else shownBody(event)
        val builder = NotificationCompat.Builder(app, channel.id)
            .setSmallIcon(R.drawable.skywire_logo)
            .setContentTitle((if (locked) "" else shownTitle(event)).ifEmpty { channel.label })
            .setContentText(body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(body))
            .setContentIntent(open)
            .setAutoCancel(true)
        channel.category?.let(builder::setCategory)

        // The publisher's tag is its own idea of "this again" — a conversation,
        // a market, a link. Namespacing it by app is what stops two apps that
        // both say "lifecycle" from silently replacing each other's alerts.
        // Untagged means "not the same as anything", so those stack.
        val tag = event.tag.takeIf { it.isNotEmpty() }?.let { "${event.app}:$it" }
        val id = if (tag != null) TAGGED_ID else untagged++
        runCatching { notifications.notify(tag, id, builder.build()) }
            .onFailure { Log.w(TAG, "cannot post a notification from ${event.app}", it) }
    }

    /**
     * The chat's own notification settings, which only this side can apply:
     * skychat publishes whenever no UI shows the thread, and the tag is the
     * conversation (peer key, group id, or `join:<group>` for a join request).
     */
    private fun chatAllows(event: NotifyEvent): Boolean {
        val prefs = ChatRepository.get(app).store.notif.value
        if (!prefs.enabled) return false
        val thread = event.tag.lowercase()
        if (thread.isEmpty() || thread.startsWith("join:")) return true
        return thread !in prefs.muted && event.tag !in prefs.muted
    }

    // SkyChat titles these in English (group.go scanPendingJoins and deliverGroupMessages,
    // skychat.go onChatEvent). A group post is tagged with the group's id.
    private fun shownTitle(event: NotifyEvent): String = when {
        event.app != SKYCHAT -> event.title
        event.title == JOIN_TITLE -> AppLocale.localized(app).getString(R.string.chat_notif_join_request)
        event.title == REQUEST_TITLE -> AppLocale.localized(app).getString(R.string.chat_notif_message_request)
        event.title == GROUP_TITLE -> ChatRepository.get(app).groupInfo(event.tag)?.name?.takeIf { it.isNotBlank() }
            ?: AppLocale.localized(app).getString(R.string.chat_notif_group_message)
        else -> event.title
    }

    // SkyChat stores its call records in English (voice_missed.go callRecordText),
    // and a missed call is the one it notifies.
    private fun shownBody(event: NotifyEvent): String {
        val text = AppLocale.localized(app)
        when (event.app) {
            // skymail notify.go writes an empty subject as "(no subject)".
            SKYMAIL -> return if (event.body == MAIL_NO_SUBJECT) text.getString(R.string.mail_no_subject) else event.body
            SKYDEX -> return localizeDexBody(
                event.body,
                { text.getString(R.string.dex_notif_market_unreachable, it) },
                { text.getString(R.string.dex_notif_market_connected, it) },
                text.getString(R.string.dex_notif_stopped),
            )
            SKYCHAT -> Unit
            else -> return event.body
        }
        localizeMissedCall(event.body, AppLocale.localized(app).getString(R.string.call_missed_title))?.let { return it }
        // group.go scanPendingJoins: "<n> waiting to join <group name>".
        if (event.tag.startsWith("join:")) {
            JOIN_WAITING.matchEntire(event.body)?.let { m ->
                val n = m.groupValues[1].toIntOrNull() ?: return event.body
                return AppLocale.localized(app).resources.getQuantityString(R.plurals.chat_notif_join_waiting, n, n, m.groupValues[2])
            }
        }
        val message = event.tag.isNotEmpty() && !event.tag.startsWith("join:") && !event.body.startsWith(CALL_ICON)
        if (message && !ChatRepository.get(app).store.notif.value.preview) {
            return AppLocale.localized(app).getString(R.string.chat_notif_new_message)
        }
        return if (message) localizedFile(event.body) else event.body
    }

    private fun localizedFile(body: String): String {
        val text = AppLocale.localized(app)
        val file = localizeFileBody(body, text.getString(R.string.chat_voice_message), text.getString(R.string.chat_video_message))
        return localizeInviteBody(file, { text.getString(R.string.chat_notif_invite_named, it) }, text.getString(R.string.chat_notif_invite))
    }

    /**
     * The channel an app's notifications belong in, created on first use.
     *
     * An unknown app is not an error and is never dropped — it gets a channel
     * of its own, named after itself.
     */
    private fun channelFor(publisher: String): Channel {
        val channel = CHANNELS[publisher] ?: Channel(
            id = "app_" + publisher.ifEmpty { "visor" }.lowercase().replace(UNSAFE_ID, "_"),
            label = publisher.ifEmpty { app.getString(R.string.app_name) },
            importance = NotificationManager.IMPORTANCE_DEFAULT,
            category = null,
        )
        if (ensured.add(channel.id)) {
            manager.createNotificationChannel(
                NotificationChannel(channel.id, channel.label, channel.importance),
            )
        }
        return channel
    }

    /** How one app's notifications are presented. */
    private data class Channel(
        val id: String,
        val label: String,
        val importance: Int,
        val category: String?,
    )

    companion object {
        /**
         * Takes down a conversation's notification once the user has it open in
         * the app, so it does not wait for a tap to say what was already read.
         */
        fun clearChat(context: Context, thread: String) {
            val notifications = NotificationManagerCompat.from(context)
            for (t in setOf(thread, thread.lowercase())) notifications.cancel("$SKYCHAT:$t", TAGGED_ID)
        }

        /** Takes down the new-mail notifications for the message ids [gone] says are read or deleted. */
        fun clearMail(context: Context, gone: (String) -> Boolean) {
            val manager = context.getSystemService(NotificationManager::class.java) ?: return
            runCatching { manager.activeNotifications }.getOrNull()?.forEach { n ->
                val id = n.tag?.removePrefix("$SKYMAIL:")?.takeIf { it != n.tag } ?: return@forEach
                if (gone(id)) manager.cancel(n.tag, n.id)
            }
        }

        private const val TAG = "SkywireNotify"
        private const val SKYCHAT = "skychat"
        private const val SKYMAIL = "skymail"
        private const val SKYDEX = "skydex-client"
        private const val MAIL_NO_SUBJECT = "(no subject)"
        private const val CALL_ICON = "\uD83D\uDCDE"
        private val JOIN_WAITING = Regex("(\\d+) waiting to join (.*)", RegexOption.DOT_MATCHES_ALL)
        private const val JOIN_TITLE = "Group join request"
        private const val REQUEST_TITLE = "Message request"
        private const val GROUP_TITLE = "Group message"
        private const val DATA_PREFIX = "data: "
        private const val RETRY_MS = 2_000L

        /** One id for every tagged notification; the tag is what separates them. */
        private const val TAGGED_ID = 100
        private const val UNTAGGED_ID_BASE = 1_000

        private val UNSAFE_ID = Regex("[^a-z0-9_]")

        /**
         * Presentation for the apps we already know. Everything else is handled
         * by [channelFor]'s fallback, so this table is a nicety and never a
         * gate: adding a row changes an app's label or how loudly it
         * interrupts; adding a NOTIFICATION needs no row at all.
         */
        private val CHANNELS = mapOf(
            "skychat" to Channel(
                id = "app_skychat",
                label = "SkyChat",
                // A message from a person interrupts — that is what a chat is.
                importance = NotificationManager.IMPORTANCE_HIGH,
                category = NotificationCompat.CATEGORY_MESSAGE,
            ),
            "skymail" to Channel(
                id = "app_skymail",
                label = "SkyMail",
                importance = NotificationManager.IMPORTANCE_DEFAULT,
                category = NotificationCompat.CATEGORY_EMAIL,
            ),
            "skydex-client" to Channel(
                id = "app_skydex",
                label = "SkyDEX",
                importance = NotificationManager.IMPORTANCE_DEFAULT,
                category = null,
            ),
            // The visor's own events — transports, reachability, updates.
            // Informational, and deliberately quieter than a message.
            "visor" to Channel(
                id = "app_visor",
                label = "Skywire",
                importance = NotificationManager.IMPORTANCE_LOW,
                category = NotificationCompat.CATEGORY_STATUS,
            ),
        )
    }
}
