import SwiftUI

/// Full-screen vertical swipeable player for an author's videos,
/// allowing continuous up/down swiping through all works with auto-pagination
/// and left-edge swipe-right to return to the author grid.
private struct AuthorFeedPlayerView: View {
    let client: CoreClient
    @Binding var items: [MediaCard]
    let initialKey: String
    let hasMore: Bool
    let onLoadMore: () -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var currentKey: String?

    var body: some View {
        ZStack(alignment: .topLeading) {
            Color.black.ignoresSafeArea()

            ScrollView(.vertical) {
                LazyVStack(spacing: 0) {
                    ForEach(items) { card in
                        let isCurrent = (currentKey ?? initialKey) == card.uniqueKey
                        VideoPlayerView(client: client, card: card, isEmbedded: true, isActive: isCurrent, bottomClearance: 24)
                            .containerRelativeFrame([.horizontal, .vertical])
                            .id(card.uniqueKey)
                            .onAppear {
                                if let idx = items.firstIndex(where: { $0.uniqueKey == card.uniqueKey }),
                                   idx >= max(0, items.count - 3),
                                   hasMore {
                                    onLoadMore()
                                }
                            }
                    }
                }
                .scrollTargetLayout()
            }
            .scrollTargetBehavior(.paging)
            .scrollPosition(id: $currentKey)
            .ignoresSafeArea()
            .onChange(of: currentKey) { _, newKey in
                if let newKey,
                   let idx = items.firstIndex(where: { $0.uniqueKey == newKey }),
                   idx >= max(0, items.count - 3),
                   hasMore {
                    onLoadMore()
                }
            }

            // Floating Liquid Glass back button
            Button {
                ActiveAudioPlayerRegistry.shared.pauseAll()
                dismiss()
            } label: {
                Image(systemName: "chevron.left")
                    .font(.headline.weight(.semibold))
                    .foregroundStyle(.white)
                    .frame(width: 38, height: 38)
                    .liquidGlassCircle()
            }
            .padding(.leading, 16)
            .padding(.top, 10)
        }
        .simultaneousGesture(
            DragGesture(minimumDistance: 30)
                .onEnded { value in
                    if value.startLocation.x < 44
                        && value.translation.width > 75
                        && abs(value.translation.width) > abs(value.translation.height) * 1.3 {
                        ActiveAudioPlayerRegistry.shared.pauseAll()
                        dismiss()
                    }
                }
        )
        .onAppear {
            if currentKey == nil {
                currentKey = initialKey
            }
        }
    }
}

/// Native author profile & video grid view opened by tapping an author's `@name`
/// in the player HUD. Supports Douyin and Bilibili author spaces with follow toggle,
/// pagination, left-edge swipe back, and continuous vertical swipe playback.
struct AuthorProfileView: View {
    let client: CoreClient
    let source: String
    let authorId: String
    let authorName: String

    @Environment(\.dismiss) private var dismiss
    @State private var profile: AuthorProfile?
    @State private var items: [MediaCard] = []
    @State private var nextCursor = ""
    @State private var hasMore = false
    @State private var isLoading = true
    @State private var isLoadingMore = false
    @State private var errorMessage: String?
    @State private var followed = false
    @State private var activeCard: MediaCard?

    private var columns: [GridItem] {
        let count = source == "bili" ? 2 : 3
        return Array(repeating: GridItem(.flexible(), spacing: 8), count: count)
    }

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()

                ScrollView {
                    VStack(alignment: .leading, spacing: 18) {
                        headerCard

                        if isLoading && items.isEmpty {
                            HStack {
                                Spacer()
                                ProgressView("正在加载作者作品…")
                                    .tint(.white)
                                    .foregroundStyle(.white.opacity(0.75))
                                Spacer()
                            }
                            .padding(.top, 50)
                        } else if let errorMessage, items.isEmpty {
                            VStack(spacing: 12) {
                                Image(systemName: "person.crop.circle.badge.exclamationmark")
                                    .font(.largeTitle)
                                    .foregroundStyle(.white.opacity(0.6))
                                Text(errorMessage)
                                    .font(.subheadline)
                                    .foregroundStyle(.white.opacity(0.8))
                                    .multilineTextAlignment(.center)
                                Button("重试") {
                                    Task { await loadInitial() }
                                }
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 18)
                                .padding(.vertical, 8)
                                .liquidGlassCapsule(tint: .douyinAccent)
                            }
                            .frame(maxWidth: .infinity)
                            .padding(.top, 40)
                            .padding(.horizontal, 24)
                        } else if items.isEmpty {
                            Text("暂未获取到该作者的公开视频")
                                .font(.subheadline)
                                .foregroundStyle(.white.opacity(0.6))
                                .frame(maxWidth: .infinity)
                                .padding(.top, 40)
                        } else {
                            LazyVGrid(columns: columns, spacing: 10) {
                                ForEach(items) { card in
                                    Button {
                                        activeCard = card
                                    } label: {
                                        authorVideoTile(card)
                                    }
                                    .buttonStyle(.plain)
                                    .onAppear {
                                        if card.uniqueKey == items.last?.uniqueKey && hasMore && !isLoadingMore {
                                            Task { await loadMore() }
                                        }
                                    }
                                }
                            }
                            .padding(.horizontal, 12)

                            if isLoadingMore {
                                HStack {
                                    Spacer()
                                    ProgressView().tint(.white)
                                    Spacer()
                                }
                                .padding(.vertical, 16)
                            } else if hasMore {
                                Button {
                                    Task { await loadMore() }
                                } label: {
                                    Text("加载更多作品")
                                        .font(.caption.weight(.semibold))
                                        .foregroundStyle(.white.opacity(0.85))
                                        .frame(maxWidth: .infinity)
                                        .padding(.vertical, 10)
                                        .liquidGlassCapsule()
                                }
                                .padding(.horizontal, 24)
                                .padding(.vertical, 8)
                            }
                        }
                    }
                    .padding(.top, 8)
                    .padding(.bottom, 32)
                }
            }
            .navigationTitle(profile?.name.isEmpty == false ? (profile?.name ?? authorName) : (authorName.isEmpty ? "作者主页" : authorName))
            .navigationBarTitleDisplayMode(.inline)
            .toolbarColorScheme(.dark, for: .navigationBar)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        dismiss()
                    } label: {
                        Image(systemName: "chevron.left")
                            .font(.headline.weight(.semibold))
                            .foregroundStyle(.white)
                    }
                }
            }
        }
        .preferredColorScheme(.dark)
        .simultaneousGesture(
            DragGesture(minimumDistance: 28)
                .onEnded { value in
                    if value.startLocation.x < 44
                        && value.translation.width > 70
                        && abs(value.translation.width) > abs(value.translation.height) * 1.25 {
                        dismiss()
                    }
                }
        )
        .task {
            await loadInitial()
        }
        .fullScreenCover(item: $activeCard) { card in
            AuthorFeedPlayerView(
                client: client,
                items: $items,
                initialKey: card.uniqueKey,
                hasMore: hasMore,
                onLoadMore: {
                    Task { await loadMore() }
                }
            )
        }
    }

    private var headerCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 14) {
                AsyncImage(url: URL(string: profile?.avatar ?? "")) { phase in
                    switch phase {
                    case .success(let image):
                        image.resizable().scaledToFill()
                    default:
                        Circle()
                            .fill(Color.white.opacity(0.14))
                            .overlay(
                                Image(systemName: "person.fill")
                                    .font(.title2)
                                    .foregroundStyle(.white.opacity(0.65))
                            )
                    }
                }
                .frame(width: 62, height: 62)
                .clipShape(Circle())
                .overlay(Circle().strokeBorder(Color.white.opacity(0.22), lineWidth: 1))

                VStack(alignment: .leading, spacing: 4) {
                    Text(profile?.name.isEmpty == false ? (profile?.name ?? authorName) : authorName)
                        .font(.title3.weight(.bold))
                        .foregroundStyle(.white)
                        .lineLimit(1)

                    HStack(spacing: 8) {
                        if let handle = profile?.handle, !handle.isEmpty {
                            Text("号：\(handle)")
                                .font(.caption2)
                                .foregroundStyle(.white.opacity(0.6))
                        }
                        if let place = profile?.place, !place.isEmpty {
                            Text("IP：\(place)")
                                .font(.caption2)
                                .foregroundStyle(.white.opacity(0.6))
                        }
                    }
                }

                Spacer()

                if profile?.canFollow == true {
                    Button {
                        toggleFollow()
                    } label: {
                        Text(followed ? "已关注" : "+ 关注")
                            .font(.caption.weight(.bold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 7)
                            .liquidGlassCapsule(interactive: true, tint: followed ? nil : .douyinAccent)
                    }
                    .buttonStyle(.plain)
                }
            }

            if let sig = profile?.signature, !sig.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                Text(sig)
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.8))
                    .lineLimit(3)
            }

            if let p = profile, (p.followers ?? 0) > 0 || (p.liked ?? 0) > 0 || (p.works ?? 0) > 0 {
                HStack(spacing: 18) {
                    statItem(value: formatNum(p.followers ?? 0), label: "粉丝")
                    statItem(value: formatNum(p.liked ?? 0), label: "获赞")
                    statItem(value: "\(p.works ?? items.count)", label: "作品")
                }
                .padding(.top, 2)
            }
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
        .padding(.horizontal, 12)
    }

    private func statItem(value: String, label: String) -> some View {
        HStack(spacing: 4) {
            Text(value)
                .font(.subheadline.weight(.bold))
                .foregroundStyle(.white)
            Text(label)
                .font(.caption2)
                .foregroundStyle(.white.opacity(0.6))
        }
    }

    private func authorVideoTile(_ card: MediaCard) -> some View {
        let isWide = source == "bili"
        return VStack(alignment: .leading, spacing: 5) {
            ZStack(alignment: .bottomLeading) {
                Color.white.opacity(0.08)
                    .aspectRatio(isWide ? 16.0 / 10.0 : 3.0 / 4.0, contentMode: .fit)
                    .overlay {
                        AsyncImage(url: URL(string: card.cover ?? "")) { phase in
                            if case .success(let image) = phase {
                                image.resizable().scaledToFill()
                            }
                        }
                    }
                    .clipped()

                LinearGradient(
                    colors: [.clear, .black.opacity(0.65)],
                    startPoint: .center,
                    endPoint: .bottom
                )
                .allowsHitTesting(false)

                if let sub = card.subtitle, !sub.isEmpty {
                    Text(sub)
                        .font(.system(size: 10, weight: .medium))
                        .foregroundStyle(.white.opacity(0.9))
                        .lineLimit(1)
                        .padding(6)
                }
            }
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(Color.white.opacity(0.12), lineWidth: 0.5)
            )

            Text(card.title)
                .font(.caption2.weight(.medium))
                .foregroundStyle(.white.opacity(0.9))
                .lineLimit(2)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func loadInitial() async {
        isLoading = true
        errorMessage = nil
        defer { isLoading = false }
        guard !authorId.isEmpty else {
            errorMessage = "当前视频未提供作者 ID"
            return
        }
        do {
            let page = try await client.authorVideos(mode: source, authorId: authorId, name: authorName, cursor: "")
            profile = page.author
            followed = page.author.followed == true
            items = page.items ?? []
            nextCursor = page.nextCursor ?? ""
            hasMore = (page.hasMore ?? false) || !nextCursor.isEmpty
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func loadMore() async {
        guard hasMore, !nextCursor.isEmpty, !isLoadingMore else { return }
        isLoadingMore = true
        defer { isLoadingMore = false }
        do {
            let page = try await client.authorVideos(mode: source, authorId: authorId, name: authorName, cursor: nextCursor)
            let incoming = page.items ?? []
            let seen = Set(items.map(\.uniqueKey))
            let fresh = incoming.filter { !seen.contains($0.uniqueKey) }
            items.append(contentsOf: fresh)
            nextCursor = page.nextCursor ?? ""
            hasMore = ((page.hasMore ?? false) || !nextCursor.isEmpty) && !fresh.isEmpty
        } catch {
            hasMore = false
        }
    }

    private func toggleFollow() {
        let target = !followed
        followed = target
        Task {
            try? await client.interact(
                source: source,
                id: items.first?.id ?? "",
                authorId: authorId,
                action: "follow",
                on: target
            )
        }
    }

    private func formatNum(_ n: Int) -> String {
        if n >= 10000 {
            return String(format: "%.1fw", Double(n) / 10000.0)
        }
        return "\(n)"
    }
}
