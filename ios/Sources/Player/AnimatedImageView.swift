import ImageIO
import SwiftUI
import UIKit

/// In-memory cache of decoded multi-frame GIF / Animated WebP UIImages.
final class AnimatedImageCache {
    static let shared = AnimatedImageCache()
    private let cache: NSCache<NSString, UIImage> = {
        let c = NSCache<NSString, UIImage>()
        c.countLimit = 60
        c.totalCostLimit = 48 * 1024 * 1024
        return c
    }()

    func image(for url: String) -> UIImage? {
        cache.object(forKey: url as NSString)
    }

    func set(_ img: UIImage, for url: String) {
        cache.setObject(img, forKey: url as NSString)
    }
}

/// Decodes all frames & frame delays of GIF and Animated WebP using native iOS ImageIO.
enum AnimatedImageDecoder {
    static func decode(data: Data, maxFrames: Int = 72) -> UIImage? {
        guard let source = CGImageSourceCreateWithData(data as CFData, nil) else {
            return UIImage(data: data)
        }
        let count = CGImageSourceGetCount(source)
        if count <= 1 {
            return UIImage(data: data)
        }
        let step = max(1, count / maxFrames)
        var frames: [UIImage] = []
        frames.reserveCapacity(min(count, maxFrames))
        var totalDuration: Double = 0

        for idx in stride(from: 0, to: count, by: step) {
            guard let cg = CGImageSourceCreateImageAtIndex(source, idx, nil) else { continue }
            frames.append(UIImage(cgImage: cg))
            totalDuration += frameDelay(source: source, index: idx) * Double(step)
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

    @State private var loadedImage: UIImage?
    @State private var failed = false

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
        .task(id: urlString) {
            failed = false
            if let cached = AnimatedImageCache.shared.image(for: urlString) {
                loadedImage = cached
                return
            }
            guard let url = URL(string: urlString) else {
                failed = true
                return
            }
            do {
                let (data, _) = try await URLSession.shared.data(from: url)
                let decoded = await Task.detached(priority: .userInitiated) {
                    AnimatedImageDecoder.decode(data: data)
                }.value
                if let decoded {
                    AnimatedImageCache.shared.set(decoded, for: urlString)
                    loadedImage = decoded
                } else {
                    failed = true
                }
            } catch {
                failed = true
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
        iv.image = image
        return iv
    }

    func updateUIView(_ uiView: UIImageView, context: Context) {
        uiView.contentMode = contentMode
        if uiView.image !== image {
            uiView.image = image
        }
    }
}
