import Foundation
import WebKit

/// Connects to Go core's WS `/api/v1/native/bridge` and services `webview.eval`
/// requests using a hidden `WKWebView` so Douyin / TikTok / Bilibili web
/// signing and cookie flows work natively on iOS.
@MainActor
final class NativeWebBridge: NSObject, WKNavigationDelegate {
    private var webView: WKWebView?
    private var wsTask: URLSessionWebSocketTask?
    private var isRunning = false
    private var pendingNav: CheckedContinuation<Void, Never>?

    func start(info: CoreInfo) {
        stop()
        isRunning = true

        let config = WKWebViewConfiguration()
        config.websiteDataStore = .default()
        let wv = WKWebView(frame: CGRect(x: 0, y: 0, width: 1280, height: 800), configuration: config)
        wv.customUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15"
        wv.navigationDelegate = self
        self.webView = wv

        let wsURLString = info.apiBaseUrl
            .replacingOccurrences(of: "http://", with: "ws://")
            .replacingOccurrences(of: "https://", with: "wss://")
            + "/api/v1/native/bridge?token=" + (info.token.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? info.token)
        guard let wsURL = URL(string: wsURLString) else { return }

        let task = URLSession.shared.webSocketTask(with: wsURL)
        self.wsTask = task
        task.resume()
        Task { await receiveLoop(task: task) }
    }

    func stop() {
        isRunning = false
        wsTask?.cancel(with: .normalClosure, reason: nil)
        wsTask = nil
        webView?.stopLoading()
        webView = nil
    }

    private func receiveLoop(task: URLSessionWebSocketTask) async {
        while isRunning {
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
                break
            }
        }
    }

    private func handle(id: String, method: String, params: [String: Any]) async -> [String: Any] {
        guard method == "webview.eval", let wv = webView else {
            return ["id": id, "error": "unsupported method: \(method)"]
        }
        let targetURL = params["url"] as? String ?? ""
        let script = params["script"] as? String ?? ""
        if !targetURL.isEmpty, let url = URL(string: targetURL), wv.url?.absoluteString != targetURL {
            await loadURL(wv, url: url)
        }
        var valueStr = "null"
        if !script.isEmpty {
            do {
                let wrapped = "(function() { \(script) })()"
                let res = try await wv.evaluateJavaScript(wrapped)
                if let s = res as? String {
                    valueStr = s
                } else if let obj = res, JSONSerialization.isValidJSONObject(obj),
                          let jd = try? JSONSerialization.data(withJSONObject: obj),
                          let js = String(data: jd, encoding: .utf8) {
                    valueStr = js
                } else if let res {
                    valueStr = "\(res)"
                }
            } catch {
                return ["id": id, "error": error.localizedDescription]
            }
        }
        let cookies = await readCookies(for: targetURL)
        return [
            "id": id,
            "result": [
                "value": valueStr,
                "cookies": cookies
            ]
        ]
    }

    private func loadURL(_ wv: WKWebView, url: URL) async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            self.pendingNav = cont
            wv.load(URLRequest(url: url))
            Task { @MainActor in
                try? await Task.sleep(nanoseconds: 8_000_000_000)
                if let pending = self.pendingNav {
                    self.pendingNav = nil
                    pending.resume()
                }
            }
        }
    }

    private func readCookies(for rawURL: String) async -> String {
        guard let host = URL(string: rawURL)?.host?.lowercased(), let wv = webView else { return "" }
        let all = await wv.configuration.websiteDataStore.httpCookieStore.allCookies()
        let matched = all.filter { cookie in
            let d = cookie.domain.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "."))
            return host == d || host.hasSuffix("." + d)
        }
        return matched.map { "\($0.name)=\($0.value)" }.joined(separator: "; ")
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
