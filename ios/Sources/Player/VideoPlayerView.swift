import AVFoundation
import SwiftUI
import UIKit

/// Global single-audio coordinator guaranteeing that at most ONE AVPlayer
/// across the entire app can play audio at any instant (eliminates dual audio).
@MainActor
final class ActiveAudioPlayerRegistry {
    static let shared = ActiveAudioPlayerRegistry()
    private weak var current: AVPlayer?

    func claim(_ player: AVPlayer) {
        if let prev = current, prev !== player {
            prev.isMuted = true
            prev.pause()
        }
        current = player
    }

    func release(_ player: AVPlayer) {
        player.isMuted = true
        player.pause()
        if current === player {
            current = nil
        }
    }

    func pauseAll() {
        if let prev = current {
            prev.isMuted = true
            prev.pause()
        }
    }
}

final class PlayerContainerView: UIView {
    override static var layerClass: AnyClass { AVPlayerLayer.self }
    var playerLayer: AVPlayerLayer { layer as! AVPlayerLayer }
    private var readyObservation: NSKeyValueObservation?
    var onReadyForDisplay: ((Bool) -> Void)?

    func observeReadyForDisplay() {
        readyObservation?.invalidate()
        readyObservation = playerLayer.observe(\.isReadyForDisplay, options: [.initial, .new]) { [weak self] layer, _ in
            let ready = layer.isReadyForDisplay
            DispatchQueue.main.async {
                self?.onReadyForDisplay?(ready)
            }
        }
    }

    deinit {
        readyObservation?.invalidate()
    }
}

struct AVPlayerSurface: UIViewRepresentable {
    let player: AVPlayer
    let videoGravity: AVLayerVideoGravity
    let onReadyForDisplay: (Bool) -> Void

    func makeUIView(context: Context) -> PlayerContainerView {
        let view = PlayerContainerView()
        view.backgroundColor = .black
        view.playerLayer.player = player
        view.playerLayer.videoGravity = videoGravity
        view.onReadyForDisplay = onReadyForDisplay
        view.observeReadyForDisplay()
        return view
    }

    func updateUIView(_ uiView: PlayerContainerView, context: Context) {
        uiView.onReadyForDisplay = onReadyForDisplay
        if uiView.playerLayer.player !== player {
            uiView.playerLayer.player = player
        }
        if uiView.playerLayer.videoGravity != videoGravity {
            uiView.playerLayer.videoGravity = videoGravity
        }
    }
}

/// Edge-to-edge ultra-thin 2pt progress bar with left/right compact timestamps.
struct ThinScrubBar: View {
    @Binding var currentTime: Double
    let duration: Double
    let onSeek: (Double) -> Void

    @State private var isDragging = false
    @State private var dragProgress: Double = 0

    private var progress: Double {
        if isDragging { return dragProgress }
        guard duration > 0 else { return 0 }
        return min(max(currentTime / duration, 0), 1)
    }

    var body: some View {
        VStack(spacing: 3) {
            if isDragging {
                HStack(spacing: 4) {
                    Text(formatSeconds(dragProgress * duration))
                        .foregroundStyle(.white)
                    Text("/")
                        .foregroundStyle(.white.opacity(0.45))
                    Text(formatSeconds(duration))
                        .foregroundStyle(.white.opacity(0.75))
                }
                .font(.caption.monospacedDigit().weight(.semibold))
                .padding(.horizontal, 12)
                .padding(.vertical, 5)
                .liquidGlassCapsule(interactive: false)
                .transition(.opacity.combined(with: .scale(scale: 0.92)))
            } else {
                HStack {
                    Text(formatSeconds(currentTime))
                    Spacer()
                    Text(formatSeconds(duration))
                }
                .font(.system(size: 11, weight: .medium).monospacedDigit())
                .foregroundStyle(.white.opacity(0.72))
                .shadow(color: .black.opacity(0.7), radius: 2)
                .padding(.horizontal, 2)
            }

            GeometryReader { geo in
                let width = max(geo.size.width, 1)
                let trackHeight: CGFloat = isDragging ? 5 : 2
                let thumbSize: CGFloat = isDragging ? 13 : 5

                ZStack(alignment: .leading) {
                    Capsule()
                        .fill(Color.white.opacity(0.28))
                        .frame(height: trackHeight)

                    Capsule()
                        .fill(Color.white.opacity(0.92))
                        .frame(width: width * progress, height: trackHeight)

                    Circle()
                        .fill(Color.white)
                        .frame(width: thumbSize, height: thumbSize)
                        .shadow(color: Color.black.opacity(0.45), radius: isDragging ? 5 : 1)
                        .offset(x: max(0, min(width - thumbSize, width * progress - thumbSize / 2)))
                }
                .frame(maxHeight: .infinity)
                .contentShape(Rectangle())
                .gesture(
                    DragGesture(minimumDistance: 0)
                        .onChanged { value in
                            let ratio = min(max(Double(value.location.x / width), 0), 1)
                            if !isDragging {
                                withAnimation(.easeOut(duration: 0.14)) {
                                    isDragging = true
                                }
                            }
                            dragProgress = ratio
                        }
                        .onEnded { value in
                            let ratio = min(max(Double(value.location.x / width), 0), 1)
                            let target = ratio * duration
                            currentTime = target
                            onSeek(target)
                            withAnimation(.easeOut(duration: 0.16)) {
                                isDragging = false
                            }
                        }
                )
            }
            .frame(height: 16)
        }
    }

    private func formatSeconds(_ sec: Double) -> String {
        let s = max(0, Int(sec))
        let h = s / 3600
        let m = (s % 3600) / 60
        let r = s % 60
        if h > 0 {
            return String(format: "%d:%02d:%02d", h, m, r)
        }
        return String(format: "%d:%02d", m, r)
    }
}

struct VideoPlayerView: View {
    let client: CoreClient
    let card: MediaCard
    let isEmbedded: Bool
    var isActive: Bool = true

    @Environment(\.dismiss) private var dismiss
    @AppStorage("ios.smartCover") private var smartCover = true
    @AppStorage("ios.doubleTapLike") private var doubleTapLike = true
    @AppStorage("ios.autoLoop") private var autoLoop = true
    @AppStorage("ios.hapticsEnabled") private var hapticsEnabled = true
    @AppStorage("ios.backgroundAudio") private var backgroundAudio = true
    @AppStorage("ios.defaultSpeed") private var defaultSpeed = 1.0
    @AppStorage("ios.preferredQuality") private var preferredQuality = ""
    @AppStorage("ios.danmakuEnabled") private var danmakuEnabled = true
    @AppStorage("ios.danmakuOpacity") private var danmakuOpacity = 0.85
    @AppStorage("ios.danmakuArea") private var danmakuArea = 0.30
    @AppStorage("ios.hideRailLike") private var hideRailLike = false
    @AppStorage("ios.hideRailComments") private var hideRailComments = false
    @AppStorage("ios.hideRailCollect") private var hideRailCollect = false
    @AppStorage("ios.hideRailSpeed") private var hideRailSpeed = false

    @State private var player = AVPlayer()
    @State private var session: PlaySession?
    @State private var loadError: String?
    @State private var isLoading = true
    @State private var hasFirstFrame = false
    @State private var isPaused = false
    @State private var isClear = false
    @State private var isBoosting = false
    @State private var playbackRate: Float = 1.0
    @State private var currentTime: Double = 0
    @State private var duration: Double = 0
    @State private var showHeartBurst = false
    @State private var showComments = false
    @State private var showLoginForVerify = false
    @State private var comments: [Comment] = []
    @State private var commentCursor = ""
    @State private var commentHasMore = false
    @State private var loadingMoreComments = false
    @State private var commentError: String?
    @State private var loadingComments = false
    @State private var danmakuLines: [String] = []
    @State private var timeObserver: Any?
    @State private var endObserver: NSObjectProtocol?
    @State private var stallObserver: NSObjectProtocol?
    @State private var itemStatusObs: NSKeyValueObservation?
    @State private var sizeObs: NSKeyValueObservation?
    @State private var videoNaturalSize: CGSize = .zero

    var body: some View {
        GeometryReader { geo in
            ZStack {
                Color.black.ignoresSafeArea()

                AVPlayerSurface(player: player, videoGravity: resolvedGravity(size: geo.size)) { ready in
                    if ready && !hasFirstFrame {
                        withAnimation(.easeOut(duration: 0.15)) {
                            hasFirstFrame = true
                        }
                    }
                }
                .ignoresSafeArea()
                .contentShape(Rectangle())
                .onTapGesture(count: 2) {
                    if doubleTapLike { triggerLike(forceOn: true) }
                }
                .onTapGesture(count: 1) {
                    togglePlayPause()
                }
                .onLongPressGesture(minimumDuration: 0.25, pressing: { pressing in
                    if pressing && !isBoosting {
                        isBoosting = true
                        player.rate = max(2.0, playbackRate * 2.0)
                        triggerHaptic(.light)
                    } else if !pressing && isBoosting {
                        isBoosting = false
                        player.rate = isPaused ? 0 : playbackRate
                    }
                }, perform: {})

                // Cover poster placed cleanly on top of AVPlayerSurface until first frame composites
                if !hasFirstFrame, let coverStr = session?.cover ?? card.cover, let coverURL = URL(string: coverStr) {
                    AsyncImage(url: coverURL) { phase in
                        if case .success(let image) = phase {
                            image
                                .resizable()
                                .aspectRatio(contentMode: resolvedGravity(size: geo.size) == .resizeAspectFill ? .fill : .fit)
                                .frame(width: geo.size.width, height: geo.size.height)
                                .clipped()
                        }
                    }
                    .ignoresSafeArea()
                    .allowsHitTesting(false)
                    .transition(.opacity)
                }

                // Native 60fps scrolling danmaku layer in the upper viewport
                if danmakuEnabled && !isClear && !danmakuLines.isEmpty {
                    DanmakuOverlayView(
                        lines: danmakuLines,
                        isPaused: isPaused || !isActive,
                        opacity: danmakuOpacity,
                        areaFraction: danmakuArea
                    )
                    .padding(.top, isEmbedded ? 96 : 56)
                }

                if (isLoading || !hasFirstFrame) && loadError == nil && isActive {
                    ProgressView()
                        .tint(.white)
                        .padding(14)
                        .liquidGlassCircle(interactive: false)
                        .allowsHitTesting(false)
                }

                if let loadError {
                    VStack(spacing: 12) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.title2)
                            .foregroundStyle(.yellow)
                        Text(loadError)
                            .font(.subheadline)
                            .foregroundStyle(.white)
                            .multilineTextAlignment(.center)
                        Button("重试") {
                            Task { await loadPlaySession(forceRefresh: true) }
                        }
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 18)
                        .padding(.vertical, 8)
                        .liquidGlassCapsule(tint: .douyinAccent)
                    }
                    .padding(20)
                    .liquidGlassCard(cornerRadius: 20)
                    .padding(.horizontal, 32)
                }

                if isPaused && !isLoading && loadError == nil {
                    Image(systemName: "play.fill")
                        .font(.system(size: 38))
                        .foregroundStyle(.white.opacity(0.85))
                        .shadow(color: .black.opacity(0.5), radius: 8)
                        .allowsHitTesting(false)
                }

                if showHeartBurst {
                    Image(systemName: "heart.fill")
                        .font(.system(size: 84))
                        .foregroundStyle(Color.douyinAccent)
                        .shadow(color: Color.douyinAccent.opacity(0.6), radius: 20)
                        .transition(.scale.combined(with: .opacity))
                        .allowsHitTesting(false)
                }

                // Top floating status bar (back button in full-screen + 2x boost badge)
                VStack {
                    HStack {
                        if !isEmbedded {
                            Button {
                                dismiss()
                            } label: {
                                Image(systemName: "chevron.left")
                                    .font(.headline.weight(.semibold))
                                    .foregroundStyle(.white)
                                    .frame(width: 38, height: 38)
                                    .liquidGlassCircle()
                            }
                        }
                        Spacer()
                        if isBoosting {
                            Label("2.0× 倍速播放中", systemImage: "forward.fill")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 7)
                                .liquidGlassCapsule(interactive: false, tint: .douyinAccent)
                        }
                        Spacer()
                        if !isEmbedded {
                            Button {
                                withAnimation(.snappy) { isClear.toggle() }
                            } label: {
                                Image(systemName: isClear ? "eye.slash.fill" : "sparkles")
                                    .font(.subheadline.weight(.semibold))
                                    .foregroundStyle(.white)
                                    .frame(width: 38, height: 38)
                                    .liquidGlassCircle()
                            }
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, isEmbedded ? 52 : 10)
                    Spacer()
                }

                if !isClear {
                    overlayHUD
                } else {
                    VStack {
                        Spacer()
                        HStack {
                            Spacer()
                            Button {
                                withAnimation(.snappy) { isClear = false }
                            } label: {
                                Image(systemName: "eye.fill")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(.white.opacity(0.85))
                                    .frame(width: 36, height: 36)
                                    .liquidGlassCircle()
                            }
                            .padding(.trailing, 14)
                            .padding(.bottom, isEmbedded ? 96 : 24)
                        }
                    }
                }
            }
        }
        .sheet(isPresented: $showComments) {
            commentsSheet
        }
        .sheet(isPresented: $showLoginForVerify) {
            LoginSheetView(client: client, initialMode: card.source) {
                Task { await loadComments(forceRefresh: true) }
            }
        }
        .task(id: card.uniqueKey) {
            playbackRate = Float(defaultSpeed > 0 ? defaultSpeed : 1.0)
            danmakuLines = []
            if isActive {
                await loadPlaySession()
                if danmakuEnabled {
                    await loadDanmakuFromCacheOrAPI()
                }
            } else {
                player.isMuted = true
                player.pause()
            }
        }
        .onChange(of: isActive) { _, active in
            if active {
                ActiveAudioPlayerRegistry.shared.claim(player)
                player.isMuted = false
                if player.currentItem == nil {
                    Task {
                        await loadPlaySession()
                        if danmakuEnabled {
                            await loadDanmakuFromCacheOrAPI()
                        }
                    }
                } else if !isPaused {
                    player.play()
                    player.rate = playbackRate
                }
            } else {
                ActiveAudioPlayerRegistry.shared.release(player)
            }
        }
        .onDisappear {
            cleanupPlayer()
        }
    }

    private var overlayHUD: some View {
        ZStack(alignment: .bottom) {
            LinearGradient(
                colors: [.clear, .black.opacity(0.28), .black.opacity(0.68)],
                startPoint: .top,
                endPoint: .bottom
            )
            .frame(height: 220)
            .allowsHitTesting(false)

            VStack(spacing: 8) {
                Spacer()
                HStack(alignment: .bottom, spacing: 12) {
                    VStack(alignment: .leading, spacing: 5) {
                        if let author = session?.author ?? card.author, !author.isEmpty {
                            Text("@\(author)")
                                .font(.system(size: 16, weight: .bold))
                                .foregroundStyle(.white)
                                .shadow(color: .black.opacity(0.7), radius: 2, x: 0, y: 1)
                        }
                        Text(session?.title ?? card.title)
                            .font(.system(size: 14))
                            .foregroundStyle(.white.opacity(0.92))
                            .lineLimit(2)
                            .shadow(color: .black.opacity(0.7), radius: 2, x: 0, y: 1)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    // Airy, shadow-only right action rail
                    VStack(spacing: 16) {
                        if !hideRailLike {
                            railIconButton(
                                icon: "heart.fill",
                                tint: (session?.actions.liked ?? false) ? .douyinAccent : .white,
                                label: formatCount(session?.actions.likeCount ?? 0)
                            ) {
                                triggerLike(forceOn: nil)
                            }
                        }
                        if !hideRailComments {
                            railIconButton(
                                icon: "ellipsis.message.fill",
                                tint: .white,
                                label: formatCount(session?.actions.commentCount ?? 0)
                            ) {
                                showComments = true
                                Task { await loadComments(forceRefresh: false) }
                            }
                        }
                        if !hideRailCollect {
                            railIconButton(
                                icon: "star.fill",
                                tint: (session?.actions.collected ?? false) ? .yellow : .white,
                                label: "收藏"
                            ) {
                                toggleCollect()
                            }
                        }
                        if !hideRailSpeed {
                            Menu {
                                ForEach([Float(0.75), 1.0, 1.25, 1.5, 2.0], id: \.self) { rate in
                                    Button("\(String(format: "%.2g", rate))×") {
                                        playbackRate = rate
                                        if !isPaused { player.rate = rate }
                                    }
                                }
                            } label: {
                                VStack(spacing: 2) {
                                    Image(systemName: "gauge.with.needle.fill")
                                        .font(.system(size: 24, weight: .semibold))
                                        .foregroundStyle(.white)
                                        .shadow(color: .black.opacity(0.65), radius: 3, x: 0, y: 1)
                                    Text("\(String(format: "%.2g", playbackRate))×")
                                        .font(.system(size: 11, weight: .semibold))
                                        .foregroundStyle(.white)
                                        .shadow(color: .black.opacity(0.75), radius: 2)
                                }
                            }
                        }
                        if isEmbedded {
                            railIconButton(
                                icon: "sparkles",
                                tint: .white.opacity(0.9),
                                label: "清屏"
                            ) {
                                withAnimation(.snappy) { isClear.toggle() }
                            }
                        }
                    }
                    .padding(.bottom, 2)
                }
                .padding(.horizontal, 14)

                if duration > 0 {
                    ThinScrubBar(currentTime: $currentTime, duration: duration) { target in
                        player.seek(to: CMTime(seconds: target, preferredTimescale: 600))
                    }
                    .padding(.horizontal, 12)
                }
            }
            .padding(.bottom, isEmbedded ? 98 : 22)
        }
    }

    private func railIconButton(icon: String, tint: Color, label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            VStack(spacing: 3) {
                Image(systemName: icon)
                    .font(.system(size: 27, weight: .semibold))
                    .foregroundStyle(tint)
                    .shadow(color: .black.opacity(0.65), radius: 3, x: 0, y: 1)
                if !label.isEmpty {
                    Text(label)
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(.white)
                        .shadow(color: .black.opacity(0.75), radius: 2)
                }
            }
        }
    }

    private var commentsSheet: some View {
        NavigationStack {
            Group {
                if loadingComments && comments.isEmpty {
                    ProgressView("加载评论中…")
                } else if let commentError, comments.isEmpty {
                    VStack(spacing: 14) {
                        Image(systemName: "shield.lefthalf.filled")
                            .font(.largeTitle)
                            .foregroundStyle(.orange)
                        Text(commentError)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .multilineTextAlignment(.center)
                        HStack(spacing: 10) {
                            Button("去登录 / 完成验证") {
                                showComments = false
                                showLoginForVerify = true
                            }
                            .buttonStyle(.borderedProminent)
                            .tint(.douyinAccent)

                            Button("重试") {
                                Task { await loadComments(forceRefresh: true) }
                            }
                            .buttonStyle(.bordered)
                        }
                    }
                    .padding(24)
                } else if comments.isEmpty {
                    ContentUnavailableView("暂无评论", systemImage: "bubble.left.and.bubble.right")
                } else {
                    List {
                        ForEach(comments) { c in
                            VStack(alignment: .leading, spacing: 5) {
                                HStack {
                                    Text(c.author)
                                        .font(.subheadline.weight(.semibold))
                                    Spacer()
                                    if let likes = c.likeCount, likes > 0 {
                                        HStack(spacing: 3) {
                                            Image(systemName: "heart")
                                                .font(.caption2)
                                            Text(formatCount(likes))
                                                .font(.caption2)
                                        }
                                        .foregroundStyle(.secondary)
                                    }
                                    if let t = c.timeText, !t.isEmpty {
                                        Text(t).font(.caption).foregroundStyle(.secondary)
                                    }
                                }
                                Text(c.text).font(.subheadline)
                            }
                            .padding(.vertical, 4)
                            .onAppear {
                                if c.id == comments.last?.id && commentHasMore && !loadingMoreComments {
                                    Task { await loadMoreComments() }
                                }
                            }
                        }

                        if commentHasMore {
                            HStack {
                                Spacer()
                                if loadingMoreComments {
                                    HStack(spacing: 8) {
                                        ProgressView()
                                        Text("加载更多评论中…")
                                            .font(.caption)
                                            .foregroundStyle(.secondary)
                                    }
                                } else {
                                    Button("加载更多评论") {
                                        Task { await loadMoreComments() }
                                    }
                                    .font(.subheadline.weight(.semibold))
                                    .foregroundStyle(Color.douyinAccent)
                                }
                                Spacer()
                            }
                            .padding(.vertical, 10)
                            .listRowSeparator(.hidden)
                        } else {
                            HStack {
                                Spacer()
                                Text("已显示全部评论")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                Spacer()
                            }
                            .padding(.vertical, 8)
                            .listRowSeparator(.hidden)
                        }
                    }
                    .listStyle(.plain)
                }
            }
            .navigationTitle(commentTitle)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        Task { await loadComments(forceRefresh: true) }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("关闭") { showComments = false }
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationBackground(.ultraThinMaterial)
    }

    private func resolvedGravity(size: CGSize) -> AVLayerVideoGravity {
        guard smartCover, size.height > 0 else {
            return .resizeAspect
        }
        // Prefer actual decoded presentationSize over guessed metadata (critical for Live streams!)
        let ratio: Double?
        if videoNaturalSize.width > 0 && videoNaturalSize.height > 0 {
            ratio = Double(videoNaturalSize.width / videoNaturalSize.height)
        } else if session?.isLive == true {
            // Never force-crop live streams before knowing their real resolution
            return .resizeAspect
        } else {
            ratio = session?.aspectRatio
        }
        guard let ratio, ratio > 0 else { return .resizeAspect }
        if ratio < 0.72 && size.height > size.width {
            return .resizeAspectFill
        }
        if ratio > 1.0 {
            let viewRatio = Double(size.width / size.height)
            if viewRatio > ratio && ratio / viewRatio >= 0.86 {
                return .resizeAspectFill
            }
        }
        return .resizeAspect
    }

    private func loadPlaySession(forceRefresh: Bool = false) async {
        isLoading = true
        hasFirstFrame = false
        loadError = nil
        do {
            if backgroundAudio {
                try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .moviePlayback)
            } else {
                try? AVAudioSession.sharedInstance().setCategory(.ambient, mode: .moviePlayback)
            }
            try? AVAudioSession.sharedInstance().setActive(true)
            let s = try await client.play(source: card.source, id: card.id, quality: preferredQuality, forceRefresh: forceRefresh)
            session = s
            guard let url = URL(string: s.streamUrl) else {
                loadError = "无效播放地址"
                isLoading = false
                return
            }
            var options: [String: Any] = [:]
            if let hdrs = s.headers, !hdrs.isEmpty {
                options["AVURLAssetHTTPHeaderFieldsKey"] = hdrs
            }
            let asset = AVURLAsset(url: url, options: options)
            let item = AVPlayerItem(asset: asset)
            item.preferredForwardBufferDuration = 2.0
            player.replaceCurrentItem(with: item)
            // Keep automatic stall recovery ON so cold loopback streams never freeze at 0:00
            player.automaticallyWaitsToMinimizeStalling = true
            if s.resumePositionSec > 2 {
                await player.seek(to: CMTime(seconds: Double(s.resumePositionSec), preferredTimescale: 600))
            }
            if isActive {
                ActiveAudioPlayerRegistry.shared.claim(player)
                player.isMuted = false
                player.play()
                player.rate = playbackRate
                isPaused = false
            } else {
                ActiveAudioPlayerRegistry.shared.release(player)
            }
            duration = Double(s.durationSec)
            attachObservers(for: item)
        } catch {
            loadError = error.localizedDescription
        }
        isLoading = false
    }

    private func loadDanmakuFromCacheOrAPI() async {
        if let cached = await client.cachedComments(mode: card.source, id: card.id) {
            danmakuLines = cached.map(\.text).filter { !$0.isEmpty }
            return
        }
        if let page = try? await client.comments(mode: card.source, id: card.id, forceRefresh: false) {
            let items = page.items ?? []
            comments = items
            danmakuLines = items.map(\.text).filter { !$0.isEmpty }
        }
    }

    private func attachObservers(for item: AVPlayerItem) {
        clearObservers()
        itemStatusObs = item.observe(\.status, options: [.new]) { item, _ in
            DispatchQueue.main.async {
                if item.status == .failed {
                    loadError = item.error?.localizedDescription ?? "视频流加载失败，请点击重试"
                    isLoading = false
                }
            }
        }
        sizeObs = item.observe(\.presentationSize, options: [.initial, .new]) { item, _ in
            let sz = item.presentationSize
            if sz.width > 0 && sz.height > 0 {
                DispatchQueue.main.async {
                    videoNaturalSize = sz
                }
            }
        }
        timeObserver = player.addPeriodicTimeObserver(
            forInterval: CMTime(seconds: 0.25, preferredTimescale: 600),
            queue: .main
        ) { time in
            if time.seconds.isFinite {
                currentTime = time.seconds
                if !hasFirstFrame && time.seconds > 0.02 {
                    withAnimation(.easeOut(duration: 0.15)) {
                        hasFirstFrame = true
                    }
                }
            }
            if let d = player.currentItem?.duration.seconds, d.isFinite, d > 0 {
                duration = d
            }
        }
        endObserver = NotificationCenter.default.addObserver(
            forName: .AVPlayerItemDidPlayToEndTime,
            object: item,
            queue: .main
        ) { _ in
            if autoLoop && isActive {
                player.seek(to: .zero)
                player.play()
                player.rate = playbackRate
            }
        }
        stallObserver = NotificationCenter.default.addObserver(
            forName: .AVPlayerItemPlaybackStalled,
            object: item,
            queue: .main
        ) { _ in
            if isActive && !isPaused {
                player.play()
                player.rate = playbackRate
            }
        }
    }

    private func clearObservers() {
        itemStatusObs?.invalidate()
        itemStatusObs = nil
        sizeObs?.invalidate()
        sizeObs = nil
        if let obs = timeObserver {
            player.removeTimeObserver(obs)
            timeObserver = nil
        }
        if let endObs = endObserver {
            NotificationCenter.default.removeObserver(endObs)
            endObserver = nil
        }
        if let stallObs = stallObserver {
            NotificationCenter.default.removeObserver(stallObs)
            stallObserver = nil
        }
    }

    private func cleanupPlayer() {
        clearObservers()
        ActiveAudioPlayerRegistry.shared.release(player)
        player.replaceCurrentItem(with: nil)
    }

    private func togglePlayPause() {
        isPaused.toggle()
        if isPaused {
            player.pause()
        } else {
            player.play()
            player.rate = playbackRate
        }
    }

    private func triggerHaptic(_ style: UIImpactFeedbackGenerator.FeedbackStyle) {
        guard hapticsEnabled else { return }
        UIImpactFeedbackGenerator(style: style).impactOccurred()
    }

    private func triggerLike(forceOn: Bool?) {
        guard var s = session else { return }
        let target = forceOn ?? !s.actions.liked
        s.actions.liked = target
        s.actions.likeCount += target ? 1 : -1
        session = s
        triggerHaptic(.medium)
        if target {
            withAnimation(.spring(response: 0.25, dampingFraction: 0.6)) {
                showHeartBurst = true
            }
            Task {
                try? await Task.sleep(nanoseconds: 550_000_000)
                withAnimation(.easeOut(duration: 0.2)) { showHeartBurst = false }
            }
        }
        Task {
            try? await client.interact(
                source: card.source,
                id: card.id,
                authorId: card.authorId ?? "",
                action: "like",
                on: target
            )
        }
    }

    private func toggleCollect() {
        guard var s = session else { return }
        let target = !s.actions.collected
        s.actions.collected = target
        session = s
        triggerHaptic(.light)
        Task {
            try? await client.interact(
                source: card.source,
                id: card.id,
                authorId: card.authorId ?? "",
                action: "collect",
                on: target
            )
        }
    }

    private var commentTitle: String {
        let total = session?.actions.commentCount ?? 0
        if total > 0 {
            return "评论 (\(formatCount(total)))"
        }
        return comments.isEmpty ? "评论" : "评论 (\(comments.count))"
    }

    private func loadComments(forceRefresh: Bool) async {
        loadingComments = true
        commentError = nil
        defer { loadingComments = false }
        do {
            let page = try await client.comments(mode: card.source, id: card.id, cursor: "", forceRefresh: forceRefresh)
            let items = page.items ?? []
            comments = items
            commentCursor = page.nextCursor ?? ""
            commentHasMore = (page.hasMore ?? false) || !commentCursor.isEmpty
            if danmakuEnabled {
                danmakuLines = items.map(\.text).filter { !$0.isEmpty }
            }
        } catch {
            commentError = error.localizedDescription
        }
    }

    private func loadMoreComments() async {
        guard commentHasMore, !commentCursor.isEmpty, !loadingMoreComments else { return }
        loadingMoreComments = true
        defer { loadingMoreComments = false }
        do {
            let page = try await client.comments(mode: card.source, id: card.id, cursor: commentCursor, forceRefresh: false)
            let incoming = page.items ?? []
            let seen = Set(comments.map(\.id))
            let fresh = incoming.filter { !seen.contains($0.id) }
            comments.append(contentsOf: fresh)
            let next = page.nextCursor ?? ""
            commentCursor = next
            commentHasMore = ((page.hasMore ?? false) || !next.isEmpty) && !fresh.isEmpty
        } catch {
            commentHasMore = false
        }
    }

    private func formatCount(_ n: Int64) -> String {
        if n <= 0 { return "" }
        if n >= 10_000 { return String(format: "%.1f万", Double(n) / 10_000.0) }
        return "\(n)"
    }
}
