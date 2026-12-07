import SwiftUI

private enum MineSection: String, CaseIterable {
    case allHistory = "历史"
    case offline = "离线/本地"
    case dyFollow = "关注"
    case hgTrack = "追剧"
    case dyHistory = "抖音"
}

/// Desktop-parity "我的" (Mine) page with multi-platform account card,
/// cross-platform watch history with progress bars, Douyin Follow, and Hongguo Track.
struct MineView: View {
    let client: CoreClient

    @State private var authStates: [String: AuthState] = [:]
    @State private var section: MineSection = .allHistory
    @State private var cards: [MediaCard] = []
    @State private var isLoading = false
    @State private var errorMsg: String?
    @State private var activeCard: MediaCard?
    @State private var showLoginSheet = false
    @State private var loginMode = "douyin"

    private let columns = [
        GridItem(.flexible(), spacing: 12),
        GridItem(.flexible(), spacing: 12)
    ]

    private let badges: [(id: String, name: String)] = [
        ("douyin", "抖音"),
        ("bili", "B站"),
        ("youtube", "YouTube"),
        ("hongguo", "红果"),
        ("tiktok", "TikTok")
    ]

    var body: some View {
        ZStack {
            Color.black.ignoresSafeArea()
            ScrollView {
                VStack(spacing: 16) {
                    profileCard
                    sectionPicker

                    if section == .offline {
                        OfflineLibraryView()
                    } else if isLoading && cards.isEmpty {
                        ProgressView("加载中…")
                            .tint(.white)
                            .foregroundStyle(.white.opacity(0.8))
                            .padding(.top, 80)
                    } else if let errorMsg, cards.isEmpty {
                        VStack(spacing: 12) {
                            Text(errorMsg)
                                .font(.subheadline)
                                .foregroundStyle(.white.opacity(0.85))
                                .multilineTextAlignment(.center)
                            HStack(spacing: 10) {
                                Button("去登录") {
                                    loginMode = (section == .hgTrack) ? "hongguo" : "douyin"
                                    showLoginSheet = true
                                }
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 16)
                                .padding(.vertical, 8)
                                .liquidGlassCapsule(tint: .douyinAccent)

                                Button("重试") {
                                    Task { await loadSection() }
                                }
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 16)
                                .padding(.vertical, 8)
                                .liquidGlassCapsule()
                            }
                        }
                        .padding(22)
                        .liquidGlassCard(cornerRadius: 20)
                        .padding(.top, 40)
                    } else if cards.isEmpty {
                        ContentUnavailableView(
                            "暂无\(section.rawValue)",
                            systemImage: "sparkles.tv",
                            description: Text("看过的视频和追更内容会自动汇总在这里")
                        )
                        .foregroundStyle(.white.opacity(0.75))
                        .padding(.top, 50)
                    } else {
                        if section == .allHistory {
                            HStack {
                                Text("共 \(cards.count) 条观看记录")
                                    .font(.caption)
                                    .foregroundStyle(.white.opacity(0.6))
                                Spacer()
                                Button("清空历史", role: .destructive) {
                                    Task {
                                        try? await client.clearHubHistory()
                                        cards = []
                                    }
                                }
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.red)
                            }
                            .padding(.horizontal, 4)
                        }

                        LazyVGrid(columns: columns, spacing: 14) {
                            ForEach(cards) { card in
                                Button {
                                    activeCard = card
                                } label: {
                                    MediaCardTile(card: card)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 100)
            }
            .refreshable {
                await refreshAuth()
                await loadSection()
            }
        }
        .fullScreenCover(item: $activeCard) { card in
            VideoPlayerView(client: client, card: card, isEmbedded: false, isActive: true)
        }
        .sheet(isPresented: $showLoginSheet) {
            LoginSheetView(client: client, initialMode: loginMode) {
                Task {
                    await refreshAuth()
                    await loadSection()
                }
            }
        }
        .task {
            await refreshAuth()
            await loadSection()
        }
        .onChange(of: section) { _, _ in
            Task { await loadSection() }
        }
    }

    private var profileCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 12) {
                Image(systemName: "person.crop.circle.fill")
                    .font(.system(size: 42))
                    .foregroundStyle(Color.douyinAccent)

                VStack(alignment: .leading, spacing: 3) {
                    let dyName = authStates["douyin"]?.account
                    Text((dyName?.isEmpty == false) ? dyName! : "我的空间")
                        .font(.headline.weight(.bold))
                        .foregroundStyle(.white)
                    let signedCount = authStates.values.filter(\.signedIn).count
                    Text(signedCount > 0 ? "已连接 \(signedCount) 个平台账号" : "未登录账号，登录后同步关注与收藏")
                        .font(.caption)
                        .foregroundStyle(.white.opacity(0.68))
                }
                Spacer()
                Button("账号管理") {
                    loginMode = "douyin"
                    showLoginSheet = true
                }
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white)
                .padding(.horizontal, 12)
                .padding(.vertical, 7)
                .liquidGlassCapsule(tint: .douyinAccent)
            }

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    ForEach(badges, id: \.id) { b in
                        let signed = authStates[b.id]?.signedIn == true
                        Button {
                            loginMode = b.id
                            showLoginSheet = true
                        } label: {
                            HStack(spacing: 5) {
                                Circle()
                                    .fill(signed ? Color.green : Color.white.opacity(0.3))
                                    .frame(width: 6, height: 6)
                                Text(b.name)
                                    .font(.caption2.weight(.semibold))
                            }
                            .foregroundStyle(.white)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .liquidGlassCapsule()
                        }
                    }
                }
            }
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 22)
    }

    private var sectionPicker: some View {
        Picker("我的栏目", selection: $section) {
            ForEach(MineSection.allCases, id: \.self) { s in
                Text(s.rawValue).tag(s)
            }
        }
        .pickerStyle(.segmented)
    }

    private func refreshAuth() async {
        authStates = (try? await client.authStatus()) ?? authStates
    }

    private func loadSection() async {
        isLoading = true
        errorMsg = nil
        cards = []
        defer { isLoading = false }
        do {
            switch section {
            case .offline:
                return
            case .allHistory:
                cards = try await client.hubHistory(limit: 80)
            case .dyFollow:
                let page = try await client.feed(mode: "douyin", channel: "follow", cursor: "")
                cards = page.allCards
            case .hgTrack:
                let page = try await client.feed(mode: "hongguo", channel: "track", cursor: "")
                cards = page.allCards
            case .dyHistory:
                let page = try await client.feed(mode: "douyin", channel: "history", cursor: "")
                cards = page.allCards
            }
        } catch {
            errorMsg = error.localizedDescription
        }
    }
}
