import CoreClient
import os
import UIKit
import UserNotifications

/// The phone as a sink for the visor's notification hub (Android:
/// core/NotificationBridge.kt). The hub is the visor's, not any one app's: an
/// app publishes a notification and stops caring, and the hub hands it to
/// whichever sink can reach the user, here a subscribed host app. Everything
/// known about a notification is what the hub sends: the app, a title, a
/// body, an optional tag.
///
/// Nothing here is per feature. A notification that does not exist yet needs
/// one publish on the Go side and no change in this file; `presentation`
/// only gives the apps we know a label and a volume.
///
/// Runs whenever the core is connected, whichever screen is up. With the core
/// in this process, that is while the app runs (in the foreground or briefly
/// in the background): the proxy for the device, where the core in the
/// packet-tunnel extension keeps receiving while the app is suspended (Lane D).
///
/// Also skychat's unread count: the Chat tab's badge and the app icon's.
@MainActor
final class NotificationBridge: NSObject, ObservableObject {
    static let shared = NotificationBridge()

    /// skychat's unread estimate; nil when unknown (no badge beats a wrong one).
    @Published private(set) var unread: Int?

    /// The hub keeps no backlog, so a dropped stream is reopened promptly:
    /// anything published while it is down is gone.
    static let retryInterval: Duration = .seconds(2)
    static let unreadInterval: Duration = .seconds(10)

    private let center = UNUserNotificationCenter.current()
    /// skychat's own API while the core is connected (the unread count, and
    /// the focus the app clears when it leaves the foreground).
    private var skychat: SkychatClient?
    private let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "skywire", category: "notify")

    private override init() {
        super.init()
        // Before the app finishes launching, so a tap that launched it is
        // delivered here.
        center.delegate = self
    }

    /// Asks once whether notifications may be shown, at the first Connect as
    /// Android asks for POST_NOTIFICATIONS there. The core runs either way.
    func requestAuthorization() {
        Task {
            do {
                _ = try await center.requestAuthorization(options: [.alert, .sound, .badge])
            } catch {
                log.error("notification permission request failed: \(error.localizedDescription, privacy: .public)")
            }
        }
    }

    /// Reads the hub and skychat's unread count for as long as the core is
    /// connected (SwiftUI's `.task(id: app.connected)` ends it).
    func run(_ app: AppModel) async {
        guard app.connected else {
            setUnread(nil)
            return
        }
        async let hub: Void = readHub(app)
        async let badge: Void = pollUnread(app)
        _ = await (hub, badge)
    }

    private func readHub(_ app: AppModel) async {
        while !Task.isCancelled {
            do {
                let events = try await app.client.notifications()
                logOpened()
                for try await event in events {
                    post(event)
                }
                log.notice("notification stream ended")
            } catch is CancellationError {
                return
            } catch {
                if app.handle(error) { return }
                log.notice("notification stream failed: \(error.localizedDescription, privacy: .public)")
            }
            do {
                try await Task.sleep(for: Self.retryInterval)
            } catch {
                return
            }
        }
    }

    /// The permission alongside "open", for reading a run's log back. Its
    /// own task: the settings call can wait until the system's permission
    /// prompt has been shown (minutes on a fresh Simulator, G3), and the
    /// stream must be read from the moment it opens.
    private func logOpened() {
        Task { [center, log] in
            let allowed = await center.notificationSettings().authorizationStatus
            log.notice("notification stream open (permission: \(allowed.rawValue, privacy: .public))")
        }
    }

    /// The app left the foreground: nothing is on screen any more. Said at
    /// once rather than left to the chat's focus lease, whose next refresh may
    /// not run before the app is suspended. Runs in the app's background grace
    /// (AppModel.enteredBackground).
    func appLeft() {
        guard let skychat else { return }
        Task { [log] in
            await skychat.clearFocus()
            log.notice("told skychat nothing is on screen")
        }
    }

    private func pollUnread(_ app: AppModel) async {
        defer { skychat = nil }
        while !Task.isCancelled {
            if skychat == nil, let state = try? await app.client.app(SkychatProfile.app) {
                let origin = SkychatProfile.origin(port: SkychatProfile.listenPort(state.args))
                // The secret read per request, not kept: a rotated one
                // (ChatRepository rewrites the gate's file) must not leave this
                // asking with the old.
                skychat = SkychatClient(transport: LoopbackTransport(origin: origin)) {
                    try SecretStore.app().password(.skychatPassword)
                }
            }
            // The chat screens' own count while they follow skychat, so the badge matches the
            // rows. skychat's estimate counts every inbound message.
            if ChatRepository.shared.conn.ready {
                setUnread(ChatRepository.shared.totalUnread)
            } else if let skychat {
                setUnread(await skychat.unread())
            }
            do {
                try await Task.sleep(for: Self.unreadInterval)
            } catch {
                return
            }
        }
    }

    private func setUnread(_ count: Int?) {
        guard count != unread else { return }
        unread = count
        center.setBadgeCount(count ?? 0, withCompletionHandler: nil)
    }

    /// Takes down a conversation's notification once it is open in the app,
    /// so it does not wait for a tap to say what was already read.
    static func clearChat(_ thread: String) {
        let ids = Set([thread, thread.lowercased()]).map { "\(SkychatProfile.app):\($0)" }
        UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: ids)
    }

    /// Takes down the new-mail notifications for the message ids `gone` says are read or deleted.
    static func clearMail(_ gone: @escaping @Sendable (String) -> Bool) {
        let prefix = "\(MailProfile.app):"
        // The handler runs off the main thread, so it must not take this type's isolation.
        UNUserNotificationCenter.current().getDeliveredNotifications { @Sendable delivered in
            let ids = delivered.map(\.request.identifier).filter { $0.hasPrefix(prefix) && gone(String($0.dropFirst(prefix.count))) }
            if !ids.isEmpty { UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: ids) }
        }
    }

    private func post(_ event: NotifyEvent) {
        if event.app == SkychatProfile.app && !Self.chatAllows(event, ChatRepository.shared.store.notif) { return }
        let style = Self.presentation(of: event.app)
        let content = UNMutableNotificationContent()
        let title = Self.shownTitle(event, groupName: ChatRepository.shared.groupInfo(event.tag)?.name)
        content.title = title.isEmpty ? style.label : title
        content.body = Self.shownBody(event, ChatRepository.shared.store.notif)
        content.sound = style.sound ? .default : nil
        content.interruptionLevel = style.level
        content.userInfo = ["app": event.app, "tag": event.tag]
        // The publisher's tag is its own "this again" (a conversation, a
        // market). The same identifier replaces the notification before it,
        // as Android's tag does, and it groups the thread in the list;
        // namespacing by app keeps two apps' tags apart. Untagged ones stack.
        let key = event.tag.isEmpty ? nil : "\(event.app):\(event.tag)"
        content.threadIdentifier = key ?? event.app
        let request = UNNotificationRequest(identifier: key ?? UUID().uuidString, content: content, trigger: nil)
        center.add(request) { [log] error in
            if let error {
                log.error("cannot post a notification from \(event.app, privacy: .public): \(error.localizedDescription, privacy: .public)")
            } else {
                log.info("posted a notification from \(event.app, privacy: .public)\(key == nil ? "" : " (tagged)", privacy: .public)")
            }
        }
    }

    /// The chat's own notification settings, which only this side can apply:
    /// skychat publishes whenever no screen shows the thread, and the tag is
    /// the conversation (a key, a group id, or `join:<group>` for a join request).
    static func chatAllows(_ event: NotifyEvent, _ prefs: NotifPrefs) -> Bool {
        guard prefs.enabled else { return false }
        let thread = event.tag.lowercased()
        if thread.isEmpty || thread.hasPrefix("join:") { return true }
        return !prefs.isMuted(event.tag)
    }

    /// SkyChat titles these in English (group.go scanPendingJoins and deliverGroupMessages, skychat.go
    /// onChatEvent). A group post is tagged with the group's id, and `groupName` is that group's name.
    static func shownTitle(_ event: NotifyEvent, groupName: String? = nil) -> String {
        guard event.app == SkychatProfile.app else { return event.title }
        return switch event.title {
        case "Group join request": L10n.text("chat_notif_join_request")
        case "Message request": L10n.text("chat_notif_message_request")
        case "Group message":
            if let groupName, !groupName.trimmingCharacters(in: .whitespaces).isEmpty { groupName } else { L10n.text("chat_notif_group_message") }
        default: event.title
        }
    }

    /// A message's text, or a plain "new message" with previews off. A missed call and a join
    /// request arrive in English (voice_missed.go callRecordText, group.go scanPendingJoins), as do
    /// SkyMail's empty subject (notify.go) and SkyDEX's market state (skydex-client.go Dial).
    static func shownBody(_ event: NotifyEvent, _ prefs: NotifPrefs) -> String {
        switch event.app {
        case MailProfile.app: return event.body == "(no subject)" ? L10n.text("mail_no_subject") : event.body
        case SkydexProfile.app:
            return localizeDexBody(
                event.body,
                unreachable: { L10n.format("dex_notif_market_unreachable", $0) },
                connected: { L10n.format("dex_notif_market_connected", $0) },
                stopped: L10n.text("dex_notif_stopped")
            )
        case SkychatProfile.app: break
        default: return event.body
        }
        if let missed = localizeMissedCall(event.body, missed: L10n.text("call_missed_title")) { return missed }
        if event.tag.hasPrefix("join:"), let waiting = joinWaiting(event.body) {
            return L10n.format("chat_notif_join_waiting", waiting.count, waiting.group)
        }
        let message = !event.tag.isEmpty && !event.tag.hasPrefix("join:") && !event.body.hasPrefix("📞")
        guard message else { return event.body }
        if !prefs.preview { return L10n.text("chat_notif_new_message") }
        let file = localizeFileBody(event.body, voice: L10n.text("chat_voice_message"), video: L10n.text("chat_video_message"))
        return localizeInviteBody(file, named: { L10n.format("chat_notif_invite_named", $0) }, unnamed: L10n.text("chat_notif_invite"))
    }

    /// A group invite in the app's language. SkyChat names an invite link by its group before it cuts
    /// the body (osnotify.go inviteNotice): "🔗 Invite to “<name>”", or "🔗 Group invite".
    static func localizeInviteBody(_ body: String, named: (String) -> String, unnamed: String) -> String {
        var out = ""
        var rest = Substring(body)
        while let start = rest.range(of: "🔗 Invite to “"), let end = rest[start.upperBound...].firstIndex(of: "”") {
            out += rest[..<start.lowerBound] + "🔗 " + named(String(rest[start.upperBound..<end]))
            rest = rest[rest.index(after: end)...]
        }
        return (out + rest).replacingOccurrences(of: "🔗 Group invite", with: "🔗 " + unnamed)
    }

    /// A missed call in the app's language. skychat writes "📞 Missed call", and "<name>: 📞 Missed call"
    /// for a caller approval holds back (voice_missed.go recordCall). Nil for anything else.
    static func localizeMissedCall(_ body: String, missed: String) -> String? {
        let text = "📞 Missed call"
        guard body.hasSuffix(text) else { return nil }
        return String(body.dropLast(text.count)) + "📞 " + missed
    }

    /// A SkyDEX notification in the app's language; anything it does not know stays as written.
    static func localizeDexBody(_ body: String, unreachable: (String) -> String, connected: (String) -> String, stopped: String) -> String {
        func market(_ prefix: String) -> String? {
            body.hasPrefix(prefix) && body.count > prefix.count ? String(body.dropFirst(prefix.count)) : nil
        }
        if let pk = market("Could not reach market ") { return unreachable(pk) }
        if let pk = market("Connected to market ") { return connected(pk) }
        return body == "Trading client stopped unexpectedly" ? stopped : body
    }

    /// A body with its file named the way the chat names it. SkyChat writes "📎 <name>" in a group and
    /// "📎 <Kind>: <name>" in a chat (osnotify.go fileKindLabel); a recorded clip is voice-<stamp> or video-<stamp>.
    static func localizeFileBody(_ body: String, voice: String, video: String) -> String {
        let kind = "(?:Audio: |Video: |File: )?"
        let clip = "-(?:sq-)?\\d\\S*"
        var out = body
        for (name, label) in [("voice", "🎤 " + voice), ("video", "📹 " + video)] {
            out = out.replacingOccurrences(
                of: "📎 " + kind + name + clip, with: NSRegularExpression.escapedTemplate(for: label),
                options: [.regularExpression, .caseInsensitive]
            )
        }
        return out.replacingOccurrences(of: "📎 (?:Image|Video|Audio|PDF|Archive|Document|File): ", with: "📎 ", options: .regularExpression)
    }

    /// The parts of "<n> waiting to join <group name>".
    private static func joinWaiting(_ body: String) -> (count: Int, group: String)? {
        let marker = " waiting to join "
        guard let at = body.range(of: marker), let count = Int(body[..<at.lowerBound]) else { return nil }
        return (count, String(body[at.upperBound...]))
    }

    /// How one app's notifications are presented. An unknown app is never
    /// dropped: it is named after itself, at the default volume.
    static func presentation(of app: String) -> (label: String, sound: Bool, level: UNNotificationInterruptionLevel) {
        switch app {
        // A message from a person interrupts: that is what a chat is.
        case SkychatProfile.app: (L10n.text("app_skychat"), true, .active)
        case SkydexProfile.app: ("SkyDEX", true, .active)
        case MailProfile.app: (L10n.text("app_skymail"), true, .active)
        // The visor's own events (transports, reachability, updates):
        // informational, and quieter than a message.
        case "visor", "":
            (L10n.text("app_name"), false, .passive)
        default: (app, true, .active)
        }
    }
}

extension NotificationBridge: UNUserNotificationCenterDelegate {
    /// In the foreground too: the chat shows no notifications of its own, and
    /// skychat already holds back the ones for the conversation on screen.
    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        completionHandler([.banner, .list, .sound])
    }

    /// A tapped skychat notification opens its conversation, a mail one its message.
    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse,
        withCompletionHandler completionHandler: @escaping () -> Void
    ) {
        let info = response.notification.request.content.userInfo
        let app = info["app"] as? String ?? ""
        let tag = info["tag"] as? String ?? ""
        Task { @MainActor in
            if app == SkychatProfile.app {
                ChatRouter.shared.openConversation(tag: tag)
            } else if app == MailProfile.app {
                // The visor tags a mail notification with the message's id.
                MailRouter.shared.open(id: tag)
            }
        }
        completionHandler()
    }
}
