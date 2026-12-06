import SwiftUI

private struct ChannelSnapshot {
    let cards: [MediaCard]
    let nextCursor: String
    let verticalIndex: String?
}

struct FeedView: View {
    let client: CoreClient
    let mode: ModeInfo
    let modes: [ModeInfo]
    @Binding var selectedModeID: String
    var isTabActive: Bool = true

    @AppStorage("ios.preferredQuality") private var preferredQuality = ""
    @AppStorage("ios.prefetchNextEnabled") private var prefetchNextEnabled = true
    @State private var channels: [ChannelTab] = []
    @State private var selectedChannel = ""
    @State private var cards: [MediaCard] = []
    @State private var nextCursor = ""
    @State private var isLoading = false
    @State private var errorMsg: String?
    @State private var activeCard: MediaCard?
    @State private var verticalIndex: String?
    @State private var authState: AuthState?
    @State private var showLoginSheet = false
    @State private var channelCache: [String: ChannelSnapshot] = [:]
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

            if isVerticalFeedChannel && !cards.isEmpty {
                verticalFeed
            } else {
                gridFeed
            }

            topAiryHeader
        }
        .fullScreenCover(item: $activeCard) { card in
            VideoPlayerView(client: client, card: card, isEmbedded: false, isActive: true)
        }
        .sheet(isPresented: $showLoginSheet) {
            LoginSheetView(client: client, initialMode: mode.id) {
                channelCache.removeAll()
                Task {
                    await refreshAuth()
                    startFeedLoad(reset: true)
                }
            }
        }
        .task(id: mode.id) {
            // Returning from Settings/Search tab must NOT reload the current feed!
            if !cards.isEmpty {
                await refreshAuth()
                return
            }
            feedTask?.cancel()
            channelCache.removeAll()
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

    /// Minimal, unobstructed top bar: platform switcher on left, channels in center, login on right.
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

        // Snapshot current channel before switching away so switching back is 0ms instant
        if !selectedChannel.isEmpty && !cards.isEmpty {
            channelCache[selectedChannel] = ChannelSnapshot(
                cards: cards,
                nextCursor: nextCursor,
                verticalIndex: verticalIndex
            )
        }

        feedTask?.cancel()
        ActiveAudioPlayerRegistry.shared.pauseAll()
        withAnimation(.easeOut(duration: 0.16)) {
            selectedChannel = targetID
        }

        // Restore cached channel immediately without animating ScrollView teardown
        if let snap = channelCache[targetID], !snap.cards.isEmpty {
            errorMsg = nil
            isLoading = false
            cards = snap.cards
            nextCursor = snap.nextCursor
            verticalIndex = snap.verticalIndex ?? snap.cards.first?.uniqueKey
            prefetchNextCard(after: verticalIndex)
        } else {
            cards = []
            verticalIndex = nil
            nextCursor = ""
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
                ForEach(cards) { card in
                    let isCurrent = isTabActive && !showLoginSheet && activeCard == nil && (verticalIndex ?? cards.first?.uniqueKey) == card.uniqueKey
                    VideoPlayerView(client: client, card: card, isEmbedded: true, isActive: isCurrent)
                        .containerRelativeFrame([.horizontal, .vertical])
                        .id(card.uniqueKey)
                        .onAppear {
                            if verticalIndex == nil {
                                verticalIndex = card.uniqueKey
                            }
                            if card.id == cards.last?.id, !nextCursor.isEmpty {
                                startFeedLoad(reset: false)
                            }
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
        }
    }

    private func prefetchNextCard(after currentKey: String?) {
        guard prefetchNextEnabled,
              let currentKey,
              let idx = cards.firstIndex(where: { $0.uniqueKey == currentKey }),
              idx + 1 < cards.count else { return }
        let next = cards[idx + 1]
        let q = preferredQuality
        Task(priority: .utility) {
            await client.prefetchPlay(source: next.source, id: next.id, quality: q)
        }
    }

    private var gridFeed: some View {
        ScrollView {
            if isLoading && cards.isEmpty {
                ProgressView("载入中…")
                    .tint(.white)
                    .foregroundStyle(.white.opacity(0.8))
                    .padding(.top, 160)
            } else if let errorMsg, cards.isEmpty {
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
            } else if cards.isEmpty {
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
                    ForEach(cards) { card in
                        Button {
                            activeCard = card
                        } label: {
                            MediaCardTile(card: card)
                        }
                        .buttonStyle(.plain)
                        .onAppear {
                            if card.id == cards.last?.id, !nextCursor.isEmpty {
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
            channelCache.removeValue(forKey: selectedChannel)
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
        cards = []
        errorMsg = nil
        // For Douyin cold start, kick off "recommend" feed in parallel with channels() to save an entire RTT!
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
            // Some modes work with empty channel fallback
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
        do {
            let page = try await client.feed(mode: mode.id, channel: channelID, cursor: reset ? "" : nextCursor)
            guard !Task.isCancelled, reqID == activeRequestID, channelID == selectedChannel else { return }
            let incoming = page.allCards
            if reset {
                cards = incoming
                verticalIndex = incoming.first?.uniqueKey
                if incoming.count > 1 {
                    let second = incoming[1]
                    let q = preferredQuality
                    Task(priority: .utility) {
                        await client.prefetchPlay(source: second.source, id: second.id, quality: q)
                    }
                }
            } else {
                let seen = Set(cards.map(\.uniqueKey))
                cards.append(contentsOf: incoming.filter { !seen.contains($0.uniqueKey) })
            }
            nextCursor = page.nextCursor ?? ""
            if !cards.isEmpty {
                channelCache[channelID] = ChannelSnapshot(
                    cards: cards,
                    nextCursor: nextCursor,
                    verticalIndex: verticalIndex
                )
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
                AsyncImage(url: URL(string: card.cover ?? "")) { phase in
                    switch phase {
                    case .success(let image):
                        image.resizable().scaledToFill()
                    default:
                        Color.white.opacity(0.08)
                    }
                }
                .frame(height: (card.isVertical ?? false) ? 210 : 120)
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
    }
}
