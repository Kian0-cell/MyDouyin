import SwiftUI

/// MyDouyin's iconic Gravity Field (引力场): 60fps orbiting video covers
/// circling smoothly around the centered search portal.
struct GravityFieldView: View {
    let cards: [MediaCard]
    var isLoading: Bool = false
    let onSelect: (MediaCard) -> Void
    let onRefresh: () -> Void

    @State private var startDate = Date()

    var body: some View {
        GeometryReader { geo in
            let cx = geo.size.width / 2
            let cy = geo.size.height * 0.44
            let minDim = min(geo.size.width, geo.size.height)
            let innerR = minDim * 0.28
            let outerR = minDim * 0.43
            let visible = Array(cards.prefix(10))

            ZStack {
                // Subtle cosmic radial glow
                RadialGradient(
                    colors: [
                        Color.douyinAccent.opacity(0.16),
                        Color.blue.opacity(0.08),
                        Color.clear
                    ],
                    center: .center,
                    startRadius: 20,
                    endRadius: outerR * 1.35
                )
                .position(x: cx, y: cy)
                .allowsHitTesting(false)

                // Orbit guide rings
                Circle()
                    .stroke(Color.white.opacity(0.07), style: StrokeStyle(lineWidth: 1, dash: [4, 6]))
                    .frame(width: innerR * 2, height: innerR * 2)
                    .position(x: cx, y: cy)
                    .allowsHitTesting(false)

                Circle()
                    .stroke(Color.white.opacity(0.05), style: StrokeStyle(lineWidth: 1, dash: [4, 8]))
                    .frame(width: outerR * 2, height: outerR * 2)
                    .position(x: cx, y: cy)
                    .allowsHitTesting(false)

                if !visible.isEmpty {
                    TimelineView(.animation(minimumInterval: 1.0 / 60.0)) { timeline in
                        let t = timeline.date.timeIntervalSince(startDate)

                        ZStack {
                            ForEach(Array(visible.enumerated()), id: \.element.uniqueKey) { idx, card in
                                let isInner = idx % 2 == 0
                                let ringCount = max(1, isInner ? (visible.count + 1) / 2 : visible.count / 2)
                                let slot = idx / 2
                                let baseAngle = (Double(slot) / Double(ringCount)) * 2.0 * Double.pi
                                let speed = isInner ? 0.14 : -0.095
                                let angle = baseAngle + t * speed
                                let rx = (isInner ? innerR : outerR) * 1.02
                                let ry = (isInner ? innerR : outerR) * 1.18
                                let x = cx + CGFloat(cos(angle)) * rx
                                let y = cy + CGFloat(sin(angle)) * ry
                                let depthScale = 0.86 + 0.16 * (sin(angle) + 1.0) / 2.0

                                Button {
                                    onSelect(card)
                                } label: {
                                    VStack(spacing: 4) {
                                        AsyncImage(url: URL(string: card.cover ?? "")) { phase in
                                            switch phase {
                                            case .success(let image):
                                                image.resizable().scaledToFill()
                                            default:
                                                LinearGradient(
                                                    colors: [Color.douyinAccent.opacity(0.35), Color.blue.opacity(0.28)],
                                                    startPoint: .topLeading,
                                                    endPoint: .bottomTrailing
                                                )
                                                .overlay(
                                                    Image(systemName: "play.fill")
                                                        .font(.caption)
                                                        .foregroundStyle(.white.opacity(0.75))
                                                )
                                            }
                                        }
                                        .frame(width: isInner ? 66 : 74, height: isInner ? 88 : 98)
                                        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                                        .overlay(alignment: .topLeading) {
                                            Text(platformTag(card.source))
                                                .font(.system(size: 8, weight: .bold))
                                                .foregroundStyle(.white)
                                                .padding(.horizontal, 5)
                                                .padding(.vertical, 2)
                                                .background(platformColor(card.source).opacity(0.88), in: Capsule())
                                                .padding(4)
                                        }
                                        .overlay(
                                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                                .strokeBorder(Color.white.opacity(0.28), lineWidth: 0.8)
                                        )
                                        .shadow(color: .black.opacity(0.55), radius: 10, x: 0, y: 4)

                                        Text(card.title)
                                            .font(.system(size: 10, weight: .semibold))
                                            .foregroundStyle(.white.opacity(0.85))
                                            .lineLimit(1)
                                            .frame(width: 78)
                                            .shadow(color: .black.opacity(0.8), radius: 2)
                                    }
                                    .scaleEffect(depthScale)
                                }
                                .buttonStyle(.plain)
                                .position(x: x, y: y)
                            }
                        }
                    }
                }

                // Center Gravity Field emblem & refresh pill
                VStack(spacing: 8) {
                    Text("引力场")
                        .font(.system(size: 20, weight: .bold))
                        .foregroundStyle(.white)
                        .shadow(color: Color.douyinAccent.opacity(0.55), radius: 12)
                    Text(isLoading && visible.isEmpty ? "正在汇聚星轨内容…" : "点击任意环绕封面直接播放")
                        .font(.caption2)
                        .foregroundStyle(.white.opacity(0.65))
                    if isLoading && visible.isEmpty {
                        ProgressView().tint(.white).controlSize(.small).padding(.top, 2)
                    } else {
                        Button {
                            onRefresh()
                        } label: {
                            Label("换一批", systemImage: "sparkles")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 6)
                                .liquidGlassCapsule(interactive: true)
                        }
                        .padding(.top, 2)
                    }
                }
                .position(x: cx, y: cy)
            }
        }
    }

    private func platformTag(_ source: String) -> String {
        switch source {
        case "douyin": return "抖音"
        case "bili": return "B站"
        case "hongguo": return "红果"
        case "youtube": return "YT"
        case "tiktok": return "TT"
        default: return "推荐"
        }
    }

    private func platformColor(_ source: String) -> Color {
        switch source {
        case "douyin": return Color.douyinAccent
        case "bili": return Color(red: 0.98, green: 0.45, blue: 0.60)
        case "hongguo": return Color.orange
        default: return Color.blue
        }
    }
}
