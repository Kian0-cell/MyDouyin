import Foundation

/// Shared in-memory pool of recently loaded feed cards across all platforms,
/// giving Gravity Field (引力场) instant 0ms orbiting covers even before a fresh fetch completes.
@MainActor
final class FeedCardPool {
    static let shared = FeedCardPool()
    private var cards: [MediaCard] = []
    private var seen = Set<String>()

    func record(_ incoming: [MediaCard]) {
        for c in incoming where !c.title.isEmpty {
            if seen.insert(c.uniqueKey).inserted {
                cards.append(c)
            }
        }
        if cards.count > 160 {
            let overflow = cards.count - 160
            for old in cards.prefix(overflow) {
                seen.remove(old.uniqueKey)
            }
            cards.removeFirst(overflow)
        }
    }

    func sample(count: Int) -> [MediaCard] {
        guard !cards.isEmpty else { return [] }
        return Array(cards.shuffled().prefix(count))
    }

    func clear() {
        cards.removeAll()
        seen.removeAll()
    }
}

actor CoreClient {
    let info: CoreInfo
    private let session: URLSession
    private let decoder = JSONDecoder()

    private struct CachedComments {
        let page: CommentPage
        let fetchedAt: Date
    }

    private struct CachedSearch {
        let sections: [SearchSection]
        let fetchedAt: Date
    }

    private struct CachedPlay {
        let session: PlaySession
        let fetchedAt: Date
    }

    private var commentCache: [String: CachedComments] = [:]
    private var replyCache: [String: CachedComments] = [:]
    private var searchCache: [String: CachedSearch] = [:]
    private var playCache: [String: CachedPlay] = [:]
    private var inFlightPlay: [String: Task<PlaySession, Error>] = [:]
    private let commentTTL: TimeInterval = 180
    private let searchTTL: TimeInterval = 120
    private let playTTL: TimeInterval = 90

    init(info: CoreInfo) {
        self.info = info
        let cfg = URLSessionConfiguration.default
        cfg.timeoutIntervalForRequest = 25
        cfg.timeoutIntervalForResource = 60
        cfg.waitsForConnectivity = true
        cfg.httpCookieStorage = .shared
        cfg.httpShouldSetCookies = true
        self.session = URLSession(configuration: cfg)
    }

    func clearCaches() {
        commentCache.removeAll()
        replyCache.removeAll()
        searchCache.removeAll()
        playCache.removeAll()
    }

    private func request<T: Decodable>(
        method: String = "GET",
        path: String,
        query: [URLQueryItem] = [],
        body: [String: Any]? = nil,
        rawBody: Data? = nil,
        contentType: String = "application/json"
    ) async throws -> T {
        guard var comp = URLComponents(string: info.apiBaseUrl + path) else {
            throw CoreAPIError(message: "无效接口地址：\(path)")
        }
        if !query.isEmpty {
            comp.queryItems = query
        }
        guard let url = comp.url else {
            throw CoreAPIError(message: "无法构建请求 URL")
        }
        var req = URLRequest(url: url)
        req.httpMethod = method
        req.setValue("Bearer \(info.token)", forHTTPHeaderField: "Authorization")
        if let rawBody {
            req.setValue(contentType, forHTTPHeaderField: "Content-Type")
            req.httpBody = rawBody
        } else if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let (data, resp) = try await session.data(for: req)
        if let http = resp as? HTTPURLResponse, !(200..<300).contains(http.statusCode) {
            if let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
               let errObj = obj["error"] as? [String: Any],
               let msg = errObj["message"] as? String {
                throw CoreAPIError(message: msg)
            }
            throw CoreAPIError(message: "HTTP \(http.statusCode)")
        }
        return try decoder.decode(T.self, from: data)
    }

    func listModes() async throws -> [ModeInfo] {
        let resp: ModesResponse = try await request(path: "/api/v1/modes")
        return resp.modes
    }

    func channels(mode: String) async throws -> [ChannelTab] {
        let resp: ChannelsResponse = try await request(path: "/api/v1/modes/\(mode)/channels")
        return resp.channels
    }

    func feed(mode: String, channel: String, cursor: String = "") async throws -> FeedPage {
        var q = [URLQueryItem(name: "channel", value: channel)]
        if !cursor.isEmpty {
            q.append(URLQueryItem(name: "cursor", value: cursor))
        }
        let page: FeedPage = try await request(path: "/api/v1/modes/\(mode)/feed", query: q)
        let cards = page.allCards
        if !cards.isEmpty {
            await MainActor.run {
                FeedCardPool.shared.record(cards)
            }
        }
        return page
    }

    func authorVideos(mode: String, authorId: String, name: String = "", cursor: String = "") async throws -> AuthorPage {
        var q = [URLQueryItem(name: "id", value: authorId)]
        if !name.isEmpty {
            q.append(URLQueryItem(name: "name", value: name))
        }
        if !cursor.isEmpty {
            q.append(URLQueryItem(name: "cursor", value: cursor))
        }
        return try await request(path: "/api/v1/modes/\(mode)/author", query: q)
    }

    /// Fetches comments with short-term in-memory caching so reopening comments or
    /// feeding the danmaku overlay never spams duplicate upstream requests.
    func comments(mode: String, id: String, cursor: String = "", forceRefresh: Bool = false) async throws -> CommentPage {
        let key = "\(mode):\(id):\(cursor)"
        if !forceRefresh, let hit = commentCache[key], Date().timeIntervalSince(hit.fetchedAt) < commentTTL {
            return hit.page
        }
        var q = [URLQueryItem(name: "id", value: id)]
        if !cursor.isEmpty {
            q.append(URLQueryItem(name: "cursor", value: cursor))
        }
        let page: CommentPage = try await request(path: "/api/v1/modes/\(mode)/comments", query: q)
        if commentCache.count >= 40, let oldest = commentCache.min(by: { $0.value.fetchedAt < $1.value.fetchedAt })?.key {
            commentCache.removeValue(forKey: oldest)
        }
        commentCache[key] = CachedComments(page: page, fetchedAt: Date())
        return page
    }

    func cachedComments(mode: String, id: String) -> [Comment]? {
        let key = "\(mode):\(id):"
        if let hit = commentCache[key], Date().timeIntervalSince(hit.fetchedAt) < commentTTL {
            return hit.page.items
        }
        return nil
    }

    func commentReplies(mode: String, videoId: String, commentId: String, cursor: String = "", forceRefresh: Bool = false) async throws -> CommentPage {
        let key = "\(mode):\(videoId):\(commentId):\(cursor)"
        if !forceRefresh, let hit = replyCache[key], Date().timeIntervalSince(hit.fetchedAt) < commentTTL {
            return hit.page
        }
        var q = [
            URLQueryItem(name: "id", value: videoId),
            URLQueryItem(name: "commentId", value: commentId)
        ]
        if !cursor.isEmpty {
            q.append(URLQueryItem(name: "cursor", value: cursor))
        }
        let page: CommentPage = try await request(path: "/api/v1/modes/\(mode)/comments/replies", query: q)
        if replyCache.count >= 60, let oldest = replyCache.min(by: { $0.value.fetchedAt < $1.value.fetchedAt })?.key {
            replyCache.removeValue(forKey: oldest)
        }
        replyCache[key] = CachedComments(page: page, fetchedAt: Date())
        return page
    }

    func likeComment(mode: String, videoId: String, commentId: String, isReply: Bool, on: Bool) async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(
            method: "POST",
            path: "/api/v1/modes/\(mode)/comments/like",
            body: [
                "videoId": videoId,
                "commentId": commentId,
                "isReply": isReply,
                "on": on
            ]
        )
    }

    func postComment(mode: String, videoId: String, text: String, replyId: String = "", replyToReplyId: String = "") async throws -> Comment {
        try await request(
            method: "POST",
            path: "/api/v1/modes/\(mode)/comments/post",
            body: [
                "videoId": videoId,
                "text": text,
                "replyId": replyId,
                "replyToReplyId": replyToReplyId
            ]
        )
    }

    func reportProgress(card: MediaCard, positionSec: Int, durationSec: Int) async {
        struct Empty: Codable {}
        var cardDict: [String: Any] = [
            "source": card.source,
            "id": card.id,
            "title": card.title,
            "isLive": card.isLive ?? false
        ]
        if let a = card.author { cardDict["author"] = a }
        if let aid = card.authorId { cardDict["authorId"] = aid }
        if let c = card.cover { cardDict["cover"] = c }
        let _: Empty? = try? await request(
            method: "POST",
            path: "/api/v1/play/progress",
            body: [
                "source": card.source,
                "id": card.id,
                "positionSec": max(0, positionSec),
                "durationSec": max(0, durationSec),
                "card": cardDict
            ]
        )
    }

    func hubHistory(limit: Int = 60) async throws -> [MediaCard] {
        let resp: HistoryResponse = try await request(
            path: "/api/v1/hub/history",
            query: [URLQueryItem(name: "limit", value: "\(limit)")]
        )
        return resp.items ?? []
    }

    func clearHubHistory() async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(method: "DELETE", path: "/api/v1/hub/history")
    }

    func sendDanmaku(source: String, id: String, text: String, atSec: Double) async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(
            method: "POST",
            path: "/api/v1/danmaku/send",
            body: ["source": source, "id": id, "text": text, "atSec": atSec]
        )
    }

    func suggest(query: String, mode: String = "douyin") async throws -> SuggestResponse {
        try await request(
            path: "/api/v1/search/suggest",
            query: [
                URLQueryItem(name: "q", value: query),
                URLQueryItem(name: "mode", value: mode)
            ]
        )
    }

    func forgetSearch(keyword: String = "") async {
        struct Empty: Codable {}
        let q = keyword.isEmpty ? [] : [URLQueryItem(name: "q", value: keyword)]
        let _: Empty? = try? await request(method: "DELETE", path: "/api/v1/search/recent", query: q)
    }

    func tvSources() async throws -> TVSourcesResponse {
        try await request(path: "/api/v1/tvbox/sources")
    }

    func tvAddSource(kind: String, name: String, url: String) async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(
            method: "POST",
            path: "/api/v1/tvbox/sources",
            body: ["kind": kind, "name": name, "url": url]
        )
    }

    func tvActivateSource(id: String) async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(method: "POST", path: "/api/v1/tvbox/sources/\(id)/activate")
    }

    func tvRemoveSource(id: String, kind: String) async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(
            method: "DELETE",
            path: "/api/v1/tvbox/sources/\(id)",
            query: [URLQueryItem(name: "kind", value: kind)]
        )
    }

    func play(source: String, id: String, episodeIndex: Int = 0, quality: String = "", routeId: String = "", forceRefresh: Bool = false, forceProxy: Bool = false) async throws -> PlaySession {
        let key = "\(source):\(id):\(routeId):\(episodeIndex):\(quality):\(forceProxy ? 1 : 0)"
        if !forceRefresh && !forceProxy, let hit = playCache[key], Date().timeIntervalSince(hit.fetchedAt) < playTTL {
            return hit.session
        }
        if !forceRefresh && !forceProxy, let pending = inFlightPlay[key] {
            return try await pending.value
        }
        let task = Task<PlaySession, Error> {
            var payload: [String: Any] = [
                "source": source,
                "id": id,
                "episodeIndex": episodeIndex
            ]
            if !quality.isEmpty {
                payload["quality"] = quality
            }
            if !routeId.isEmpty {
                payload["routeId"] = routeId
            }
            if forceProxy {
                payload["extra"] = ["forceProxy": true]
            }
            return try await self.request(method: "POST", path: "/api/v1/play", body: payload)
        }
        inFlightPlay[key] = task
        defer {
            if inFlightPlay[key] == task {
                inFlightPlay.removeValue(forKey: key)
            }
        }
        let session = try await task.value
        if playCache.count >= 12, let oldest = playCache.min(by: { $0.value.fetchedAt < $1.value.fetchedAt })?.key {
            playCache.removeValue(forKey: oldest)
        }
        playCache[key] = CachedPlay(session: session, fetchedAt: Date())
        return session
    }

    func prefetchPlay(source: String, id: String, quality: String = "") async {
        let key = "\(source):\(id)::0:\(quality):0"
        if let hit = playCache[key], Date().timeIntervalSince(hit.fetchedAt) < playTTL {
            return
        }
        // Calling play() runs the Go proxy's 256 KiB preflight head cache and keeps
        // headRest warm for the next swipe without draining or breaking the stream.
        _ = try? await play(source: source, id: id, episodeIndex: 0, quality: quality, forceRefresh: false)
    }

    func interact(source: String, id: String, authorId: String, action: String, on: Bool) async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(
            method: "POST",
            path: "/api/v1/play/interact",
            body: [
                "source": source,
                "id": id,
                "authorId": authorId,
                "action": action,
                "on": on
            ]
        )
    }

    /// Searches across platforms with short-term TTL caching to prevent redundant requests.
    func search(keyword: String, mode: String = "", forceRefresh: Bool = false) async throws -> [SearchSection] {
        let norm = keyword.trimmingCharacters(in: .whitespacesAndNewlines)
        let key = "\(mode):\(norm.lowercased())"
        if !forceRefresh, let hit = searchCache[key], Date().timeIntervalSince(hit.fetchedAt) < searchTTL {
            return hit.sections
        }
        var q = [URLQueryItem(name: "q", value: norm)]
        if !mode.isEmpty {
            q.append(URLQueryItem(name: "mode", value: mode))
        }
        let resp: SearchResponse = try await request(path: "/api/v1/search", query: q)
        let sections = resp.sections ?? []
        if searchCache.count >= 25, let oldest = searchCache.min(by: { $0.value.fetchedAt < $1.value.fetchedAt })?.key {
            searchCache.removeValue(forKey: oldest)
        }
        searchCache[key] = CachedSearch(sections: sections, fetchedAt: Date())
        return sections
    }

    func authStatus() async throws -> [String: AuthState] {
        let resp: AuthStatusResponse = try await request(path: "/api/v1/auth/status")
        return resp.modes
    }

    func qrStart(mode: String) async throws -> QRStart {
        try await request(method: "POST", path: "/api/v1/auth/\(mode)/qr/start")
    }

    func qrPoll(mode: String, sessionId: String) async throws -> QRPoll {
        try await request(
            path: "/api/v1/auth/\(mode)/qr/poll",
            query: [URLQueryItem(name: "sessionId", value: sessionId)]
        )
    }

    @discardableResult
    func importCookies(mode: String, raw: String) async throws -> AuthState {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        let state: AuthState
        switch mode {
        case "bili":
            state = try await request(
                method: "POST",
                path: "/api/v1/auth/\(mode)/import",
                body: ["cookie": trimmed]
            )
        case "renren":
            state = try await request(
                method: "POST",
                path: "/api/v1/auth/\(mode)/import",
                body: ["token": trimmed]
            )
        default:
            state = try await request(
                method: "POST",
                path: "/api/v1/auth/\(mode)/import",
                rawBody: Data(trimmed.utf8),
                contentType: "text/plain; charset=utf-8"
            )
        }
        clearCaches()
        return state
    }

    func logout(mode: String) async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(method: "POST", path: "/api/v1/auth/\(mode)/logout")
        clearCaches()
    }

    func getSettings() async throws -> CoreSettings {
        try await request(path: "/api/v1/settings")
    }

    @discardableResult
    func updateSettings(_ patch: [String: Any]) async throws -> CoreSettings {
        try await request(method: "PUT", path: "/api/v1/settings", body: patch)
    }

    func edgeStatus() async throws -> EdgeStatus {
        try await request(path: "/api/v1/edge/status")
    }

    func updateEdgeConfig(enabled: Bool, baseUrl: String, token: String = "", videoMode: String = "smart") async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(
            method: "PUT",
            path: "/api/v1/edge/config",
            body: [
                "enabled": enabled,
                "baseUrl": baseUrl,
                "token": token,
                "videoMode": videoMode
            ]
        )
    }

    func edgePrewarm() async throws -> EdgePrewarmResult {
        try await request(method: "POST", path: "/api/v1/edge/prewarm")
    }

    func edgeSpeed(kb: Int = 1024) async throws -> EdgeSpeedResult {
        try await request(path: "/api/v1/edge/speed", query: [URLQueryItem(name: "kb", value: "\(kb)")])
    }

    func edgePlatforms() async throws -> EdgePlatformsResult {
        try await request(path: "/api/v1/edge/platforms")
    }

    func detail(mode: String, id: String) async throws -> MediaDetail {
        try await request(
            path: "/api/v1/modes/\(mode)/detail",
            query: [URLQueryItem(name: "id", value: id)]
        )
    }

    func fetchSubtitleText(urlString: String) async throws -> String {
        let resolved: URL?
        if urlString.hasPrefix("http://") || urlString.hasPrefix("https://") {
            resolved = URL(string: urlString)
        } else {
            resolved = URL(string: info.apiBaseUrl + urlString)
        }
        guard let url = resolved else {
            throw CoreAPIError(message: "无效字幕地址")
        }
        var req = URLRequest(url: url)
        req.setValue("Bearer \(info.token)", forHTTPHeaderField: "Authorization")
        let (data, _) = try await session.data(for: req)
        return String(data: data, encoding: .utf8) ?? ""
    }

    func tvLiveGroups(liveId: String = "") async throws -> [TVLiveGroup] {
        var q: [URLQueryItem] = []
        if !liveId.isEmpty {
            q.append(URLQueryItem(name: "id", value: liveId))
        }
        let resp: TVLiveGroupsResponse = try await request(path: "/api/v1/tvbox/live/groups", query: q)
        return resp.groups ?? []
    }

    func tvDiskList(diskId: String, dir: String = "") async throws -> TVDiskListResponse {
        var q = [URLQueryItem(name: "id", value: diskId)]
        if !dir.isEmpty {
            q.append(URLQueryItem(name: "dir", value: dir))
        }
        return try await request(path: "/api/v1/tvbox/disk/list", query: q)
    }

    func companionDiscover() async throws -> [CompanionPeer] {
        let resp: CompanionDiscoverResponse = try await request(path: "/api/v1/companion/discover")
        return resp.peers ?? []
    }

    func companionStatus() async throws -> CompanionStatus {
        try await request(path: "/api/v1/companion/status")
    }

    func companionPair(url: String, code: String) async throws -> CompanionStatus {
        try await request(
            method: "POST",
            path: "/api/v1/companion/pair",
            body: ["url": url, "code": code]
        )
    }

    func companionUnpair() async throws {
        struct Empty: Codable {}
        let _: Empty = try await request(method: "DELETE", path: "/api/v1/companion/pair")
    }

    func companionSync() async throws -> CompanionSyncResponse {
        let resp: CompanionSyncResponse = try await request(method: "POST", path: "/api/v1/companion/sync")
        clearCaches()
        return resp
    }
}
