import Foundation
import UIKit

@MainActor
final class CoreRuntime: ObservableObject {
    @Published private(set) var info: CoreInfo?
    @Published private(set) var startError: String?
    @Published private(set) var isReady = false

    private var observers: [NSObjectProtocol] = []

    init() {
        registerLifecycleObservers()
    }

    deinit {
        for obs in observers {
            NotificationCenter.default.removeObserver(obs)
        }
    }

    func start() async {
        if isReady { return }
        startError = nil
        let fm = FileManager.default
        let appSupport = fm.urls(for: .applicationSupportDirectory, in: .userDomainMask).first!
            .appendingPathComponent("MyDouyin", isDirectory: true)
        let caches = fm.urls(for: .cachesDirectory, in: .userDomainMask).first!
            .appendingPathComponent("MyDouyin", isDirectory: true)
        try? fm.createDirectory(at: appSupport, withIntermediateDirectories: true)
        try? fm.createDirectory(at: caches, withIntermediateDirectories: true)

        let version = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "0.2.93"
        let deviceName = UIDevice.current.name
        let cfg: [String: Any] = [
            "deviceId": UIDevice.current.identifierForVendor?.uuidString ?? "ios-device",
            "deviceName": deviceName,
            "appVersion": version,
            "enableRemoteWeb": false
        ]
        let cfgJSON = (try? JSONSerialization.data(withJSONObject: cfg))
            .flatMap { String(data: $0, encoding: .utf8) } ?? "{}"

        let resultJSON = await Task.detached(priority: .userInitiated) { () -> String in
            return appSupport.path.withCString { dPtr in
                caches.path.withCString { cPtr in
                    cfgJSON.withCString { cfgPtr in
                        guard let raw = MyDouyinStartCore(dPtr, cPtr, cfgPtr) else {
                            return #"{"error":"MyDouyinStartCore returned nil"}"#
                        }
                        defer { MyDouyinFreeString(raw) }
                        return String(cString: raw)
                    }
                }
            }
        }.value

        guard let data = resultJSON.data(using: .utf8),
              let parsed = try? JSONDecoder().decode(CoreInfo.self, from: data) else {
            startError = "内核返回格式异常：\(resultJSON)"
            return
        }
        if let err = parsed.error, !err.isEmpty {
            startError = err
            return
        }
        info = parsed
        isReady = true
    }

    func trimMemory(level: Int32 = 2) {
        Task.detached(priority: .utility) {
            MyDouyinTrimMemory(level)
        }
    }

    func stop() {
        isReady = false
        Task.detached {
            MyDouyinStopCore()
        }
    }

    private func registerLifecycleObservers() {
        let nc = NotificationCenter.default
        observers.append(
            nc.addObserver(forName: UIApplication.didReceiveMemoryWarningNotification, object: nil, queue: .main) { [weak self] _ in
                Task { @MainActor in self?.trimMemory(level: 2) }
            }
        )
        observers.append(
            nc.addObserver(forName: UIApplication.didEnterBackgroundNotification, object: nil, queue: .main) { [weak self] _ in
                Task { @MainActor in self?.trimMemory(level: 1) }
            }
        )
    }
}
