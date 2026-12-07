import SwiftUI

struct MediaDetailSheet: View {
    let client: CoreClient
    let card: MediaCard
    let onSelectEpisode: (String, Int) -> Void
    let onSelectRelated: (MediaCard) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var detail: MediaDetail?
    @State private var isLoading = true
    @State private var errorText: String?
    @State private var selectedRouteID: String = ""

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()
                if isLoading {
                    ProgressView("正在加载详情…").tint(.white)
                } else if let errorText {
                    ContentUnavailableView("无法加载详情", systemImage: "exclamationmark.triangle", description: Text(errorText))
                        .foregroundStyle(.white.opacity(0.8))
                } else if let detail {
                    ScrollView {
                        VStack(alignment: .leading, spacing: 16) {
                            HStack(alignment: .top, spacing: 14) {
                                AsyncImage(url: URL(string: detail.card.cover ?? card.cover ?? "")) { phase in
                                    if case .success(let img) = phase {
                                        img.resizable().scaledToFill()
                                    } else {
                                        Color.white.opacity(0.08)
                                    }
                                }
                                .frame(width: 108, height: 148)
                                .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))

                                VStack(alignment: .leading, spacing: 6) {
                                    Text(detail.card.title)
                                        .font(.headline.weight(.bold))
                                        .foregroundStyle(.white)
                                    if let author = detail.card.author, !author.isEmpty {
                                        Text(author)
                                            .font(.caption.weight(.semibold))
                                            .foregroundStyle(Color.douyinAccent)
                                    }
                                    let meta = [detail.year, detail.area].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
                                    if !meta.isEmpty {
                                        Text(meta)
                                            .font(.caption)
                                            .foregroundStyle(.white.opacity(0.65))
                                    }
                                    if let tags = detail.tags, !tags.isEmpty {
                                        ScrollView(.horizontal, showsIndicators: false) {
                                            HStack(spacing: 6) {
                                                ForEach(tags.prefix(6), id: \.self) { tag in
                                                    Text(tag)
                                                        .font(.caption2)
                                                        .foregroundStyle(.white.opacity(0.85))
                                                        .padding(.horizontal, 8)
                                                        .padding(.vertical, 3)
                                                        .background(Color.white.opacity(0.12), in: Capsule())
                                                }
                                            }
                                        }
                                    }
                                    if let actors = detail.actors, !actors.isEmpty {
                                        Text("主演：\(actors.prefix(4).joined(separator: " / "))")
                                            .font(.caption2)
                                            .foregroundStyle(.white.opacity(0.65))
                                            .lineLimit(2)
                                    }
                                }
                            }
                            .padding(14)
                            .liquidGlassCard(cornerRadius: 18)

                            if let desc = detail.description, !desc.isEmpty {
                                VStack(alignment: .leading, spacing: 6) {
                                    Text("简介")
                                        .font(.subheadline.weight(.bold))
                                        .foregroundStyle(.white)
                                    Text(desc)
                                        .font(.footnote)
                                        .foregroundStyle(.white.opacity(0.82))
                                        .lineSpacing(3)
                                }
                                .padding(14)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .liquidGlassCard(cornerRadius: 16)
                            }

                            if let routes = detail.routes, !routes.isEmpty {
                                VStack(alignment: .leading, spacing: 10) {
                                    ScrollView(.horizontal, showsIndicators: false) {
                                        HStack(spacing: 8) {
                                            ForEach(routes) { route in
                                                let active = selectedRouteID == route.id
                                                Button {
                                                    selectedRouteID = route.id
                                                } label: {
                                                    Text(route.name)
                                                        .font(.caption.weight(.semibold))
                                                        .foregroundStyle(.white)
                                                        .padding(.horizontal, 12)
                                                        .padding(.vertical, 7)
                                                        .liquidGlassCapsule(tint: active ? .douyinAccent : nil)
                                                }
                                            }
                                        }
                                    }

                                    let eps = routes.first(where: { $0.id == selectedRouteID })?.episodes ?? routes.first?.episodes ?? []
                                    if !eps.isEmpty {
                                        LazyVGrid(columns: [GridItem(.adaptive(minimum: 84), spacing: 8)], spacing: 8) {
                                            ForEach(eps) { ep in
                                                Button {
                                                    onSelectEpisode(selectedRouteID, ep.index)
                                                    dismiss()
                                                } label: {
                                                    Text(ep.title.isEmpty ? "第\(ep.index + 1)集" : ep.title)
                                                        .font(.caption.weight(.semibold))
                                                        .foregroundStyle(.white)
                                                        .lineLimit(1)
                                                        .frame(maxWidth: .infinity)
                                                        .padding(.vertical, 9)
                                                        .padding(.horizontal, 6)
                                                        .background(Color.white.opacity(0.1), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                                                }
                                            }
                                        }
                                    }
                                }
                                .padding(14)
                                .liquidGlassCard(cornerRadius: 16)
                            }

                            if let related = detail.related, !related.isEmpty {
                                VStack(alignment: .leading, spacing: 10) {
                                    Text("相关推荐")
                                        .font(.subheadline.weight(.bold))
                                        .foregroundStyle(.white)
                                    LazyVGrid(columns: [GridItem(.flexible(), spacing: 10), GridItem(.flexible(), spacing: 10)], spacing: 10) {
                                        ForEach(related.prefix(8), id: \.uniqueKey) { rel in
                                            Button {
                                                onSelectRelated(rel)
                                                dismiss()
                                            } label: {
                                                VStack(alignment: .leading, spacing: 4) {
                                                    AsyncImage(url: URL(string: rel.cover ?? "")) { phase in
                                                        if case .success(let img) = phase {
                                                            img.resizable().scaledToFill()
                                                        } else {
                                                            Color.white.opacity(0.08)
                                                        }
                                                    }
                                                    .frame(height: 100)
                                                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                                    Text(rel.title)
                                                        .font(.caption.weight(.semibold))
                                                        .foregroundStyle(.white)
                                                        .lineLimit(2)
                                                }
                                            }
                                            .buttonStyle(.plain)
                                        }
                                    }
                                }
                                .padding(14)
                                .liquidGlassCard(cornerRadius: 16)
                            }
                        }
                        .padding(14)
                    }
                }
            }
            .navigationTitle("作品详情")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("关闭") { dismiss() }.foregroundStyle(.white)
                }
            }
            .task {
                isLoading = true
                errorText = nil
                do {
                    let d = try await client.detail(mode: card.source, id: card.id)
                    detail = d
                    selectedRouteID = d.resumeRouteId ?? d.routes?.first?.id ?? ""
                } catch {
                    errorText = error.localizedDescription
                }
                isLoading = false
            }
        }
    }
}
