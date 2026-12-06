import Foundation

/// Persistent cross-session ring buffer of recently watched/seen video IDs so
/// recommend feeds never keep repeating the same videos across refreshes or restarts.
@MainActor
final class RecommendDeduper: ObservableObject {
    static let shared = RecommendDeduper()

    private let storageKey = "ios.recommend.seenKeys.v1"
    private let maxEntries = 600

    private var ordered: [String] = []
    private var set: Set<String> = []

    @Published private(set) var count: Int = 0

    private init() {
        if let saved = UserDefaults.standard.stringArray(forKey: storageKey) {
            ordered = saved
            set = Set(saved)
            count = ordered.count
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

    func clear() {
        ordered.removeAll()
        set.removeAll()
        count = 0
        UserDefaults.standard.removeObject(forKey: storageKey)
    }
}
