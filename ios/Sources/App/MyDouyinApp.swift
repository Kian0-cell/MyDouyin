import SwiftUI

@main
struct MyDouyinApp: App {
    @StateObject private var runtime = CoreRuntime()
    @State private var bridge = NativeWebBridge()

    var body: some Scene {
        WindowGroup {
            RootShellView(runtime: runtime, bridge: bridge)
                .preferredColorScheme(.dark)
                .task {
                    await runtime.start()
                    if let info = runtime.info {
                        bridge.start(info: info)
                    }
                }
        }
    }
}

private enum AppTab: String, CaseIterable {
    case feed = "首页"
    case search = "搜索"
    case settings = "设置"

    var icon: String {
        switch self {
        case .feed: return "play.tv.fill"
        case .search: return "magnifyingglass"
        case .settings: return "slider.horizontal.3"
        }
    }
}

struct RootShellView: View {
    @ObservedObject var runtime: CoreRuntime
    let bridge: NativeWebBridge

    @State private var client: CoreClient?
    @State private var modes: [ModeInfo] = []
    @State private var selectedModeID = "douyin"
    @State private var selectedTab: AppTab = .feed

    var body: some View {
        ZStack(alignment: .bottom) {
            Color.black.ignoresSafeArea()

            if let err = runtime.startError {
                VStack(spacing: 12) {
                    Image(systemName: "bolt.slash.fill").font(.largeTitle).foregroundStyle(.red)
                    Text("内核启动失败").font(.headline).foregroundStyle(.white)
                    Text(err).font(.caption).foregroundStyle(.white.opacity(0.75)).multilineTextAlignment(.center)
                    Button("重试启动") {
                        Task { await runtime.start() }
                    }
                    .foregroundStyle(.white)
                    .padding(.horizontal, 18)
                    .padding(.vertical, 9)
                    .liquidGlassCapsule(tint: .douyinAccent)
                }
                .padding(24)
                .liquidGlassCard(cornerRadius: 22)
                .padding(.horizontal, 28)
            } else if let client, !modes.isEmpty {
                Group {
                    switch selectedTab {
                    case .feed:
                        if let mode = modes.first(where: { $0.id == selectedModeID }) ?? modes.first {
                            FeedView(client: client, mode: mode)
                        }
                    case .search:
                        SearchView(client: client)
                    case .settings:
                        SettingsView(client: client, runtime: runtime)
                    }
                }
                floatingLiquidDock
            } else {
                VStack(spacing: 14) {
                    ProgressView().tint(.white)
                    Text("正在启动 MyDouyin 4K 内核…")
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.8))
                }
                .padding(24)
                .liquidGlassCard(cornerRadius: 22)
            }
        }
        .onChange(of: runtime.info) { _, newInfo in
            guard let newInfo else { return }
            let c = CoreClient(info: newInfo)
            client = c
            Task {
                if let list = try? await c.listModes(), !list.isEmpty {
                    modes = list
                    if !list.contains(where: { $0.id == selectedModeID }) {
                        selectedModeID = list.first(where: { $0.id == "douyin" })?.id ?? list[0].id
                    }
                }
            }
        }
    }

    private var floatingLiquidDock: some View {
        LiquidGlassGroup(spacing: 10) {
            HStack(spacing: 10) {
                // Mode switcher menu capsule
                if selectedTab == .feed {
                    Menu {
                        ForEach(modes) { m in
                            Button {
                                selectedModeID = m.id
                            } label: {
                                Label(m.label, systemImage: m.id == selectedModeID ? "checkmark" : "sparkles")
                            }
                        }
                    } label: {
                        HStack(spacing: 5) {
                            Text(modes.first(where: { $0.id == selectedModeID })?.label ?? "抖音")
                                .font(.caption.weight(.bold))
                            Image(systemName: "chevron.up.chevron.down")
                                .font(.caption2)
                        }
                        .foregroundStyle(.white)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 11)
                        .liquidGlassCapsule(interactive: true, tint: .douyinAccent)
                    }
                }

                // Floating Liquid Glass Tab Bar
                HStack(spacing: 6) {
                    ForEach(AppTab.allCases, id: \.self) { tab in
                        let active = tab == selectedTab
                        Button {
                            withAnimation(.snappy) { selectedTab = tab }
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: tab.icon)
                                    .font(.subheadline.weight(.semibold))
                                if active {
                                    Text(tab.rawValue)
                                        .font(.caption.weight(.bold))
                                }
                            }
                            .foregroundStyle(active ? .white : .white.opacity(0.7))
                            .padding(.horizontal, active ? 14 : 12)
                            .padding(.vertical, 10)
                            .background {
                                if active {
                                    Capsule().fill(Color.white.opacity(0.18))
                                }
                            }
                        }
                    }
                }
                .padding(4)
                .liquidGlassCapsule(interactive: true)
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 10)
        }
    }
}
