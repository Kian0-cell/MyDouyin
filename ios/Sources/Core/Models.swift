import Foundation

struct CoreInfo: Codable, Equatable {
    let apiBaseUrl: String
    let mediaBaseUrl: String
    let remoteWebUrl: String?
    let token: String
    let error: String?
}

struct ModeInfo: Codable, Identifiable, Equatable {
    let id: String
    let name: String
    let label: String
    let accentColor: String
    let isVertical: Bool
    let ready: Bool
    let signedIn: Bool
    let needsLogin: Bool
    let needsProxy: Bool
}

struct ModesResponse: Codable {
    let modes: [ModeInfo]
}

struct ChannelTab: Codable, Identifiable, Equatable {
    let id: String
    let title: String
    let kind: String
}

struct ChannelsResponse: Codable {
    let channels: [ChannelTab]
}

struct MediaCard: Codable, Identifiable, Equatable {
    let source: String
    let id: String
    let title: String
    let subtitle: String?
    let author: String?
    let authorId: String?
    let cover: String?
    let aspect: String?
    let badge: String?
    let score: String?
    let durationSec: Int?
    let progressSec: Int?
    let episode: Int?
    let totalEpisodes: Int?
    let isLive: Bool?
    let isVertical: Bool?

    var uniqueKey: String { "\(source):\(id)" }
}

struct Shelf: Codable, Identifiable, Equatable {
    let id: String
    let title: String
    let aspect: String?
    let items: [MediaCard]
    let hasMore: Bool?
    let cursor: String?
}

struct FeedPage: Codable {
    let hero: MediaCard?
    let shelves: [Shelf]?
    let items: [MediaCard]?
    let nextCursor: String?
    let hasMore: Bool?

    var allCards: [MediaCard] {
        if let items, !items.isEmpty { return items }
        var out: [MediaCard] = []
        if let hero { out.append(hero) }
        for s in shelves ?? [] {
            out.append(contentsOf: s.items)
        }
        return out
    }
}

struct Episode: Codable, Identifiable, Equatable {
    let index: Int
    let id: String
    let title: String
    let durationSec: Int?
    let url: String?
}

struct Quality: Codable, Identifiable, Equatable {
    let id: String
    let label: String
    let active: Bool
}

struct PlayActions: Codable, Equatable {
    var canLike: Bool
    var liked: Bool
    var canCollect: Bool
    var collected: Bool
    var canFollow: Bool
    var followed: Bool
    var likeCount: Int64
    var commentCount: Int64
}

struct DanmakuInfo: Codable, Equatable {
    let supported: Bool?
    let mode: String?
    let endpoint: String?
    let wsEndpoint: String?
}

struct LiveDanmakuMessage: Codable, Identifiable, Equatable {
    let id = UUID()
    let author: String?
    let text: String
    let color: String?

    enum CodingKeys: String, CodingKey {
        case author, text, color
    }
}

struct HistoryResponse: Codable {
    let items: [MediaCard]?
}

struct SuggestResponse: Codable {
    let suggestions: [String]?
    let hot: [String]?
    let recent: [String]?
}

struct TVSubItem: Codable, Identifiable, Equatable {
    let id: String
    let name: String
    let url: String
}

struct TVSourcesResponse: Codable {
    let subscriptions: [TVSubItem]?
    let disks: [TVSubItem]?
    let lives: [TVSubItem]?
    let activeSubId: String?
}

struct RouteRef: Codable, Identifiable, Equatable {
    let id: String
    let name: String
    let active: Bool?
}

struct PlaySession: Codable, Equatable {
    let sessionId: String
    let source: String
    let id: String
    let title: String
    let subtitle: String?
    let author: String?
    let cover: String?
    let isLive: Bool
    let isVertical: Bool
    let aspectRatio: Double?
    let streamUrl: String
    let streamType: String
    let headers: [String: String]?
    let audioUrl: String?
    let durationSec: Int
    let resumePositionSec: Int
    let qualities: [Quality]?
    let routes: [RouteRef]?
    let episodes: [Episode]?
    let currentEpisodeIndex: Int?
    let danmaku: DanmakuInfo?
    var actions: PlayActions
}

struct CommentPic: Codable, Hashable, Identifiable, Equatable {
    let thumb: String
    let full: String
    var id: String { full.isEmpty ? thumb : full }
}

struct Comment: Codable, Identifiable, Equatable {
    let id: String
    let author: String
    let avatar: String?
    let text: String
    let timeText: String?
    let likeCount: Int64?
    let replyCount: Int64?
    let pics: [CommentPic]?
}

struct CommentPage: Codable {
    let items: [Comment]?
    let nextCursor: String?
    let hasMore: Bool?
}

struct SearchSection: Codable, Identifiable {
    var id: String { source }
    let source: String
    let label: String
    let items: [MediaCard]?
    let error: String?
    let nextCursor: String?
}

struct SearchResponse: Codable {
    let sections: [SearchSection]?
}

struct AuthState: Codable, Equatable {
    let signedIn: Bool
    let account: String?
    let canQr: Bool?
    let canImport: Bool?
}

struct AuthStatusResponse: Codable {
    let modes: [String: AuthState]
}

struct QRStart: Codable {
    let sessionId: String
    let qrUrl: String?
    let userCode: String?
    let verificationUrl: String?
    let expiresInSec: Int?
    let hint: String?
}

struct QRPoll: Codable {
    let qrUrl: String?
    let status: String
    let account: String?
    let message: String?
}

struct CoreSettings: Codable, Equatable {
    var theme: String?
    var proxyUrl: String?
    var skipLive: Bool?
    var autoNext: Bool?
    var danmaku: Bool?
    var subtitles: Bool?
    var subtitleBilingual: Bool?
    var skipIntroOutro: Bool?
    var tiktokRegion: String?
}

struct AuthorProfile: Codable {
    let id: String
    let name: String
    let avatar: String?
    let signature: String?
    let handle: String?
    let place: String?
    let followers: Int?
    let following: Int?
    let liked: Int?
    let works: Int?
    var followed: Bool?
    let canFollow: Bool?
}

struct AuthorPage: Codable {
    let author: AuthorProfile
    let items: [MediaCard]?
    let nextCursor: String?
    let hasMore: Bool?
}

struct EdgeStatus: Codable {
    let enabled: Bool
    let baseUrl: String
    let videoMode: String?
    let ok: Bool
    let colo: String?
    let country: String?
    let city: String?
    let isp: String?
    let latencyMs: Int64?
    let cachedHosts: Int?
    let videoHits: Int64?
    let failoverHits: Int64?
    let error: String?
}

struct EdgePlatformProbe: Codable, Identifiable {
    let id: String
    let name: String
    let ok: Bool
    let status: Int?
    let ms: Int64?
}

struct EdgePlatformsResult: Codable {
    let ok: Bool
    let colo: String?
    let platforms: [EdgePlatformProbe]?
    let error: String?
}

struct EdgePrewarmResult: Codable {
    let ok: Bool
    let count: Int?
    let colo: String?
    let elapsedMs: Int64?
    let error: String?
}

struct EdgeSpeedResult: Codable {
    let ok: Bool
    let bytes: Int64?
    let elapsedMs: Int64?
    let mbps: Double?
    let colo: String?
    let error: String?
}

struct CoreAPIError: LocalizedError {
    let message: String
    var errorDescription: String? { message }
}
