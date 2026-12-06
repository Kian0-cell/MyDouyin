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
    case settings
    case search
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
        .onChange(of: selectedTab) { _, tab in
            if tab != .feed {
                ActiveAudioPlayerRegistry.shared.pauseAll()
            }
        }
    }

    /// Uses Apple's genuine native SwiftUI TabView so iOS 26 renders the authentic
    /// chromatic-refraction Liquid Glass floating tab bar with press-and-drag lens magnification
    /// and a detached circular search button on the right.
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
}
