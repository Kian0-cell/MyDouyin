import SwiftUI

struct SearchView: View {
    let client: CoreClient

    @State private var query = ""
    @State private var sections: [SearchSection] = []
    @State private var searching = false
    @State private var activeCard: MediaCard?

    var body: some View {
        ZStack(alignment: .top) {
            Color.black.ignoresSafeArea()

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    if searching {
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
                            description: Text("支持抖音、红果短剧、B 站、YouTube、人人与网盘")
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
                            }
                        }
                    }
                }
                .padding(.top, 72)
                .padding(.bottom, 110)
            }

            HStack(spacing: 10) {
                Image(systemName: "magnifyingglass")
                    .foregroundStyle(.white.opacity(0.75))
                TextField("搜索视频、短剧、UP主…", text: $query)
                    .foregroundStyle(.white)
                    .submitLabel(.search)
                    .onSubmit {
                        Task { await runSearch() }
                    }
                if !query.isEmpty {
                    Button {
                        query = ""
                        sections = []
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .foregroundStyle(.white.opacity(0.6))
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
            .liquidGlassCapsule(interactive: true)
            .padding(.horizontal, 16)
            .padding(.top, 8)
        }
        .fullScreenCover(item: $activeCard) { card in
            VideoPlayerView(client: client, card: card, isEmbedded: false)
        }
    }

    private func runSearch() async {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        searching = true
        defer { searching = false }
        sections = (try? await client.search(keyword: trimmed)) ?? []
    }
}
