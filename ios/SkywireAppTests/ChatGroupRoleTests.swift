import CoreClient
@testable import Skywire
import XCTest

/// The role under a group's name: skychat's record says owner or member, admins are a list
/// (Android: ChatGroupRoleTest).
@MainActor
final class ChatGroupRoleTests: XCTestCase {
    private let me = "02" + String(repeating: "a", count: 64)
    private let other = "03" + String(repeating: "b", count: 64)

    private func group(role: String, admins: [String]) -> GroupInfo {
        var g = GroupInfo(id: "g1", name: "G")
        g.role = role
        g.admins = admins
        return g
    }

    func testAnAdminReadsAdminNotMember() {
        XCTAssertEqual(ChatText.groupRole(group(role: "member", admins: [me.uppercased()]), me: me), "admin")
        XCTAssertEqual(ChatText.groupRole(group(role: "", admins: [other, me]), me: me), "admin")
        XCTAssertTrue(ChatText.groupSubtitle(group(role: "member", admins: [me]), me: me).hasPrefix(L10n.text("chat_tag_admin")))
    }

    func testOwnerAndPlainMemberAreUnchanged() {
        XCTAssertEqual(ChatText.groupRole(group(role: "owner", admins: [me]), me: me), "owner")
        XCTAssertEqual(ChatText.groupRole(group(role: "member", admins: [other]), me: me), "member")
        XCTAssertEqual(ChatText.groupRole(group(role: "member", admins: [me]), me: ""), "member")
    }
}
