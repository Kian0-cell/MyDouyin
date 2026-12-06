import SwiftUI

struct SearchView: View {
    let client: CoreClient

    @State private var query = ""
    @State private var sections: [SearchSection] = []
    @State private var searching = false
    @State private var activeCard: MediaCard?
    @State private var debounceTask: Task<Void, Never>?
    @State private var loginTargetMode: String?

    var body: some View {
        ZStack(alignment: .top) {
            Color.black.ignoresSafeArea()

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    if searching && sections.isEmpty {
                        HStack {
                            Spacer()
                            ProgressView("搜索全平台…").tint(.white).foregroundStyle(.white.opacity(0.8))
                            Spacer()
                        }
                        .padding(.top, 80)
                    } else if sections.isEmpty {
                        ContentUnavailableView(
                            "全平台聚合搜索",
                            systemImage: "magnifyingglass",
                            description: Text("支持抖音、红果短剧、B 站、YouTube、人人与网盘\n已启用 450ms 防抖与短期结果缓存")
                        )
                        .foregroundStyle(.white.opacity(0.8))
                        .padding(.top, 90)
                    } else {
                        ForEach(sections) { sec in
                            if let items = sec.items, !items.isEmpty {
                                VStack(alignment: .leading, spacing: 10) {
                                    Text(sec.label)
                                        .font(.headline.weight(.bold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 16)
                                    ScrollView(.horizontal, showsIndicators: false) {
                                        HStack(spacing: 12) {
                                            ForEach(items) { item in
                                                Button {
                                                    activeCard = item
                                                } label: {
                                                    MediaCardTile(card: item)
                                                        .frame(width: 150)
                                                }
                                                .buttonStyle(.plain)
                                            }
                                        }
                                        .padding(.horizontal, 16)
                                    }
                                }
                            } else if let err = sec.error, !err.isEmpty {
                                HStack(spacing: 10) {
                                    VStack(alignment: .leading, spacing: 3) {
                                        Text(sec.label)
                                            .font(.subheadline.weight(.bold))
                                            .foregroundStyle(.white)
                                        Text(err)
                                            .font(.caption)
                                            .foregroundStyle(.white.opacity(0.72))
                                            .lineLimit(2)
                                    }
                                    Spacer()
                                    Button("去登录/验证") {
                                        loginTargetMode = sec.source
                                    }
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 7)
                                    .liquidGlassCapsule(tint: .douyinAccent)
                                }
                                .padding(14)
                                .liquidGlassCard(cornerRadius: 16)
                                .padding(.horizontal, 16)
                            }
                        }
                    }
                }
                .padding(.top, 70)
                .padding(.bottom, 105)
            }

            HStack(spacing: 10) {
                Image(systemName: "magnifyingglass")
                    .foregroundStyle(.white.opacity(0.75))
                TextField("搜索视频、短剧、UP主…", text: $query)
                    .foregroundStyle(.white)
                    .submitLabel(.search)
                    .onSubmit {
                        debounceTask?.cancel()
                        Task { await runSearch(forceRefresh: false) }
                    }
                if searching {
                    ProgressView()
                        .tint(.white)
                        .controlSize(.small)
                }
                if !query.isEmpty {
                    Button {
                        debounceTask?.cancel()
                        query = ""
                        sections = []
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .foregroundStyle(.white.opacity(0.6))
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 11)
            .liquidGlassCapsule(interactive: true)
            .padding(.horizontal, 16)
            .padding(.top, 8)
        }
        .onChange(of: query) { _, newValue in
            debounceTask?.cancel()
            let trimmed = newValue.trimmingCharacters(in: .whitespacesAndNewlines)
            guard trimmed.count >= 2 else {
                if trimmed.isEmpty { sections = [] }
                return
            }
            debounceTask = Task {
                try? await Task.sleep(nanoseconds: 450_000_000)
                guard !Task.isCancelled else { return }
                await runSearch(forceRefresh: false)
            }
        }
        .fullScreenCover(item: $activeCard) { card in
            VideoPlayerView(client: client, card: card, isEmbedded: false)
        }
        .sheet(isPresented: Binding(
            get: { loginTargetMode != nil },
            set: { if !$0 { loginTargetMode = nil } }
        )) {
            LoginSheetView(client: client, initialMode: loginTargetMode ?? "douyin") {
                Task { await runSearch(forceRefresh: true) }
            }
        }
    }

    private func runSearch(forceRefresh: Bool) async {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        searching = true
        defer { searching = false }
        sections = (try? await client.search(keyword: trimmed, forceRefresh: forceRefresh)) ?? []
    }
}
