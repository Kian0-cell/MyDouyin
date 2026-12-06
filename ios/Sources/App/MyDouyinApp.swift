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
    @State private var bootError: String?

    var body: some View {
        ZStack(alignment: .bottom) {
            Color.black.ignoresSafeArea()

            if let err = runtime.startError ?? bootError {
                VStack(spacing: 12) {
                    Image(systemName: "bolt.slash.fill").font(.largeTitle).foregroundStyle(.red)
                    Text("内核启动异常").font(.headline).foregroundStyle(.white)
                    Text(err).font(.caption).foregroundStyle(.white.opacity(0.75)).multilineTextAlignment(.center)
                    Button("重试启动") {
                        bootError = nil
                        Task {
                            if runtime.info == nil {
                                await runtime.start()
                            } else if let info = runtime.info {
                                await bootstrap(info: info)
                            }
                        }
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
                            FeedView(client: client, mode: mode, isTabActive: selectedTab == .feed)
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
        .task(id: runtime.info) {
            guard let info = runtime.info else { return }
            await bootstrap(info: info)
        }
    }

    private func bootstrap(info: CoreInfo) async {
        bootError = nil
        bridge.start(info: info)
        let c = CoreClient(info: info)
        client = c
        var lastErr: Error?
        for attempt in 0..<4 {
            do {
                let list = try await c.listModes()
                if !list.isEmpty {
                    modes = list
                    if !list.contains(where: { $0.id == selectedModeID }) {
                        selectedModeID = list.first(where: { $0.id == "douyin" })?.id ?? list[0].id
                    }
                    return
                }
            } catch {
                lastErr = error
            }
            if attempt < 3 {
                try? await Task.sleep(nanoseconds: 400_000_000)
            }
        }
        bootError = lastErr?.localizedDescription ?? "无法连接到本地内核，请重试"
    }

    /// True floating iOS 26 Liquid Glass capsule dock + companion platform-switcher glass circle.
    private var floatingLiquidDock: some View {
        LiquidGlassGroup(spacing: 12) {
            HStack(spacing: 12) {
                HStack(spacing: 4) {
                    ForEach(AppTab.allCases, id: \.self) { tab in
                        let active = tab == selectedTab
                        Button {
                            withAnimation(.snappy) { selectedTab = tab }
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: tab.icon)
                                    .font(.system(size: 14, weight: .semibold))
                                Text(tab.rawValue)
                                    .font(.system(size: 13, weight: active ? .bold : .medium))
                            }
                            .foregroundStyle(active ? .white : .white.opacity(0.72))
                            .frame(maxWidth: .infinity)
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

                if !modes.isEmpty {
                    Menu {
                        ForEach(modes) { m in
                            Button {
                                selectedModeID = m.id
                                if selectedTab != .feed {
                                    withAnimation(.snappy) { selectedTab = .feed }
                                }
                            } label: {
                                Label(m.label, systemImage: m.id == selectedModeID ? "checkmark" : "sparkles")
                            }
                        }
                    } label: {
                        Text(shortModeLabel)
                            .font(.system(size: 12, weight: .bold))
                            .foregroundStyle(.white)
                            .frame(width: 48, height: 48)
                            .liquidGlassCircle(interactive: true)
                    }
                }
            }
            .padding(.horizontal, 18)
            .padding(.bottom, 6)
        }
    }

    private var shortModeLabel: String {
        let label = modes.first(where: { $0.id == selectedModeID })?.label ?? "抖音"
        return String(label.prefix(2))
    }
}
