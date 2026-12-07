import Foundation
import SwiftUI

struct SubtitleCue: Identifiable, Equatable {
    let id = UUID()
    let start: Double
    let end: Double
    let text: String
}

enum SubtitleParser {
    /// Parses WebVTT and SRT subtitle text into sorted, time-synced cues.
    static func parse(_ raw: String) -> [SubtitleCue] {
        let normalized = raw
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        let blocks = normalized.components(separatedBy: "\n\n")
        var cues: [SubtitleCue] = []
        cues.reserveCapacity(blocks.count)

        for block in blocks {
            let lines = block
                .split(separator: "\n", omittingEmptySubsequences: false)
                .map { String($0).trimmingCharacters(in: .whitespaces) }
                .filter { !$0.isEmpty }
            guard let arrowIdx = lines.firstIndex(where: { $0.contains("-->") }) else { continue }
            let timing = lines[arrowIdx]
            let parts = timing.components(separatedBy: "-->")
            guard parts.count >= 2,
                  let start = parseTimestamp(parts[0]),
                  let end = parseTimestamp(parts[1].components(separatedBy: " ").first ?? parts[1]) else {
                continue
            }
            let bodyLines = lines[(arrowIdx + 1)...]
            let joined = bodyLines.joined(separator: "\n")
            let cleaned = stripTags(joined).trimmingCharacters(in: .whitespacesAndNewlines)
            if !cleaned.isEmpty {
                cues.append(SubtitleCue(start: start, end: max(end, start + 0.4), text: cleaned))
            }
        }
        return cues.sorted { $0.start < $1.start }
    }

    static func activeText(in cues: [SubtitleCue], at sec: Double) -> String? {
        guard !cues.isEmpty else { return nil }
        // Binary search for fast lookup during 5Hz playback updates
        var lo = 0
        var hi = cues.count - 1
        while lo <= hi {
            let mid = (lo + hi) / 2
            let cue = cues[mid]
            if sec < cue.start {
                hi = mid - 1
            } else if sec > cue.end {
                lo = mid + 1
            } else {
                return cue.text
            }
        }
        return nil
    }

    private static func parseTimestamp(_ raw: String) -> Double? {
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: ",", with: ".")
        let comps = s.split(separator: ":")
        if comps.count == 3,
           let h = Double(comps[0]),
           let m = Double(comps[1]),
           let sec = Double(comps[2]) {
            return h * 3600 + m * 60 + sec
        }
        if comps.count == 2,
           let m = Double(comps[0]),
           let sec = Double(comps[1]) {
            return m * 60 + sec
        }
        return nil
    }

    private static func stripTags(_ s: String) -> String {
        var out = ""
        out.reserveCapacity(s.count)
        var inTag = false
        for ch in s {
            if ch == "<" || ch == "{" {
                inTag = true
                continue
            }
            if ch == ">" || ch == "}" {
                inTag = false
                continue
            }
            if !inTag {
                out.append(ch)
            }
        }
        return out
    }
}

struct SubtitleOverlayView: View {
    let text: String?
    let fontSize: CGFloat

    var body: some View {
        if let text, !text.isEmpty {
            Text(text)
                .font(.system(size: fontSize, weight: .semibold))
                .foregroundStyle(.white)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .background(Color.black.opacity(0.62), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .shadow(color: .black.opacity(0.85), radius: 3, x: 0, y: 1)
                .padding(.horizontal, 20)
                .allowsHitTesting(false)
                .transition(.opacity)
        }
    }
}
