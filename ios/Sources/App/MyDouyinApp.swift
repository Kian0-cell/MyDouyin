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

/// Interactive floating Liquid Glass tab bar with smooth spring droplet morphing
/// and press-and-drag finger scrubbing across tabs (matching iOS 26 Liquid Glass).
private struct LiquidGlassTabPill: View {
    @Binding var selectedTab: AppTab
    @Namespace private var dockNS
    @State private var isDragging = false
    @State private var dragCenterX: CGFloat = 0
    @State private var lastTickTab: AppTab?

    private let tabs = AppTab.allCases

    var body: some View {
        GeometryReader { geo in
            let count = max(tabs.count, 1)
            let pad: CGFloat = 4
            let innerW = max(geo.size.width - pad * 2, 1)
            let segW = innerW / CGFloat(count)
            let activeIdx = tabs.firstIndex(of: selectedTab) ?? 0
            let targetX = isDragging
                ? min(max(dragCenterX - segW / 2, 0), innerW - segW)
                : CGFloat(activeIdx) * segW

            ZStack(alignment: .leading) {
                // Sliding & magnifying Liquid Glass lens droplet
                dropletLens
                    .frame(width: segW, height: geo.size.height - pad * 2)
                    .scaleEffect(x: isDragging ? 1.07 : 1.0, y: isDragging ? 1.12 : 1.0)
                    .offset(x: pad + targetX)
                    .animation(
                        isDragging
                            ? .interactiveSpring(response: 0.22, dampingFraction: 0.78)
                            : .spring(response: 0.36, dampingFraction: 0.72),
                        value: targetX
                    )
                    .animation(.spring(response: 0.26, dampingFraction: 0.72), value: isDragging)

                HStack(spacing: 0) {
                    ForEach(tabs, id: \.self) { tab in
                        let active = tab == selectedTab
                        HStack(spacing: 5) {
                            Image(systemName: tab.icon)
                                .font(.system(size: 14, weight: .semibold))
                            Text(tab.rawValue)
                                .font(.system(size: 13, weight: active ? .bold : .medium))
                        }
                        .foregroundStyle(active ? .white : .white.opacity(0.72))
                        .scaleEffect(active && isDragging ? 1.06 : 1.0)
                        .frame(width: segW, height: geo.size.height - pad * 2)
                        .contentShape(Rectangle())
                    }
                }
                .padding(.horizontal, pad)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .contentShape(Capsule())
            .gesture(
                DragGesture(minimumDistance: 0)
                    .onChanged { value in
                        let localX = min(max(value.location.x - pad, 0), innerW)
                        if !isDragging {
                            isDragging = true
                            lastTickTab = selectedTab
                            UIImpactFeedbackGenerator(style: .light).impactOccurred()
                        }
                        dragCenterX = localX
                        let idx = min(max(Int(localX / segW), 0), count - 1)
                        let hovered = tabs[idx]
                        if hovered != selectedTab {
                            withAnimation(.spring(response: 0.32, dampingFraction: 0.74)) {
                                selectedTab = hovered
                            }
                            if lastTickTab != hovered {
                                lastTickTab = hovered
                                UISelectionFeedbackGenerator().selectionChanged()
                            }
                        }
                    }
                    .onEnded { value in
                        let localX = min(max(value.location.x - pad, 0), innerW)
                        let idx = min(max(Int(localX / segW), 0), count - 1)
                        let chosen = tabs[idx]
                        withAnimation(.spring(response: 0.36, dampingFraction: 0.72)) {
                            selectedTab = chosen
                            isDragging = false
                        }
                        lastTickTab = nil
                    }
            )
        }
        .frame(height: 48)
        .liquidGlassCapsule(interactive: true)
    }

    @ViewBuilder
    private var dropletLens: some View {
        #if compiler(>=6.2)
        if #available(iOS 26.0, *) {
            Capsule()
                .fill(Color.white.opacity(0.16))
                .glassEffect(.regular.interactive(), in: .capsule)
                .glassEffectID("dockLens", in: dockNS)
        } else {
            fallbackDroplet
        }
        #else
        fallbackDroplet
        #endif
    }

    private var fallbackDroplet: some View {
        Capsule()
            .fill(
                LinearGradient(
                    colors: [
                        Color.white.opacity(0.30),
                        Color.white.opacity(0.15)
                    ],
                    startPoint: .top,
                    endPoint: .bottom
                )
            )
            .overlay(
                Capsule()
                    .strokeBorder(Color.white.opacity(0.42), lineWidth: 0.75)
            )
            .shadow(color: Color.white.opacity(0.14), radius: 6, x: 0, y: 1)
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
                LiquidGlassTabPill(selectedTab: $selectedTab)

                if !modes.isEmpty {
                    Menu {
                        ForEach(modes) { m in
                            Button {
                                selectedModeID = m.id
                                if selectedTab != .feed {
                                    withAnimation(.spring(response: 0.34, dampingFraction: 0.74)) {
                                        selectedTab = .feed
                                    }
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
