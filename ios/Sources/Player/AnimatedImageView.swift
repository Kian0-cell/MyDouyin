import ImageIO
import SwiftUI
import UIKit

/// In-memory cache of decoded multi-frame GIF / Animated WebP UIImages.
final class AnimatedImageCache {
    static let shared = AnimatedImageCache()
    private let cache: NSCache<NSString, UIImage> = {
        let c = NSCache<NSString, UIImage>()
        c.countLimit = 40
        c.totalCostLimit = 32 * 1024 * 1024
        return c
    }()

    func image(for key: String) -> UIImage? {
        cache.object(forKey: key as NSString)
    }

    func set(_ img: UIImage, for key: String, cost: Int = 0) {
        if cost > 0 {
            cache.setObject(img, forKey: key as NSString, cost: cost)
        } else {
            cache.setObject(img, forKey: key as NSString)
        }
    }
}

/// Decodes frames & frame delays of GIF / Animated WebP safely with downsampling
/// so high-res animated stickers never trigger OOM jetsam crashes on iOS.
enum AnimatedImageDecoder {
    static func decode(data: Data, maxPixelSize: Int = 320, maxFrames: Int = 36) -> UIImage? {
        guard !data.isEmpty, data.count <= 12 * 1024 * 1024 else {
            return nil
        }
        guard let source = CGImageSourceCreateWithData(data as CFData, nil) else {
            return UIImage(data: data)
        }
        let count = CGImageSourceGetCount(source)
        let thumbOpts: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceShouldCacheImmediately: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: max(64, maxPixelSize)
        ]
        if count <= 1 {
            if let cg = CGImageSourceCreateThumbnailAtIndex(source, 0, thumbOpts as CFDictionary) {
                return UIImage(cgImage: cg)
            }
            return UIImage(data: data)
        }
        let step = max(1, (count + maxFrames - 1) / maxFrames)
        var frames: [UIImage] = []
        frames.reserveCapacity(min(count, maxFrames))
        var totalDuration: Double = 0

        for idx in stride(from: 0, to: count, by: step) {
            autoreleasepool {
                if let cg = CGImageSourceCreateThumbnailAtIndex(source, idx, thumbOpts as CFDictionary)
                    ?? CGImageSourceCreateImageAtIndex(source, idx, nil) {
                    frames.append(UIImage(cgImage: cg))
                    totalDuration += frameDelay(source: source, index: idx) * Double(step)
                }
            }
        }
        guard !frames.isEmpty else { return UIImage(data: data) }
        if frames.count == 1 { return frames[0] }
        return UIImage.animatedImage(with: frames, duration: max(totalDuration, 0.25))
    }

    private static func frameDelay(source: CGImageSource, index: Int) -> Double {
        guard let props = CGImageSourceCopyPropertiesAtIndex(source, index, nil) as? [CFString: Any] else {
            return 0.1
        }
        if let gif = props[kCGImagePropertyGIFDictionary] as? [CFString: Any] {
            if let unclamped = gif[kCGImagePropertyGIFUnclampedDelayTime] as? Double, unclamped > 0.01 {
                return unclamped
            }
            if let clamped = gif[kCGImagePropertyGIFDelayTime] as? Double, clamped > 0.01 {
                return clamped
            }
        }
        if let webp = props[kCGImagePropertyWebPDictionary] as? [CFString: Any] {
            if let unclamped = webp[kCGImagePropertyWebPUnclampedDelayTime] as? Double, unclamped > 0.01 {
                return unclamped
            }
            if let clamped = webp[kCGImagePropertyWebPDelayTime] as? Double, clamped > 0.01 {
                return clamped
            }
        }
        return 0.1
    }
}

/// Native SwiftUI view that renders both static images and animated GIF / WebP stickers smoothly.
struct AnimatedImageView: View {
    let urlString: String
    var contentMode: UIView.ContentMode = .scaleAspectFill
    var maxPixelSize: Int = 280

    @State private var loadedImage: UIImage?
    @State private var failed = false

    private var cacheKey: String { "\(maxPixelSize):\(urlString)" }

    var body: some View {
        Group {
            if let loadedImage {
                AnimatedUIImageRepresentable(image: loadedImage, contentMode: contentMode)
            } else if failed {
                Image(systemName: "photo")
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.45))
            } else {
                ProgressView()
                    .controlSize(.mini)
                    .tint(.white.opacity(0.6))
            }
        }
        .task(id: cacheKey) {
            failed = false
            if let cached = AnimatedImageCache.shared.image(for: cacheKey) {
                loadedImage = cached
                return
            }
            guard let url = URL(string: urlString) else {
                failed = true
                return
            }
            do {
                let (data, _) = try await URLSession.shared.data(from: url)
                guard !Task.isCancelled else { return }
                let px = maxPixelSize
                let decoded = await Task.detached(priority: .utility) {
                    AnimatedImageDecoder.decode(data: data, maxPixelSize: px)
                }.value
                guard !Task.isCancelled else { return }
                if let decoded {
                    let frameCount = max(1, decoded.images?.count ?? 1)
                    let estCost = Int(decoded.size.width * decoded.size.height * 4) * frameCount
                    AnimatedImageCache.shared.set(decoded, for: cacheKey, cost: estCost)
                    loadedImage = decoded
                } else {
                    failed = true
                }
            } catch {
                if !Task.isCancelled {
                    failed = true
                }
            }
        }
    }
}

private struct AnimatedUIImageRepresentable: UIViewRepresentable {
    let image: UIImage
    let contentMode: UIView.ContentMode

    func makeUIView(context: Context) -> UIImageView {
        let iv = UIImageView()
        iv.clipsToBounds = true
        iv.contentMode = contentMode
        iv.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        iv.setContentCompressionResistancePriority(.defaultLow, for: .vertical)
        iv.setContentHuggingPriority(.defaultLow, for: .horizontal)
        iv.setContentHuggingPriority(.defaultLow, for: .vertical)
        iv.image = image
        return iv
    }

    func updateUIView(_ uiView: UIImageView, context: Context) {
        uiView.contentMode = contentMode
        if uiView.image !== image {
            uiView.image = image
        }
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: UIImageView, context: Context) -> CGSize? {
        CGSize(
            width: proposal.width ?? 84,
            height: proposal.height ?? 84
        )
    }
}
