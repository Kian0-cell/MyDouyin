import SwiftUI

private struct ChannelSnapshot {
    let cards: [MediaCard]
    let nextCursor: String
}

struct FeedView: View {
    let client: CoreClient
    let mode: ModeInfo
    let modes: [ModeInfo]
    @Binding var selectedModeID: String
    var isTabActive: Bool = true

    @AppStorage("ios.preferredQuality") private var preferredQuality = ""
    @AppStorage("ios.prefetchNextEnabled") private var prefetchNextEnabled = true
    @AppStorage("ios.dedupRecommend") private var dedupRecommend = true

    @State private var channels: [ChannelTab] = []
    @State private var selectedChannel = ""

    // Dedicated kept-alive state for vertical short-video feed (NEVER torn down on Follow/Live/Settings switch!)
    @State private var verticalCards: [MediaCard] = []
    @State private var verticalCursor = ""
    @State private var verticalIndex: String?

    // Grid state for Follow / Live / History / Bili / Hongguo / YouTube / TVBox
    @State private var gridCards: [MediaCard] = []
    @State private var gridCursor = ""
    @State private var gridCache: [String: ChannelSnapshot] = [:]

    @State private var isLoading = false
    @State private var errorMsg: String?
    @State private var activeCard: MediaCard?
    @State private var authState: AuthState?
    @State private var showLoginSheet = false
    @State private var feedTask: Task<Void, Never>?
    @State private var activeRequestID = UUID()

    private let columns = [
        GridItem(.flexible(), spacing: 12),
        GridItem(.flexible(), spacing: 12)
    ]

    private var isVerticalFeedChannel: Bool {
        guard mode.isVertical else { return false }
        guard let ch = channels.first(where: { $0.id == selectedChannel }) else {
            return true
        }
        return ch.kind == "short_feed" || ch.kind.isEmpty
    }

    var body: some View {
        ZStack(alignment: .top) {
            Color.black.ignoresSafeArea()

            // Keep verticalFeed permanently mounted in ZStack so switching
            // 推荐 -> 关注/直播/设置 -> 推荐 NEVER destroys AVPlayer or restarts from 0:00!
            if mode.isVertical && !verticalCards.isEmpty {
                verticalFeed
                    .opacity(isVerticalFeedChannel ? 1 : 0)
                    .allowsHitTesting(isVerticalFeedChannel)
            }

            if !isVerticalFeedChannel || verticalCards.isEmpty {
                gridFeed
            }

            topAiryHeader
        }
        .fullScreenCover(item: $activeCard) { card in
            VideoPlayerView(client: client, card: card, isEmbedded: false, isActive: true)
        }
        .sheet(isPresented: $showLoginSheet) {
            LoginSheetView(client: client, initialMode: mode.id) {
                gridCache.removeAll()
                Task {
                    await refreshAuth()
                    startFeedLoad(reset: true)
                }
            }
        }
        .task(id: mode.id) {
            // Returning from Settings/Search tab must NOT reload existing feed!
            if !verticalCards.isEmpty || !gridCards.isEmpty {
                await refreshAuth()
                return
            }
            feedTask?.cancel()
            gridCache.removeAll()
            authState = nil
            async let authJob: Void = refreshAuth()
            await loadChannelsAndFeed()
            await authJob
        }
        .onChange(of: showLoginSheet) { _, open in
            if open { ActiveAudioPlayerRegistry.shared.pauseAll() }
        }
        .onDisappear {
            feedTask?.cancel()
        }
    }

    private var topAiryHeader: some View {
        HStack(spacing: 8) {
            Menu {
                ForEach(modes) { m in
                    Button {
                        selectedModeID = m.id
                    } label: {
                        Label(m.label, systemImage: m.id == selectedModeID ? "checkmark" : "sparkles")
                    }
                }
            } label: {
                HStack(spacing: 3) {
                    Text(mode.label)
                        .font(.system(size: 13, weight: .bold))
                    Image(systemName: "chevron.down")
                        .font(.system(size: 10, weight: .bold))
                }
                .foregroundStyle(.white)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .liquidGlassCapsule(interactive: true)
            }
            .padding(.leading, 12)

            if !channels.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 18) {
                        ForEach(channels) { ch in
                            let selected = ch.id == selectedChannel
                            Button {
                                switchChannel(to: ch.id)
                            } label: {
                                VStack(spacing: 4) {
                                    Text(ch.title)
                                        .font(.system(size: 15, weight: selected ? .bold : .medium))
                                        .foregroundStyle(selected ? .white : .white.opacity(0.65))
                                        .shadow(color: .black.opacity(0.65), radius: 2, x: 0, y: 1)
                                    Capsule()
                                        .fill(selected ? Color.white : Color.clear)
                                        .frame(width: 18, height: 2.5)
                                        .shadow(color: .black.opacity(0.45), radius: 2)
                                }
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .padding(.horizontal, 6)
                }
            } else {
                Spacer()
            }

            Button {
                showLoginSheet = true
            } label: {
                HStack(spacing: 4) {
                    if authState?.signedIn == true {
                        Circle()
                            .fill(Color.green)
                            .frame(width: 7, height: 7)
                        Text(shortAccountName)
                            .font(.system(size: 12, weight: .semibold))
                            .lineLimit(1)
                    } else {
                        Image(systemName: "person.crop.circle")
                            .font(.system(size: 16, weight: .semibold))
                        Text("登录")
                            .font(.system(size: 13, weight: .semibold))
                    }
                }
                .foregroundStyle(.white.opacity(0.92))
                .shadow(color: .black.opacity(0.75), radius: 2, x: 0, y: 1)
                .padding(.horizontal, 8)
                .padding(.vertical, 6)
            }
            .padding(.trailing, 10)
        }
        .padding(.top, 6)
    }

    private func switchChannel(to targetID: String) {
        guard selectedChannel != targetID else { return }

        if !isVerticalFeedChannel && !selectedChannel.isEmpty && !gridCards.isEmpty {
            gridCache[selectedChannel] = ChannelSnapshot(cards: gridCards, nextCursor: gridCursor)
        }

        feedTask?.cancel()
        withAnimation(.easeOut(duration: 0.16)) {
            selectedChannel = targetID
        }

        // Switching back to 推荐 (vertical feed): already mounted & alive, 0ms instant resume!
        if isVerticalFeedChannel {
            errorMsg = nil
            isLoading = false
            if verticalCards.isEmpty {
                startFeedLoad(reset: true)
            }
            return
        }

        // Leaving 推荐 -> pause audio cleanly without destroying verticalFeed
        ActiveAudioPlayerRegistry.shared.pauseAll()

        if let snap = gridCache[targetID], !snap.cards.isEmpty {
            errorMsg = nil
            isLoading = false
            gridCards = snap.cards
            gridCursor = snap.nextCursor
        } else {
            gridCards = []
            gridCursor = ""
            errorMsg = nil
            startFeedLoad(reset: true)
        }
    }

    private var shortAccountName: String {
        if let name = authState?.account, !name.isEmpty {
            return String(name.prefix(5))
        }
        return "已登录"
    }

    private var verticalFeed: some View {
        ScrollView(.vertical) {
            LazyVStack(spacing: 0) {
                ForEach(verticalCards) { card in
                    let isCurrent = isTabActive
                        && isVerticalFeedChannel
                        && !showLoginSheet
                        && activeCard == nil
                        && (verticalIndex ?? verticalCards.first?.uniqueKey) == card.uniqueKey
                    VideoPlayerView(client: client, card: card, isEmbedded: true, isActive: isCurrent)
                        .containerRelativeFrame([.horizontal, .vertical])
                        .id(card.uniqueKey)
                        .onAppear {
                            if verticalIndex == nil {
                                verticalIndex = card.uniqueKey
                            }
                            triggerVerticalLoadMoreIfNeeded(for: card.uniqueKey)
                        }
                }
            }
            .scrollTargetLayout()
        }
        .scrollTargetBehavior(.paging)
        .scrollPosition(id: $verticalIndex)
        .ignoresSafeArea()
        .onChange(of: verticalIndex) { _, newKey in
            prefetchNextCard(after: newKey)
            triggerVerticalLoadMoreIfNeeded(for: newKey)
        }
    }

    private func triggerVerticalLoadMoreIfNeeded(for key: String?) {
        guard let key,
              let idx = verticalCards.firstIndex(where: { $0.uniqueKey == key }) else { return }
        let nearEnd = idx >= max(0, verticalCards.count - 4)
        let canLoadMore = !verticalCursor.isEmpty || selectedChannel == "recommend"
        if nearEnd && canLoadMore && !isLoading {
            startFeedLoad(reset: false)
        }
    }

    private func prefetchNextCard(after currentKey: String?) {
        guard prefetchNextEnabled,
              let currentKey,
              let idx = verticalCards.firstIndex(where: { $0.uniqueKey == currentKey }),
              idx + 1 < verticalCards.count else { return }
        let next = verticalCards[idx + 1]
        let q = preferredQuality
        Task(priority: .utility) {
            await client.prefetchPlay(source: next.source, id: next.id, quality: q)
        }
    }

    private var gridFeed: some View {
        ScrollView {
            if isLoading && gridCards.isEmpty {
                ProgressView("载入中…")
                    .tint(.white)
                    .foregroundStyle(.white.opacity(0.8))
                    .padding(.top, 160)
            } else if let errorMsg, gridCards.isEmpty {
                VStack(spacing: 12) {
                    Text(errorMsg)
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.85))
                        .multilineTextAlignment(.center)
                    HStack(spacing: 10) {
                        Button("重新加载") {
                            startFeedLoad(reset: true)
                        }
                        .foregroundStyle(.white)
                        .padding(.horizontal, 16)
                        .padding(.vertical, 8)
                        .liquidGlassCapsule(tint: Color(hex: mode.accentColor))

                        if authState?.signedIn != true {
                            Button("去登录") {
                                showLoginSheet = true
                            }
                            .foregroundStyle(.white)
                            .padding(.horizontal, 16)
                            .padding(.vertical, 8)
                            .liquidGlassCapsule()
                        }
                    }
                }
                .padding(24)
                .liquidGlassCard(cornerRadius: 20)
                .padding(.top, 130)
                .padding(.horizontal, 24)
            } else if gridCards.isEmpty {
                VStack(spacing: 12) {
                    Image(systemName: "tray")
                        .font(.largeTitle)
                        .foregroundStyle(.white.opacity(0.45))
                    Text("当前频道暂无内容")
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.8))
                    Button("刷新看看") {
                        startFeedLoad(reset: true)
                    }
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.white)
                    .padding(.horizontal, 16)
                    .padding(.vertical, 8)
                    .liquidGlassCapsule(tint: Color(hex: mode.accentColor))
                }
                .padding(24)
                .liquidGlassCard(cornerRadius: 20)
                .padding(.top, 140)
            } else {
                LazyVGrid(columns: columns, spacing: 14) {
                    ForEach(gridCards) { card in
                        Button {
                            activeCard = card
                        } label: {
                            MediaCardTile(card: card)
                        }
                        .buttonStyle(.plain)
                        .onAppear {
                            if card.id == gridCards.last?.id, !gridCursor.isEmpty {
                                startFeedLoad(reset: false)
                            }
                        }
                    }
                }
                .padding(.horizontal, 14)
                .padding(.top, 52)
                .padding(.bottom, 92)
            }
        }
        .refreshable {
            await refreshAuth()
            gridCache.removeValue(forKey: selectedChannel)
            await loadFeed(reset: true, channelID: selectedChannel, reqID: UUID())
        }
    }

    private func refreshAuth() async {
        do {
            let states = try await client.authStatus()
            authState = states[mode.id] ?? AuthState(signedIn: false, account: nil, canQr: nil, canImport: nil)
        } catch {
            authState = AuthState(signedIn: false, account: nil, canQr: nil, canImport: nil)
        }
    }

    private func loadChannelsAndFeed() async {
        channels = []
        verticalCards = []
        gridCards = []
        errorMsg = nil
        let optimisticChannel = (mode.id == "douyin") ? "recommend" : ""
        if !optimisticChannel.isEmpty {
            selectedChannel = optimisticChannel
            startFeedLoad(reset: true)
            if let list = try? await client.channels(mode: mode.id) {
                channels = list
                if !list.contains(where: { $0.id == selectedChannel }), let first = list.first {
                    selectedChannel = first.id
                    startFeedLoad(reset: true)
                }
            }
            return
        }
        selectedChannel = ""
        do {
            let list = try await client.channels(mode: mode.id)
            channels = list
            selectedChannel = list.first?.id ?? ""
        } catch {
            // Fallback with empty channel
        }
        startFeedLoad(reset: true)
    }

    private func startFeedLoad(reset: Bool) {
        if !reset && isLoading { return }
        if reset {
            feedTask?.cancel()
        }
        let targetChannel = selectedChannel
        let reqID = UUID()
        activeRequestID = reqID
        feedTask = Task {
            await loadFeed(reset: reset, channelID: targetChannel, reqID: reqID)
        }
    }

    private func loadFeed(reset: Bool, channelID: String, reqID: UUID) async {
        isLoading = true
        if reset { errorMsg = nil }
        let verticalTarget = isVerticalFeedChannel
        var curCursor = reset ? "" : (verticalTarget ? verticalCursor : gridCursor)
        do {
            if verticalTarget {
                var collected: [MediaCard] = []
                var fallback: [MediaCard] = []
                let existingKeys = reset ? Set<String>() : Set(verticalCards.map(\.uniqueKey))
                var batchSeen = existingKeys
                var nextCur = curCursor

                // On cold start (reset == true), fetch strictly 1 page so the first video
                // starts immediately instead of waiting on up to 3 sequential upstream requests.
                let maxPages = reset ? 1 : (dedupRecommend ? 3 : 1)
                for _ in 0..<maxPages {
                    let page = try await client.feed(mode: mode.id, channel: channelID, cursor: nextCur)
                    guard !Task.isCancelled, reqID == activeRequestID, channelID == selectedChannel else { return }
                    let incoming = page.allCards
                    nextCur = page.nextCursor ?? ""

                    for item in incoming {
                        if batchSeen.contains(item.uniqueKey) { continue }
                        batchSeen.insert(item.uniqueKey)
                        if !dedupRecommend || !RecommendDeduper.shared.contains(item.uniqueKey) {
                            collected.append(item)
                        } else {
                            fallback.append(item)
                        }
                    }
                    if collected.count >= (reset ? 1 : 4) || nextCur.isEmpty {
                        break
                    }
                }

                // If every single item across 3 pages was already seen, fall back gracefully so screen is never empty
                let rawFinal = collected.isEmpty ? fallback : collected
                let finalItems = RecommendDeduper.shared.diversify(rawFinal)
                if !reset && !finalItems.isEmpty {
                    verticalCards.append(contentsOf: finalItems)
                } else if reset {
                    verticalCards = finalItems
                    verticalIndex = finalItems.first?.uniqueKey
                    if prefetchNextEnabled && finalItems.count > 1 {
                        let q = preferredQuality
                        let second = finalItems[1]
                        Task(priority: .utility) {
                            // Let video #0 finish DNS/TLS/initial buffer before prefetching video #1.
                            try? await Task.sleep(nanoseconds: 3_500_000_000)
                            guard !Task.isCancelled else { return }
                            await client.prefetchPlay(source: second.source, id: second.id, quality: q)
                        }
                    }
                }
                verticalCursor = nextCur
            } else {
                let page = try await client.feed(mode: mode.id, channel: channelID, cursor: curCursor)
                guard !Task.isCancelled, reqID == activeRequestID, channelID == selectedChannel else { return }
                let incoming = page.allCards
                if reset {
                    gridCards = incoming
                } else {
                    let seen = Set(gridCards.map(\.uniqueKey))
                    gridCards.append(contentsOf: incoming.filter { !seen.contains($0.uniqueKey) })
                }
                gridCursor = page.nextCursor ?? ""
                if !gridCards.isEmpty {
                    gridCache[channelID] = ChannelSnapshot(cards: gridCards, nextCursor: gridCursor)
                }
            }
        } catch {
            guard !Task.isCancelled, reqID == activeRequestID, channelID == selectedChannel else { return }
            if reset { errorMsg = error.localizedDescription }
        }
        if reqID == activeRequestID {
            isLoading = false
        }
    }
}

struct MediaCardTile: View {
    let card: MediaCard

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ZStack(alignment: .bottomTrailing) {
                Color.white.opacity(0.08)
                    .frame(height: (card.isVertical ?? false) ? 200 : 112)
                    .overlay {
                        AsyncImage(url: URL(string: card.cover ?? "")) { phase in
                            if case .success(let image) = phase {
                                image
                                    .resizable()
                                    .scaledToFill()
                            }
                        }
                    }
                    .clipped()

                if card.isLive == true {
                    HStack(spacing: 4) {
                        Circle().fill(Color.red).frame(width: 6, height: 6)
                        Text("LIVE")
                            .font(.caption2.weight(.bold))
                    }
                    .foregroundStyle(.white)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 3)
                    .background(Color.black.opacity(0.65), in: Capsule())
                    .padding(6)
                } else if let badge = card.badge, !badge.isEmpty {
                    Text(badge)
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .liquidGlassCapsule(interactive: false)
                        .padding(6)
                }

                if let prog = card.progressSec, let dur = card.durationSec, prog > 0, dur > 0 {
                    let ratio = min(max(Double(prog) / Double(dur), 0.04), 1.0)
                    GeometryReader { g in
                        VStack {
                            Spacer()
                            ZStack(alignment: .leading) {
                                Rectangle().fill(Color.white.opacity(0.28)).frame(height: 3)
                                Rectangle().fill(Color.douyinAccent).frame(width: g.size.width * ratio, height: 3)
                            }
                        }
                    }
                }
            }
            .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))

            Text(card.title)
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white)
                .lineLimit(2)

            if let author = card.author, !author.isEmpty {
                Text(author)
                    .font(.caption2)
                    .foregroundStyle(.white.opacity(0.6))
                    .lineLimit(1)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}
