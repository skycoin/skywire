@testable import Skywire
import XCTest

/// Chat state the visor now keeps for every UI: the contact book (#6334) and the mutes (#6357)
/// (Android: ChatContactsBookTest, ChatMuteSyncTest).
@MainActor
final class ChatVisorSyncTests: XCTestCase {
    private let a = "02" + String(repeating: "a", count: 64)
    private let b = "03" + String(repeating: "b", count: 64)
    private let c = "02" + String(repeating: "c", count: 64)

    func testAContactSavedOnTheDashboardShowsInChat() {
        XCTAssertEqual(ChatRepository.contactsFromBook([a], book: [a, b]), [a, b])
    }

    func testAContactRemovedOnTheDashboardLeavesChat() {
        XCTAssertEqual(ChatRepository.contactsFromBook([a, b], book: [b]), [b])
    }

    func testKeysAreLowerCasedAndAnythingElseIsSkipped() {
        XCTAssertEqual(ChatRepository.contactsFromBook([], book: [c.uppercased(), "not a key", ""]), [c])
    }
}
