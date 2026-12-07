import Foundation
import UIKit
import WebKit

/// Connects to Go core's WS `/api/v1/native/bridge` and services `webview.eval`
/// requests using a hidden desktop-mode `WKWebView` with automatic reconnect
/// after iOS background suspension.
@MainActor
final class NativeWebBridge: NSObject, WKNavigationDelegate {
    private var webView: WKWebView?
    private var wsTask: URLSessionWebSocketTask?
    private var currentInfo: CoreInfo?
    private var isRunning = false
    private var pendingNav: CheckedContinuation<Void, Never>?
    private var foregroundObserver: NSObjectProtocol?
    private var verifyObserver: NSObjectProtocol?

    override init() {
        super.init()
        foregroundObserver = NotificationCenter.default.addObserver(
            forName: UIApplication.willEnterForegroundNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor in
                self?.reconnectIfNeeded()
            }
        }
        verifyObserver = NotificationCenter.default.addObserver(
            forName: Notification.Name("MyDouyinDidCompleteVerify"),
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor in
                self?.clearStaleCaptchaOverlay()
            }
        }
    }

    deinit {
        if let obs = foregroundObserver {
            NotificationCenter.default.removeObserver(obs)
        }
        if let obs = verifyObserver {
            NotificationCenter.default.removeObserver(obs)
        }
    }

    func start(info: CoreInfo) {
        if isRunning && currentInfo == info && wsTask != nil {
            return
        }
        stop()
        currentInfo = info
        isRunning = true

        let config = WKWebViewConfiguration()
        config.websiteDataStore = .default()
        config.allowsInlineMediaPlayback = true
        config.mediaTypesRequiringUserActionForPlayback = .all
        config.defaultWebpagePreferences.preferredContentMode = .desktop
        let wv = WKWebView(frame: CGRect(x: -1280, y: -800, width: 1280, height: 800), configuration: config)
        wv.customUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
        wv.alpha = 0.01
        wv.isUserInteractionEnabled = false
        wv.isAccessibilityElement = false
        wv.accessibilityElementsHidden = true
        wv.navigationDelegate = self
        self.webView = wv
        attachToWindowIfNeeded(wv)

        connectSocket(info: info)

        // Silently pre-warm Douyin's desktop signing page after initial feed & first
        // video have finished buffering so it never competes for cold-start bandwidth.
        Task { @MainActor [weak self] in
            try? await Task.sleep(nanoseconds: 9_000_000_000)
            guard let self, self.isRunning, let wv = self.webView, wv.url == nil,
                  let warmURL = URL(string: "https://www.douyin.com/?recommend=1") else { return }
            self.attachToWindowIfNeeded(wv)
            wv.load(URLRequest(url: warmURL))
        }
    }

    func stop() {
        isRunning = false
        wsTask?.cancel(with: .normalClosure, reason: nil)
        wsTask = nil
        webView?.stopLoading()
        webView?.removeFromSuperview()
        webView = nil
    }

    private func attachToWindowIfNeeded(_ wv: WKWebView) {
        if wv.superview != nil { return }
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        let window = scenes
            .first(where: { $0.activationState == .foregroundActive })?
            .windows
            .first(where: { $0.isKeyWindow })
            ?? scenes.flatMap(\.windows).first
        if let window {
            wv.frame = CGRect(x: -1280, y: -800, width: 1280, height: 800)
            window.addSubview(wv)
        }
    }

    private func reconnectIfNeeded() {
        if let wv = webView {
            attachToWindowIfNeeded(wv)
        }
        guard isRunning, let info = currentInfo, wsTask == nil else { return }
        connectSocket(info: info)
    }

    private func clearStaleCaptchaOverlay() {
        guard let wv = webView else { return }
        attachToWindowIfNeeded(wv)
        let cleanupJS = """
        document.querySelectorAll('.captcha_verify_container, .vc-captcha-verify-container, #secsdk-captcha-drag-wrapper, #vc_captcha_wrapper, .second-verify-mask, .vc-second-valid-container, .vc-second-valid-mask').forEach(el => el.remove());
        """
        wv.evaluateJavaScript(cleanupJS, completionHandler: nil)
    }

    private func connectSocket(info: CoreInfo) {
        wsTask?.cancel(with: .goingAway, reason: nil)
        wsTask = nil
        let wsURLString = info.apiBaseUrl
            .replacingOccurrences(of: "http://", with: "ws://")
            .replacingOccurrences(of: "https://", with: "wss://")
            + "/api/v1/native/bridge?token=" + (info.token.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? info.token)
        guard let wsURL = URL(string: wsURLString) else { return }

        let task = URLSession.shared.webSocketTask(with: wsURL)
        self.wsTask = task
        task.resume()
        Task { await receiveLoop(task: task, info: info) }
    }

    private func receiveLoop(task: URLSessionWebSocketTask, info: CoreInfo) async {
        while isRunning && wsTask === task {
            do {
                let message = try await task.receive()
                guard case .string(let text) = message,
                      let data = text.data(using: .utf8),
                      let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
                      let id = obj["id"] as? String,
                      let method = obj["method"] as? String else {
                    continue
                }
                let params = obj["params"] as? [String: Any] ?? [:]
                let reply = await handle(id: id, method: method, params: params)
                if let out = try? JSONSerialization.data(withJSONObject: reply),
                   let outStr = String(data: out, encoding: .utf8) {
                    try? await task.send(.string(outStr))
                }
            } catch {
                if wsTask === task {
                    wsTask = nil
                }
                if isRunning {
                    try? await Task.sleep(nanoseconds: 1_500_000_000)
                    if isRunning && wsTask == nil, let latest = currentInfo {
                        connectSocket(info: latest)
                    }
                }
                break
            }
        }
    }

    private func handle(id: String, method: String, params: [String: Any]) async -> [String: Any] {
        guard method == "webview.eval", let wv = webView else {
            return ["id": id, "error": "unsupported method: \(method)"]
        }
        attachToWindowIfNeeded(wv)
        let targetURL = params["url"] as? String ?? ""
        let js = (params["js"] as? String) ?? (params["script"] as? String) ?? ""
        let blank = params["blank"] as? Bool ?? false

        if blank {
            if let blankURL = URL(string: "about:blank"), wv.url?.absoluteString != "about:blank" {
                await loadURL(wv, url: blankURL)
            }
        } else if !targetURL.isEmpty, let url = URL(string: targetURL) {
            let curURL = wv.url
            let isRootHomeRequest = (url.path.isEmpty || url.path == "/")
            let sameOriginLoaded = isRootHomeRequest
                && curURL?.host?.lowercased() == url.host?.lowercased()
                && curURL?.scheme?.lowercased() == url.scheme?.lowercased()
            if !sameOriginLoaded && curURL?.absoluteString != targetURL {
                await loadURL(wv, url: url)
                try? await Task.sleep(nanoseconds: 350_000_000)
            }
        }

        var valueObj: Any = "null"
        if !js.isEmpty {
            do {
                let asyncBody = "return await (\(js));"
                let res = try await wv.callAsyncJavaScript(asyncBody, arguments: [:], in: nil, contentWorld: .page)
                if let s = res as? String {
                    valueObj = s
                } else if let obj = res, JSONSerialization.isValidJSONObject(obj),
                          let jd = try? JSONSerialization.data(withJSONObject: obj),
                          let str = String(data: jd, encoding: .utf8) {
                    valueObj = str
                } else if let res {
                    valueObj = "\(res)"
                }
            } catch {
                return ["id": id, "error": error.localizedDescription]
            }
        }

        let cookies = await readCookies(for: targetURL)
        return [
            "id": id,
            "result": [
                "value": valueObj,
                "cookies": cookies
            ]
        ]
    }

    private func loadURL(_ wv: WKWebView, url: URL) async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            self.pendingNav = cont
            wv.load(URLRequest(url: url))
            Task { @MainActor in
                try? await Task.sleep(nanoseconds: 5_000_000_000)
                if let pending = self.pendingNav {
                    self.pendingNav = nil
                    pending.resume()
                }
            }
        }
    }

    private func readCookies(for rawURL: String) async -> [[String: String]] {
        guard let wv = webView else { return [] }
        let host = (URL(string: rawURL)?.host ?? wv.url?.host)?.lowercased()
        guard let host, !host.isEmpty else { return [] }
        let all = await wv.configuration.websiteDataStore.httpCookieStore.allCookies()
        let matched = all.filter { cookie in
            let d = cookie.domain.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "."))
            return host == d || host.hasSuffix("." + d)
        }
        return matched.map { c in
            [
                "name": c.name,
                "value": c.value,
                "domain": c.domain,
                "path": c.path
            ]
        }
    }

    nonisolated func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationAction: WKNavigationAction,
        preferences: WKWebpagePreferences,
        decisionHandler: @escaping (WKNavigationActionPolicy, WKWebpagePreferences) -> Void
    ) {
        preferences.preferredContentMode = .desktop
        decisionHandler(.allow, preferences)
    }

    nonisolated func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        Task { @MainActor in
            if let pending = self.pendingNav {
                self.pendingNav = nil
                pending.resume()
            }
        }
    }

    nonisolated func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        Task { @MainActor in
            if let pending = self.pendingNav {
                self.pendingNav = nil
                pending.resume()
            }
        }
    }
}
