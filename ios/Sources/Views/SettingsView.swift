import SwiftUI
import WebKit

struct SettingsView: View {
    let client: CoreClient
    @ObservedObject var runtime: CoreRuntime

    // Local iOS playback & UI preferences
    @AppStorage("ios.defaultStartMode") private var defaultStartMode = "douyin"
    @AppStorage("ios.smartCover") private var smartCover = true
    @AppStorage("ios.videoFitMode") private var videoFitMode = "smart"
    @AppStorage("ios.bufferSeconds") private var bufferSeconds = 1.5
    @AppStorage("ios.doubleTapLike") private var doubleTapLike = true
    @AppStorage("ios.autoLoop") private var autoLoop = true
    @AppStorage("ios.hapticsEnabled") private var hapticsEnabled = true
    @AppStorage("ios.backgroundAudio") private var backgroundAudio = true
    @AppStorage("ios.prefetchNextEnabled") private var prefetchNextEnabled = true
    @AppStorage("ios.dedupRecommend") private var dedupRecommend = true
    @ObservedObject private var deduper = RecommendDeduper.shared
    @AppStorage("ios.defaultSpeed") private var defaultSpeed = 1.0
    @AppStorage("ios.boostSpeed") private var boostSpeed = 2.0
    @AppStorage("ios.preferredQuality") private var preferredQuality = ""
    @AppStorage("ios.danmakuEnabled") private var danmakuEnabled = true
    @AppStorage("ios.danmakuOpacity") private var danmakuOpacity = 0.85
    @AppStorage("ios.danmakuArea") private var danmakuArea = 0.30
    @AppStorage("ios.danmakuFontSize") private var danmakuFontSize = 14.0
    @AppStorage("ios.danmakuDedup") private var danmakuDedup = true
    @AppStorage("ios.danmakuBlockWords") private var danmakuBlockWords = ""
    @AppStorage("ios.danmakuDensity") private var danmakuDensity = 1.0
    @AppStorage("ios.autoNextEpisode") private var autoNextEpisode = true
    @AppStorage("ios.liveChatEnabled") private var liveChatEnabled = true
    @AppStorage("ios.hideRailLike") private var hideRailLike = false
    @AppStorage("ios.hideRailComments") private var hideRailComments = false
    @AppStorage("ios.hideRailCollect") private var hideRailCollect = false
    @AppStorage("ios.hideRailSpeed") private var hideRailSpeed = false
    @AppStorage("ios.edgeAccelEnabled") private var edgeAccelEnabled = true
    @AppStorage("ios.edgeAccelURL") private var edgeAccelURL = "https://edge.661299.xyz"
    @AppStorage("ios.edgeAccelToken") private var edgeAccelToken = "xiaoxi1209"
    @AppStorage("ios.edgeVideoMode") private var edgeVideoMode = "smart"

    // Core-synced settings & auth
    @State private var authStates: [String: AuthState] = [:]
    @State private var coreSettings = CoreSettings()
    @State private var proxyInput = ""
    @State private var edgeStatus: EdgeStatus?
    @State private var edgeSpeedText: String?
    @State private var edgePlatforms: [EdgePlatformProbe] = []
    @State private var testingEdge = false
    @State private var statusBanner: String?
    @State private var loginTargetMode: String?
    @State private var showHistorySheet = false
    @State private var showTVBoxSheet = false
    @State private var showTVBoxBrowser = false

    private let accountPlatforms: [(id: String, name: String, icon: String, loginLabel: String)] = [
        ("douyin", "抖音", "music.note", "手机号登录"),
        ("bili", "B站", "tv", "手机号登录"),
        ("youtube", "YouTube", "play.rectangle.fill", "授权登录"),
        ("tiktok", "TikTok", "globe", "网页登录"),
        ("hongguo", "红果短剧", "film", "手机号/扫码登录"),
        ("renren", "人人视频", "play.tv", "Token 登录")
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
                    historyQuickCard
                    tvboxQuickCard
                    tvboxBrowserQuickCard
                    CompanionCardView(client: client) {
                        Task { await reloadAll() }
                    }
                    accountCenterCard
                    playbackCard
                    danmakuLiveCard
                    coreFeaturesCard
                    edgeAccelCard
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
        .sheet(isPresented: $showHistorySheet) {
            HistorySheetView(client: client)
        }
        .sheet(isPresented: $showTVBoxSheet) {
            TVBoxSourcesSheetView(client: client)
        }
        .sheet(isPresented: $showTVBoxBrowser) {
            TVBoxBrowserView(client: client)
        }
        .task {
            try? await client.updateEdgeConfig(
                enabled: edgeAccelEnabled,
                baseUrl: edgeAccelURL,
                token: edgeAccelToken,
                videoMode: edgeVideoMode
            )
            await reloadAll()
            edgeStatus = try? await client.edgeStatus()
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
                    Text("v0.2.122")
                        .font(.caption2.weight(.bold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2)
                        .liquidGlassCapsule(interactive: false, tint: .douyinAccent)
                }
                Text("原生 SwiftUI · iOS 26 Liquid Glass · 内嵌 Go 4K 内核")
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.68))
            }
            Spacer()
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 22)
    }

    private var edgeAccelCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Label("边缘加速引擎 (Edge Turbo v4)", systemImage: "bolt.horizontal.circle.fill")
                    .font(.subheadline.weight(.bold))
                    .foregroundStyle(.white)
                Spacer()
                if let st = edgeStatus, st.ok {
                    Text("● \(st.colo ?? "EDGE") · \(st.latencyMs ?? 0)ms")
                        .font(.caption2.weight(.bold))
                        .foregroundStyle(.green)
                } else {
                    Text(testingEdge ? "探测中…" : "待探测")
                        .font(.caption2)
                        .foregroundStyle(.white.opacity(0.6))
                }
            }

            if let st = edgeStatus {
                Text("已缓存 \(st.cachedHosts ?? 0) 域名 · 视频边缘加速 \(st.videoHits ?? 0) 次 · 故障切边缘 \(st.failoverHits ?? 0) 次")
                    .font(.caption2)
                    .foregroundStyle(.white.opacity(0.68))
            }

            Toggle("启用 Cloudflare 边缘 DNS + 视频加速", isOn: $edgeAccelEnabled)
                .tint(Color.douyinAccent)
                .foregroundStyle(.white.opacity(0.92))
                .font(.subheadline)
                .onChange(of: edgeAccelEnabled) { _, on in
                    Task {
                        try? await client.updateEdgeConfig(enabled: on, baseUrl: edgeAccelURL, token: edgeAccelToken, videoMode: edgeVideoMode)
                        statusBanner = on ? "已启用 Edge Turbo v4 全链路加速" : "已切换回纯本地直连"
                    }
                }

            VStack(alignment: .leading, spacing: 6) {
                Text("视频边缘加速策略（2MB 首片缓存 + 下一分片预取 + 故障切边缘）")
                    .font(.caption2)
                    .foregroundStyle(.white.opacity(0.65))
                Picker("视频边缘加速策略", selection: $edgeVideoMode) {
                    Text("智能(海外+故障切)").tag("smart")
                    Text("全量边缘加速").tag("all")
                    Text("仅 DNS 加速").tag("off")
                }
                .pickerStyle(.segmented)
                .onChange(of: edgeVideoMode) { _, mode in
                    Task {
                        try? await client.updateEdgeConfig(enabled: edgeAccelEnabled, baseUrl: edgeAccelURL, token: edgeAccelToken, videoMode: mode)
                        statusBanner = mode == "all" ? "已开启全量视频边缘预取加速" : (mode == "smart" ? "已开启智能海外加速 + 多CDN故障自动切边缘" : "已切换为仅 DNS 加速")
                    }
                }
            }

            HStack(spacing: 8) {
                TextField("https://edge.661299.xyz", text: $edgeAccelURL)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .font(.caption)
                    .foregroundStyle(.white)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10, style: .continuous))

                SecureField("Token", text: $edgeAccelToken)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .font(.caption)
                    .foregroundStyle(.white)
                    .frame(width: 96)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10, style: .continuous))

                Button("保存") {
                    Task {
                        try? await client.updateEdgeConfig(enabled: edgeAccelEnabled, baseUrl: edgeAccelURL, token: edgeAccelToken, videoMode: edgeVideoMode)
                        edgeStatus = try? await client.edgeStatus()
                        statusBanner = "已保存边缘节点与鉴权配置"
                    }
                }
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white)
                .padding(.horizontal, 11)
                .padding(.vertical, 8)
                .liquidGlassCapsule(tint: .douyinAccent)
            }

            HStack(spacing: 8) {
                Button {
                    Task {
                        testingEdge = true
                        defer { testingEdge = false }
                        edgeStatus = try? await client.edgeStatus()
                        if let st = edgeStatus, st.ok {
                            statusBanner = "节点在线：\(st.colo ?? "EDGE") · 延迟 \(st.latencyMs ?? 0)ms · 缓存 \(st.cachedHosts ?? 0) 域名"
                        } else {
                            statusBanner = "边缘节点探活失败，已自动回退本地 DNS"
                        }
                    }
                } label: {
                    Text("测延迟")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 8)
                        .liquidGlassCapsule()
                }
                .disabled(testingEdge)

                Button {
                    Task {
                        testingEdge = true
                        defer { testingEdge = false }
                        if let sp = try? await client.edgeSpeed(kb: 1024), sp.ok {
                            let val = String(format: "%.2f MB/s", sp.mbps ?? 0)
                            edgeSpeedText = val
                            statusBanner = "边缘下行测速：\(val)（机房 \(sp.colo ?? "EDGE")）"
                        } else {
                            statusBanner = "下行测速失败"
                        }
                    }
                } label: {
                    Text(edgeSpeedText ?? "测下行")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 8)
                        .liquidGlassCapsule()
                }
                .disabled(testingEdge)

                Button {
                    Task {
                        testingEdge = true
                        defer { testingEdge = false }
                        if let pw = try? await client.edgePrewarm(), pw.ok {
                            statusBanner = "已从 \(pw.colo ?? "EDGE") 批量预热 \(pw.count ?? 0) 个核心域名（\(pw.elapsedMs ?? 0)ms）"
                            edgeStatus = try? await client.edgeStatus()
                        } else {
                            statusBanner = "批量预热失败"
                        }
                    }
                } label: {
                    Text("预热 DNS")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 8)
                        .liquidGlassCapsule()
                }
                .disabled(testingEdge)

                Button {
                    Task {
                        testingEdge = true
                        defer { testingEdge = false }
                        if let res = try? await client.edgePlatforms(), res.ok {
                            edgePlatforms = res.platforms ?? []
                            statusBanner = "五大平台边缘体检完成（机房 \(res.colo ?? "EDGE")）"
                        } else {
                            statusBanner = "平台体检失败"
                        }
                    }
                } label: {
                    Text("平台体检")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 8)
                        .liquidGlassCapsule(tint: .douyinAccent)
                }
                .disabled(testingEdge)
            }

            if !edgePlatforms.isEmpty {
                LazyVGrid(columns: [GridItem(.flexible()), GridItem(.flexible())], spacing: 8) {
                    ForEach(edgePlatforms) { p in
                        HStack(spacing: 6) {
                            Circle()
                                .fill(!p.ok ? Color.red : ((p.ms ?? 999) < 300 ? Color.green : Color.yellow))
                                .frame(width: 7, height: 7)
                            Text(p.name)
                                .font(.caption2.weight(.semibold))
                                .foregroundStyle(.white)
                                .lineLimit(1)
                            Spacer()
                            Text(p.ok ? "\(p.ms ?? 0)ms" : "超时")
                                .font(.caption2.monospacedDigit())
                                .foregroundStyle(.white.opacity(0.7))
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                        .background(Color.white.opacity(0.06), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                }
            }
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var historyQuickCard: some View {
        Button {
            showHistorySheet = true
        } label: {
            HStack(spacing: 12) {
                Image(systemName: "clock.arrow.circlepath")
                    .font(.title3.weight(.semibold))
                    .foregroundStyle(Color.douyinAccent)
                    .frame(width: 40, height: 40)
                    .liquidGlassCircle(interactive: false)
                VStack(alignment: .leading, spacing: 2) {
                    Text("全平台观看历史与续播")
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(.white)
                    Text("跨平台汇总抖音、B站、红果、油管等播放进度，点开直接续播")
                        .font(.caption2)
                        .foregroundStyle(.white.opacity(0.62))
                }
                Spacer()
                Image(systemName: "chevron.right")
                    .font(.caption.weight(.bold))
                    .foregroundStyle(.white.opacity(0.5))
            }
            .padding(14)
            .liquidGlassCard(cornerRadius: 20)
        }
        .buttonStyle(.plain)
    }

    private var tvboxBrowserQuickCard: some View {
        Button {
            showTVBoxBrowser = true
        } label: {
            HStack(spacing: 12) {
                Image(systemName: "play.tv.fill")
                    .font(.title3.weight(.semibold))
                    .foregroundStyle(.teal)
                    .frame(width: 40, height: 40)
                    .liquidGlassCircle(interactive: false)
                VStack(alignment: .leading, spacing: 2) {
                    Text("IPTV 电视直播与网盘浏览器")
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(.white)
                    Text("浏览已订阅的 IPTV 频道分组、夸克 / 阿里 / UC 网盘目录并直接播放")
                        .font(.caption2)
                        .foregroundStyle(.white.opacity(0.62))
                }
                Spacer()
                Image(systemName: "chevron.right")
                    .font(.caption.weight(.bold))
                    .foregroundStyle(.white.opacity(0.5))
            }
            .padding(14)
            .liquidGlassCard(cornerRadius: 20)
        }
        .buttonStyle(.plain)
    }

    private var tvboxQuickCard: some View {
        Button {
            showTVBoxSheet = true
        } label: {
            HStack(spacing: 12) {
                Image(systemName: "antenna.radiowaves.left.and.right")
                    .font(.title3.weight(.semibold))
                    .foregroundStyle(.cyan)
                    .frame(width: 40, height: 40)
                    .liquidGlassCircle(interactive: false)
                VStack(alignment: .leading, spacing: 2) {
                    Text("TVBox 影视源 / 直播源 / 网盘管理")
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(.white)
                    Text("添加、切换或删除影视订阅源与 IPTV 直播源")
                        .font(.caption2)
                        .foregroundStyle(.white.opacity(0.62))
                }
                Spacer()
                Image(systemName: "chevron.right")
                    .font(.caption.weight(.bold))
                    .foregroundStyle(.white.opacity(0.5))
            }
            .padding(14)
            .liquidGlassCard(cornerRadius: 20)
        }
        .buttonStyle(.plain)
    }

    private var accountCenterCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("账号与登录（支持手机号 / 扫码 / 授权码 / Cookie）")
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
            Text("启动、播放与画质")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.65))

            HStack {
                Text("启动默认平台")
                    .font(.subheadline)
                Spacer()
                Picker("默认平台", selection: $defaultStartMode) {
                    Text("抖音").tag("douyin")
                    Text("B站").tag("bili")
                    Text("红果短剧").tag("hongguo")
                    Text("YouTube").tag("youtube")
                    Text("TikTok").tag("tiktok")
                    Text("影视").tag("tvbox")
                }
                .pickerStyle(.menu)
                .tint(.douyinAccent)
            }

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

            HStack {
                Text("长按屏幕加速倍率")
                    .font(.subheadline)
                Spacer()
                Picker("长按倍速", selection: $boostSpeed) {
                    Text("1.5×").tag(1.5)
                    Text("2.0×").tag(2.0)
                    Text("3.0×").tag(3.0)
                }
                .pickerStyle(.menu)
                .tint(.douyinAccent)
            }

            Toggle("下一条视频 512KB 预热秒开", isOn: $prefetchNextEnabled).tint(.douyinAccent)
            Toggle("推荐流智能去重（过滤已看视频）", isOn: $dedupRecommend).tint(.douyinAccent)
            if dedupRecommend {
                HStack {
                    Text("已过滤 \(deduper.count) 条已看视频")
                        .font(.caption)
                        .foregroundStyle(.white.opacity(0.65))
                    Spacer()
                    if deduper.count > 0 {
                        Button("重置去重") {
                            deduper.clear()
                            statusBanner = "已重置推荐去重记录"
                        }
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 5)
                        .liquidGlassCapsule()
                    }
                }
            }
            HStack {
                Text("画面填充模式")
                    .font(.subheadline)
                Spacer()
                Picker("画面模式", selection: $videoFitMode) {
                    Text("智能无黑边").tag("smart")
                    Text("始终完整居中").tag("contain")
                    Text("始终全屏铺满").tag("fill")
                }
                .pickerStyle(.menu)
                .tint(.douyinAccent)
            }

            HStack {
                Text("起播缓冲档位")
                    .font(.subheadline)
                Spacer()
                Picker("起播缓冲", selection: $bufferSeconds) {
                    Text("极速起播 (1.5秒)").tag(1.5)
                    Text("均衡流畅 (3.0秒)").tag(3.0)
                    Text("弱网防卡 (6.0秒)").tag(6.0)
                }
                .pickerStyle(.menu)
                .tint(.douyinAccent)
            }

            Toggle("横竖屏智能无黑边铺满（Smart Cover）", isOn: $smartCover).tint(.douyinAccent)
            Toggle("单视频自动循环播放", isOn: $autoLoop).tint(.douyinAccent)
            Toggle("剧集播完自动连播下一集", isOn: $autoNextEpisode).tint(.douyinAccent)
            Toggle("后台 / 锁屏继续播放音频", isOn: $backgroundAudio).tint(.douyinAccent)
            Toggle("双击画面点赞", isOn: $doubleTapLike).tint(.douyinAccent)
            Toggle("操作触感反馈", isOn: $hapticsEnabled).tint(.douyinAccent)
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var danmakuLiveCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("弹幕与直播间")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.65))

            Toggle("开启 60fps 彩色滚动弹幕", isOn: $danmakuEnabled).tint(.douyinAccent)
            if danmakuEnabled {
                Toggle("弹幕智能去重（过滤刷屏重复弹幕）", isOn: $danmakuDedup).tint(.douyinAccent)
                HStack {
                    Text("弹幕字号")
                        .font(.subheadline)
                    Spacer()
                    Picker("弹幕字号", selection: $danmakuFontSize) {
                        Text("小 (12pt)").tag(12.0)
                        Text("标准 (14pt)").tag(14.0)
                        Text("大 (17pt)").tag(17.0)
                    }
                    .pickerStyle(.menu)
                    .tint(.douyinAccent)
                }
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
                HStack(spacing: 10) {
                    Text("弹幕显示密度")
                        .font(.subheadline)
                    Slider(value: $danmakuDensity, in: 0.2...1.0, step: 0.1)
                        .tint(.douyinAccent)
                    Text("\(Int(danmakuDensity * 100))%")
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(.white.opacity(0.75))
                }
                VStack(alignment: .leading, spacing: 6) {
                    Text("弹幕关键词屏蔽（用逗号分隔）")
                        .font(.caption)
                        .foregroundStyle(.white.opacity(0.65))
                    TextField("例如：剧透, 广告, 引战", text: $danmakuBlockWords)
                        .textFieldStyle(.plain)
                        .font(.footnote)
                        .foregroundStyle(.white)
                        .padding(10)
                        .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
                }
            }
            Divider().overlay(Color.white.opacity(0.12))
            Toggle("直播间默认显示实时公屏聊天", isOn: $liveChatEnabled).tint(.douyinAccent)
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
            Text("右侧操作栏定制（开启即隐藏对应图标）")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.65))
            Toggle("隐藏点赞按钮", isOn: $hideRailLike).tint(.douyinAccent)
            Toggle("隐藏评论 / 公屏按钮", isOn: $hideRailComments).tint(.douyinAccent)
            Toggle("隐藏收藏按钮", isOn: $hideRailCollect).tint(.douyinAccent)
            Toggle("隐藏倍速按钮", isOn: $hideRailSpeed).tint(.douyinAccent)
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var maintenanceCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("缓存、性能与维护")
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
                let cacheMB = Double(URLCache.shared.currentDiskUsage + URLCache.shared.currentMemoryUsage) / (1024.0 * 1024.0)
                VStack(alignment: .leading, spacing: 2) {
                    Text("清理网络、图片与评论缓存")
                        .font(.subheadline)
                        .foregroundStyle(.white)
                    Text(String(format: "当前已用约 %.1f MB", cacheMB))
                        .font(.caption2)
                        .foregroundStyle(.white.opacity(0.55))
                }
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

            HStack {
                Text("恢复默认播放与界面偏好")
                    .font(.subheadline)
                    .foregroundStyle(.white)
                Spacer()
                Button("重置设置") {
                    defaultStartMode = "douyin"
                    smartCover = true
                    doubleTapLike = true
                    autoLoop = true
                    hapticsEnabled = true
                    backgroundAudio = true
                    prefetchNextEnabled = true
                    defaultSpeed = 1.0
                    boostSpeed = 2.0
                    preferredQuality = ""
                    danmakuEnabled = true
                    danmakuOpacity = 0.85
                    danmakuArea = 0.30
                    danmakuFontSize = 14.0
                    liveChatEnabled = true
                    hideRailLike = false
                    hideRailComments = false
                    hideRailCollect = false
                    hideRailSpeed = false
                    statusBanner = "已恢复全部默认设置"
                }
                .font(.caption.weight(.semibold))
                .foregroundStyle(.orange)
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

struct TVBoxSourcesSheetView: View {
    let client: CoreClient
    @Environment(\.dismiss) private var dismiss

    @State private var subs: [TVSubItem] = []
    @State private var lives: [TVSubItem] = []
    @State private var activeSubID = ""
    @State private var newKind = "sub"
    @State private var newName = ""
    @State private var newURL = ""
    @State private var banner: String?
    @State private var busy = false

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()
                ScrollView {
                    VStack(spacing: 14) {
                        if let banner {
                            Text(banner)
                                .font(.caption)
                                .foregroundStyle(.green)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(12)
                                .liquidGlassCard(cornerRadius: 14)
                        }

                        VStack(alignment: .leading, spacing: 10) {
                            Text("添加新片源")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white.opacity(0.65))
                            Picker("类型", selection: $newKind) {
                                Text("影视订阅 (sub)").tag("sub")
                                Text("直播源 (live)").tag("live")
                            }
                            .pickerStyle(.segmented)
                            TextField("片源名称（可选）", text: $newName)
                                .textFieldStyle(.plain)
                                .foregroundStyle(.white)
                                .padding(10)
                                .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
                            TextField("粘贴接口 URL（http:// 或 https://）", text: $newURL)
                                .textFieldStyle(.plain)
                                .autocorrectionDisabled()
                                .textInputAutocapitalization(.never)
                                .font(.footnote.monospaced())
                                .foregroundStyle(.white)
                                .padding(10)
                                .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
                            Button {
                                Task { await addSource() }
                            } label: {
                                Text(busy ? "添加中…" : "添加片源")
                                    .font(.subheadline.weight(.semibold))
                                    .foregroundStyle(.white)
                                    .frame(maxWidth: .infinity)
                                    .padding(.vertical, 10)
                                    .liquidGlassCapsule(tint: .douyinAccent)
                            }
                            .disabled(newURL.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || busy)
                        }
                        .padding(16)
                        .liquidGlassCard(cornerRadius: 20)

                        VStack(alignment: .leading, spacing: 10) {
                            Text("已添加影视订阅 (\(subs.count))")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white.opacity(0.65))
                            if subs.isEmpty {
                                Text("暂无影视订阅源").font(.caption).foregroundStyle(.white.opacity(0.5))
                            } else {
                                ForEach(subs) { sub in
                                    let active = sub.id == activeSubID
                                    HStack {
                                        VStack(alignment: .leading, spacing: 2) {
                                            Text(sub.name.isEmpty ? sub.id : sub.name)
                                                .font(.subheadline.weight(.semibold))
                                                .foregroundStyle(.white)
                                            Text(sub.url)
                                                .font(.caption2.monospaced())
                                                .foregroundStyle(.white.opacity(0.55))
                                                .lineLimit(1)
                                        }
                                        Spacer()
                                        if active {
                                            Text("使用中").font(.caption2.weight(.bold)).foregroundStyle(.green)
                                        } else {
                                            Button("启用") {
                                                Task {
                                                    try? await client.tvActivateSource(id: sub.id)
                                                    await reload()
                                                    banner = "已切换为 \(sub.name)"
                                                }
                                            }
                                            .font(.caption.weight(.semibold))
                                            .foregroundStyle(.white)
                                            .padding(.horizontal, 10)
                                            .padding(.vertical, 5)
                                            .liquidGlassCapsule(tint: .douyinAccent)
                                        }
                                        Button(role: .destructive) {
                                            Task {
                                                try? await client.tvRemoveSource(id: sub.id, kind: "sub")
                                                await reload()
                                            }
                                        } label: {
                                            Image(systemName: "trash").font(.caption).foregroundStyle(.red)
                                        }
                                    }
                                    .padding(.vertical, 4)
                                }
                            }
                        }
                        .padding(16)
                        .liquidGlassCard(cornerRadius: 20)
                    }
                    .padding(16)
                }
            }
            .navigationTitle("TVBox 片源管理")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }
                }
            }
        }
        .preferredColorScheme(.dark)
        .task { await reload() }
    }

    private func reload() async {
        if let res = try? await client.tvSources() {
            subs = res.subscriptions ?? []
            lives = res.lives ?? []
            activeSubID = res.activeSubId ?? ""
        }
    }

    private func addSource() async {
        busy = true
        defer { busy = false }
        do {
            try await client.tvAddSource(kind: newKind, name: newName, url: newURL)
            newName = ""
            newURL = ""
            await reload()
            banner = "片源添加成功"
        } catch {
            banner = "添加失败：\(error.localizedDescription)"
        }
    }
}

/// Cross-platform watch history sheet with resume progress bars and one-tap clear.
struct HistorySheetView: View {
    let client: CoreClient
    @Environment(\.dismiss) private var dismiss

    @State private var items: [MediaCard] = []
    @State private var loading = true
    @State private var activeCard: MediaCard?

    private let columns = [
        GridItem(.flexible(), spacing: 12),
        GridItem(.flexible(), spacing: 12)
    ]

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()
                if loading && items.isEmpty {
                    ProgressView("加载观看历史…").tint(.white)
                } else if items.isEmpty {
                    ContentUnavailableView(
                        "暂无观看历史",
                        systemImage: "clock.arrow.circlepath",
                        description: Text("刷过的抖音、B 站、红果和油管视频会自动记录在这里")
                    )
                    .foregroundStyle(.white.opacity(0.8))
                } else {
                    ScrollView {
                        LazyVGrid(columns: columns, spacing: 14) {
                            ForEach(items) { card in
                                Button {
                                    activeCard = card
                                } label: {
                                    MediaCardTile(card: card)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(14)
                    }
                    .refreshable {
                        await loadHistory()
                    }
                }
            }
            .navigationTitle("观看历史")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    if !items.isEmpty {
                        Button("清空", role: .destructive) {
                            Task {
                                try? await client.clearHubHistory()
                                items = []
                            }
                        }
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("关闭") { dismiss() }
                }
            }
        }
        .preferredColorScheme(.dark)
        .fullScreenCover(item: $activeCard) { card in
            VideoPlayerView(client: client, card: card, isEmbedded: false, isActive: true)
        }
        .task {
            await loadHistory()
        }
    }

    private func loadHistory() async {
        loading = true
        defer { loading = false }
        items = (try? await client.hubHistory()) ?? []
    }
}
