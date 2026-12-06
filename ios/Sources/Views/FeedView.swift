import SwiftUI

struct FeedView: View {
    let client: CoreClient
    let mode: ModeInfo

    @State private var channels: [ChannelTab] = []
    @State private var selectedChannel = ""
    @State private var cards: [MediaCard] = []
    @State private var nextCursor = ""
    @State private var isLoading = false
    @State private var errorMsg: String?
    @State private var activeCard: MediaCard?
    @State private var verticalIndex: String?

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

            if !channels.isEmpty {
                channelStrip
            }
        }
        .fullScreenCover(item: $activeCard) { card in
            VideoPlayerView(client: client, card: card, isEmbedded: false)
        }
        .task(id: mode.id) {
            await loadChannelsAndFeed()
        }
    }

    private var channelStrip: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            LiquidGlassGroup(spacing: 8) {
                HStack(spacing: 8) {
                    ForEach(channels) { ch in
                        let selected = ch.id == selectedChannel
                        Button {
                            selectedChannel = ch.id
                            Task { await loadFeed(reset: true) }
                        } label: {
                            Text(ch.title)
                                .font(.subheadline.weight(selected ? .bold : .medium))
                                .foregroundStyle(selected ? .white : .white.opacity(0.75))
                                .padding(.horizontal, 14)
                                .padding(.vertical, 8)
                                .liquidGlassCapsule(
                                    interactive: true,
                                    tint: selected ? Color(hex: mode.accentColor) : nil
                                )
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 8)
            }
        }
    }

    private var verticalFeed: some View {
        ScrollView(.vertical) {
            LazyVStack(spacing: 0) {
                ForEach(cards) { card in
                    VideoPlayerView(client: client, card: card, isEmbedded: true)
                        .containerRelativeFrame([.horizontal, .vertical])
                        .id(card.uniqueKey)
                        .onAppear {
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
                    Button("重新加载") {
                        Task { await loadFeed(reset: true) }
                    }
                    .foregroundStyle(.white)
                    .padding(.horizontal, 18)
                    .padding(.vertical, 8)
                    .liquidGlassCapsule(tint: Color(hex: mode.accentColor))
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
                .padding(.top, channels.isEmpty ? 16 : 64)
                .padding(.bottom, 108)
            }
        }
        .refreshable {
            await loadFeed(reset: true)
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
