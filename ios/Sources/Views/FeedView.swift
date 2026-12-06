import SwiftUI

struct FeedView: View {
    let client: CoreClient
    let mode: ModeInfo
    var isTabActive: Bool = true

    @AppStorage("ios.preferredQuality") private var preferredQuality = ""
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

    private let columns = [
        GridItem(.flexible(), spacing: 12),
        GridItem(.flexible(), spacing: 12)
    ]

    var body: some View {
        ZStack(alignment: .top) {
            Color.black.ignoresSafeArea()

            if mode.isVertical && !cards.isEmpty {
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
                Task {
                    await refreshAuth()
                    await loadFeed(reset: true)
                }
            }
        }
        .task(id: mode.id) {
            await refreshAuth()
            await loadChannelsAndFeed()
        }
    }

    /// Minimal, unobstructed top channel strip with active underline + compact login button.
    private var topAiryHeader: some View {
        HStack(spacing: 10) {
            if !channels.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 20) {
                        ForEach(channels) { ch in
                            let selected = ch.id == selectedChannel
                            Button {
                                guard selectedChannel != ch.id else { return }
                                withAnimation(.snappy) {
                                    selectedChannel = ch.id
                                    cards = []
                                    verticalIndex = nil
                                    nextCursor = ""
                                    errorMsg = nil
                                }
                                Task { await loadFeed(reset: true) }
                            } label: {
                                VStack(spacing: 4) {
                                    Text(ch.title)
                                        .font(.system(size: 16, weight: selected ? .bold : .medium))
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
                    .padding(.leading, 18)
                    .padding(.trailing, 8)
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
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
            }
            .padding(.trailing, 10)
        }
        .padding(.top, 6)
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
                                Task { await loadFeed(reset: false) }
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
        guard let currentKey,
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
                    .padding(.top, 140)
            } else if let errorMsg, cards.isEmpty {
                VStack(spacing: 12) {
                    Text(errorMsg)
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.85))
                        .multilineTextAlignment(.center)
                    HStack(spacing: 10) {
                        Button("重新加载") {
                            Task { await loadFeed(reset: true) }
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
                .padding(.top, 120)
                .padding(.horizontal, 24)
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
                                Task { await loadFeed(reset: false) }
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
            await loadFeed(reset: true)
        }
    }

    private func refreshAuth() async {
        if let states = try? await client.authStatus() {
            authState = states[mode.id]
        }
    }

    private func loadChannelsAndFeed() async {
        channels = []
        cards = []
        selectedChannel = ""
        errorMsg = nil
        do {
            let list = try await client.channels(mode: mode.id)
            channels = list
            selectedChannel = list.first?.id ?? ""
        } catch {
            // Some modes work with empty channel fallback
        }
        await loadFeed(reset: true)
    }

    private func loadFeed(reset: Bool) async {
        if isLoading { return }
        isLoading = true
        defer { isLoading = false }
        if reset { errorMsg = nil }
        do {
            let page = try await client.feed(mode: mode.id, channel: selectedChannel, cursor: reset ? "" : nextCursor)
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
        } catch {
            if reset { errorMsg = error.localizedDescription }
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

                if let badge = card.badge, !badge.isEmpty {
                    Text(badge)
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .liquidGlassCapsule(interactive: false)
                        .padding(6)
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
