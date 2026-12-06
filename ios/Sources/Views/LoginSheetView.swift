import CoreImage.CIFilterBuiltins
import SwiftUI
import UIKit
import WebKit

private enum LoginMethod: String, CaseIterable {
    case phoneWeb = "手机号/网页登录"
    case qr = "扫码登录"
    case cookie = "手动 Cookie"
}

private struct PlatformLoginProfile {
    let id: String
    let name: String
    let mobileURL: String
    let desktopURL: String
    let cookieDomains: [String]
    let requiredCookieKeys: [String]
    let hint: String
}

private let loginProfiles: [PlatformLoginProfile] = [
    PlatformLoginProfile(
        id: "douyin",
        name: "抖音",
        mobileURL: "https://www.douyin.com/?recommend=1",
        desktopURL: "https://www.douyin.com/",
        cookieDomains: ["douyin.com"],
        requiredCookieKeys: ["sessionid", "sessionid_ss"],
        hint: "在下方官方页面点击登录，输入手机号获取短信验证码完成登录，成功后将自动同步。"
    ),
    PlatformLoginProfile(
        id: "bili",
        name: "B站",
        mobileURL: "https://passport.bilibili.com/h5-app/passport/login",
        desktopURL: "https://passport.bilibili.com/login",
        cookieDomains: ["bilibili.com"],
        requiredCookieKeys: ["SESSDATA"],
        hint: "直接输入手机号和短信验证码登录 B 站，登录完成后自动提取会话并同步到 4K 内核。"
    ),
    PlatformLoginProfile(
        id: "tiktok",
        name: "TikTok",
        mobileURL: "https://www.tiktok.com/login/phone-or-email/phone",
        desktopURL: "https://www.tiktok.com/login/phone-or-email/phone",
        cookieDomains: ["tiktok.com"],
        requiredCookieKeys: ["sessionid", "sessionid_ss"],
        hint: "使用手机号或邮箱登录 TikTok（需在设置中配置可用代理），登录完成后自动同步。"
    ),
    PlatformLoginProfile(
        id: "hongguo",
        name: "红果",
        mobileURL: "https://www.douyin.com/?recommend=1",
        desktopURL: "https://www.douyin.com/",
        cookieDomains: ["douyin.com"],
        requiredCookieKeys: ["sessionid", "sessionid_ss"],
        hint: "红果短剧支持使用抖音/扫码登录，登录成功后自动同步。"
    )
]

final class LoginWebController: ObservableObject {
    weak var webView: WKWebView?

    func reload(urlString: String, desktopUA: Bool) {
        guard let webView, let url = URL(string: urlString) else { return }
        webView.customUserAgent = desktopUA
            ? "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15"
            : "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"
        webView.load(URLRequest(url: url))
    }

    func collectCookies(domains: [String]) async -> [HTTPCookie] {
        guard let store = webView?.configuration.websiteDataStore.httpCookieStore else {
            return []
        }
        return await withCheckedContinuation { continuation in
            store.getAllCookies { cookies in
                let matched = cookies.filter { cookie in
                    domains.contains { d in
                        cookie.domain.lowercased().contains(d.lowercased())
                    }
                }
                continuation.resume(returning: matched)
            }
        }
    }
}

private struct LoginWebView: UIViewRepresentable {
    let urlString: String
    let desktopUA: Bool
    let controller: LoginWebController

    func makeUIView(context: Context) -> WKWebView {
        let cfg = WKWebViewConfiguration()
        cfg.websiteDataStore = .default()
        cfg.allowsInlineMediaPlayback = true
        let webView = WKWebView(frame: .zero, configuration: cfg)
        webView.backgroundColor = .black
        webView.isOpaque = false
        controller.webView = webView
        controller.reload(urlString: urlString, desktopUA: desktopUA)
        return webView
    }

    func updateUIView(_ uiView: WKWebView, context: Context) {
        controller.webView = uiView
    }
}

struct LoginSheetView: View {
    let client: CoreClient
    let initialMode: String
    var onAuthChanged: (() -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @State private var selectedMode: String
    @State private var method: LoginMethod = .phoneWeb
    @State private var useDesktopUA = false
    @State private var authStates: [String: AuthState] = [:]
    @State private var statusText: String?
    @State private var statusIsError = false
    @State private var isSyncing = false

    // Web login controller
    @StateObject private var webController = LoginWebController()

    // QR state
    @State private var qrSession: QRStart?
    @State private var qrStatusText = "点击下方按钮生成登录二维码"
    @State private var qrLoading = false
    @State private var qrTask: Task<Void, Never>?

    // Manual Cookie state
    @State private var manualCookie = ""

    init(client: CoreClient, initialMode: String = "douyin", onAuthChanged: (() -> Void)? = nil) {
        self.client = client
        self.initialMode = initialMode
        self.onAuthChanged = onAuthChanged
        let valid = loginProfiles.contains { $0.id == initialMode } ? initialMode : "douyin"
        _selectedMode = State(initialValue: valid)
    }

    private var currentProfile: PlatformLoginProfile {
        loginProfiles.first { $0.id == selectedMode } ?? loginProfiles[0]
    }

    private var currentAuth: AuthState? {
        authStates[selectedMode]
    }

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()
                VStack(spacing: 12) {
                    platformPicker
                    methodPicker

                    if let st = currentAuth, st.signedIn {
                        signedInBanner(st)
                    }

                    if let statusText {
                        Text(statusText)
                            .font(.caption.weight(.medium))
                            .foregroundStyle(statusIsError ? Color.orange : Color.green)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 8)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .liquidGlassCard(cornerRadius: 12)
                            .padding(.horizontal, 14)
                    }

                    Group {
                        switch method {
                        case .phoneWeb:
                            phoneWebSection
                        case .qr:
                            qrSection
                        case .cookie:
                            manualCookieSection
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
                .padding(.top, 8)
            }
            .navigationTitle("账号登录")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }
                        .foregroundStyle(.white)
                }
            }
        }
        .preferredColorScheme(.dark)
        .task {
            await refreshAuthStates()
        }
        .onChange(of: selectedMode) { _, _ in
            qrTask?.cancel()
            qrSession = nil
            statusText = nil
            let url = useDesktopUA ? currentProfile.desktopURL : currentProfile.mobileURL
            webController.reload(urlString: url, desktopUA: useDesktopUA)
        }
        .onDisappear {
            qrTask?.cancel()
        }
    }

    private var platformPicker: some View {
        Picker("平台", selection: $selectedMode) {
            ForEach(loginProfiles, id: \.id) { p in
                Text(p.name).tag(p.id)
            }
        }
        .pickerStyle(.segmented)
        .padding(.horizontal, 14)
    }

    private var methodPicker: some View {
        Picker("登录方式", selection: $method) {
            ForEach(LoginMethod.allCases, id: \.self) { m in
                Text(m.rawValue).tag(m)
            }
        }
        .pickerStyle(.segmented)
        .padding(.horizontal, 14)
    }

    private func signedInBanner(_ st: AuthState) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "checkmark.seal.fill")
                .foregroundStyle(.green)
            VStack(alignment: .leading, spacing: 2) {
                Text("\(currentProfile.name) 已登录")
                    .font(.caption.weight(.bold))
                    .foregroundStyle(.white)
                if let acc = st.account, !acc.isEmpty {
                    Text(acc)
                        .font(.caption2)
                        .foregroundStyle(.white.opacity(0.75))
                }
            }
            Spacer()
            Button("退出登录") {
                Task {
                    try? await client.logout(mode: selectedMode)
                    await refreshAuthStates()
                    onAuthChanged?()
                    statusIsError = false
                    statusText = "已退出 \(currentProfile.name) 账号"
                }
            }
            .font(.caption.weight(.semibold))
            .foregroundStyle(.red)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .liquidGlassCapsule()
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .liquidGlassCard(cornerRadius: 14)
        .padding(.horizontal, 14)
    }

    private var phoneWebSection: some View {
        VStack(spacing: 8) {
            HStack(spacing: 8) {
                Text(currentProfile.hint)
                    .font(.caption2)
                    .foregroundStyle(.white.opacity(0.72))
                    .lineLimit(2)
                Spacer()
                Button(useDesktopUA ? "手机版" : "桌面版") {
                    useDesktopUA.toggle()
                    let url = useDesktopUA ? currentProfile.desktopURL : currentProfile.mobileURL
                    webController.reload(urlString: url, desktopUA: useDesktopUA)
                }
                .font(.caption2.weight(.semibold))
                .foregroundStyle(.white)
                .padding(.horizontal, 10)
                .padding(.vertical, 5)
                .liquidGlassCapsule()
            }
            .padding(.horizontal, 14)

            LoginWebView(
                urlString: useDesktopUA ? currentProfile.desktopURL : currentProfile.mobileURL,
                desktopUA: useDesktopUA,
                controller: webController
            )
            .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 16, style: .continuous)
                    .strokeBorder(Color.white.opacity(0.14), lineWidth: 0.75)
            )
            .padding(.horizontal, 12)
            .task(id: "\(selectedMode)-\(method.rawValue)") {
                while !Task.isCancelled && method == .phoneWeb {
                    try? await Task.sleep(nanoseconds: 1_800_000_000)
                    if currentAuth?.signedIn != true {
                        await syncWebCookies(silentIfMissing: true)
                    }
                }
            }

            HStack(spacing: 10) {
                Button {
                    let url = useDesktopUA ? currentProfile.desktopURL : currentProfile.mobileURL
                    webController.reload(urlString: url, desktopUA: useDesktopUA)
                } label: {
                    Label("刷新页面", systemImage: "arrow.clockwise")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 10)
                        .liquidGlassCapsule()
                }

                Button {
                    Task { await syncWebCookies(silentIfMissing: false) }
                } label: {
                    HStack(spacing: 6) {
                        if isSyncing {
                            ProgressView().tint(.white).controlSize(.small)
                        } else {
                            Image(systemName: "checkmark.circle.fill")
                        }
                        Text("我已登录，立即同步")
                            .font(.subheadline.weight(.semibold))
                    }
                    .foregroundStyle(.white)
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 10)
                    .liquidGlassCapsule(tint: .douyinAccent)
                }
                .disabled(isSyncing)
            }
            .padding(.horizontal, 14)
            .padding(.bottom, 10)
        }
    }

    private var qrSection: some View {
        ScrollView {
            VStack(spacing: 16) {
                if let qr = qrSession, let qrURL = qr.qrUrl, let img = makeQRImage(from: qrURL) {
                    Image(uiImage: img)
                        .interpolation(.none)
                        .resizable()
                        .scaledToFit()
                        .frame(width: 210, height: 210)
                        .padding(14)
                        .background(Color.white, in: RoundedRectangle(cornerRadius: 18, style: .continuous))

                    Text(qr.hint ?? qrStatusText)
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.85))
                        .multilineTextAlignment(.center)

                    Text(qrStatusText)
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(Color.douyinAccent)

                    Button {
                        UIPasteboard.general.string = qrURL
                        statusIsError = false
                        statusText = "已复制二维码链接，可发送到另一台设备或微信打开"
                    } label: {
                        Label("复制二维码链接", systemImage: "doc.on.doc")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 8)
                            .liquidGlassCapsule()
                    }
                } else {
                    Image(systemName: "qrcode")
                        .font(.system(size: 64))
                        .foregroundStyle(.white.opacity(0.35))
                        .padding(.top, 24)
                    Text(qrStatusText)
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.75))
                        .multilineTextAlignment(.center)
                }

                Button {
                    startQRLogin()
                } label: {
                    HStack(spacing: 6) {
                        if qrLoading {
                            ProgressView().tint(.white).controlSize(.small)
                        } else {
                            Image(systemName: "qrcode.viewfinder")
                        }
                        Text(qrSession == nil ? "获取登录二维码" : "刷新二维码")
                            .font(.subheadline.weight(.semibold))
                    }
                    .foregroundStyle(.white)
                    .padding(.horizontal, 22)
                    .padding(.vertical, 11)
                    .liquidGlassCapsule(tint: .douyinAccent)
                }
                .disabled(qrLoading)
            }
            .padding(20)
            .frame(maxWidth: .infinity)
            .liquidGlassCard(cornerRadius: 22)
            .padding(.horizontal, 14)
        }
    }

    private var manualCookieSection: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                Text("粘贴 \(currentProfile.name) 的完整 Cookie 字符串（如 sessionid=...; 或 SESSDATA=...;）")
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.7))

                TextEditor(text: $manualCookie)
                    .scrollContentBackground(.hidden)
                    .font(.caption.monospaced())
                    .foregroundStyle(.white)
                    .frame(minHeight: 130)
                    .padding(10)
                    .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 12))

                HStack(spacing: 10) {
                    Button {
                        if let clip = UIPasteboard.general.string {
                            manualCookie = clip
                        }
                    } label: {
                        Label("粘贴剪贴板", systemImage: "doc.on.clipboard")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 10)
                            .liquidGlassCapsule()
                    }

                    Button {
                        Task { await importManualCookie() }
                    } label: {
                        Text("导入登录")
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(.white)
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 10)
                            .liquidGlassCapsule(tint: .douyinAccent)
                    }
                    .disabled(manualCookie.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || isSyncing)
                }
            }
            .padding(16)
            .liquidGlassCard(cornerRadius: 20)
            .padding(.horizontal, 14)
        }
    }

    private func refreshAuthStates() async {
        authStates = (try? await client.authStatus()) ?? authStates
    }

    private func syncWebCookies(silentIfMissing: Bool) async {
        if isSyncing { return }
        let profile = currentProfile
        let cookies = await webController.collectCookies(domains: profile.cookieDomains)
        let hasRequired = cookies.contains { c in
            profile.requiredCookieKeys.contains { key in
                c.name.caseInsensitiveCompare(key) == .orderedSame && !c.value.isEmpty
            }
        }
        guard hasRequired else {
            if !silentIfMissing {
                statusIsError = true
                statusText = "尚未检测到登录态，请先在上方网页完成手机号验证后再点同步"
            }
            return
        }
        let header = cookies.map { "\($0.name)=\($0.value)" }.joined(separator: "; ")
        isSyncing = true
        defer { isSyncing = false }
        do {
            let state = try await client.importCookies(mode: profile.id, raw: header)
            await refreshAuthStates()
            onAuthChanged?()
            statusIsError = false
            statusText = "\(profile.name) 登录成功：\(state.account ?? "已同步")"
            UIImpactFeedbackGenerator(style: .medium).impactOccurred()
        } catch {
            if !silentIfMissing {
                statusIsError = true
                statusText = "同步失败：\(error.localizedDescription)"
            }
        }
    }

    private func importManualCookie() async {
        isSyncing = true
        defer { isSyncing = false }
        do {
            let state = try await client.importCookies(mode: selectedMode, raw: manualCookie)
            manualCookie = ""
            await refreshAuthStates()
            onAuthChanged?()
            statusIsError = false
            statusText = "导入成功：\(state.account ?? "已登录")"
        } catch {
            statusIsError = true
            statusText = "导入失败：\(error.localizedDescription)"
        }
    }

    private func startQRLogin() {
        qrTask?.cancel()
        qrLoading = true
        statusText = nil
        qrTask = Task {
            do {
                let start = try await client.qrStart(mode: selectedMode)
                qrSession = start
                qrStatusText = "请使用对应 App 扫描二维码"
                qrLoading = false

                while !Task.isCancelled {
                    try? await Task.sleep(nanoseconds: 2_000_000_000)
                    let poll = try await client.qrPoll(mode: selectedMode, sessionId: start.sessionId)
                    switch poll.status {
                    case "waiting":
                        qrStatusText = poll.message?.isEmpty == false ? poll.message! : "等待扫码…"
                    case "scanned":
                        qrStatusText = "已扫码，请在手机上点击确认登录"
                    case "confirmed":
                        qrStatusText = "登录成功：\(poll.account ?? "")"
                        statusIsError = false
                        statusText = "\(currentProfile.name) 扫码登录成功"
                        await refreshAuthStates()
                        onAuthChanged?()
                        return
                    case "expired":
                        qrStatusText = "二维码已过期，请点击刷新"
                        return
                    default:
                        qrStatusText = poll.message ?? "登录失败，请重试"
                        return
                    }
                }
            } catch {
                qrLoading = false
                statusIsError = true
                statusText = "获取二维码失败：\(error.localizedDescription)"
            }
        }
    }

    private func makeQRImage(from text: String) -> UIImage? {
        let context = CIContext()
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(text.utf8)
        filter.correctionLevel = "M"
        guard let output = filter.outputImage else { return nil }
        let scaled = output.transformed(by: CGAffineTransform(scaleX: 8, y: 8))
        guard let cgImage = context.createCGImage(scaled, from: scaled.extent) else { return nil }
        return UIImage(cgImage: cgImage)
    }
}
