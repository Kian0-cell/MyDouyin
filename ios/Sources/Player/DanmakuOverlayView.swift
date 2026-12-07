import SwiftUI
import UIKit

private struct ScheduledDanmaku: Identifiable {
    let id: Int
    let text: String
    let lane: Int
    let startTime: Double
    let speed: Double
    let measuredWidth: CGFloat
    let colorIndex: Int
}

/// Collision-free 60fps scrolling danmaku layer with exact UIFont width measurement
/// and desktop-parity text deduplication (exact + normalized + repeated-char spam).
struct DanmakuOverlayView: View {
    let lines: [String]
    let isPaused: Bool
    let opacity: Double
    let areaFraction: Double
    var fontSize: Double = 14.0
    var speedMultiplier: Double = 1.0
    var blockedKeywords: String = ""
    var dedupEnabled: Bool = true

    @State private var startDate = Date()

    private let palette: [Color] = [
        .white,
        Color(red: 1.0, green: 0.90, blue: 0.45),
        Color(red: 0.99, green: 0.52, blue: 0.72),
        Color(red: 0.56, green: 0.88, blue: 1.0),
        Color(red: 0.62, green: 0.96, blue: 0.72)
    ]

    var body: some View {
        GeometryReader { geo in
            let viewW = max(geo.size.width, 320)
            let maxH = max(88, geo.size.height * min(max(areaFraction, 0.2), 0.92))
            let laneHeight = CGFloat(fontSize) + 15.0
            let laneCount = max(2, min(12, Int(maxH / laneHeight)))
            let schedule = buildSchedule(from: lines, laneCount: laneCount, viewWidth: viewW)

            if !schedule.items.isEmpty {
                TimelineView(.animation(minimumInterval: 1.0 / 60.0, paused: isPaused)) { timeline in
                    let elapsed = timeline.date.timeIntervalSince(startDate)

                    ZStack(alignment: .topLeading) {
                        ForEach(schedule.items) { item in
                            let travel = Double(viewW + item.measuredWidth + 24)
                            let duration = travel / item.speed
                            // Play each danmaku ONCE — never loop old lines when a video has few comments
                            let localT = elapsed - item.startTime
                            let active = localT >= 0 && localT <= duration

                            if active {
                                let x = viewW - CGFloat(localT * item.speed)
                                let y = CGFloat(item.lane) * laneHeight + 4
                                Text(item.text)
                                    .font(.system(size: CGFloat(fontSize), weight: .semibold))
                                    .foregroundStyle(palette[item.colorIndex % palette.count].opacity(opacity))
                                    .shadow(color: .black.opacity(0.85), radius: 1.5, x: 0, y: 1)
                                    .lineLimit(1)
                                    .fixedSize()
                                    .offset(x: x, y: y)
                            }
                        }
                    }
                    .frame(width: viewW, height: maxH, alignment: .topLeading)
                    .clipped()
                }
            }
        }
        .allowsHitTesting(false)
        .onChange(of: lines) { _, _ in
            startDate = Date()
        }
    }

    private func buildSchedule(from rawLines: [String], laneCount: Int, viewWidth: CGFloat) -> (items: [ScheduledDanmaku], cycleDuration: Double) {
        var filtered: [String] = []
        var seenNorm = Set<String>()
        var seenPrefix = Set<String>()

        let blocks = blockedKeywords
            .split(whereSeparator: { $0 == "," || $0 == "，" || $0 == "\n" })
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
            .filter { !$0.isEmpty }

        for raw in rawLines {
            let trimmed = raw
                .replacingOccurrences(of: "\n", with: " ")
                .trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty else { continue }
            if !blocks.isEmpty {
                let low = trimmed.lowercased()
                if blocks.contains(where: { low.contains($0) }) { continue }
            }

            // Cleanly truncate ultra-long comments so they stay readable on mobile
            let displayText: String
            if trimmed.count > 36 {
                displayText = String(trimmed.prefix(36)) + "…"
            } else {
                displayText = trimmed
            }

            if dedupEnabled {
                let norm = normalizeForDedup(trimmed)
                if norm.isEmpty || seenNorm.contains(norm) { continue }
                // Also deduplicate near-identical spam sharing the same 10-char normalized core
                if norm.count >= 10 {
                    let core = String(norm.prefix(10))
                    if seenPrefix.contains(core) { continue }
                    seenPrefix.insert(core)
                }
                seenNorm.insert(norm)
            }

            filtered.append(displayText)
            if filtered.count >= 28 { break }
        }

        // Exact UIFont pixel width measurement prevents long CJK / emoji strings
        // from ever overlapping the next danmaku in the same lane.
        let uiFont = UIFont.systemFont(ofSize: CGFloat(fontSize), weight: .semibold)
        let attrs: [NSAttributedString.Key: Any] = [.font: uiFont]

        var laneNextFree = Array(repeating: 0.0, count: laneCount)
        for i in 0..<laneCount {
            laneNextFree[i] = Double(i) * 0.95
        }

        var items: [ScheduledDanmaku] = []
        var maxFinish = 0.0

        for (idx, text) in filtered.enumerated() {
            var bestLane = 0
            for l in 1..<laneCount {
                if laneNextFree[l] < laneNextFree[bestLane] {
                    bestLane = l
                }
            }
            // Uniform speed per lane guarantees zero overtaking within a lane.
            let speed: Double = (70.0 + Double((bestLane % 3) * 6)) * max(0.55, min(speedMultiplier, 1.8))
            let measuredW = ceil((text as NSString).size(withAttributes: attrs).width) + 12.0
            let start = laneNextFree[bestLane]
            // Generous 76pt horizontal breathing gap between consecutive items in the same lane.
            let tailClearTime = Double(measuredW + 76.0) / speed
            laneNextFree[bestLane] = start + max(tailClearTime, 2.0)

            let finish = start + Double(viewWidth + measuredW + 24.0) / speed
            if finish > maxFinish { maxFinish = finish }

            items.append(ScheduledDanmaku(
                id: idx,
                text: text,
                lane: bestLane,
                startTime: start,
                speed: speed,
                measuredWidth: measuredW,
                colorIndex: idx
            ))
        }
        return (items, maxFinish + 2.0)
    }

    private func normalizeForDedup(_ text: String) -> String {
        // Strip bracketed emoji tokens like [捂脸], [呲牙], etc. before normalizing
        var cleaned = text.lowercased()
        while let l = cleaned.firstIndex(of: "["), let r = cleaned[l...].firstIndex(of: "]") {
            cleaned.removeSubrange(l...r)
        }
        var out = ""
        out.reserveCapacity(cleaned.count)
        var prevChar: Character?
        var runLen = 0
        for ch in cleaned {
            guard let scalar = ch.unicodeScalars.first else { continue }
            if CharacterSet.whitespacesAndNewlines.contains(scalar)
                || CharacterSet.punctuationCharacters.contains(scalar)
                || CharacterSet.symbols.contains(scalar) {
                continue
            }
            // Collapse repeated consecutive characters ("哈哈哈哈哈" == "哈哈")
            if ch == prevChar {
                runLen += 1
                if runLen > 2 { continue }
            } else {
                prevChar = ch
                runLen = 1
            }
            out.append(ch)
        }
        return out
    }
}
