import SwiftUI
import UIKit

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

private enum AppTab: Hashable {
    case feed
    case mine
    case settings
    case search
}

struct RootShellView: View {
    @ObservedObject var runtime: CoreRuntime
    let bridge: NativeWebBridge

    @AppStorage("ios.defaultStartMode") private var defaultStartMode = "douyin"
    @AppStorage("ios.cachedModesJSON") private var cachedModesJSON = ""

    @State private var client: CoreClient?
    @State private var modes: [ModeInfo] = []
    @State private var selectedModeID = "douyin"
    @State private var selectedTab: AppTab = .feed
    @State private var bootError: String?

    var body: some View {
        ZStack {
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
                nativeTabShell(client: client)
            } else {
                VStack(spacing: 14) {
                    ProgressView().tint(.white)
                    Text("正在启动 XoDouyin 4K 内核…")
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
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.didReceiveMemoryWarningNotification)) { _ in
            FeedCardPool.shared.clear()
            URLCache.shared.removeAllCachedResponses()
            if let c = client {
                Task { await c.clearCaches() }
            }
        }
        .onChange(of: selectedTab) { _, tab in
            if tab != .feed {
                ActiveAudioPlayerRegistry.shared.pauseAll()
            }
        }
    }

    @ViewBuilder
    private func nativeTabShell(client: CoreClient) -> some View {
        if #available(iOS 18.0, *) {
            TabView(selection: $selectedTab) {
                Tab("首页", systemImage: "play.tv.fill", value: AppTab.feed) {
                    if let mode = modes.first(where: { $0.id == selectedModeID }) ?? modes.first {
                        FeedView(
                            client: client,
                            mode: mode,
                            modes: modes,
                            selectedModeID: $selectedModeID,
                            isTabActive: selectedTab == .feed
                        )
                        .id(mode.id)
                    }
                }
                Tab("我的", systemImage: "person.crop.circle.fill", value: AppTab.mine) {
                    MineView(client: client)
                }
                Tab("设置", systemImage: "slider.horizontal.3", value: AppTab.settings) {
                    SettingsView(client: client, runtime: runtime)
                }
                Tab("搜索", systemImage: "magnifyingglass", value: AppTab.search, role: .search) {
                    SearchView(client: client)
                }
            }
            .tint(.white)
        } else {
            TabView(selection: $selectedTab) {
                Group {
                    if let mode = modes.first(where: { $0.id == selectedModeID }) ?? modes.first {
                        FeedView(
                            client: client,
                            mode: mode,
                            modes: modes,
                            selectedModeID: $selectedModeID,
                            isTabActive: selectedTab == .feed
                        )
                        .id(mode.id)
                    }
                }
                .tabItem { Label("首页", systemImage: "play.tv.fill") }
                .tag(AppTab.feed)

                MineView(client: client)
                    .tabItem { Label("我的", systemImage: "person.crop.circle.fill") }
                    .tag(AppTab.mine)

                SettingsView(client: client, runtime: runtime)
                    .tabItem { Label("设置", systemImage: "slider.horizontal.3") }
                    .tag(AppTab.settings)

                SearchView(client: client)
                    .tabItem { Label("搜索", systemImage: "magnifyingglass") }
                    .tag(AppTab.search)
            }
            .tint(.white)
        }
    }

    private func bootstrap(info: CoreInfo) async {
        bootError = nil
        bridge.start(info: info)
        let c = CoreClient(info: info)
        client = c

        // Mount cached (or default Douyin) modes immediately at 0ms on cold start so
        // FeedView starts fetching the first video right away without waiting for listModes().
        if modes.isEmpty {
            if !cachedModesJSON.isEmpty,
               let data = cachedModesJSON.data(using: .utf8),
               let cached = try? JSONDecoder().decode([ModeInfo].self, from: data),
               !cached.isEmpty {
                modes = cached
                selectedModeID = cached.contains(where: { $0.id == defaultStartMode }) ? defaultStartMode : cached[0].id
            } else {
                let fallbackDouyin = ModeInfo(
                    id: "douyin",
                    name: "douyin",
                    label: "抖音",
                    accentColor: "#FE2C55",
                    isVertical: true,
                    ready: true,
                    signedIn: false,
                    needsLogin: false,
                    needsProxy: false
                )
                modes = [fallbackDouyin]
                selectedModeID = "douyin"
            }
        }

        var lastErr: Error?
        for attempt in 0..<4 {
            do {
                let list = try await c.listModes()
                if !list.isEmpty {
                    if modes != list {
                        modes = list
                    }
                    if !list.contains(where: { $0.id == selectedModeID }) {
                        selectedModeID = list.first(where: { $0.id == defaultStartMode })?.id
                            ?? list.first(where: { $0.id == "douyin" })?.id
                            ?? list[0].id
                    }
                    if let encoded = try? JSONEncoder().encode(list),
                       let str = String(data: encoded, encoding: .utf8) {
                        cachedModesJSON = str
                    }
                    return
                }
            } catch {
                lastErr = error
            }
            if attempt < 3 {
                try? await Task.sleep(nanoseconds: 350_000_000)
            }
        }
        if modes.isEmpty {
            bootError = lastErr?.localizedDescription ?? "无法连接到本地内核，请重试"
        }
    }
}
