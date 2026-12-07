import SwiftUI
import AVKit
import UniformTypeIdentifiers

struct OfflineLibraryView: View {
    @ObservedObject private var downloads = DownloadManager.shared
    @State private var showFileImporter = false
    @State private var importNotice: String?
    @State private var playingIndex: Int?
    @State private var shareURL: URL?

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Text("共 \(downloads.items.count) 个本地/离线视频")
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.62))
                Spacer()
                Button {
                    showFileImporter = true
                } label: {
                    Label("导入本地视频", systemImage: "folder.badge.plus")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                        .liquidGlassCapsule(tint: .douyinAccent)
                }
            }

            if let importNotice {
                Text(importNotice)
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.85))
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .liquidGlassCard(cornerRadius: 12)
            }

            if !downloads.activeDownloads.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    Text("正在下载")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white.opacity(0.75))
                    ForEach(downloads.activeDownloads) { task in
                        VStack(alignment: .leading, spacing: 6) {
                            HStack {
                                Text(task.title)
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(.white)
                                    .lineLimit(1)
                                Spacer()
                                Button {
                                    downloads.cancelDownload(id: task.id)
                                } label: {
                                    Image(systemName: "xmark.circle.fill")
                                        .foregroundStyle(.white.opacity(0.65))
                                }
                            }
                            ProgressView(value: task.progress)
                                .tint(Color.douyinAccent)
                            Text(task.statusText)
                                .font(.caption2)
                                .foregroundStyle(.white.opacity(0.6))
                        }
                        .padding(12)
                        .liquidGlassCard(cornerRadius: 14)
                    }
                }
            }

            if downloads.items.isEmpty && downloads.activeDownloads.isEmpty {
                ContentUnavailableView(
                    "暂无离线或本地视频",
                    systemImage: "arrow.down.circle",
                    description: Text("可在播放器「更多 → 离线缓存」下载视频，或点击右上角导入本地视频竖屏连刷")
                )
                .foregroundStyle(.white.opacity(0.72))
                .padding(.top, 36)
            } else {
                LazyVStack(spacing: 10) {
                    ForEach(Array(downloads.items.enumerated()), id: \.element.id) { idx, item in
                        HStack(spacing: 12) {
                            Button {
                                playingIndex = idx
                            } label: {
                                HStack(spacing: 12) {
                                    ZStack {
                                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                                            .fill(Color.white.opacity(0.08))
                                            .frame(width: 64, height: 64)
                                        Image(systemName: item.isLocalImport ? "film.fill" : "play.circle.fill")
                                            .font(.title2)
                                            .foregroundStyle(Color.douyinAccent)
                                    }
                                    VStack(alignment: .leading, spacing: 4) {
                                        Text(item.title)
                                            .font(.subheadline.weight(.semibold))
                                            .foregroundStyle(.white)
                                            .lineLimit(2)
                                        HStack(spacing: 8) {
                                            Text(item.isLocalImport ? "本地视频" : item.source.uppercased())
                                                .font(.system(size: 10, weight: .bold))
                                                .foregroundStyle(.white)
                                                .padding(.horizontal, 6)
                                                .padding(.vertical, 2)
                                                .background(Color.douyinAccent.opacity(0.7), in: Capsule())
                                            Text(item.formattedSize)
                                                .font(.caption2)
                                                .foregroundStyle(.white.opacity(0.6))
                                        }
                                    }
                                    Spacer()
                                }
                            }
                            .buttonStyle(.plain)

                            Menu {
                                Button {
                                    playingIndex = idx
                                } label: {
                                    Label("竖屏连刷播放", systemImage: "play.fill")
                                }
                                Button {
                                    shareURL = item.fileURL
                                } label: {
                                    Label("导出 / 保存到相册", systemImage: "square.and.arrow.up")
                                }
                                Button(role: .destructive) {
                                    downloads.deleteItem(item)
                                } label: {
                                    Label("删除文件", systemImage: "trash")
                                }
                            } label: {
                                Image(systemName: "ellipsis.circle")
                                    .font(.title3)
                                    .foregroundStyle(.white.opacity(0.75))
                                    .padding(6)
                            }
                        }
                        .padding(10)
                        .liquidGlassCard(cornerRadius: 16)
                    }
                }
            }
        }
        .fileImporter(
            isPresented: $showFileImporter,
            allowedContentTypes: [.movie, .mpeg4Movie, .quickTimeMovie, .video],
            allowsMultipleSelection: true
        ) { result in
            switch result {
            case .success(let urls):
                var added = 0
                for url in urls {
                    if (try? downloads.importLocalVideo(from: url)) != nil {
                        added += 1
                    }
                }
                importNotice = added > 0 ? "已导入 \(added) 个本地视频，点击即可抖音式竖滑连刷" : "未导入任何视频"
            case .failure(let err):
                importNotice = "导入失败：\(err.localizedDescription)"
            }
        }
        .fullScreenCover(isPresented: Binding(
            get: { playingIndex != nil },
            set: { if !$0 { playingIndex = nil } }
        )) {
            if let start = playingIndex {
                LocalVerticalFeedPlayerView(items: downloads.items, startIndex: start)
            }
        }
        .sheet(isPresented: Binding(
            get: { shareURL != nil },
            set: { if !$0 { shareURL = nil } }
        )) {
            if let url = shareURL {
                LocalActivityShareView(items: [url])
            }
        }
    }
}

private struct LocalActivityShareView: UIViewControllerRepresentable {
    let items: [Any]
    func makeUIViewController(context: Context) -> UIActivityViewController {
        UIActivityViewController(activityItems: items, applicationActivities: nil)
    }
    func updateUIViewController(_ uiViewController: UIActivityViewController, context: Context) {}
}

/// TikTok-style vertical swipe player for offline downloaded & imported local videos (1:1 with Desktop dy_local.go).
struct LocalVerticalFeedPlayerView: View {
    let items: [OfflineVideoItem]
    let startIndex: Int
    @Environment(\.dismiss) private var dismiss
    @State private var currentID: String?

    var body: some View {
        ZStack(alignment: .topLeading) {
            Color.black.ignoresSafeArea()
            GeometryReader { geo in
                ScrollView(.vertical) {
                    LazyVStack(spacing: 0) {
                        ForEach(items) { item in
                            LocalSingleVideoCell(item: item, isActive: (currentID ?? items.first?.id) == item.id)
                                .frame(width: geo.size.width, height: geo.size.height)
                                .id(item.id)
                        }
                    }
                    .scrollTargetLayout()
                }
                .scrollTargetBehavior(.paging)
                .scrollIndicators(.hidden)
                .scrollPosition(id: $currentID)
            }
            .ignoresSafeArea()

            Button {
                dismiss()
            } label: {
                Image(systemName: "chevron.left")
                    .font(.body.weight(.semibold))
                    .foregroundStyle(.white)
                    .frame(width: 40, height: 40)
                    .liquidGlassCircle(interactive: true)
            }
            .padding(.leading, 14)
            .padding(.top, 56)
        }
        .onAppear {
            if items.indices.contains(startIndex) {
                currentID = items[startIndex].id
            } else {
                currentID = items.first?.id
            }
        }
    }
}

private struct LocalSingleVideoCell: View {
    let item: OfflineVideoItem
    let isActive: Bool
    @State private var player: AVPlayer?

    var body: some View {
        ZStack(alignment: .bottomLeading) {
            if let player {
                VideoPlayer(player: player)
                    .ignoresSafeArea()
            } else {
                Color.black
            }
            VStack(alignment: .leading, spacing: 4) {
                Text(item.title)
                    .font(.subheadline.weight(.bold))
                    .foregroundStyle(.white)
                    .lineLimit(2)
                Text("\(item.author) · \(item.formattedSize)")
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.78))
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 58)
            .allowsHitTesting(false)
        }
        .onAppear {
            if isActive { start() }
        }
        .onChange(of: isActive) { _, active in
            if active { start() } else { player?.pause() }
        }
        .onDisappear {
            player?.pause()
            player = nil
        }
    }

    private func start() {
        if player == nil {
            player = AVPlayer(url: item.fileURL)
        }
        player?.play()
    }
}
