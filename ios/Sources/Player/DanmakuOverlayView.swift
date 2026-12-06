import SwiftUI

private struct ScheduledDanmaku: Identifiable {
    let id: Int
    let text: String
    let lane: Int
    let startTime: Double
    let speed: Double
    let estWidth: CGFloat
    let colorIndex: Int
}

/// Collision-free 60fps scrolling danmaku layer with desktop-parity deduplication.
struct DanmakuOverlayView: View {
    let lines: [String]
    let isPaused: Bool
    let opacity: Double
    let areaFraction: Double
    var fontSize: Double = 14.0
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
            let maxH = max(88, geo.size.height * min(max(areaFraction, 0.2), 0.55))
            let laneHeight = CGFloat(fontSize) + 14.0
            let laneCount = max(2, min(6, Int(maxH / laneHeight)))
            let schedule = buildSchedule(from: lines, laneCount: laneCount, viewWidth: geo.size.width)
            let totalCycle = max(schedule.cycleDuration, 10.0)

            if !schedule.items.isEmpty {
                TimelineView(.animation(minimumInterval: 1.0 / 60.0, paused: isPaused)) { timeline in
                    let elapsed = timeline.date.timeIntervalSince(startDate)

                    ZStack(alignment: .topLeading) {
                        ForEach(schedule.items) { item in
                            let travel = Double(geo.size.width + item.estWidth)
                            let duration = travel / item.speed
                            let rawT = elapsed - item.startTime
                            let localT = rawT >= 0 ? rawT.truncatingRemainder(dividingBy: totalCycle) : -1
                            let active = localT >= 0 && localT <= duration

                            if active {
                                let x = geo.size.width - CGFloat(localT * item.speed)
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
                    .frame(width: geo.size.width, height: maxH, alignment: .topLeading)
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
        var seen = Set<String>()
        for raw in rawLines {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty else { continue }
            if dedupEnabled {
                let norm = normalizeForDedup(trimmed)
                if norm.isEmpty || seen.contains(norm) { continue }
                seen.insert(norm)
            }
            filtered.append(trimmed)
            if filtered.count >= 28 { break }
        }

        // Strict zero-overlap lane scheduler: each lane tracks when the previous
        // danmaku's tail has cleared the right edge + safety gap.
        var laneNextFree = Array(repeating: 0.0, count: laneCount)
        for i in 0..<laneCount {
            laneNextFree[i] = Double(i) * 0.85
        }

        var items: [ScheduledDanmaku] = []
        var maxFinish = 0.0
        let charW = CGFloat(fontSize) * 1.02

        for (idx, text) in filtered.enumerated() {
            // Pick the lane that becomes free earliest
            var bestLane = 0
            for l in 1..<laneCount {
                if laneNextFree[l] < laneNextFree[bestLane] {
                    bestLane = l
                }
            }
            // Uniform speed per lane prevents faster danmaku from overtaking slower ones!
            let speed: Double = 72.0 + Double((bestLane % 3) * 6)
            let estWidth = CGFloat(min(max(text.count, 3), 34)) * charW + 24.0
            let start = laneNextFree[bestLane]
            let tailClearTime = Double(estWidth + 56.0) / speed
            laneNextFree[bestLane] = start + max(tailClearTime, 1.8)

            let finish = start + Double(viewWidth + estWidth) / speed
            if finish > maxFinish { maxFinish = finish }

            items.append(ScheduledDanmaku(
                id: idx,
                text: text,
                lane: bestLane,
                startTime: start,
                speed: speed,
                estWidth: estWidth,
                colorIndex: idx
            ))
        }
        return (items, maxFinish + 1.5)
    }

    private func normalizeForDedup(_ text: String) -> String {
        let lower = text.lowercased()
        let stripped = lower.unicodeScalars.filter { scalar in
            !CharacterSet.whitespacesAndNewlines.contains(scalar)
                && !CharacterSet.punctuationCharacters.contains(scalar)
        }
        return String(String.UnicodeScalarView(stripped))
    }
}
