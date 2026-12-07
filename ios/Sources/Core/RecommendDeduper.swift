import Foundation

/// Persistent cross-session ring buffer of recently watched/seen video IDs +
/// lightweight liked-author affinity & diversity interleaver for recommend feeds.
@MainActor
final class RecommendDeduper: ObservableObject {
    static let shared = RecommendDeduper()

    private let storageKey = "ios.recommend.seenKeys.v1"
    private let likedAuthorsKey = "ios.recommend.likedAuthors.v1"
    private let maxEntries = 1200
    private let maxLikedAuthors = 120

    private var ordered: [String] = []
    private var set: Set<String> = []
    private var likedAuthors: Set<String> = []

    @Published private(set) var count: Int = 0

    private init() {
        if let saved = UserDefaults.standard.stringArray(forKey: storageKey) {
            ordered = saved
            set = Set(saved)
            count = ordered.count
        }
        if let authors = UserDefaults.standard.stringArray(forKey: likedAuthorsKey) {
            likedAuthors = Set(authors)
        }
    }

    func contains(_ uniqueKey: String) -> Bool {
        set.contains(uniqueKey)
    }

    func markSeen(_ uniqueKey: String) {
        guard !uniqueKey.isEmpty, !set.contains(uniqueKey) else { return }
        ordered.append(uniqueKey)
        set.insert(uniqueKey)
        if ordered.count > maxEntries {
            let overflow = ordered.count - maxEntries
            let removed = ordered.prefix(overflow)
            ordered.removeFirst(overflow)
            for k in removed {
                set.remove(k)
            }
        }
        count = ordered.count
        UserDefaults.standard.set(ordered, forKey: storageKey)
    }

    func recordLikedAuthor(_ authorId: String?) {
        guard let aid = authorId, !aid.isEmpty else { return }
        likedAuthors.insert(aid)
        if likedAuthors.count > maxLikedAuthors {
            likedAuthors = Set(Array(likedAuthors).prefix(maxLikedAuthors))
        }
        UserDefaults.standard.set(Array(likedAuthors), forKey: likedAuthorsKey)
    }

    /// Prevents consecutive duplicate authors while gently surfacing liked creators.
    func diversify(_ cards: [MediaCard]) -> [MediaCard] {
        guard cards.count > 2 else { return cards }
        var pool = cards.sorted { a, b in
            let aFav = (a.authorId.map { likedAuthors.contains($0) } ?? false) ? 1 : 0
            let bFav = (b.authorId.map { likedAuthors.contains($0) } ?? false) ? 1 : 0
            return aFav > bFav
        }
        var out: [MediaCard] = []
        out.reserveCapacity(pool.count)
        var lastAuthor = ""
        while !pool.isEmpty {
            if let idx = pool.firstIndex(where: { ($0.authorId ?? "").isEmpty || $0.authorId != lastAuthor }) {
                let item = pool.remove(at: idx)
                lastAuthor = item.authorId ?? ""
                out.append(item)
            } else {
                let item = pool.removeFirst()
                lastAuthor = item.authorId ?? ""
                out.append(item)
            }
        }
        return out
    }

    func clear() {
        ordered.removeAll()
        set.removeAll()
        count = 0
        UserDefaults.standard.removeObject(forKey: storageKey)
    }
}
