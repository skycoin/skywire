@testable import Skywire
import XCTest

/// SkyVPN offers the core log once a running core has not answered for a minute (Android: VpnScreen).
final class VpnCoreWaitTests: XCTestCase {
    func testTheLogIsOfferedOnlyAfterAMinuteOfSilence() {
        let start = Date(timeIntervalSince1970: 1_800_000_000)
        XCTAssertFalse(VpnView.coreStuck(waitingSince: nil, now: start))
        XCTAssertFalse(VpnView.coreStuck(waitingSince: start, now: start.addingTimeInterval(59)))
        XCTAssertTrue(VpnView.coreStuck(waitingSince: start, now: start.addingTimeInterval(61)))
    }
}
