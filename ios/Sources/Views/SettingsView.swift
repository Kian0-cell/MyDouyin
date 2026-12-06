import SwiftUI

struct SettingsView: View {
    let client: CoreClient
    @ObservedObject var runtime: CoreRuntime

    @AppStorage("ios.smartCover") private var smartCover = true
    @AppStorage("ios.doubleTapLike") private var doubleTapLike = true
    @AppStorage("ios.hideRailLike") private var hideRailLike = false
    @AppStorage("ios.hideRailComments") private var hideRailComments = false
    @AppStorage("ios.hideRailCollect") private var hideRailCollect = false

    @State private var authStates: [String: AuthState] = [:]
    @State private var cookieMode = "douyin"
    @State private var cookieInput = ""
    @State private var statusBanner: String?

    var body: some View {
        ZStack {
            Color.black.ignoresSafeArea()
            ScrollView {
                VStack(spacing: 16) {
                    headerCard
                    playbackCard
                    railButtonsCard
                    cookieImportCard
                    maintenanceCard
                }
                .padding(.horizontal, 16)
                .padding(.top, 16)
                .padding(.bottom, 110)
            }
        }
        .task {
            authStates = (try? await client.authStatus()) ?? [:]
        }
    }

    private var headerCard: some View {
        HStack(spacing: 14) {
            Image(systemName: "play.rectangle.on.rectangle.fill")
                .font(.title)
                .foregroundStyle(Color.douyinAccent)
                .frame(width: 50, height: 50)
                .liquidGlassCircle(interactive: false)
            VStack(alignment: .leading, spacing: 3) {
                Text("MyDouyin iOS")
                    .font(.headline.weight(.bold))
                    .foregroundStyle(.white)
                Text("原生 SwiftUI · iOS 26 Liquid Glass · 内嵌 Go 4K 内核")
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.68))
            }
            Spacer()
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 22)
    }

    private var playbackCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("播放与观感")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.6))
            Toggle("16:9 横屏智能无黑边铺满", isOn: $smartCover)
                .tint(.douyinAccent)
            Toggle("双击画面点赞", isOn: $doubleTapLike)
                .tint(.douyinAccent)
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var railButtonsCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("右侧操作栏精简（开启即隐藏对应图标）")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.6))
            Toggle("隐藏点赞按钮", isOn: $hideRailLike).tint(.douyinAccent)
            Toggle("隐藏评论按钮", isOn: $hideRailComments).tint(.douyinAccent)
            Toggle("隐藏收藏按钮", isOn: $hideRailCollect).tint(.douyinAccent)
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var cookieImportCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("账号 Cookie 导入")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.6))

            Picker("平台", selection: $cookieMode) {
                Text("抖音").tag("douyin")
                Text("B站").tag("bili")
                Text("红果").tag("hongguo")
                Text("TikTok").tag("tiktok")
            }
            .pickerStyle(.segmented)

            if let st = authStates[cookieMode], st.signedIn {
                Text("已登录：\(st.account ?? "当前账号")")
                    .font(.caption)
                    .foregroundStyle(.green)
            }

            TextField("粘贴 Cookie 字符串", text: $cookieInput)
                .textFieldStyle(.plain)
                .foregroundStyle(.white)
                .padding(10)
                .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))

            Button("导入 Cookie") {
                Task {
                    do {
                        try await client.importCookies(mode: cookieMode, raw: cookieInput)
                        cookieInput = ""
                        authStates = (try? await client.authStatus()) ?? authStates
                        statusBanner = "Cookie 导入成功"
                    } catch {
                        statusBanner = "导入失败：\(error.localizedDescription)"
                    }
                }
            }
            .font(.subheadline.weight(.semibold))
            .foregroundStyle(.white)
            .padding(.horizontal, 16)
            .padding(.vertical, 8)
            .liquidGlassCapsule(tint: .douyinAccent)

            if let statusBanner {
                Text(statusBanner)
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.8))
            }
        }
        .foregroundStyle(.white)
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }

    private var maintenanceCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("性能与版本")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.white.opacity(0.6))
            HStack {
                Text("立即释放 Go 内核与缓存内存")
                    .font(.subheadline)
                    .foregroundStyle(.white)
                Spacer()
                Button("释放内存") {
                    runtime.trimMemory(level: 2)
                    statusBanner = "已释放内核空闲内存"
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
            }
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 20)
    }
}
