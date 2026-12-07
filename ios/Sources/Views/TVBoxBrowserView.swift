import SwiftUI

struct TVBoxBrowserView: View {
    let client: CoreClient
    @Environment(\.dismiss) private var dismiss

    enum Tab: String, CaseIterable {
        case iptv = "IPTV 直播"
        case disk = "网盘资源"
    }

    @State private var tab: Tab = .iptv
    @State private var liveGroups: [TVLiveGroup] = []
    @State private var selectedGroupName: String = ""
    @State private var disks: [TVSubItem] = []
    @State private var selectedDiskID: String = ""
    @State private var diskPathStack: [String] = [""]
    @State private var diskEntries: [TVDiskEntry] = []
    @State private var isLoading = false
    @State private var errorText: String?
    @State private var activeCard: MediaCard?

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()
                VStack(spacing: 12) {
                    Picker("浏览模式", selection: $tab) {
                        ForEach(Tab.allCases, id: \.self) { t in
                            Text(t.rawValue).tag(t)
                        }
                    }
                    .pickerStyle(.segmented)
                    .padding(.horizontal, 14)
                    .padding(.top, 8)

                    if isLoading {
                        Spacer()
                        ProgressView("加载中…").tint(.white)
                        Spacer()
                    } else if let errorText {
                        Spacer()
                        ContentUnavailableView("加载失败", systemImage: "tv.slash", description: Text(errorText))
                            .foregroundStyle(.white.opacity(0.75))
                        Spacer()
                    } else if tab == .iptv {
                        iptvContent
                    } else {
                        diskContent
                    }
                }
            }
            .navigationTitle("TVBox 直播与网盘")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("关闭") { dismiss() }.foregroundStyle(.white)
                }
            }
            .task(id: tab) {
                await loadCurrentTab()
            }
            .fullScreenCover(item: $activeCard) { card in
                VideoPlayerView(client: client, card: card, isEmbedded: false)
            }
        }
    }

    private var iptvContent: some View {
        Group {
            if liveGroups.isEmpty {
                ContentUnavailableView(
                    "暂无 IPTV 直播源",
                    systemImage: "dot.radiowaves.left.and.right",
                    description: Text("请先在「设置 → TVBox 影视源管理」中添加直播源地址")
                )
                .foregroundStyle(.white.opacity(0.75))
            } else {
                VStack(spacing: 10) {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 8) {
                            ForEach(liveGroups) { group in
                                let active = selectedGroupName == group.name
                                Button {
                                    selectedGroupName = group.name
                                } label: {
                                    Text(group.name)
                                        .font(.caption.weight(.semibold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 12)
                                        .padding(.vertical, 7)
                                        .liquidGlassCapsule(tint: active ? .douyinAccent : nil)
                                }
                            }
                        }
                        .padding(.horizontal, 14)
                    }

                    let channels = liveGroups.first(where: { $0.name == selectedGroupName })?.channels ?? []
                    List {
                        ForEach(channels) { ch in
                            Button {
                                activeCard = MediaCard(
                                    source: "tvbox",
                                    id: "live:" + ch.url,
                                    title: ch.name,
                                    subtitle: selectedGroupName,
                                    author: "IPTV 直播",
                                    authorId: nil,
                                    authorAvatar: nil,
                                    cover: nil,
                                    aspect: "16:9",
                                    badge: "LIVE",
                                    score: nil,
                                    durationSec: nil,
                                    progressSec: nil,
                                    episode: nil,
                                    totalEpisodes: nil,
                                    isLive: true,
                                    isVertical: false
                                )
                            } label: {
                                HStack {
                                    Image(systemName: "play.tv.fill")
                                        .foregroundStyle(Color.douyinAccent)
                                    Text(ch.name)
                                        .foregroundStyle(.white)
                                    Spacer()
                                    Text("直播")
                                        .font(.caption2.weight(.bold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 8)
                                        .padding(.vertical, 3)
                                        .background(Color.douyinAccent.opacity(0.75), in: Capsule())
                                }
                            }
                            .listRowBackground(Color.white.opacity(0.06))
                        }
                    }
                    .listStyle(.plain)
                    .scrollContentBackground(.hidden)
                }
            }
        }
    }

    private var diskContent: some View {
        Group {
            if disks.isEmpty {
                ContentUnavailableView(
                    "暂无网盘源",
                    systemImage: "externaldrive.badge.icloud",
                    description: Text("请先在「设置 → TVBox 影视源管理」中添加夸克 / 阿里 / UC 网盘源")
                )
                .foregroundStyle(.white.opacity(0.75))
            } else {
                VStack(spacing: 10) {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 8) {
                            ForEach(disks) { disk in
                                let active = selectedDiskID == disk.id
                                Button {
                                    selectedDiskID = disk.id
                                    diskPathStack = [""]
                                    Task { await loadDiskDir("") }
                                } label: {
                                    Text(disk.name)
                                        .font(.caption.weight(.semibold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 12)
                                        .padding(.vertical, 7)
                                        .liquidGlassCapsule(tint: active ? .douyinAccent : nil)
                                }
                            }
                        }
                        .padding(.horizontal, 14)
                    }

                    if diskPathStack.count > 1 {
                        HStack {
                            Button {
                                diskPathStack.removeLast()
                                Task { await loadDiskDir(diskPathStack.last ?? "") }
                            } label: {
                                Label("返回上一级", systemImage: "chevron.left")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 6)
                                    .liquidGlassCapsule()
                            }
                            Spacer()
                        }
                        .padding(.horizontal, 14)
                    }

                    List {
                        ForEach(diskEntries) { entry in
                            Button {
                                if entry.isDir {
                                    diskPathStack.append(entry.id)
                                    Task { await loadDiskDir(entry.id) }
                                } else if let card = entry.card {
                                    activeCard = card
                                }
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: entry.isDir ? "folder.fill" : "film.fill")
                                        .foregroundStyle(entry.isDir ? .yellow : Color.douyinAccent)
                                    Text(entry.name)
                                        .foregroundStyle(.white)
                                        .lineLimit(2)
                                    Spacer()
                                    if let sz = entry.size, sz > 0, !entry.isDir {
                                        Text(ByteCountFormatter.string(fromByteCount: sz, countStyle: .file))
                                            .font(.caption2)
                                            .foregroundStyle(.white.opacity(0.55))
                                    }
                                }
                            }
                            .listRowBackground(Color.white.opacity(0.06))
                        }
                    }
                    .listStyle(.plain)
                    .scrollContentBackground(.hidden)
                }
            }
        }
    }

    private func loadCurrentTab() async {
        isLoading = true
        errorText = nil
        do {
            if tab == .iptv {
                let groups = try await client.tvLiveGroups()
                liveGroups = groups
                if selectedGroupName.isEmpty || !groups.contains(where: { $0.name == selectedGroupName }) {
                    selectedGroupName = groups.first?.name ?? ""
                }
            } else {
                let src = try await client.tvSources()
                disks = src.disks ?? []
                if selectedDiskID.isEmpty, let first = disks.first {
                    selectedDiskID = first.id
                }
                if !selectedDiskID.isEmpty {
                    let list = try await client.tvDiskList(diskId: selectedDiskID, dir: diskPathStack.last ?? "")
                    diskEntries = list.entries ?? []
                }
            }
        } catch {
            errorText = error.localizedDescription
        }
        isLoading = false
    }

    private func loadDiskDir(_ dir: String) async {
        guard !selectedDiskID.isEmpty else { return }
        isLoading = true
        errorText = nil
        do {
            let list = try await client.tvDiskList(diskId: selectedDiskID, dir: dir)
            diskEntries = list.entries ?? []
        } catch {
            errorText = error.localizedDescription
        }
        isLoading = false
    }
}
