import CoreClient
@testable import Skywire
import XCTest

/// Group mentions in the chat: shown as "@name", sent as "@" and the whole key (#6367, #6368)
/// (Android: ChatMentionsTest, ChatMentionTransformationTest).
@MainActor
final class ChatMentionsTests: XCTestCase {
    private let bob = "03" + String(repeating: "b", count: 64)
    private let bobby = "02" + String(repeating: "c", count: 64)

    func testPickedNamesAreSentAsKeys() {
        let picks = ["@Bob": bob, "@Bobby": bobby, "@Pixel Phone": bobby]
        XCTAssertEqual(ChatText.mentionWire("hi @Bob and @Bobby!", picks: picks), "hi @\(bob) and @\(bobby)!")
        XCTAssertEqual(ChatText.mentionWire("@Pixel Phone welcome", picks: picks), "@\(bobby) welcome")
        // Not a pick: inside a word, or a longer name typed by hand.
        XCTAssertEqual(ChatText.mentionWire("mail@Bob @Bobcat", picks: ["@Bob": bob]), "mail@Bob @Bobcat")
        XCTAssertEqual(ChatText.mentionWire("no picks @Bob", picks: [:]), "no picks @Bob")
    }

    func testABubbleShowsMentionsByName() {
        let styled = ChatText.mentionStyled("hi @\(bob) look", name: { $0 == self.bob ? "Bob" : "?" })
        XCTAssertEqual(String(styled.characters), "hi @Bob look")
        let bold = styled.runs.filter { $0.inlinePresentationIntent == .stronglyEmphasized }.map { String(styled[$0.range].characters) }
        XCTAssertEqual(bold, ["@Bob"])
        XCTAssertEqual(ChatText.shown("hi @\(bob)", name: { _ in "Bob" }), "hi @Bob")
        XCTAssertEqual(ChatText.shown("hi @\(bob)"), "hi @\(bob)")
    }
}
