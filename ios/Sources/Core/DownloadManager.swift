import Foundation
import SwiftUI

struct OfflineVideoItem: Codable, Identifiable, Equatable {
    let id: String
    let source: String
    let title: String
    let author: String
    let fileName: String
    let fileSizeBytes: Int64
    let createdAt: Date
    let isLocalImport: Bool

    var fileURL: URL {
        DownloadManager.directoryURL.appendingPathComponent(fileName)
    }

    var formattedSize: String {
        ByteCountFormatter.string(fromByteCount: fileSizeBytes, countStyle: .file)
    }
}

struct ActiveDownloadTask: Identifiable, Equatable {
    let id: String
    let title: String
    let source: String
    var progress: Double
    var statusText: String
}

/// Persistent offline download & local video manager (1:1 parity with Desktop downloads + local TikTok-style feed).
@MainActor
final class DownloadManager: ObservableObject {
    static let shared = DownloadManager()

    @Published var items: [OfflineVideoItem] = []
    @Published var activeDownloads: [ActiveDownloadTask] = []

    nonisolated static var directoryURL: URL {
        let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first!
        return docs.appendingPathComponent("OfflineVideos", isDirectory: true)
    }

    private var indexURL: URL {
        Self.directoryURL.appendingPathComponent("index.json")
    }

    private var runningTasks: [String: Task<Void, Never>] = [:]

    private init() {
        try? FileManager.default.createDirectory(at: Self.directoryURL, withIntermediateDirectories: true)
        loadIndex()
    }

    func loadIndex() {
        guard let data = try? Data(contentsOf: indexURL),
              let decoded = try? JSONDecoder().decode([OfflineVideoItem].self, from: data) else {
            return
        }
        items = decoded.filter { FileManager.default.fileExists(atPath: $0.fileURL.path) }
    }

    private func saveIndex() {
        if let data = try? JSONEncoder().encode(items) {
            try? data.write(to: indexURL, options: .atomic)
        }
    }

    func enqueueDownload(id: String, source: String, title: String, author: String, streamURL: URL, headers: [String: String]?) {
        let key = "\(source)-\(id)"
        if activeDownloads.contains(where: { $0.id == key }) { return }
        activeDownloads.insert(ActiveDownloadTask(id: key, title: title, source: source, progress: 0.02, statusText: "正在连接…"), at: 0)

        let task = Task { [weak self] in
            guard let self else { return }
            do {
                var req = URLRequest(url: streamURL)
                if let headers {
                    for (k, v) in headers { req.setValue(v, forHTTPHeaderField: k) }
                }
                req.timeoutInterval = 300
                let (bytes, resp) = try await URLSession.shared.bytes(for: req)
                let expected = resp.expectedContentLength
                let safeName = "\(key)-\(Int(Date().timeIntervalSince1970)).mp4"
                    .replacingOccurrences(of: "/", with: "_")
                    .replacingOccurrences(of: ":", with: "_")
                let dest = Self.directoryURL.appendingPathComponent(safeName)
                FileManager.default.createFile(atPath: dest.path, contents: nil)
                let handle = try FileHandle(forWritingTo: dest)
                defer { try? handle.close() }

                var total: Int64 = 0
                var buffer = Data()
                buffer.reserveCapacity(128 * 1024)
                var lastUpdate = Date.distantPast

                for try await byte in bytes {
                    try Task.checkCancellation()
                    buffer.append(byte)
                    if buffer.count >= 64 * 1024 {
                        try handle.write(contentsOf: buffer)
                        total += Int64(buffer.count)
                        buffer.removeAll(keepingCapacity: true)
                        let now = Date()
                        if now.timeIntervalSince(lastUpdate) >= 0.25 {
                            lastUpdate = now
                            let prog = expected > 0 ? min(0.99, Double(total) / Double(expected)) : 0.5
                            let sizeStr = ByteCountFormatter.string(fromByteCount: total, countStyle: .file)
                            self.updateTask(id: key, progress: prog, status: expected > 0 ? "\(Int(prog * 100))% · \(sizeStr)" : "已下载 \(sizeStr)")
                        }
                    }
                }
                if !buffer.isEmpty {
                    try handle.write(contentsOf: buffer)
                    total += Int64(buffer.count)
                }

                let item = OfflineVideoItem(
                    id: key,
                    source: source,
                    title: title.isEmpty ? "离线视频" : title,
                    author: author,
                    fileName: safeName,
                    fileSizeBytes: total,
                    createdAt: Date(),
                    isLocalImport: false
                )
                self.items.removeAll { $0.id == key }
                self.items.insert(item, at: 0)
                self.saveIndex()
                self.activeDownloads.removeAll { $0.id == key }
                self.runningTasks[key] = nil
            } catch {
                self.activeDownloads.removeAll { $0.id == key }
                self.runningTasks[key] = nil
            }
        }
        runningTasks[key] = task
    }

    func cancelDownload(id: String) {
        runningTasks[id]?.cancel()
        runningTasks[id] = nil
        activeDownloads.removeAll { $0.id == id }
    }

    func importLocalVideo(from sourceURL: URL, title: String? = nil) throws -> OfflineVideoItem {
        let accessed = sourceURL.startAccessingSecurityScopedResource()
        defer { if accessed { sourceURL.stopAccessingSecurityScopedResource() } }
        let ext = sourceURL.pathExtension.isEmpty ? "mp4" : sourceURL.pathExtension
        let id = "local-\(UUID().uuidString.prefix(8))"
        let fileName = "\(id).\(ext)"
        let dest = Self.directoryURL.appendingPathComponent(fileName)
        if FileManager.default.fileExists(atPath: dest.path) {
            try FileManager.default.removeItem(at: dest)
        }
        try FileManager.default.copyItem(at: sourceURL, to: dest)
        let attrs = try? FileManager.default.attributesOfItem(atPath: dest.path)
        let size = (attrs?[.size] as? Int64) ?? 0
        let displayTitle = title ?? sourceURL.deletingPathExtension().lastPathComponent
        let item = OfflineVideoItem(
            id: id,
            source: "local",
            title: displayTitle.isEmpty ? "本地视频" : displayTitle,
            author: "本地导入",
            fileName: fileName,
            fileSizeBytes: size,
            createdAt: Date(),
            isLocalImport: true
        )
        items.insert(item, at: 0)
        saveIndex()
        return item
    }

    func deleteItem(_ item: OfflineVideoItem) {
        try? FileManager.default.removeItem(at: item.fileURL)
        items.removeAll { $0.id == item.id }
        saveIndex()
    }

    private func updateTask(id: String, progress: Double, status: String) {
        if let idx = activeDownloads.firstIndex(where: { $0.id == id }) {
            activeDownloads[idx].progress = progress
            activeDownloads[idx].statusText = status
        }
    }
}
