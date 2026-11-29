import Combine
import CoreBridge
import CoreClient
import Foundation
import os
import UIKit

/// The app's model of the core: its lifecycle, whether its local API is up,
/// the session, and the user's Connect. Every screen reads it; only it starts
/// and stops the core. The Swift side of Android's SkywireCoreService plus the
/// connect half of HomeViewModel.
@MainActor
final class AppModel: ObservableObject {
    @Published private(set) var coreState: CoreState = .stopped
    /// The local API has answered /api/ping since the core last came up.
    @Published private(set) var apiUp = false
    /// Since when a running core's API has not answered; nil while it answers or the core is not running.
    @Published private(set) var apiWaitSince: Date?
    /// A Connect, Disconnect or restart is in progress.
    @Published private(set) var busy = false
    /// Why the last of those failed, in the core's words.
    @Published private(set) var lastError: String?
    /// The visor's public key, read from the config on disk, so it is known
    /// before the core runs and right after an operation took it down.
    @Published private(set) var publicKey: String?
    /// The process's phys_footprint (Footprint), refreshed once a minute.
    @Published private(set) var footprint: UInt64?
    /// The next start's number while a failed core waits to start again (Android: CoreState.Restarting).
    @Published private(set) var restartAttempt: Int?
    /// A start held back: mobile data is off and the phone is on no unmetered network. Android's
    /// service waits the same way, in its Starting state.
    @Published private(set) var heldForWifi = false

    /// The core runs and its API answers.
    var connected: Bool { coreState == .running && apiUp }
    /// On the way up: the core is starting, running with its API not yet answering, or failed and
    /// waiting to start again.
    var connecting: Bool { coreState == .starting || (coreState == .running && !apiUp) || restartAttempt != nil }

    /// What Home says about the network under the core.
    var standing: NetworkStanding {
        NetworkStanding(
            coreOn: coreState == .starting || coreState == .running || restartAttempt != nil || heldForWifi,
            connected: connected, online: internet.online, metered: internet.metered == true,
            useMobileData: settings.useMobileData, asked: settings.mobileDataAsked
        )
    }

    private var networkAllowed: Bool {
        NetworkStanding.startAllowed(metered: internet.metered, useMobileData: settings.useMobileData)
    }

    let internet = Internet()
    private var internetWatch: AnyCancellable?
    let settings: AppSettings
    let client: CoreClient
    let log: CoreLog
    let paths: CorePaths
    let vault: ConfigVault
    private let host: any CoreHost
    private let network: NetworkWatcher
    private let footprintLog = Logger(subsystem: Bundle.main.bundleIdentifier ?? "skywire", category: "footprint")
    private let lifecycleLog = Logger(subsystem: Bundle.main.bundleIdentifier ?? "skywire", category: "lifecycle")
    /// The background grace in progress, if any (see `enteredBackground`).
    private var backgroundTask = UIBackgroundTaskIdentifier.invalid
    private var launched = false
    /// The account reset is tried once per process, as on Android: a second
    /// rejection means something else is wrong, and a loop would hide it.
    private var accountResetTried = false
    private var restarts = CoreRestarts()
    private var restartWait: Task<Void, Never>?

    init(host: any CoreHost, client: CoreClient, settings: AppSettings, log: CoreLog, paths: CorePaths, vault: ConfigVault) {
        self.host = host
        self.client = client
        self.settings = settings
        self.log = log
        self.paths = paths
        self.vault = vault
        network = NetworkWatcher(client: client)
    }

    /// The app's model, with the core where `CoreHostChoice` says: in the
    /// packet-tunnel extension, its data in the App Group container, or in this
    /// process under Application Support. Its API password is in the Keychain.
    static func inApp() -> AppModel {
        let log = CoreLog()
        // Before any start, so the core's first lines reach the log.
        CoreBridge.shared.setLogSink(log.sink)
        let settings = AppSettings()
        let secrets = SecretStore.app()
        let client = CoreClient(transport: LoopbackTransport(origin: ConfigProfile.apiOrigin)) {
            try secrets.password(.apiPassword)
        }
        let group = Bundle.main.object(forInfoDictionaryKey: "SkywireAppGroup") as? String
        let host: any CoreHost
        let paths: CorePaths
        if CoreHostChoice.current() == .tunnel, let group, let shared = CorePaths.appGroup(group) {
            paths = shared
            host = TunnelCoreHost(paths: paths, secrets: secrets, providerBundleID: tunnelBundleID) { settings.profileSettings }
        } else {
            paths = CorePaths.appSupport()
            host = InAppCoreHost(paths: paths, secrets: secrets) { settings.profileSettings }
        }
        return AppModel(host: host, client: client, settings: settings, log: log, paths: paths,
                        vault: ConfigVault(paths: paths, secrets: secrets))
    }

    /// The packet-tunnel extension's bundle ID (the project's PacketTunnel target).
    nonisolated static var tunnelBundleID: String {
        (Bundle.main.bundleIdentifier ?? "com.skycoin.skywire") + ".tunnel"
    }

    /// Starts the model's loops once, and connects if the user left the core
    /// connected.
    func launch() {
        // Under XCTest the app is only the host of SkywireAppTests: it must not
        // start a core, which would take 127.0.0.1:8000 from CoreBridgeTests.
        guard !launched, ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] == nil else { return }
        launched = true
        publicKey = readPublicKey()
        internet.start()
        internetWatch = internet.objectWillChange.sink { [weak self] in
            self?.objectWillChange.send()
            // The change lands after this call returns.
            Task { @MainActor in self?.startIfReleased() }
        }
        Task { [weak self, host] in
            for await state in host.state {
                guard let self else { return }
                self.coreStateChanged(state)
            }
        }
        Task { [weak self] in
            while let self {
                self.refreshFootprint()
                try? await Task.sleep(for: .seconds(60))
            }
        }
        if settings.wantsConnected {
            connect()
        } else {
            // A plaintext left by a core that never stopped cleanly (the app died under it).
            sealIfAsked()
        }
    }

    func connect() {
        settings.wantsConnected = true
        cancelRestart()
        restarts.connected()
        start()
    }

    /// Starts the core, or holds the start until the network may be used.
    private func start() {
        heldForWifi = !networkAllowed
        guard !heldForWifi else {
            lastError = nil
            return
        }
        perform { [host] in try await host.start() }
    }

    /// The network or the user's choice changed: a held start goes ahead once it may.
    private func startIfReleased() {
        guard heldForWifi, networkAllowed, settings.wantsConnected else { return }
        start()
    }

    /// Starts the core again after work that stopped it, through the same gate as a Connect.
    private func resume() async throws {
        heldForWifi = !networkAllowed
        if !heldForWifi { try await host.start() }
    }

    func disconnect() {
        settings.wantsConnected = false
        heldForWifi = false
        cancelRestart()
        perform { [host] in try await host.stop() }
        sealAfterStop = true
    }

    /// Saves the mobile data choice. A core that is on restarts to read a changed one (Android:
    /// MobileData.choose), and a held start goes ahead when the answer allows it.
    func chooseMobileData(_ allowed: Bool) {
        let was = settings.useMobileData
        settings.useMobileData = allowed
        settings.mobileDataAsked = true
        objectWillChange.send()
        if heldForWifi {
            startIfReleased()
        } else if was != allowed {
            applyPinnedSettingNow()
        }
    }

    /// Runs an identity change with the core stopped, then starts it again if it ran (Android:
    /// SettingsViewModel.identityAction). The error is the caller's to show.
    func changeIdentity(_ change: @escaping @Sendable () async throws -> Void) async throws {
        let wasRunning = coreState != .stopped && coreState != .failed
        busy = true
        defer { busy = false }
        if wasRunning { try await host.stop() }
        do {
            try await change()
        } catch {
            if wasRunning { try? await host.start() }
            throw error
        }
        // The client's cached key belongs to a visor that no longer exists.
        await client.forgetIdentity()
        publicKey = readPublicKey()
        if wasRunning {
            try await resume()
        } else {
            try vault.seal(enabled: settings.configEncrypted)
        }
    }

    /// Runs `work` with the core stopped, as a backup needs, then starts it again if it ran.
    func withCoreStopped<T: Sendable>(_ work: @escaping @Sendable () async throws -> T) async throws -> T {
        let wasRunning = coreState != .stopped && coreState != .failed
        busy = true
        defer { busy = false }
        if wasRunning { try await host.stop() }
        let result: T
        do {
            result = try await work()
        } catch {
            if wasRunning { try? await host.start() }
            throw error
        }
        if wasRunning { try await resume() }
        return result
    }

    /// Seals the config when the user asked for it and the core is down.
    private func sealIfAsked(coreStopped: Bool = false) {
        guard settings.configEncrypted, coreStopped || coreState == .stopped || coreState == .failed else { return }
        do {
            try vault.seal(enabled: true)
        } catch {
            lastError = error.localizedDescription
        }
    }

    /// Set by Disconnect, so the config is sealed once that stop has finished.
    private var sealAfterStop = false

    /// Stops the core and starts it again. The start re-applies the profile,
    /// so this is also how a pinned setting (log level, Fleet) takes effect.
    func restartCore() {
        guard networkAllowed else {
            // Android's restart passes the same gate as a start: the core stops and waits.
            heldForWifi = true
            perform { [host] in try await host.stop() }
            return
        }
        perform { [host] in try await host.restart() }
    }

    /// A pinned setting changed: restart the core if it runs, so the change
    /// applies now (Android does the same for the log level and Fleet).
    func applyPinnedSettingNow() {
        guard coreState == .running || coreState == .starting else { return }
        restartCore()
    }

    /// vpn-client's argv through `change`, written only when it differs: an args PUT restarts
    /// the app when it runs. The profile pins the same at the next start.
    func rewriteVpnArgs(_ change: ([String]) -> [String]) async throws {
        let current = try await client.app(VpnProfile.app).args
        let next = change(current)
        if next != current {
            _ = try await client.updateApp(VpnProfile.app, args: AppArgs.join(next))
        }
    }

    /// Left for the background with the core running: asks iOS for the
    /// standard background grace (about 30 s), so the core keeps receiving
    /// for that long and a message that arrives just after the user switched
    /// away still becomes a notification. After it iOS suspends the app, and
    /// the in-process core with it; receiving while suspended is the
    /// packet-tunnel extension's (Lane D), where the core outlives the app.
    /// G3 found the app suspended 5 s after the home gesture without this.
    func enteredBackground() {
        guard backgroundTask == .invalid, coreState == .running else { return }
        backgroundTask = UIApplication.shared.beginBackgroundTask(withName: "Skywire core") { [weak self] in
            self?.endBackgroundGrace(expired: true)
        }
        // The time left is not known yet here (UIKit reports no limit until
        // the app is fully in the background), so the log says how long the
        // grace lasted when it ends instead.
        graceBegan = .now
        lifecycleLog.notice("background grace began")
    }

    /// Ends the grace: back in the foreground, or iOS called time.
    func endBackgroundGrace(expired: Bool = false) {
        guard backgroundTask != .invalid else { return }
        UIApplication.shared.endBackgroundTask(backgroundTask)
        backgroundTask = .invalid
        let lasted = graceBegan.map { ContinuousClock.now - $0 } ?? .zero
        let seconds = Double(lasted.components.seconds) + Double(lasted.components.attoseconds) / 1e18
        lifecycleLog.notice("background grace \(expired ? "expired" : "ended", privacy: .public) after \(seconds, format: .fixed(precision: 1), privacy: .public) s")
    }

    private var graceBegan: ContinuousClock.Instant?

    /// Back in the foreground: the footprint on screen is minutes old, and a
    /// Simulator app that was suspended may have missed a state change.
    func becameActive() {
        endBackgroundGrace()
        refreshFootprint()
        if coreState == .running, !apiUp {
            Task { await waitForAPI() }
        }
    }

    /// Hands a failed call's error to the one place that can act on it: a
    /// rejected password is recovered here, anything else is the caller's.
    /// Returns whether it was handled.
    @discardableResult
    func handle(_ error: any Error) -> Bool {
        guard case CoreClientError.authFailed = error else { return false }
        resetAccount(after: error)
        return true
    }

    private func coreStateChanged(_ state: CoreState) {
        let wasRunning = coreState == .running
        coreState = state
        if state == .failed { scheduleRestart() }
        if state != .running {
            apiUp = false
            apiWaitSince = nil
            network.stop()
        } else if !wasRunning {
            publicKey = readPublicKey()
            apiWaitSince = Date()
            Task { await waitForAPI() }
        }
    }

    /// A core that failed while the user wants it connected starts again after a wait, as
    /// Android's service starts a visor that exited.
    private func scheduleRestart() {
        guard restartWait == nil, settings.wantsConnected else { return }
        let wait = restarts.failed()
        restartAttempt = restarts.next
        lifecycleLog.notice("core failed; start \(self.restarts.next, privacy: .public) in \(String(describing: wait), privacy: .public)")
        restartWait = Task { [weak self] in
            try? await Task.sleep(for: wait)
            guard !Task.isCancelled, let self else { return }
            self.restartWait = nil
            self.restartAttempt = nil
            guard self.settings.wantsConnected, self.coreState == .failed else { return }
            await self.restartFailedCore()
        }
    }

    private func restartFailedCore() async {
        guard networkAllowed else {
            heldForWifi = true
            return
        }
        restarts.starting()
        busy = true
        lastError = nil
        defer { busy = false }
        do {
            try await host.start()
        } catch {
            lastError = error.localizedDescription
            // A config that cannot be written is not tried again, as on Android: only the core's failure is.
            if error is CoreError { scheduleRestart() }
        }
    }

    private func cancelRestart() {
        restartWait?.cancel()
        restartWait = nil
        restartAttempt = nil
    }

    /// Pings until the API answers (a start returns once it is up, but the
    /// core also restarts itself through its API), then makes sure there is a
    /// session, so the first screen that asks has one.
    private func waitForAPI() async {
        while coreState == .running, !apiUp {
            if await client.ping() {
                apiUp = true
                apiWaitSince = nil
                break
            }
            try? await Task.sleep(for: .milliseconds(700))
        }
        guard apiUp else { return }
        do {
            try await client.ensureSession()
        } catch {
            if !handle(error) {
                lastError = error.localizedDescription
            }
        }
        if coreState == .running { network.start() }
    }

    /// The Keychain's password no longer opens users.db (the Keychain lost
    /// its item under a surviving data dir). Stop, drop users.db, start: the
    /// login then creates the account with the current password.
    private func resetAccount(after error: any Error) {
        guard !accountResetTried else {
            lastError = error.localizedDescription
            return
        }
        accountResetTried = true
        perform { [host] in
            try await host.stop()
            try await host.resetAccount()
            try await host.start()
        }
    }

    private func perform(_ operation: @escaping @Sendable () async throws -> Void) {
        busy = true
        lastError = nil
        Task {
            var finished = false
            do {
                try await operation()
                finished = true
            } catch {
                // A start that Disconnect aborted fails with "stopped while
                // starting": the user's doing, not an error to show. It returns
                // while the stop still closes the core, so the state can read stopping.
                let aborted = !settings.wantsConnected && (error as? CoreError)?.isStoppedWhileStarting == true
                if !aborted && (settings.wantsConnected || CoreBridge.shared.state != .stopped) {
                    lastError = error.localizedDescription
                }
            }
            publicKey = readPublicKey()
            busy = false
            if sealAfterStop {
                sealAfterStop = false
                // The stop has finished; coreState may read "stopping" until its next 250 ms poll.
                if finished { sealIfAsked(coreStopped: true) }
            }
        }
    }

    private func refreshFootprint() {
        footprint = Footprint.current()
        // Into the unified log as well, so a measurement run can be read back
        // afterwards (`log show`), as the M1 gauge did.
        if let footprint {
            let mib = Double(footprint) / 1_048_576
            let core = coreState.description
            footprintLog.notice("phys_footprint \(mib, format: .fixed(precision: 1), privacy: .public) MiB, core \(core, privacy: .public)")
        }
    }

    /// `pk` from the config, sealed or not, or nil before the first start.
    private func readPublicKey() -> String? {
        guard let text = try? vault.readText(),
              let config = try? JSONSerialization.jsonObject(with: Data(text.utf8)) as? [String: Any],
              let pk = config["pk"] as? String, !pk.isEmpty
        else { return nil }
        return pk
    }
}

extension SecretStore {
    /// The app's store: the bundle's service name and the Keychain access
    /// group the xcconfig names (Info.plist `SkywireKeychainGroup`).
    static func app() -> SecretStore {
        let bundle = Bundle.main
        let group = (bundle.object(forInfoDictionaryKey: "SkywireKeychainGroup") as? String).flatMap { $0.isEmpty ? nil : $0 }
        return SecretStore(service: "\(bundle.bundleIdentifier ?? "com.skycoin.skywire").core", accessGroup: group)
    }
}
