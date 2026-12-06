import SwiftUI

/// Lightweight 60fps scrolling danmaku layer rendered over the upper portion of the video.
struct DanmakuOverlayView: View {
    let lines: [String]
    let isPaused: Bool
    let opacity: Double
    let areaFraction: Double
    var fontSize: Double = 14.0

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
            let maxH = max(84, geo.size.height * min(max(areaFraction, 0.2), 0.55))
            let laneHeight: CGFloat = 26
            let laneCount = max(2, min(6, Int(maxH / laneHeight)))
            let visibleItems = Array(lines.prefix(24))

            if !visibleItems.isEmpty {
                TimelineView(.animation(minimumInterval: 1.0 / 60.0, paused: isPaused)) { timeline in
                    let elapsed = timeline.date.timeIntervalSince(startDate)

                    ZStack(alignment: .topLeading) {
                        ForEach(Array(visibleItems.enumerated()), id: \.offset) { idx, text in
                            let lane = idx % laneCount
                            let slot = idx / laneCount
                            let speed: Double = 64.0 + Double((idx * 13) % 28)
                            let estWidth = CGFloat(min(max(text.count, 4), 26)) * 15.0 + 36.0
                            let travel = Double(geo.size.width + estWidth)
                            let cycle = max(travel / speed + 3.2, 8.5)
                            let stagger = Double(slot) * 3.8 + Double(lane) * 1.15
                            let localT = (elapsed - stagger).truncatingRemainder(dividingBy: cycle)
                            let active = elapsed >= stagger && localT >= 0 && localT <= (travel / speed)

                            if active {
                                let x = geo.size.width - CGFloat(localT * speed)
                                let y = CGFloat(lane) * laneHeight + 4
                                Text(text)
                                    .font(.system(size: CGFloat(fontSize), weight: .semibold))
                                    .foregroundStyle(palette[idx % palette.count].opacity(opacity))
                                    .shadow(color: .black.opacity(0.82), radius: 1.5, x: 0, y: 1)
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
}
