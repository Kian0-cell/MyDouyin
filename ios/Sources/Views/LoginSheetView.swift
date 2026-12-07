import CoreImage.CIFilterBuiltins
import SwiftUI
import UIKit
import WebKit

private enum LoginMethod: String, CaseIterable {
    case phoneWeb = "手机号/网页"
    case qr = "扫码/授权码"
    case cookie = "手动 Cookie"
}

private struct PlatformLoginProfile {
    let id: String
    let name: String
    let mobileURL: String
    let desktopURL: String
    let defaultDesktop: Bool
    let defaultMethod: LoginMethod
    let supportsWebLogin: Bool
    let supportsCookieImport: Bool
    let cookieDomains: [String]
    let requiredCookieKeys: [String]
    let hint: String
}

private let loginProfiles: [PlatformLoginProfile] = [
    PlatformLoginProfile(
        id: "douyin",
        name: "抖音",
        mobileURL: "https://www.douyin.com/?recommend=1",
        desktopURL: "https://creator.douyin.com/",
        defaultDesktop: true,
        defaultMethod: .phoneWeb,
        supportsWebLogin: true,
        supportsCookieImport: true,
        cookieDomains: ["douyin.com"],
        requiredCookieKeys: ["sessionid", "sessionid_ss"],
        hint: "桌面视口打开抖音官方创作者登录页，支持手机号验证码或扫码登录，完成后自动同步。"
    ),
    PlatformLoginProfile(
        id: "bili",
        name: "B站",
        mobileURL: "https://passport.bilibili.com/h5-app/passport/login",
        desktopURL: "https://passport.bilibili.com/login",
        defaultDesktop: false,
        defaultMethod: .phoneWeb,
        supportsWebLogin: true,
        supportsCookieImport: true,
        cookieDomains: ["bilibili.com"],
        requiredCookieKeys: ["SESSDATA"],
        hint: "直接输入手机号和短信验证码登录 B 站，登录完成后自动同步。"
    ),
    PlatformLoginProfile(
        id: "youtube",
        name: "YouTube",
        mobileURL: "https://www.google.com/device",
        desktopURL: "https://www.google.com/device",
        defaultDesktop: false,
        defaultMethod: .qr,
        supportsWebLogin: false,
        supportsCookieImport: false,
        cookieDomains: ["youtube.com", "google.com"],
        requiredCookieKeys: [],
        hint: "YouTube 使用 Google 官方设备授权登录：点击下方生成授权码后，直接一键打开 Google 授权页粘贴代码即可。"
    ),
    PlatformLoginProfile(
        id: "tiktok",
        name: "TikTok",
        mobileURL: "https://www.tiktok.com/login/phone-or-email/phone",
        desktopURL: "https://www.tiktok.com/login/phone-or-email/phone",
        defaultDesktop: true,
        defaultMethod: .phoneWeb,
        supportsWebLogin: true,
        supportsCookieImport: true,
        cookieDomains: ["tiktok.com"],
        requiredCookieKeys: ["sessionid", "sessionid_ss"],
        hint: "使用手机号或邮箱登录 TikTok（如无法打开页面，请先开启系统代理或在设置中配置代理）。"
    ),
    PlatformLoginProfile(
        id: "hongguo",
        name: "红果",
        mobileURL: "https://hongguoduanju.com/",
        desktopURL: "https://hongguoduanju.com/",
        defaultDesktop: true,
        defaultMethod: .phoneWeb,
        supportsWebLogin: true,
        supportsCookieImport: true,
        cookieDomains: ["hongguoduanju.com"],
        requiredCookieKeys: ["sessionid", "sessionid_ss", "sid_tt", "sid_guard", "sid_ucp_v1", "ssid_ucp_v1", "tt_sessionid"],
        hint: "支持手机号短信验证码（含 +60 / +852 等海外区号）与滑块验证，也支持切换扫码登录，成功后自动同步云端追剧与记录。"
    ),
    PlatformLoginProfile(
        id: "renren",
        name: "人人视频",
        mobileURL: "https://m.rr.tv/",
        desktopURL: "https://www.rr.tv/",
        defaultDesktop: false,
        defaultMethod: .cookie,
        supportsWebLogin: false,
        supportsCookieImport: true,
        cookieDomains: ["rr.tv"],
        requiredCookieKeys: ["token"],
        hint: "粘贴人人视频 Token 即可完成登录并同步追剧记录与高清画质。"
    )
]

final class LoginWebController: NSObject, ObservableObject, WKNavigationDelegate {
    weak var webView: WKWebView?
    var desktopMode: Bool = true
    @Published var pageError: String?
    @Published var isLoadingPage = false
    var onPageFinished: ((URL?) -> Void)?

    func reload(urlString: String, desktopUA: Bool) {
        self.desktopMode = desktopUA
        self.pageError = nil
        guard let webView, let url = URL(string: urlString) else { return }
        webView.configuration.defaultWebpagePreferences.preferredContentMode = desktopUA ? .desktop : .mobile
        webView.customUserAgent = desktopUA
            ? "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
            : "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"
        webView.load(URLRequest(url: url))
    }

    func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationAction: WKNavigationAction,
        preferences: WKWebpagePreferences,
        decisionHandler: @escaping (WKNavigationActionPolicy, WKWebpagePreferences) -> Void
    ) {
        preferences.preferredContentMode = desktopMode ? .desktop : .mobile
        decisionHandler(.allow, preferences)
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        DispatchQueue.main.async {
            self.isLoadingPage = true
            self.pageError = nil
        }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        let finishedURL = webView.url
        if let host = finishedURL?.host?.lowercased(),
           host == "hongguoduanju.com" || host == "www.hongguoduanju.com" {
            let hgHelperJS = """
            (() => {
              if (!document.getElementById('__md_hg_style')) {
                const style = document.createElement('style');
                style.id = '__md_hg_style';
                style.textContent = '[role="dialog"]{overflow-x:hidden!important;overflow-y:auto!important;overscroll-behavior:contain}';
                document.head.appendChild(style);
              }
              if (!window.__mygoHongguoLoginOpened && !document.querySelector('[role="dialog"]')) {
                const btn = Array.from(document.querySelectorAll('button')).find((b) => b.textContent && b.textContent.trim() === '登录' && String(b.className || '').includes('pc-entry'));
                if (btn) {
                  window.__mygoHongguoLoginOpened = true;
                  btn.click();
                }
              }
            })();
            """
            webView.evaluateJavaScript(hgHelperJS, completionHandler: nil)
        }
        DispatchQueue.main.async {
            self.isLoadingPage = false
            self.onPageFinished?(finishedURL)
        }
    }

    /// Desktop-parity `passVerification` trigger: runs the held-back same-origin
    /// API fetch inside the visible full-size `www.douyin.com` WKWebView so
    /// Douyin's official `verifyCenter` script pops up the verification dialog
    /// directly in front of the user, and resolves `true` as soon as the user
    /// completes it and Douyin returns a non-empty 200 response.
    @MainActor
    func triggerVerifyFetch(path: String) async -> Bool {
        guard let webView else { return false }
        let safePath = path.isEmpty ? "/aweme/v1/web/comment/list/?device_platform=webapp&aid=6383&channel=channel_pc_web&cursor=0&count=20" : path
        let quoted: String
        if let data = try? JSONEncoder().encode(safePath), let s = String(data: data, encoding: .utf8) {
            quoted = s
        } else {
            quoted = "\"/aweme/v1/web/comment/list/\""
        }
        let js = """
        while (!(innerWidth > 0 && innerHeight > 0)) await new Promise(r => setTimeout(r, 100));
        await new Promise(r => setTimeout(r, 450));
        const r = await fetch(\(quoted), { credentials: "include" });
        const txt = await r.text();
        if (r.status !== 200 || txt.length === 0) return false;
        try {
            const j = JSON.parse(txt);
            if (j && typeof j === "object") {
                if (j.verify_data || (j.status_code !== undefined && j.status_code !== 0)) return false;
            }
        } catch (_) {}
        return true;
        """
        do {
            let res = try await webView.callAsyncJavaScript(js, arguments: [:], in: nil, contentWorld: .page)
            if let b = res as? Bool { return b }
            if let n = res as? NSNumber { return n.boolValue }
            return false
        } catch {
            return false
        }
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        let ns = error as NSError
        if ns.code == NSURLErrorCancelled { return }
        DispatchQueue.main.async {
            self.isLoadingPage = false
            self.pageError = "页面加载失败：\(error.localizedDescription)"
        }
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
        cfg.defaultWebpagePreferences.preferredContentMode = desktopUA ? .desktop : .mobile
        let webView = WKWebView(frame: .zero, configuration: cfg)
        webView.backgroundColor = .black
        webView.isOpaque = false
        webView.navigationDelegate = controller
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
    var openMainSiteForVerify: Bool = false
    var verifyPath: String = ""
    var onAuthChanged: (() -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var selectedMode: String
    @State private var method: LoginMethod
    @State private var useDesktopUA: Bool
    @State private var authStates: [String: AuthState] = [:]
    @State private var statusText: String?
    @State private var statusIsError = false
    @State private var isSyncing = false
    @State private var verifyTriggered = false
    @State private var verifyTask: Task<Void, Never>?

    @StateObject private var webController = LoginWebController()

    // QR / Device-code state
    @State private var qrSession: QRStart?
    @State private var qrImage: UIImage?
    @State private var qrRawLink: String?
    @State private var qrStatusText = "正在准备登录二维码…"
    @State private var qrLoading = false
    @State private var qrTask: Task<Void, Never>?

    // Manual Cookie state
    @State private var manualCookie = ""

    init(
        client: CoreClient,
        initialMode: String = "douyin",
        openMainSiteForVerify: Bool = false,
        verifyPath: String = "",
        onAuthChanged: (() -> Void)? = nil
    ) {
        self.client = client
        self.initialMode = initialMode
        self.openMainSiteForVerify = openMainSiteForVerify
        self.verifyPath = verifyPath
        self.onAuthChanged = onAuthChanged
        let profile = loginProfiles.first { $0.id == initialMode } ?? loginProfiles[0]
        _selectedMode = State(initialValue: profile.id)
        _method = State(initialValue: openMainSiteForVerify ? .phoneWeb : profile.defaultMethod)
        _useDesktopUA = State(initialValue: openMainSiteForVerify ? true : profile.defaultDesktop)
    }

    private var isVerifyMode: Bool {
        openMainSiteForVerify && selectedMode == "douyin"
    }

    private var activeWebURL: String {
        if openMainSiteForVerify && selectedMode == "douyin" {
            return "https://www.douyin.com/"
        }
        return useDesktopUA ? currentProfile.desktopURL : currentProfile.mobileURL
    }

    private var currentProfile: PlatformLoginProfile {
        loginProfiles.first { $0.id == selectedMode } ?? loginProfiles[0]
    }

    private var currentAuth: AuthState? {
        authStates[selectedMode]
    }

    private var availableMethods: [LoginMethod] {
        var out: [LoginMethod] = []
        if currentProfile.supportsWebLogin { out.append(.phoneWeb) }
        out.append(.qr)
        if currentProfile.supportsCookieImport { out.append(.cookie) }
        return out
    }

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()
                VStack(spacing: 12) {
                    if !isVerifyMode {
                        platformPicker
                        if availableMethods.count > 1 {
                            methodPicker
                        }

                        if let st = currentAuth, st.signedIn {
                            signedInBanner(st)
                        }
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
            .navigationTitle(isVerifyMode ? "抖音官方安全验证" : "账号登录")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }
                        .foregroundStyle(.white)
                }
            }
        }
        .preferredColorScheme(.dark)
        .onAppear {
            webController.onPageFinished = { finishedURL in
                guard isVerifyMode, !verifyTriggered else { return }
                let host = finishedURL?.host?.lowercased() ?? ""
                if host.contains("douyin.com") {
                    verifyTriggered = true
                    runDesktopVerifyFlow()
                }
            }
        }
        .onDisappear {
            verifyTask?.cancel()
            qrTask?.cancel()
        }
        .task {
            await refreshAuthStates()
            if method == .qr {
                startQRLogin()
            }
        }
        .onChange(of: selectedMode) { _, _ in
            qrTask?.cancel()
            qrSession = nil
            qrImage = nil
            qrRawLink = nil
            statusText = nil
            webController.pageError = nil
            useDesktopUA = currentProfile.defaultDesktop
            method = currentProfile.defaultMethod
            if method == .qr {
                startQRLogin()
            }
        }
        .onChange(of: method) { _, newMethod in
            if newMethod == .qr && qrImage == nil && !qrLoading {
                startQRLogin()
            } else if newMethod != .qr {
                qrTask?.cancel()
            }
        }
        .onDisappear {
            qrTask?.cancel()
        }
    }

    private var platformPicker: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(loginProfiles, id: \.id) { p in
                    let active = p.id == selectedMode
                    let signed = authStates[p.id]?.signedIn == true
                    Button {
                        selectedMode = p.id
                    } label: {
                        HStack(spacing: 5) {
                            if signed {
                                Circle().fill(Color.green).frame(width: 6, height: 6)
                            }
                            Text(p.name)
                                .font(.caption.weight(active ? .bold : .medium))
                        }
                        .foregroundStyle(.white)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 8)
                        .liquidGlassCapsule(interactive: true, tint: active ? .douyinAccent : nil)
                    }
                }
            }
            .padding(.horizontal, 14)
        }
    }

    private var methodPicker: some View {
        Picker("登录方式", selection: $method) {
            ForEach(availableMethods, id: \.self) { m in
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
                Text(openMainSiteForVerify && selectedMode == "douyin"
                     ? "请在下方抖音官方主站手动完成一次验证或浏览，完成后点「立即同步」即可恢复回复与搜索。"
                     : currentProfile.hint)
                    .font(.caption2)
                    .foregroundStyle(.white.opacity(0.78))
                    .lineLimit(2)
                Spacer()
                Button(useDesktopUA ? "切手机版" : "切桌面版") {
                    useDesktopUA.toggle()
                }
                .font(.caption2.weight(.semibold))
                .foregroundStyle(.white)
                .padding(.horizontal, 10)
                .padding(.vertical, 5)
                .liquidGlassCapsule()
            }
            .padding(.horizontal, 14)

            ZStack {
                // Fresh WKWebView identity per platform so TikTok never shows a stale Douyin page
                LoginWebView(
                    urlString: activeWebURL,
                    desktopUA: useDesktopUA,
                    controller: webController
                )
                .id("\(selectedMode)-\(useDesktopUA)-\(openMainSiteForVerify)")

                if webController.isLoadingPage {
                    ProgressView("正在打开 \(currentProfile.name) 登录页…")
                        .tint(.white)
                        .foregroundStyle(.white)
                        .padding(16)
                        .liquidGlassCard(cornerRadius: 16)
                }

                if let err = webController.pageError {
                    VStack(spacing: 10) {
                        Image(systemName: "wifi.exclamationmark")
                            .font(.title2)
                            .foregroundStyle(.orange)
                        Text(err)
                            .font(.caption)
                            .foregroundStyle(.white)
                            .multilineTextAlignment(.center)
                        Button("重试加载") {
                            webController.reload(urlString: activeWebURL, desktopUA: useDesktopUA)
                        }
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 16)
                        .padding(.vertical, 8)
                        .liquidGlassCapsule(tint: .douyinAccent)
                    }
                    .padding(20)
                    .liquidGlassCard(cornerRadius: 18)
                    .padding(24)
                }
            }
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
                    if isVerifyMode {
                        runDesktopVerifyFlow()
                    } else {
                        webController.reload(urlString: activeWebURL, desktopUA: useDesktopUA)
                    }
                } label: {
                    Label(isVerifyMode ? "唤起验证" : "刷新", systemImage: isVerifyMode ? "shield.lefthalf.filled" : "arrow.clockwise")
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
                        Text(isVerifyMode ? "验证已完成，立即同步" : "我已登录，立即同步")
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

    private func runDesktopVerifyFlow() {
        verifyTask?.cancel()
        statusIsError = false
        statusText = "正在向抖音官方页面唤起安全验证弹窗，请按画面提示完成验证（通过后自动返回）…"
        verifyTask = Task {
            let passed = await webController.triggerVerifyFetch(path: verifyPath)
            guard !Task.isCancelled else { return }
            if passed {
                statusIsError = false
                statusText = "已通过官方校验，正在自动同步并返回…"
                await syncWebCookies(silentIfMissing: false)
            } else {
                statusIsError = true
                statusText = "若页面未自动弹出验证框，请点左下角「唤起验证」或手动在页面操作后点「立即同步」。"
            }
        }
    }

    private var qrSection: some View {
        ScrollView {
            VStack(spacing: 16) {
                if let code = qrSession?.userCode, !code.isEmpty {
                    VStack(spacing: 6) {
                        Text("Google 授权验证码")
                            .font(.caption)
                            .foregroundStyle(.white.opacity(0.65))
                        Text(code)
                            .font(.system(size: 30, weight: .bold, design: .monospaced))
                            .foregroundStyle(.white)
                            .tracking(3)
                        if let verifyStr = qrSession?.verificationUrl, let verifyURL = URL(string: verifyStr) {
                            Button {
                                UIPasteboard.general.string = code
                                statusIsError = false
                                statusText = "已复制授权码 \(code)，正在打开 Google 授权页…"
                                openURL(verifyURL)
                            } label: {
                                Label("复制授权码并打开 Google 授权页", systemImage: "safari.fill")
                                    .font(.subheadline.weight(.semibold))
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 18)
                                    .padding(.vertical, 10)
                                    .liquidGlassCapsule(tint: .douyinAccent)
                            }
                            .padding(.top, 4)
                        }
                    }
                }

                if let img = qrImage {
                    Image(uiImage: img)
                        .interpolation(.none)
                        .resizable()
                        .scaledToFit()
                        .frame(width: 210, height: 210)
                        .padding(14)
                        .background(Color.white, in: RoundedRectangle(cornerRadius: 18, style: .continuous))

                    if let hint = qrSession?.hint, !hint.isEmpty {
                        Text(hint)
                            .font(.footnote)
                            .foregroundStyle(.white.opacity(0.85))
                            .multilineTextAlignment(.center)
                    }

                    Text(qrStatusText)
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(Color.douyinAccent)

                    if let link = qrRawLink, link.hasPrefix("http") {
                        Button {
                            UIPasteboard.general.string = link
                            statusIsError = false
                            statusText = "已复制授权链接"
                        } label: {
                            Label("复制授权链接", systemImage: "doc.on.doc")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 8)
                                .liquidGlassCapsule()
                        }
                    }
                } else {
                    if qrLoading {
                        ProgressView()
                            .tint(.white)
                            .scaleEffect(1.2)
                            .padding(.top, 30)
                    } else {
                        Image(systemName: "qrcode")
                            .font(.system(size: 64))
                            .foregroundStyle(.white.opacity(0.35))
                            .padding(.top, 24)
                    }
                    Text(qrStatusText)
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.78))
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
                        Text(qrImage == nil ? "获取登录二维码" : "刷新二维码")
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
        guard !profile.requiredCookieKeys.isEmpty else { return }
        let cookies = await webController.collectCookies(domains: profile.cookieDomains)
        let hasRequired = cookies.contains { c in
            profile.requiredCookieKeys.contains { key in
                c.name.caseInsensitiveCompare(key) == .orderedSame && !c.value.isEmpty
            }
        }
        guard hasRequired else {
            if !silentIfMissing {
                statusIsError = true
                statusText = "尚未检测到登录态，请先在上方网页完成登录后再点同步"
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
            statusText = isVerifyMode ? "官方验证已通过，正在返回评论…" : "\(profile.name) 登录成功：\(state.account ?? "已同步")"
            UIImpactFeedbackGenerator(style: .medium).impactOccurred()
            if isVerifyMode {
                NotificationCenter.default.post(name: Notification.Name("MyDouyinDidCompleteVerify"), object: nil)
                dismiss()
            }
        } catch {
            if !silentIfMissing {
                statusIsError = true
                if error.localizedDescription.contains("已失效") {
                    statusText = "网页登录态已过期，请直接点上方「登录」或去「我的 → 账号管理」重新登录"
                } else {
                    statusText = "同步失败：\(error.localizedDescription)"
                }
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
        qrImage = nil
        qrRawLink = nil
        qrStatusText = "正在向官方请求登录二维码…"
        statusText = nil

        qrTask = Task {
            do {
                let start = try await client.qrStart(mode: selectedMode)
                qrSession = start
                if let url = start.qrUrl, !url.isEmpty {
                    qrRawLink = url
                    qrImage = await resolveQRImage(from: url)
                    qrStatusText = start.userCode?.isEmpty == false
                        ? "等待 Google 授权确认…"
                        : "请使用对应 App 扫描二维码"
                    qrLoading = false
                } else {
                    qrStatusText = "正在加载二维码图像…"
                }

                while !Task.isCancelled {
                    if qrImage != nil {
                        try? await Task.sleep(nanoseconds: 2_500_000_000)
                    } else {
                        try? await Task.sleep(nanoseconds: 900_000_000)
                    }
                    guard !Task.isCancelled else { return }
                    let poll = try await client.qrPoll(mode: selectedMode, sessionId: start.sessionId)
                    if let pollURL = poll.qrUrl, !pollURL.isEmpty, pollURL != qrRawLink {
                        qrRawLink = pollURL
                        if let img = await resolveQRImage(from: pollURL) {
                            qrImage = img
                            qrLoading = false
                        }
                    }
                    switch poll.status {
                    case "waiting":
                        if let msg = poll.message, !msg.isEmpty {
                            qrStatusText = msg
                        } else if qrImage != nil {
                            qrStatusText = start.userCode?.isEmpty == false ? "等待 Google 授权确认…" : "请使用对应 App 扫描二维码"
                        }
                    case "scanned":
                        qrStatusText = "已扫码，请在手机上点击确认登录"
                    case "confirmed":
                        qrLoading = false
                        qrStatusText = "登录成功：\(poll.account ?? "")"
                        statusIsError = false
                        statusText = "\(currentProfile.name) 登录成功"
                        await refreshAuthStates()
                        onAuthChanged?()
                        return
                    case "expired":
                        qrLoading = false
                        qrStatusText = "二维码已过期，请点击刷新"
                        return
                    default:
                        qrLoading = false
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

    private func resolveQRImage(from value: String) async -> UIImage? {
        if value.hasPrefix("data:image/"), let comma = value.firstIndex(of: ",") {
            let b64 = String(value[value.index(after: comma)...])
            if let data = Data(base64Encoded: b64, options: .ignoreUnknownCharacters),
               let img = UIImage(data: data) {
                return img
            }
        }
        if value.hasPrefix("http"), let url = URL(string: value) {
            let lower = value.lowercased()
            if lower.contains(".png") || lower.contains(".jpg") || lower.contains(".jpeg") || lower.contains(".webp") || lower.contains("qrcode") {
                if let (data, resp) = try? await URLSession.shared.data(from: url),
                   let mime = resp.mimeType?.lowercased(), mime.hasPrefix("image/"),
                   let img = UIImage(data: data) {
                    return img
                }
            }
        }
        return makeQRImage(from: value)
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
