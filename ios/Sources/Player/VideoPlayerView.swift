import AVFoundation
import SwiftUI
import UIKit

final class PlayerContainerView: UIView {
    override static var layerClass: AnyClass { AVPlayerLayer.self }
    var playerLayer: AVPlayerLayer { layer as! AVPlayerLayer }
}

struct AVPlayerSurface: UIViewRepresentable {
    let player: AVPlayer
    let videoGravity: AVLayerVideoGravity

    func makeUIView(context: Context) -> PlayerContainerView {
        let view = PlayerContainerView()
        view.backgroundColor = .black
        view.playerLayer.player = player
        view.playerLayer.videoGravity = videoGravity
        return view
    }

    func updateUIView(_ uiView: PlayerContainerView, context: Context) {
        if uiView.playerLayer.player !== player {
            uiView.playerLayer.player = player
        }
        if uiView.playerLayer.videoGravity != videoGravity {
            uiView.playerLayer.videoGravity = videoGravity
        }
    }
}

struct VideoPlayerView: View {
    let client: CoreClient
    let card: MediaCard
    let isEmbedded: Bool

    @Environment(\.dismiss) private var dismiss
    @AppStorage("ios.smartCover") private var smartCover = true
    @AppStorage("ios.doubleTapLike") private var doubleTapLike = true
    @AppStorage("ios.hideRailLike") private var hideRailLike = false
    @AppStorage("ios.hideRailComments") private var hideRailComments = false
    @AppStorage("ios.hideRailCollect") private var hideRailCollect = false

    @State private var player = AVPlayer()
    @State private var session: PlaySession?
    @State private var loadError: String?
    @State private var isLoading = true
    @State private var isPaused = false
    @State private var isClear = false
    @State private var isBoosting = false
    @State private var playbackRate: Float = 1.0
    @State private var currentTime: Double = 0
    @State private var duration: Double = 0
    @State private var showHeartBurst = false
    @State private var showComments = false
    @State private var comments: [Comment] = []
    @State private var loadingComments = false
    @State private var timeObserver: Any?

    var body: some View {
        GeometryReader { geo in
            ZStack {
                Color.black.ignoresSafeArea()

                AVPlayerSurface(player: player, videoGravity: resolvedGravity(size: geo.size))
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
                            UIImpactFeedbackGenerator(style: .light).impactOccurred()
                        } else if !pressing && isBoosting {
                            isBoosting = false
                            player.rate = isPaused ? 0 : playbackRate
                        }
                    }, perform: {})

                if isLoading {
                    ProgressView()
                        .tint(.white)
                        .padding(18)
                        .liquidGlassCircle(interactive: false)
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
                            Task { await loadPlaySession() }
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
                        .foregroundStyle(.white.opacity(0.92))
                        .padding(22)
                        .liquidGlassCircle(interactive: false)
                        .allowsHitTesting(false)
                }

                if showHeartBurst {
                    Image(systemName: "heart.fill")
                        .font(.system(size: 86))
                        .foregroundStyle(Color.douyinAccent)
                        .shadow(color: Color.douyinAccent.opacity(0.6), radius: 20)
                        .transition(.scale.combined(with: .opacity))
                        .allowsHitTesting(false)
                }

                // Top floating Liquid Glass bar
                VStack {
                    HStack {
                        if !isEmbedded {
                            Button {
                                dismiss()
                            } label: {
                                Image(systemName: "chevron.left")
                                    .font(.headline.weight(.semibold))
                                    .foregroundStyle(.white)
                                    .frame(width: 40, height: 40)
                                    .liquidGlassCircle()
                            }
                        }
                        Spacer()
                        if isBoosting {
                            Label("2.0× 倍速播放中", systemImage: "forward.fill")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 8)
                                .liquidGlassCapsule(interactive: false, tint: .douyinAccent)
                        }
                        Spacer()
                        Button {
                            withAnimation(.snappy) { isClear.toggle() }
                        } label: {
                            Image(systemName: isClear ? "eye.slash.fill" : "sparkles")
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(.white)
                                .frame(width: 40, height: 40)
                                .liquidGlassCircle()
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, isEmbedded ? 54 : 12)
                    Spacer()
                }

                if !isClear {
                    overlayHUD
                }
            }
        }
        .sheet(isPresented: $showComments) {
            commentsSheet
        }
        .task(id: card.uniqueKey) {
            await loadPlaySession()
        }
        .onDisappear {
            cleanupPlayer()
        }
    }

    private var overlayHUD: some View {
        VStack(spacing: 0) {
            Spacer()
            HStack(alignment: .bottom, spacing: 12) {
                VStack(alignment: .leading, spacing: 6) {
                    if let author = session?.author ?? card.author, !author.isEmpty {
                        Text("@\(author)")
                            .font(.headline.weight(.bold))
                            .foregroundStyle(.white)
                            .shadow(color: .black.opacity(0.5), radius: 3)
                    }
                    Text(session?.title ?? card.title)
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.92))
                        .lineLimit(2)
                        .shadow(color: .black.opacity(0.5), radius: 3)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                // Floating Liquid Glass right action rail
                LiquidGlassGroup(spacing: 12) {
                    VStack(spacing: 12) {
                        if !hideRailLike {
                            railButton(
                                icon: (session?.actions.liked ?? false) ? "heart.fill" : "heart",
                                tint: (session?.actions.liked ?? false) ? .douyinAccent : .white,
                                label: formatCount(session?.actions.likeCount ?? 0)
                            ) {
                                triggerLike(forceOn: nil)
                            }
                        }
                        if !hideRailComments {
                            railButton(
                                icon: "bubble.right.fill",
                                tint: .white,
                                label: formatCount(session?.actions.commentCount ?? 0)
                            ) {
                                showComments = true
                                Task { await loadComments() }
                            }
                        }
                        if !hideRailCollect {
                            railButton(
                                icon: (session?.actions.collected ?? false) ? "star.fill" : "star",
                                tint: (session?.actions.collected ?? false) ? .yellow : .white,
                                label: "收藏"
                            ) {
                                toggleCollect()
                            }
                        }
                        Menu {
                            ForEach([Float(0.75), 1.0, 1.25, 1.5, 2.0], id: \.self) { rate in
                                Button("\(String(format: "%.2g", rate))×") {
                                    playbackRate = rate
                                    if !isPaused { player.rate = rate }
                                }
                            }
                        } label: {
                            VStack(spacing: 2) {
                                Text("\(String(format: "%.2g", playbackRate))×")
                                    .font(.caption.weight(.bold))
                                    .foregroundStyle(.white)
                            }
                            .frame(width: 46, height: 46)
                            .liquidGlassCircle()
                        }
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 12)

            if duration > 0 {
                HStack(spacing: 10) {
                    Text(formatSeconds(currentTime))
                        .font(.caption2.monospacedDigit())
                        .foregroundStyle(.white.opacity(0.85))
                    Slider(
                        value: Binding(
                            get: { currentTime },
                            set: { val in
                                currentTime = val
                                player.seek(to: CMTime(seconds: val, preferredTimescale: 600))
                            }
                        ),
                        in: 0...max(duration, 1)
                    )
                    .tint(.douyinAccent)
                    Text(formatSeconds(duration))
                        .font(.caption2.monospacedDigit())
                        .foregroundStyle(.white.opacity(0.7))
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .liquidGlassCapsule(interactive: true)
                .padding(.horizontal, 14)
                .padding(.bottom, isEmbedded ? 96 : 24)
            }
        }
    }

    private func railButton(icon: String, tint: Color, label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            VStack(spacing: 3) {
                Image(systemName: icon)
                    .font(.system(size: 20, weight: .semibold))
                    .foregroundStyle(tint)
                    .frame(width: 46, height: 46)
                    .liquidGlassCircle()
                if !label.isEmpty {
                    Text(label)
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(.white)
                        .shadow(color: .black.opacity(0.6), radius: 2)
                }
            }
        }
    }

    private var commentsSheet: some View {
        NavigationStack {
            Group {
                if loadingComments {
                    ProgressView("加载评论中…")
                } else if comments.isEmpty {
                    ContentUnavailableView("暂无评论", systemImage: "bubble.left.and.bubble.right")
                } else {
                    List(comments) { c in
                        VStack(alignment: .leading, spacing: 4) {
                            HStack {
                                Text(c.author)
                                    .font(.subheadline.weight(.semibold))
                                Spacer()
                                if let t = c.timeText, !t.isEmpty {
                                    Text(t).font(.caption).foregroundStyle(.secondary)
                                }
                            }
                            Text(c.text).font(.subheadline)
                        }
                        .padding(.vertical, 4)
                    }
                    .listStyle(.plain)
                }
            }
            .navigationTitle("评论")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("关闭") { showComments = false }
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationBackground(.ultraThinMaterial)
    }

    private func resolvedGravity(size: CGSize) -> AVLayerVideoGravity {
        guard smartCover, let ratio = session?.aspectRatio, ratio > 1.0, size.height > 0 else {
            return .resizeAspect
        }
        let viewRatio = Double(size.width / size.height)
        if viewRatio > ratio && ratio / viewRatio >= 0.86 {
            return .resizeAspectFill
        }
        return .resizeAspect
    }

    private func loadPlaySession() async {
        isLoading = true
        loadError = nil
        do {
            try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .moviePlayback)
            try? AVAudioSession.sharedInstance().setActive(true)
            let s = try await client.play(source: card.source, id: card.id)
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
            item.preferredForwardBufferDuration = 12
            player.replaceCurrentItem(with: item)
            player.automaticallyWaitsToMinimizeStalling = true
            if s.resumePositionSec > 2 {
                await player.seek(to: CMTime(seconds: Double(s.resumePositionSec), preferredTimescale: 600))
            }
            player.rate = playbackRate
            isPaused = false
            duration = Double(s.durationSec)
            attachTimeObserver()
        } catch {
            loadError = error.localizedDescription
        }
        isLoading = false
    }

    private func attachTimeObserver() {
        if let obs = timeObserver {
            player.removeTimeObserver(obs)
            timeObserver = nil
        }
        timeObserver = player.addPeriodicTimeObserver(
            forInterval: CMTime(seconds: 0.5, preferredTimescale: 600),
            queue: .main
        ) { time in
            if time.seconds.isFinite { currentTime = time.seconds }
            if let d = player.currentItem?.duration.seconds, d.isFinite, d > 0 {
                duration = d
            }
        }
    }

    private func cleanupPlayer() {
        if let obs = timeObserver {
            player.removeTimeObserver(obs)
            timeObserver = nil
        }
        player.pause()
        player.replaceCurrentItem(with: nil)
    }

    private func togglePlayPause() {
        isPaused.toggle()
        player.rate = isPaused ? 0 : playbackRate
    }

    private func triggerLike(forceOn: Bool?) {
        guard var s = session else { return }
        let target = forceOn ?? !s.actions.liked
        s.actions.liked = target
        s.actions.likeCount += target ? 1 : -1
        session = s
        UIImpactFeedbackGenerator(style: .medium).impactOccurred()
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
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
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

    private func loadComments() async {
        loadingComments = true
        defer { loadingComments = false }
        if let page = try? await client.comments(mode: card.source, id: card.id) {
            comments = page.items ?? []
        }
    }

    private func formatCount(_ n: Int64) -> String {
        if n <= 0 { return "" }
        if n >= 10_000 { return String(format: "%.1f万", Double(n) / 10_000.0) }
        return "\(n)"
    }

    private func formatSeconds(_ sec: Double) -> String {
        let s = max(0, Int(sec))
        return String(format: "%02d:%02d", s / 60, s % 60)
    }
}
