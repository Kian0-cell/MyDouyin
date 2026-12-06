import SwiftUI
import WebKit

struct SettingsView: View {
    let client: CoreClient
    @ObservedObject var runtime: CoreRuntime

    // Local iOS playback & UI preferences
    @AppStorage("ios.smartCover") private var smartCover = true
    @AppStorage("ios.doubleTapLike") private var doubleTapLike = true
    @AppStorage("ios.autoLoop") private var autoLoop = true
    @AppStorage("ios.hapticsEnabled") private var hapticsEnabled = true
    @AppStorage("ios.backgroundAudio") private var backgroundAudio = true
    @AppStorage("ios.defaultSpeed") private var defaultSpeed = 1.0
    @AppStorage("ios.preferredQuality") private var preferredQuality = ""
    @AppStorage("ios.danmakuEnabled") private var danmakuEnabled = true
    @AppStorage("ios.danmakuOpacity") private var danmakuOpacity = 0.85
    @AppStorage("ios.danmakuArea") private var danmakuArea = 0.30
    @AppStorage("ios.hideRailLike") private var hideRailLike = false
    @AppStorage("ios.hideRailComments") private var hideRailComments = false
    @AppStorage("ios.hideRailCollect") private var hideRailCollect = false
    @AppStorage("ios.hideRailSpeed") private var hideRailSpeed = false

    // Core-synced settings & auth
    @State private var authStates: [String: AuthState] = [:]
    @State private var coreSettings = CoreSettings()
    @State private var proxyInput = ""
    @State private var statusBanner: String?
    @State private var loginTargetMode: String?

    private let accountPlatforms: [(id: String, name: String, icon: String, loginLabel: String)] = [
        ("douyin", "抖音", "music.note", "手机号登录"),
        ("bili", "B站", "tv", "手机号登录"),
        ("youtube", "YouTube", "play.rectangle.fill", "授权登录"),
        ("tiktok", "TikTok", "globe", "网页登录"),
        ("hongguo", "红果短剧", "film", "扫码登录")
    ]

    var body: some View {
        ZStack {
            Color.black.ignoresSafeArea()
            ScrollView {
                VStack(spacing: 14) {
                    headerCard
                    if let statusBanner {
                        Text(statusBanner)
                            .font(.caption.weight(.medium))
                            .foregroundStyle(.green)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 10)
                            .liquidGlassCard(cornerRadius: 14)
                    }
                    accountCenterCard
                    playbackCard
                    coreFeaturesCard
                    networkProxyCard
                    railButtonsCard
                    maintenanceCard
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 100)
            }
        }
        .sheet(isPresented: Binding(
            get: { loginTargetMode != nil },
            set: { if !$0 { loginTargetMode = nil } }
        )) {
            LoginSheetView(client: client, initialMode: loginTargetMode ?? "douyin") {
                Task { await reloadAll() }
            }
        }
        .task {
            await reloadAll()
        }
    }

    private var headerCard: some View {
        HStack(spacing: 14) {
            Image(systemName: "play.rectangle.on.rectangle.fill")
                .font(.title2)
                .foregroundStyle(Color.douyinAccent)
                .frame(width: 50, height: 50)
                .liquidGlassCircle(interactive: false)
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text("MyDouyin iOS")
                        .font(.headline.weight(.bold))
                        .foregroundStyle(.white)
                    Text("v0.2.102")
                        .font(.caption2.weight(.bold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2)
                        .liquidGlassCapsule(interactive: false, tint: .douyinAccent)
                }
                Text("原生 SwiftUI · Apple Liquid Glass · 内嵌 Go 4K 内核")
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.68))
            }
            Spacer()
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 22)
    }

    private var accountCenterCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("账号与登录（支持手机号 / 扫码 / Cookie）")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.white.opacity(0.65))
                Spacer()
                Button("刷新") {
                    Task { await reloadAll() }
                }
                .font(.caption2.weight(.semibold))
                .foregroundStyle(.white.opacity(0.8))
            }

            ForEach(accountPlatforms, id: \.id) { platform in
                let st = authStates[platform.id]
                let signedIn = st?.signedIn == true
                HStack(spacing: 12) {
                    Image(systemName: platform.icon)
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(signedIn ? .green : .white.opacity(0.8))
                        .frame(width: 34, height: 34)
                        .liquidGlassCircle(interactive: false)

                    VStack(alignment: .leading, spacing: 2) {
                        Text(platform.name)
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(.white)
                        Text(signedIn ? (st?.account?.isEmpty == false ? st!.account! : "已登录") : "未登录")
                            .font(.caption2)
                            .foregroundStyle(signedIn ? .green : .white.opacity(0.55))
                    }
                    Spacer()

                    if signedIn {
                        Button("退出") {
                            Task {
                                try? await client.logout(mode: platform.id)
                                await reloadAll()
                                statusBanner = "已退出 \(platform.name) 账号"
                            }
                        }
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.red)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                        .liquidGlassCapsule()
                    } else {
                        Button(platform.loginLabel) {
                            loginTargetMode = platform.id
                        }
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                        .liquidGlassCapsule(tint: .douyinAccent)
                    }
                }
            }
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var playbackCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("播放与画质")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.65))

            HStack {
                Text("首选画质")
                    .font(.subheadline)
                Spacer()
                Picker("首选画质", selection: $preferredQuality) {
                    Text("自动最高").tag("")
                    Text("4K 超清").tag("4k")
                    Text("1080P 高清").tag("1080p")
                    Text("720P 流畅").tag("720p")
                }
                .pickerStyle(.menu)
                .tint(.douyinAccent)
            }

            HStack {
                Text("默认播放倍速")
                    .font(.subheadline)
                Spacer()
                Picker("默认倍速", selection: $defaultSpeed) {
                    Text("0.75×").tag(0.75)
                    Text("1.0×").tag(1.0)
                    Text("1.25×").tag(1.25)
                    Text("1.5×").tag(1.5)
                    Text("2.0×").tag(2.0)
                }
                .pickerStyle(.menu)
                .tint(.douyinAccent)
            }

            Toggle("16:9 横屏智能无黑边铺满", isOn: $smartCover).tint(.douyinAccent)
            Toggle("单视频自动循环播放", isOn: $autoLoop).tint(.douyinAccent)
            Toggle("后台 / 锁屏继续播放音频", isOn: $backgroundAudio).tint(.douyinAccent)
            Toggle("双击画面点赞", isOn: $doubleTapLike).tint(.douyinAccent)
            Toggle("操作触感反馈", isOn: $hapticsEnabled).tint(.douyinAccent)

            Divider().overlay(Color.white.opacity(0.12))

            Toggle("开启 60fps 彩色滚动弹幕", isOn: $danmakuEnabled).tint(.douyinAccent)
            if danmakuEnabled {
                HStack {
                    Text("弹幕显示区域")
                        .font(.subheadline)
                    Spacer()
                    Picker("弹幕区域", selection: $danmakuArea) {
                        Text("顶部 25%").tag(0.25)
                        Text("顶部 30%").tag(0.30)
                        Text("顶部 45%").tag(0.45)
                    }
                    .pickerStyle(.menu)
                    .tint(.douyinAccent)
                }
                HStack(spacing: 10) {
                    Text("弹幕不透明度")
                        .font(.subheadline)
                    Slider(value: $danmakuOpacity, in: 0.3...1.0, step: 0.05)
                        .tint(.douyinAccent)
                    Text("\(Int(danmakuOpacity * 100))%")
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(.white.opacity(0.75))
                }
            }
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var coreFeaturesCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("内容与内核偏好")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.65))

            Toggle("刷视频自动跳过直播间", isOn: Binding(
                get: { coreSettings.skipLive ?? false },
                set: { val in
                    coreSettings.skipLive = val
                    patchCoreSetting(["skipLive": val])
                }
            )).tint(.douyinAccent)

            Toggle("自动跳过片头 / 片尾", isOn: Binding(
                get: { coreSettings.skipIntroOutro ?? true },
                set: { val in
                    coreSettings.skipIntroOutro = val
                    patchCoreSetting(["skipIntroOutro": val])
                }
            )).tint(.douyinAccent)

            Toggle("开启字幕", isOn: Binding(
                get: { coreSettings.subtitles ?? true },
                set: { val in
                    coreSettings.subtitles = val
                    patchCoreSetting(["subtitles": val])
                }
            )).tint(.douyinAccent)

            Toggle("双语对照字幕", isOn: Binding(
                get: { coreSettings.subtitleBilingual ?? true },
                set: { val in
                    coreSettings.subtitleBilingual = val
                    patchCoreSetting(["subtitleBilingual": val])
                }
            )).tint(.douyinAccent)

            HStack {
                Text("TikTok 内容地区")
                    .font(.subheadline)
                Spacer()
                Picker("TikTok 地区", selection: Binding(
                    get: { coreSettings.tiktokRegion ?? "US" },
                    set: { val in
                        coreSettings.tiktokRegion = val
                        patchCoreSetting(["tiktokRegion": val])
                    }
                )) {
                    Text("美国 (US)").tag("US")
                    Text("日本 (JP)").tag("JP")
                    Text("韩国 (KR)").tag("KR")
                    Text("台湾 (TW)").tag("TW")
                    Text("新加坡 (SG)").tag("SG")
                    Text("英国 (GB)").tag("GB")
                }
                .pickerStyle(.menu)
                .tint(.douyinAccent)
            }
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var networkProxyCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("网络代理（用于 TikTok / YouTube 等）")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.65))

            TextField("例如 http://127.0.0.1:7890 或 socks5://...", text: $proxyInput)
                .textFieldStyle(.plain)
                .autocorrectionDisabled()
                .textInputAutocapitalization(.never)
                .font(.footnote.monospaced())
                .foregroundStyle(.white)
                .padding(10)
                .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))

            HStack(spacing: 10) {
                Button("保存代理") {
                    let trimmed = proxyInput.trimmingCharacters(in: .whitespacesAndNewlines)
                    patchCoreSetting(["proxyUrl": trimmed], message: trimmed.isEmpty ? "已关闭代理" : "代理已保存")
                }
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white)
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .liquidGlassCapsule(tint: .douyinAccent)

                if !proxyInput.isEmpty {
                    Button("清除") {
                        proxyInput = ""
                        patchCoreSetting(["proxyUrl": ""], message: "已清除代理设置")
                    }
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.white.opacity(0.8))
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .liquidGlassCapsule()
                }
            }
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var railButtonsCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("右侧液态玻璃操作栏定制（开启即隐藏对应图标）")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.65))
            Toggle("隐藏点赞按钮", isOn: $hideRailLike).tint(.douyinAccent)
            Toggle("隐藏评论按钮", isOn: $hideRailComments).tint(.douyinAccent)
            Toggle("隐藏收藏按钮", isOn: $hideRailCollect).tint(.douyinAccent)
            Toggle("隐藏倍速按钮", isOn: $hideRailSpeed).tint(.douyinAccent)
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var maintenanceCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("缓存、性能与版本")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.65))

            if let info = runtime.info {
                HStack {
                    Text("内嵌内核状态")
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.85))
                    Spacer()
                    Text("运行中 · \(info.apiBaseUrl.replacingOccurrences(of: "http://", with: ""))")
                        .font(.caption.monospaced())
                        .foregroundStyle(.green)
                }
            }

            HStack {
                Text("释放 Go 内核空闲内存")
                    .font(.subheadline)
                    .foregroundStyle(.white)
                Spacer()
                Button("立即释放") {
                    runtime.trimMemory(level: 2)
                    statusBanner = "已释放 Go 内核空闲内存"
                }
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white)
                .padding(.horizontal, 14)
                .padding(.vertical, 7)
                .liquidGlassCapsule()
            }

            HStack {
                Text("清理网络与图片缓存")
                    .font(.subheadline)
                    .foregroundStyle(.white)
                Spacer()
                Button("清理缓存") {
                    URLCache.shared.removeAllCachedResponses()
                    Task {
                        await client.clearCaches()
                        statusBanner = "已清理图片、评论与搜索缓存"
                    }
                }
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white)
                .padding(.horizontal, 14)
                .padding(.vertical, 7)
                .liquidGlassCapsule()
            }

            Link(destination: URL(string: "https://github.com/Kian0-cell/MyDouyin/releases")!) {
                HStack {
                    Text("检查新版本（Kian0-cell/MyDouyin）")
                        .font(.subheadline)
                    Spacer()
                    Image(systemName: "arrow.up.right")
                }
                .foregroundStyle(.white.opacity(0.85))
                .padding(.top, 4)
            }
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private func reloadAll() async {
        authStates = (try? await client.authStatus()) ?? authStates
        if let s = try? await client.getSettings() {
            coreSettings = s
            proxyInput = s.proxyUrl ?? ""
        }
    }

    private func patchCoreSetting(_ patch: [String: Any], message: String? = nil) {
        Task {
            do {
                let updated = try await client.updateSettings(patch)
                coreSettings = updated
                if let message { statusBanner = message }
            } catch {
                statusBanner = "保存失败：\(error.localizedDescription)"
            }
        }
    }
}
