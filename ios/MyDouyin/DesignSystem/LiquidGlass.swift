import SwiftUI
import UIKit

/// Unified iOS 26 Native Liquid Glass design system for XoDouyin iOS.
///
/// Provides genuine iOS 26 `UIGlassEffect` (UIKit) and `.glassEffect` /
/// `GlassEffectContainer` (SwiftUI) when built with Xcode 26+ (Swift 6.2+)
/// and running on iOS 26+, with graceful material fallbacks on iOS 15–18.
@MainActor
enum LiquidGlassEffect {
    enum Style {
        case regular
        case clear
    }

    /// Returns a genuine `UIGlassEffect` on iOS 26+ or a `UIBlurEffect` fallback on iOS 15–18.
    static func makeEffect(
        style: Style = .regular,
        interactive: Bool = false,
        tint: UIColor? = nil,
        fallback: UIBlurEffect.Style = .systemChromeMaterial
    ) -> UIVisualEffect {
        #if compiler(>=6.2)
        if #available(iOS 26.0, *) {
            let glass: UIGlassEffect
            switch style {
            case .regular:
                glass = UIGlassEffect(style: .regular)
            case .clear:
                glass = UIGlassEffect(style: .clear)
            }
            glass.isInteractive = interactive
            if let tint {
                glass.tintColor = tint
            }
            return glass
        }
        #endif
        return UIBlurEffect(style: fallback)
    }

    /// Creates a `UIVisualEffectView` configured with native iOS 26 Liquid Glass
    /// (and optional capsule or continuous corner configuration).
    static func makeView(
        style: Style = .regular,
        interactive: Bool = false,
        tint: UIColor? = nil,
        fallback: UIBlurEffect.Style = .systemChromeMaterial,
        capsule: Bool = false,
        cornerRadius: CGFloat? = nil
    ) -> UIVisualEffectView {
        let view = UIVisualEffectView(
            effect: makeEffect(style: style, interactive: interactive, tint: tint, fallback: fallback)
        )
        #if compiler(>=6.2)
        if #available(iOS 26.0, *) {
            if capsule {
                view.cornerConfiguration = .capsule()
            } else if let cornerRadius {
                view.cornerConfiguration = .corners(radius: .fixed(cornerRadius))
            }
            return view
        }
        #endif
        if let cornerRadius {
            view.applyContinuousCorners(cornerRadius)
            view.clipsToBounds = true
        }
        return view
    }
}

// MARK: - SwiftUI iOS 26 Native Liquid Glass

/// Apple Liquid Glass modifier for SwiftUI views in XoDouyin iOS.
/// Uses genuine iOS 26 `.glassEffect` when running on iOS 26+ and falls back
/// to `.ultraThinMaterial` + specular hairline on earlier iOS versions.
@available(iOS 17.0, *)
struct LiquidGlassModifier<S: InsettableShape>: ViewModifier {
    let shape: S
    let interactive: Bool
    let tint: Color?

    func body(content: Content) -> some View {
        #if compiler(>=6.2)
        if #available(iOS 26.0, *) {
            if let tint {
                if interactive {
                    content.glassEffect(.regular.tint(tint).interactive(), in: shape)
                } else {
                    content.glassEffect(.regular.tint(tint), in: shape)
                }
            } else {
                if interactive {
                    content.glassEffect(.regular.interactive(), in: shape)
                } else {
                    content.glassEffect(.regular, in: shape)
                }
            }
        } else {
            fallbackBody(content)
        }
        #else
        fallbackBody(content)
        #endif
    }

    @ViewBuilder
    private func fallbackBody(_ content: Content) -> some View {
        content
            .background {
                ZStack {
                    shape.fill(.ultraThinMaterial)
                    if let tint {
                        shape.fill(tint.opacity(0.18))
                    }
                }
            }
            .overlay {
                shape.strokeBorder(
                    LinearGradient(
                        colors: [
                            Color.white.opacity(0.45),
                            Color.white.opacity(0.12),
                            Color.white.opacity(0.05)
                        ],
                        startPoint: .topLeading,
                        endPoint: .bottomTrailing
                    ),
                    lineWidth: 0.8
                )
            }
            .shadow(color: Color.black.opacity(0.28), radius: 14, x: 0, y: 6)
    }
}

/// Groups neighboring SwiftUI Liquid Glass surfaces so iOS 26 blends and morphs
/// their refractive edges seamlessly.
@available(iOS 17.0, *)
struct LiquidGlassGroup<Content: View>: View {
    let spacing: CGFloat
    @ViewBuilder let content: () -> Content

    init(spacing: CGFloat = 10, @ViewBuilder content: @escaping () -> Content) {
        self.spacing = spacing
        self.content = content
    }

    var body: some View {
        #if compiler(>=6.2)
        if #available(iOS 26.0, *) {
            GlassEffectContainer(spacing: spacing) {
                content()
            }
        } else {
            content()
        }
        #else
        content()
        #endif
    }
}

@available(iOS 17.0, *)
extension View {
    func liquidGlass<S: InsettableShape>(
        in shape: S,
        interactive: Bool = true,
        tint: Color? = nil
    ) -> some View {
        modifier(LiquidGlassModifier(shape: shape, interactive: interactive, tint: tint))
    }

    func liquidGlassCapsule(interactive: Bool = true, tint: Color? = nil) -> some View {
        liquidGlass(in: Capsule(), interactive: interactive, tint: tint)
    }

    func liquidGlassCircle(interactive: Bool = true, tint: Color? = nil) -> some View {
        liquidGlass(in: Circle(), interactive: interactive, tint: tint)
    }

    func liquidGlassCard(cornerRadius: CGFloat = 20, interactive: Bool = false, tint: Color? = nil) -> some View {
        liquidGlass(in: RoundedRectangle(cornerRadius: cornerRadius, style: .continuous), interactive: interactive, tint: tint)
    }
}
