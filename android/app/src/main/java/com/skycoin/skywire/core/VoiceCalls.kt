package com.skycoin.skywire.core

import android.app.KeyguardManager
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.Person
import com.skycoin.skywire.MainActivity
import com.skycoin.skywire.R
import com.skycoin.skywire.api.OutgoingCall
import com.skycoin.skywire.api.SkychatApi
import com.skycoin.skywire.api.VisorApi
import com.skycoin.skywire.api.VoiceInvite
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import java.util.UUID
import kotlin.coroutines.coroutineContext

/** What the phone knows about calls right now. */
data class VoiceCallState(
    val ringing: List<VoiceInvite> = emptyList(),
    val dialing: List<OutgoingCall> = emptyList(),
    val activeIds: List<String> = emptyList(),
) {
    val inCall: Boolean get() = activeIds.isNotEmpty()

    /** The call to offer an answer for — one at a time is all a phone shows. */
    val invite: VoiceInvite? get() = ringing.firstOrNull()

    /**
     * The call being placed, if any — or, for a few seconds after one ended
     * unanswered, that call and why ([OutgoingCall.state]). A live one wins.
     */
    val outgoing: OutgoingCall? get() = dialing.firstOrNull { !it.state.ended } ?: dialing.firstOrNull()

    /** True whenever there is a call to put on screen, in either direction. */
    val busy: Boolean get() = inCall || invite != null || outgoing != null
}

/**
 * Process-wide view of the visor's calls.
 *
 * Read by the UI, written by the watcher below, which runs inside the core
 * service — so a call rings and connects whether or not any screen is looking,
 * which is the whole point of a phone.
 */
object VoiceCalls {

    private val mutable = MutableStateFlow(VoiceCallState())
    val state: StateFlow<VoiceCallState> = mutable.asStateFlow()

    /**
     * Calls this phone has hung up or declined but the visor still reports.
     *
     * The watcher polls, so without this the call screen stayed up for the
     * rest of the tick after the red button — several seconds of a phone that
     * looks like it did not hear you. Hanging up removes the call here at
     * once and suppresses it until the visor agrees it is gone, which is the
     * order every phone does this in. Nothing is lost if the visor disagrees:
     * a hang-up that fails un-suppresses the id (see [endFailed]) and the
     * next poll puts the call back.
     */
    private val ended = MutableStateFlow<Set<String>>(emptySet())

    /**
     * Wakes the watcher out of its poll delay. Conflated and non-blocking:
     * one nudge before the next tick is all it can usefully carry.
     */
    private val nudges = MutableSharedFlow<Unit>(extraBufferCapacity = 1)
    internal val nudge: SharedFlow<Unit> = nudges.asSharedFlow()

    /**
     * A call the user accepted from the notification, waiting for the screen
     * to pick it up.
     *
     * Answering has to happen where the call can then be heard, so the
     * notification's Answer opens the app rather than answering in place —
     * and this is how the id survives that trip. Replayed to one collector,
     * because the screen it is meant for may not exist yet when the tap
     * lands.
     */
    private val answerRequests = MutableSharedFlow<String>(replay = 1, extraBufferCapacity = 1)
    val answers: SharedFlow<String> = answerRequests.asSharedFlow()

    /**
     * The per-call token this app put in the ringing notification's Answer
     * intent, keyed by call id.
     *
     * MainActivity is exported, so any app on the phone can send it an
     * answer intent naming a call id — the id is known to whoever is
     * calling. The token is the thing an outsider cannot know: it travels
     * only inside this app's own PendingIntent, and an answer request is
     * honored solely when it carries the token minted for that call
     * (security review of mobile 0.0.16, finding 3).
     */
    private val answerTokens = MutableStateFlow<Map<String, String>>(emptyMap())

    /** Mints the answer token for [callId], replacing any earlier one. */
    internal fun mintAnswerToken(callId: String): String {
        val token = UUID.randomUUID().toString()
        answerTokens.update { it + (callId to token) }
        return token
    }

    /** [token] is the one minted for [callId]; anything else answers nothing. */
    fun validAnswerToken(callId: String, token: String?): Boolean =
        token != null && answerTokens.value[callId] == token

    /** The notification's Answer was tapped for [callId]. */
    fun requestAnswer(callId: String) {
        answerRequests.tryEmit(callId)
    }

    /** Poll the visor now rather than at the next tick — a call was just placed. */
    fun refresh() {
        nudges.tryEmit(Unit)
    }

    /** The request has been acted on; a later screen must not answer it again. */
    fun answerHandled() {
        answerRequests.resetReplayCache()
    }

    /**
     * Wait until [callId] is one of the ringing calls, or give up.
     *
     * The tap that carries an answer request can be the thing that starts the
     * app, so the call it names is routinely not in [state] yet — the first
     * poll that knows about it may still be in flight. Hence a wait rather
     * than a look.
     *
     * **Bounded, because the id may name a call that will never arrive.** A
     * notification outlives the process that posted it: kill the app mid-ring
     * and the ring stays on screen with nobody left to cancel it, so the tap
     * can land seconds or days after the call ended. An unbounded wait there
     * does not just miss one answer — it parks the collector that reads these
     * requests, and every later one queues behind it forever.
     *
     * [ANSWER_WAIT_MS] is generous against the two-second poll and still
     * short enough that a dead request clears while the user is looking at
     * the screen it failed to open.
     */
    suspend fun awaitRinging(callId: String, timeoutMs: Long = ANSWER_WAIT_MS): Boolean =
        withTimeoutOrNull(timeoutMs) {
            state.first { s -> s.ringing.any { it.callId == callId } }
        } != null

    /** How long [awaitRinging] gives a call to appear. */
    const val ANSWER_WAIT_MS = 15_000L

    /** The user ended [callId] — drop it now, confirm with the visor after. */
    fun endLocally(callId: String) {
        ended.update { it + callId }
        mutable.update { it.without(callId) }
        nudges.tryEmit(Unit)
    }

    /** The end never reached the visor: let the call come back on the next poll. */
    fun endFailed(callId: String) {
        ended.update { it - callId }
        nudges.tryEmit(Unit)
    }

    /**
     * The operator's names for public keys, from skychat's address book.
     *
     * Held here rather than fetched per screen because a call screen has to
     * name its peer the instant it appears — a name that arrives a second
     * later, after the user has already read a wall of hex, is not much of an
     * improvement. Refreshed by the watcher on the same tick as the calls.
     */
    private val names = MutableStateFlow<Map<String, String>>(emptyMap())

    /** The same names, for screens that offer a contact to pick. */
    val addressBook: StateFlow<Map<String, String>> = names.asStateFlow()

    internal fun setNames(book: Map<String, String>) {
        names.value = book.mapKeys { (pk, _) -> pk.lowercase() }
    }

    /**
     * What to call [pk]: the operator's name for it, else the shortened key.
     * The same order skychat uses for a notification title, so the two never
     * disagree about who called.
     */
    fun displayName(pk: String): String =
        names.value[pk.lowercase()]?.takeIf { it.isNotEmpty() } ?: VoiceCallWatcher.shortPk(pk)

    internal fun set(
        ringing: List<VoiceInvite>,
        dialing: List<OutgoingCall>,
        activeIds: List<String>,
    ) {
        // Ids the visor has stopped reporting have served their purpose and
        // leave the suppression set with it — kept any longer this would grow
        // for the life of the process.
        val reported = ringing.map { it.callId } + dialing.map { it.callId } + activeIds
        ended.update { it intersect reported.toSet() }
        // A token for a call the visor stopped reporting answers nothing.
        answerTokens.update { it.filterKeys { id -> id in reported.toSet() } }
        val hidden = ended.value
        mutable.update {
            it.copy(
                ringing = ringing.filterNot { call -> call.callId in hidden },
                dialing = dialing.filterNot { call -> call.callId in hidden },
                activeIds = activeIds.filterNot { id -> id in hidden },
            )
        }
    }

    internal fun clear() {
        ended.value = emptySet()
        mutable.update { VoiceCallState() }
    }
}

/** This state minus one call, whichever of the three lists it is in. */
private fun VoiceCallState.without(callId: String) = copy(
    ringing = ringing.filterNot { it.callId == callId },
    dialing = dialing.filterNot { it.callId == callId },
    activeIds = activeIds.filterNot { it == callId },
)

/**
 * Polls the visor for ringing and connected calls, and turns the answer into
 * the two things the phone owes a call: a notification you can answer from,
 * and — while connected — the service that lends the visor the microphone and
 * speaker.
 *
 * Polling rather than a subscription because that is the surface the visor
 * offers; at a two-second tick against a loopback API the cost is noise.
 */
internal class VoiceCallWatcher(context: Context) {

    private val app = context.applicationContext
    private val api = VisorApi.get(app)
    private val skychat = SkychatApi.get(app)
    private val notifications = NotificationManagerCompat.from(app)
    private var namesAt = 0L

    /**
     * The call the ringing notification is currently showing, if any.
     *
     * The watcher polls, so without this the notification was re-posted every
     * two seconds for the whole of a forty-five second ring. With the
     * full-screen intent granted that is not a redundant post — the platform
     * acts on it, and the call screen is raised again, and again, roughly
     * twenty times for one call. A caller who dialled once looked like a
     * caller who would not stop.
     */
    private var showing: String? = null

    fun watch(scope: CoroutineScope): Job = scope.launch(Dispatchers.IO) {
        ensureChannels(app)
        var wasInCall = false
        var wasWanted = false
        try {
            while (coroutineContext.isActive) {
                // Before the calls, so a name is already in hand when one
                // arrives — a call screen that shows hex and corrects itself a
                // moment later is barely better than one that never knew.
                refreshNames()
                val ringing = runCatching { api.voiceIncoming() }.getOrNull()
                val active = runCatching { api.voiceActive() }.getOrNull()
                val dialing = runCatching { api.voiceDialing() }.getOrNull().orEmpty()
                // A failed poll is left alone rather than reported as "no
                // calls": the visor restarting mid-call would otherwise cancel
                // a live call's notification and drop the audio service.
                if (ringing != null && active != null) {
                    VoiceCalls.set(ringing, dialing, active)
                    showRinging(ringing.firstOrNull())
                    val inCall = active.isNotEmpty()
                    // Up while a call is still being placed too: the
                    // microphone can only be claimed while the user is on
                    // screen, and a callee may answer after the phone is locked.
                    val wanted = inCall || dialing.any { !it.state.ended }
                    if (wanted && (!wasWanted || inCall != wasInCall)) {
                        VoiceCallService.start(app, connected = inCall)
                    } else if (!wanted && wasWanted) {
                        VoiceCallService.stop(app)
                    }
                    wasInCall = inCall
                    wasWanted = wanted
                }
                // The tick, unless something happened that the next answer
                // will be about. Hanging up nudges this so the visor is asked
                // straight away rather than up to a tick later — the screen
                // has already closed, and this is what makes the state behind
                // it catch up while the user is still looking at the phone.
                withTimeoutOrNull(POLL_MS) { VoiceCalls.nudge.first() }
            }
        } finally {
            // The core is going away, so the calls are too — leave nothing
            // ringing on screen and no service holding the microphone.
            VoiceCalls.clear()
            notifications.cancel(RINGING_NOTIFICATION_ID)
            showing = null
            if (wasWanted) VoiceCallService.stop(app)
        }
    }

    /**
     * Re-read the address book, rarely. Names change when a human edits one,
     * so polling it at the call rate would be a request every two seconds for
     * a file that changes twice a month.
     */
    private suspend fun refreshNames() {
        val now = System.currentTimeMillis()
        if (now - namesAt < NAMES_REFRESH_MS) return
        namesAt = now
        val url = SkychatProfile.baseUrl(SkychatProfile.DEFAULT_PORT)
        VoiceCalls.setNames(skychat.contacts(url))
    }

    /**
     * Put a ringing call in front of the user — as the call SCREEN, never as
     * something to read in a shade.
     *
     * With the app on screen there is nothing to do here: the UI draws the
     * call itself the moment [VoiceCalls] changes. With the app backgrounded
     * or closed, an app may not simply start an Activity — Android has
     * forbidden background activity launches since 10 — and the sanctioned
     * way to show a call is a **full-screen intent**: a notification whose
     * only job is to carry the Activity that replaces it. On an unlocked,
     * idle device the system launches that Activity directly and the
     * notification is never seen; if it cannot (the user is mid-gesture, or
     * has revoked the permission) it degrades to a heads-up banner, which is
     * the floor, not the design.
     */
    private fun showRinging(invite: VoiceInvite?) {
        if (invite == null || seen()) {
            if (showing != null) {
                notifications.cancel(RINGING_NOTIFICATION_ID)
                showing = null
            }
            return
        }
        // Once per call, not once per poll. Posting is what raises the call
        // screen, so re-posting an unchanged call re-raises it — see [showing].
        // A new call id is a new call and does get its own.
        if (invite.callId == showing) return
        showing = invite.callId
        if (!FullScreenCalls.isGranted(app)) {
            // The platform will accept the notification and drop the intent,
            // leaving a banner. Worth a line: it is the difference between
            // "the call screen is broken" and "this phone has not been asked".
            Log.i(TAG, "no full-screen-intent permission — the call arrives as a banner")
        }
        val screen = callScreenIntent(invite.callId, answer = false)
        val answer = callScreenIntent(invite.callId, answer = true, VoiceCalls.mintAnswerToken(invite.callId))
        val decline = PendingIntent.getBroadcast(
            app,
            1,
            Intent(app, VoiceCallReceiver::class.java)
                .setAction(VoiceCallReceiver.ACTION_DECLINE)
                .putExtra(VoiceCallReceiver.EXTRA_CALL_ID, invite.callId),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val caller = Person.Builder()
            .setName(VoiceCalls.displayName(invite.fromPk))
            .setImportant(true)
            .build()
        // CallStyle, not a plain notification with a category.
        //
        // The full-screen intent only takes the screen when the device is
        // locked or idle — while someone is USING the phone the platform
        // deliberately shows a notification instead, and no app overrides
        // that. So what it degrades to is not a detail, it is what an
        // incoming call looks like most of the time, and it was a line of
        // text with nothing to press: answering meant finding the app.
        //
        // CallStyle is what makes the platform treat it as a call rather than
        // as one more notification — ranked to the top, coloured, and exempt
        // from the bundling that had been folding it into an aggregate group
        // (measured: flags carried AUTOGROUP_SUMMARY and the key read
        // `g:Aggregate_AlertingSection`, which is the "only visible in the
        // dropdown" this fixes). It also carries Answer and Decline, so the
        // common case is answerable where it appears.
        val note = NotificationCompat.Builder(app, CHANNEL_RINGING)
            .setSmallIcon(R.drawable.skywire_logo)
            .setStyle(NotificationCompat.CallStyle.forIncomingCall(caller, decline, answer))
            .setCategory(NotificationCompat.CATEGORY_CALL)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setContentIntent(screen)
            .setFullScreenIntent(screen, true)
            .build()
        runCatching { notifications.notify(RINGING_NOTIFICATION_ID, note) }
            .onFailure { Log.w(TAG, "cannot raise the call screen", it) }
    }

    /**
     * Whether the user can see the app, which is what makes a ringing
     * notification redundant.
     *
     * "Started" is not "seen" while the phone is locked. A launch behind the
     * lock screen reaches onStart without anyone seeing a thing, and the
     * next poll then cancelled the notification — the only call UI a locked
     * phone had. Re-posting it re-fired the full-screen intent, so the
     * Activity flapped between start and stop. Behind the keyguard the
     * notification stays up until the call is answered or gone.
     */
    private fun seen(): Boolean {
        if (!AppVisibility.isForeground.value) return false
        val keyguard = app.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
        return keyguard?.isKeyguardLocked != true
    }

    /**
     * The call screen, optionally answering [callId] on arrival.
     *
     * Answer goes to the Activity rather than straight to the visor because a
     * call you accept needs somewhere to happen — the screen that carries the
     * audio controls and the hang-up. Decline is the one that does not (see
     * [VoiceCallReceiver]).
     *
     * Distinct request codes, or the two would collide as one PendingIntent
     * and Answer would arrive wearing Decline's extras.
     */
    private fun callScreenIntent(callId: String, answer: Boolean, answerToken: String? = null): PendingIntent {
        val intent = Intent(app, MainActivity::class.java)
            .setAction(if (answer) ACTION_ANSWER_CALL else Intent.ACTION_MAIN)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        if (answer) {
            intent.putExtra(VoiceCallReceiver.EXTRA_CALL_ID, callId)
            intent.putExtra(VoiceCallReceiver.EXTRA_ANSWER_TOKEN, answerToken)
        }
        return PendingIntent.getActivity(
            app,
            if (answer) 2 else 0,
            intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
    }

    companion object {
        private const val TAG = "SkywireVoice"

        /** MainActivity intent action meaning "answer the call in the extra". */
        const val ACTION_ANSWER_CALL = "com.skycoin.skywire.call.ANSWER"

        private const val POLL_MS = 2_000L
        private const val NAMES_REFRESH_MS = 30_000L
        const val RINGING_NOTIFICATION_ID = 2

        const val CHANNEL_RINGING = "call_incoming"
        const val CHANNEL_ONGOING = "call_ongoing"

        /**
         * Two channels because they are two different interruptions: a call
         * arriving has to break through (sound, heads-up), and a call in
         * progress must not make a sound at all.
         */
        fun ensureChannels(context: Context) {
            val manager =
                context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            // Called again when the language changes, which renames the channels.
            val text = AppLocale.localized(context)
            manager.createNotificationChannel(
                NotificationChannel(
                    CHANNEL_RINGING,
                    text.getString(R.string.call_channel_incoming),
                    NotificationManager.IMPORTANCE_HIGH,
                ),
            )
            manager.createNotificationChannel(
                NotificationChannel(
                    CHANNEL_ONGOING,
                    text.getString(R.string.call_channel_ongoing),
                    NotificationManager.IMPORTANCE_LOW,
                ),
            )
        }

        /** `03ab…c9d1` — a 66-character key is not a caller ID. */
        fun shortPk(pk: String): String =
            if (pk.length <= 12) pk else pk.take(6) + "…" + pk.takeLast(4)
    }
}
