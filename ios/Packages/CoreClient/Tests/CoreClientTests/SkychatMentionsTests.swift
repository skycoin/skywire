@testable import CoreClient
import XCTest

/// Group mentions as desktop visors write them since #6367: "@" and a whole key in hex
/// (Android: ChatMentionsTest).
final class SkychatMentionsTests: XCTestCase {
    private let me = "02" + String(repeating: "a", count: 64)
    private let bob = "03" + String(repeating: "b", count: 64)

    func testMentionsAreFoundAndNamed() {
        let body = "hi @\(bob) and @\(me.uppercased())!"
        XCTAssertEqual(Skychat.mentions(in: body).map(\.pk), [bob, me])
        XCTAssertTrue(Skychat.mentionsKey(body, pk: me))
        XCTAssertEqual(Skychat.mentionsNamed(body) { $0 == bob ? "Bob" : "Me" }, "hi @Bob and @Me!")
        XCTAssertEqual(Skychat.mentionText(bob.uppercased()), "@" + bob)
    }

    func testNotAMentionWithoutAWholeKey() {
        let found = Skychat.mentions(in: "@\(bob)c is longer, @02abc is short, mail@\(bob)")
        XCTAssertEqual(found.map(\.pk), [bob])
        XCTAssertFalse(Skychat.mentionsKey("@04" + String(repeating: "a", count: 64), pk: "04" + String(repeating: "a", count: 64)))
    }

    func testTheQueryTypedAfterAnAt() {
        XCTAssertEqual(Skychat.mentionQuery(in: "hi @bo", cursor: 6)?.query, "bo")
        XCTAssertEqual(Skychat.mentionQuery(in: "hi @bo", cursor: 6)?.at, 3)
        XCTAssertEqual(Skychat.mentionQuery(in: "@", cursor: 1)?.query, "")
        XCTAssertNil(Skychat.mentionQuery(in: "mail@bo", cursor: 7))
        XCTAssertNil(Skychat.mentionQuery(in: "hi @bob there", cursor: 13))
        XCTAssertNil(Skychat.mentionQuery(in: "@\(bob)", cursor: 67))
    }
}
