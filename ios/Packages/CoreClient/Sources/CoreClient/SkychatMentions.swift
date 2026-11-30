import Foundation

/// One mention in a body: where it is and the key it names, in lower case.
public struct SkychatMention: Sendable, Equatable {
    public let range: Range<String.Index>
    public let pk: String
}

/// Group mentions as desktop visors write them since #6367: the at sign and a whole public key in
/// hex (pkg/skychat/group/mention.go). Android: chat/Mentions.kt.
extension Skychat {
    private static let mentionPattern = try! NSRegularExpression(pattern: "@((?:02|03)[0-9a-fA-F]{64})(?![0-9a-fA-F])")
    private static let mentionQueryMax = 40

    public static func mentions(in text: String) -> [SkychatMention] {
        mentionPattern.matches(in: text, range: NSRange(text.startIndex..., in: text)).compactMap { m in
            guard let whole = Range(m.range, in: text), let key = Range(m.range(at: 1), in: text) else { return nil }
            return SkychatMention(range: whole, pk: text[key].lowercased())
        }
    }

    public static func mentionsKey(_ text: String, pk: String) -> Bool {
        !pk.isEmpty && mentions(in: text).contains { $0.pk == pk.lowercased() }
    }

    /// The mention of `pk` to put in a message body.
    public static func mentionText(_ pk: String) -> String { "@" + pk.lowercased() }

    /// `text` with each mention written as "@name".
    public static func mentionsNamed(_ text: String, name: (String) -> String) -> String {
        let found = mentions(in: text)
        if found.isEmpty { return text }
        var out = ""
        var at = text.startIndex
        for m in found {
            out += text[at..<m.range.lowerBound] + "@" + name(m.pk)
            at = m.range.upperBound
        }
        return out + text[at...]
    }

    /// The "@query" being typed right before `cursor` (a character offset), for the member picker:
    /// the query and the offset of its "@". Nil when the cursor is not in one, or the "@" already
    /// starts a whole mention.
    public static func mentionQuery(in text: String, cursor: Int) -> (query: String, at: Int)? {
        let chars = Array(text)
        guard cursor >= 1, cursor <= chars.count, let at = chars[..<cursor].lastIndex(of: "@") else { return nil }
        if at > 0 && !chars[at - 1].isWhitespace { return nil }
        let query = String(chars[(at + 1)..<cursor])
        if query.contains(where: \.isWhitespace) || query.count > mentionQueryMax { return nil }
        let start = text.index(text.startIndex, offsetBy: at)
        if mentions(in: text).contains(where: { $0.range.lowerBound == start }) { return nil }
        return (query, at)
    }
}
