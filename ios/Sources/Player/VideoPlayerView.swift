import AVFoundation
import AVKit
import MediaPlayer
import SwiftUI
import UIKit

/// Global single-audio coordinator + playback position memory across tab switches.
@MainActor
final class ActiveAudioPlayerRegistry {
    static let shared = ActiveAudioPlayerRegistry()
    private weak var current: AVPlayer?
    private var savedPositions: [String: Double] = [:]

    func claim(_ player: AVPlayer) {
        if let prev = current, prev !== player {
            prev.isMuted = true
            prev.pause()
        }
        current = player
        player.isMuted = false
        player.volume = 1.0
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

    func savePosition(for key: String, seconds: Double) {
        guard seconds.isFinite && seconds > 1.0 else { return }
        if savedPositions.count > 60 {
            savedPositions.removeAll()
        }
        savedPositions[key] = seconds
    }

    func savedPosition(for key: String) -> Double? {
        savedPositions[key]
    }
}

final class PlayerContainerView: UIView {
    override static var layerClass: AnyClass { AVPlayerLayer.self }
    var playerLayer: AVPlayerLayer { layer as! AVPlayerLayer }
    private var readyObservation: NSKeyValueObservation?
    var pipController: AVPictureInPictureController?
    var onReadyForDisplay: ((Bool) -> Void)?

    func setupPiPIfSupported() {
        if pipController == nil && AVPictureInPictureController.isPictureInPictureSupported() {
            pipController = AVPictureInPictureController(playerLayer: playerLayer)
        }
    }

    func togglePiP() {
        setupPiPIfSupported()
        guard let pip = pipController else { return }
        if pip.isPictureInPictureActive {
            pip.stopPictureInPicture()
        } else {
            pip.startPictureInPicture()
        }
    }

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

final class PiPBox: ObservableObject {
    weak var container: PlayerContainerView?
    func toggle() { container?.togglePiP() }
}

struct ShareSheet: UIViewControllerRepresentable {
    let items: [Any]
    func makeUIViewController(context: Context) -> UIActivityViewController {
        UIActivityViewController(activityItems: items, applicationActivities: nil)
    }
    func updateUIViewController(_ uiViewController: UIActivityViewController, context: Context) {}
}

struct AVPlayerSurface: UIViewRepresentable {
    let player: AVPlayer
    let videoGravity: AVLayerVideoGravity
    let pipBox: PiPBox
    let onReadyForDisplay: (Bool) -> Void

    func makeUIView(context: Context) -> PlayerContainerView {
        let view = PlayerContainerView()
        view.backgroundColor = .black
        view.playerLayer.player = player
        view.playerLayer.videoGravity = videoGravity
        view.onReadyForDisplay = onReadyForDisplay
        view.setupPiPIfSupported()
        view.observeReadyForDisplay()
        pipBox.container = view
        return view
    }

    func updateUIView(_ uiView: PlayerContainerView, context: Context) {
        uiView.onReadyForDisplay = onReadyForDisplay
        pipBox.container = uiView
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

private struct CommentPicGallery: Identifiable {
    let id = UUID()
    let pics: [CommentPic]
    let initialIndex: Int
}

/// Interactive full-screen comment image & sticker previewer with pinch-to-zoom,
/// double-tap zoom, multi-image swipe paging, swipe-down dismiss, and share/save.
private struct CommentImageLightboxView: View {
    let gallery: CommentPicGallery
    @Environment(\.dismiss) private var dismiss
    @State private var currentIndex: Int
    @State private var zoomScale: CGFloat = 1.0
    @State private var dragOffsetY: CGFloat = 0
    @State private var shareItems: [Any] = []
    @State private var isPreparingShare = false
    @State private var isSavingPhoto = false
    @State private var saveToast: String?
    @State private var showShare = false
    @State private var livePlayer: AVPlayer?
    @State private var isPlayingLive = false

    init(gallery: CommentPicGallery) {
        self.gallery = gallery
        _currentIndex = State(initialValue: gallery.initialIndex)
    }

    var body: some View {
        ZStack {
            Color.black
                .opacity(max(0.35, 1.0 - abs(dragOffsetY) / 380.0))
                .ignoresSafeArea()

            TabView(selection: $currentIndex) {
                ForEach(Array(gallery.pics.enumerated()), id: \.offset) { idx, pic in
                    let raw = pic.full.isEmpty ? pic.thumb : pic.full
                    let isAnim = (pic.animated == true) || raw.lowercased().contains(".gif")
                    let hasLive = !(pic.liveVideo ?? "").isEmpty
                    ZStack {
                        if hasLive && isPlayingLive && idx == currentIndex, let livePlayer {
                            VideoPlayer(player: livePlayer)
                                .ignoresSafeArea()
                        } else if isAnim {
                            AnimatedImageView(urlString: raw, contentMode: .scaleAspectFit, maxPixelSize: 960)
                                .scaleEffect(idx == currentIndex ? zoomScale : 1.0)
                                .onTapGesture(count: 1) {
                                    if zoomScale <= 1.05 { dismiss() }
                                }
                        } else {
                            AsyncImage(url: URL(string: raw)) { phase in
                                switch phase {
                                case .success(let image):
                                    image
                                        .resizable()
                                        .scaledToFit()
                                        .scaleEffect(idx == currentIndex ? zoomScale : 1.0)
                                        .gesture(
                                            MagnificationGesture()
                                                .onChanged { val in
                                                    zoomScale = min(max(val, 1.0), 4.0)
                                                }
                                                .onEnded { _ in
                                                    if zoomScale < 1.05 {
                                                        withAnimation(.snappy) { zoomScale = 1.0 }
                                                    }
                                                }
                                        )
                                        .onTapGesture(count: 2) {
                                            withAnimation(.snappy) {
                                                zoomScale = zoomScale > 1.2 ? 1.0 : 2.5
                                            }
                                        }
                                        .onTapGesture(count: 1) {
                                            if zoomScale <= 1.05 {
                                                dismiss()
                                            }
                                        }
                                case .failure:
                                    VStack(spacing: 10) {
                                        Image(systemName: "photo.badge.exclamationmark")
                                            .font(.largeTitle)
                                            .foregroundStyle(.white.opacity(0.6))
                                        Text("图片加载失败")
                                            .font(.caption)
                                            .foregroundStyle(.white.opacity(0.75))
                                    }
                                default:
                                    ProgressView().tint(.white)
                                }
                            }
                        }

                        if hasLive && idx == currentIndex {
                            VStack {
                                Spacer()
                                Button {
                                    toggleLivePhoto(urlString: pic.liveVideo ?? "")
                                } label: {
                                    Label(isPlayingLive ? "停止实况" : "播放实况", systemImage: isPlayingLive ? "livephoto.slash" : "livephoto.play")
                                        .font(.caption.weight(.semibold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 14)
                                        .padding(.vertical, 8)
                                        .liquidGlassCapsule(interactive: true, tint: isPlayingLive ? .douyinAccent : nil)
                                }
                                .padding(.bottom, 44)
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .tag(idx)
                }
            }
            .tabViewStyle(.page(indexDisplayMode: gallery.pics.count > 1 ? .automatic : .never))
            .offset(y: dragOffsetY)
            .simultaneousGesture(
                DragGesture(minimumDistance: 24)
                    .onChanged { value in
                        guard zoomScale <= 1.05, abs(value.translation.height) > abs(value.translation.width) else { return }
                        dragOffsetY = value.translation.height
                    }
                    .onEnded { value in
                        if zoomScale <= 1.05 && abs(value.translation.height) > 110 {
                            dismiss()
                        } else {
                            withAnimation(.snappy) { dragOffsetY = 0 }
                        }
                    }
            )
            .onChange(of: currentIndex) { _, _ in
                zoomScale = 1.0
                stopLivePhoto()
            }
            .onDisappear {
                stopLivePhoto()
            }

            VStack {
                HStack {
                    if gallery.pics.count > 1 {
                        Text("\(currentIndex + 1) / \(gallery.pics.count)")
                            .font(.caption.weight(.bold).monospacedDigit())
                            .foregroundStyle(.white)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .liquidGlassCapsule(interactive: false)
                    }
                    Spacer()
                    if currentIndex < gallery.pics.count {
                        let pic = gallery.pics[currentIndex]
                        let raw = pic.full.isEmpty ? pic.thumb : pic.full
                        if let u = URL(string: raw) {
                            Button {
                                Task { await saveCurrentToPhotos(pic: pic, fallbackURL: u) }
                            } label: {
                                Group {
                                    if isSavingPhoto {
                                        ProgressView().tint(.white).controlSize(.mini)
                                    } else {
                                        Image(systemName: "arrow.down.to.line")
                                            .font(.subheadline.weight(.semibold))
                                            .foregroundStyle(.white)
                                    }
                                }
                                .frame(width: 38, height: 38)
                                .liquidGlassCircle()
                            }

                            Button {
                                guard !isPreparingShare else { return }
                                isPreparingShare = true
                                Task {
                                    defer { isPreparingShare = false }
                                    if let (data, _) = try? await URLSession.shared.data(from: u) {
                                        let ext = raw.lowercased().contains(".gif") ? "gif" : (raw.lowercased().contains(".webp") ? "webp" : "jpg")
                                        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("comment_\(Int(Date().timeIntervalSince1970)).\(ext)")
                                        if (try? data.write(to: tmp)) != nil {
                                            shareItems = [tmp]
                                        } else if let uiImg = UIImage(data: data) {
                                            shareItems = [uiImg]
                                        } else {
                                            shareItems = [u]
                                        }
                                        showShare = true
                                    } else {
                                        shareItems = [u]
                                        showShare = true
                                    }
                                }
                            } label: {
                                Group {
                                    if isPreparingShare {
                                        ProgressView().tint(.white).controlSize(.mini)
                                    } else {
                                        Image(systemName: "square.and.arrow.up")
                                            .font(.subheadline.weight(.semibold))
                                            .foregroundStyle(.white)
                                    }
                                }
                                .frame(width: 38, height: 38)
                                .liquidGlassCircle()
                            }
                        }
                    }
                    Button {
                        dismiss()
                    } label: {
                        Image(systemName: "xmark")
                            .font(.headline.weight(.semibold))
                            .foregroundStyle(.white)
                            .frame(width: 38, height: 38)
                            .liquidGlassCircle()
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 14)
                if let saveToast {
                    Text(saveToast)
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 7)
                        .liquidGlassCapsule(interactive: false)
                        .padding(.top, 8)
                }
                Spacer()
            }
        }
        .sheet(isPresented: $showShare) {
            if !shareItems.isEmpty {
                ShareSheet(items: shareItems)
            }
        }
    }

    private func toggleLivePhoto(urlString: String) {
        if isPlayingLive {
            stopLivePhoto()
            return
        }
        guard let url = URL(string: urlString) else { return }
        let p = AVPlayer(url: url)
        livePlayer = p
        isPlayingLive = true
        p.play()
    }

    private func stopLivePhoto() {
        livePlayer?.pause()
        livePlayer = nil
        isPlayingLive = false
    }

    private func saveCurrentToPhotos(pic: CommentPic, fallbackURL: URL) async {
        guard !isSavingPhoto else { return }
        isSavingPhoto = true
        defer { isSavingPhoto = false }
        if let liveStr = pic.liveVideo, !liveStr.isEmpty, let liveURL = URL(string: liveStr) {
            if let (data, _) = try? await URLSession.shared.data(from: liveURL) {
                let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("live_\(Int(Date().timeIntervalSince1970)).mp4")
                if (try? data.write(to: tmp)) != nil {
                    UISaveVideoAtPathToSavedPhotosAlbum(tmp.path, nil, nil, nil)
                    showSaveToast("实况视频已保存到相册")
                    return
                }
            }
        }
        if let (data, _) = try? await URLSession.shared.data(from: fallbackURL),
           let uiImg = UIImage(data: data) {
            UIImageWriteToSavedPhotosAlbum(uiImg, nil, nil, nil)
            showSaveToast("已保存到系统相册")
        } else {
            showSaveToast("保存失败，请点右侧分享按钮导出")
        }
    }

    private func showSaveToast(_ msg: String) {
        saveToast = msg
        Task {
            try? await Task.sleep(nanoseconds: 2_200_000_000)
            await MainActor.run {
                if saveToast == msg { saveToast = nil }
            }
        }
    }
}

private struct CommentAuthorTarget: Identifiable {
    let id: String
    let name: String
}

private struct ReplyThreadState {
    var items: [Comment] = []
    var cursor: String = ""
    var hasMore: Bool = false
    var isLoading: Bool = false
    var expanded: Bool = false
}

struct VideoPlayerView: View {
    let client: CoreClient
    let card: MediaCard
    let isEmbedded: Bool
    var isActive: Bool = true
    var bottomClearance: CGFloat? = nil

    @Environment(\.dismiss) private var dismiss
    @AppStorage("ios.smartCover") private var smartCover = true
    @AppStorage("ios.videoFitMode") private var videoFitMode = "smart"
    @AppStorage("ios.bufferSeconds") private var bufferSeconds = 1.5
    @AppStorage("ios.doubleTapLike") private var doubleTapLike = true
    @AppStorage("ios.autoLoop") private var autoLoop = true
    @AppStorage("ios.hapticsEnabled") private var hapticsEnabled = true
    @AppStorage("ios.backgroundAudio") private var backgroundAudio = true
    @AppStorage("ios.defaultSpeed") private var defaultSpeed = 1.0
    @AppStorage("ios.boostSpeed") private var boostSpeed = 2.0
    @AppStorage("ios.preferredQuality") private var preferredQuality = ""
    @AppStorage("ios.danmakuEnabled") private var danmakuEnabled = true
    @AppStorage("ios.danmakuOpacity") private var danmakuOpacity = 0.85
    @AppStorage("ios.danmakuArea") private var danmakuArea = 0.30
    @AppStorage("ios.danmakuFontSize") private var danmakuFontSize = 14.0
    @AppStorage("ios.danmakuDedup") private var danmakuDedup = true
    @AppStorage("ios.danmakuBlockWords") private var danmakuBlockWords = ""
    @AppStorage("ios.danmakuDensity") private var danmakuDensity = 1.0
    @AppStorage("ios.danmakuSpeed") private var danmakuSpeed = 1.0
    @AppStorage("ios.subtitleFontSize") private var subtitleFontSize = 16.0
    @AppStorage("ios.autoNextEpisode") private var autoNextEpisode = true
    @AppStorage("ios.liveChatEnabled") private var liveChatEnabled = true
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
    @StateObject private var pipBox = PiPBox()
    @State private var showComments = false
    @State private var commentsExpanded = false
    @State private var commentsDragOffset: CGFloat = 0
    @State private var showEpisodes = false
    @State private var showDanmakuComposer = false
    @State private var danmakuDraft = ""
    @State private var sendingDanmaku = false
    @State private var activeQuality = ""
    @State private var currentEpisodeIndex = 0
    @State private var isDownloading = false
    @State private var downloadNotice: String?
    @State private var shareItems: [Any] = []
    @State private var showShareSheet = false
    @State private var showLoginForVerify = false
    @State private var verifyPath = ""
    @State private var pendingVerifyReplyCommentID: String?
    @State private var verifyRetryInFlight = false
    @State private var showAuthorProfile = false
    @State private var showDetailSheet = false
    @State private var relatedJumpCard: MediaCard?
    @State private var activeRouteID = ""
    @State private var subtitleCues: [SubtitleCue] = []
    @State private var activeSubtitleID = ""
    @State private var rotationAngle: Double = 0
    @State private var isMirrored = false
    @State private var sleepMinutesRemaining = 0
    @State private var sleepTimerTask: Task<Void, Never>?

    // VOD Comments + Replies + Composer
    @State private var comments: [Comment] = []
    @State private var commentCursor = ""
    @State private var commentHasMore = false
    @State private var loadingMoreComments = false
    @State private var commentError: String?
    @State private var loadingComments = false
    @State private var likedCommentIDs: Set<String> = []
    @State private var commentLikeDelta: [String: Int64] = [:]
    @State private var replyThreads: [String: ReplyThreadState] = [:]
    @State private var commentDraft = ""
    @State private var replyTarget: Comment?
    @State private var replyParentID = ""
    @State private var postingComment = false
    @State private var postNotice: String?
    @State private var previewCommentGallery: CommentPicGallery?
    @State private var commentAuthorTarget: CommentAuthorTarget?

    // Danmaku & Live Room Chat
    @State private var danmakuLines: [String] = []
    @State private var liveMessages: [LiveDanmakuMessage] = []
    @State private var showLiveChatPanel = true
    @State private var liveChatDraft = ""
    @State private var sendingLiveChat = false
    @State private var liveWSTask: URLSessionWebSocketTask?
    @State private var liveReceiveTask: Task<Void, Never>?

    @State private var timeObserver: Any?
    @State private var endObserver: NSObjectProtocol?
    @State private var stallObserver: NSObjectProtocol?
    @State private var itemStatusObs: NSKeyValueObservation?
    @State private var sizeObs: NSKeyValueObservation?
    @State private var videoNaturalSize: CGSize = .zero
    @State private var hasReportedWatched = false
    @State private var stallRetryTask: Task<Void, Never>?
    @State private var didAutoRetryStall = false
    @State private var isPlayRequestInFlight = false
    @State private var activePlayKey = ""
    @State private var danmakuDelayTask: Task<Void, Never>?

    private var isLiveSession: Bool {
        session?.isLive == true || card.isLive == true
    }

    var body: some View {
        GeometryReader { geo in
            ZStack {
                Color.black.ignoresSafeArea()

                AVPlayerSurface(player: player, videoGravity: resolvedGravity(size: geo.size), pipBox: pipBox) { ready in
                    if ready {
                        stallRetryTask?.cancel()
                        if !hasFirstFrame {
                            withAnimation(.easeOut(duration: 0.15)) {
                                hasFirstFrame = true
                            }
                        }
                        if isActive && !isPaused {
                            ActiveAudioPlayerRegistry.shared.claim(player)
                        }
                    }
                }
                .rotationEffect(.degrees(rotationAngle))
                .scaleEffect(x: isMirrored ? -1 : 1, y: 1)
                .ignoresSafeArea()
                .contentShape(Rectangle())
                .onTapGesture(count: 2) {
                    if doubleTapLike { triggerLike(forceOn: true) }
                }
                .onTapGesture(count: 1) {
                    togglePlayPause()
                }
                .onLongPressGesture(minimumDuration: 0.25, pressing: { pressing in
                    guard !isLiveSession else { return }
                    if pressing && !isBoosting {
                        isBoosting = true
                        player.rate = max(Float(boostSpeed), playbackRate * 1.5)
                        triggerHaptic(.light)
                    } else if !pressing && isBoosting {
                        isBoosting = false
                        player.rate = isPaused ? 0 : playbackRate
                    }
                }, perform: {})
                .simultaneousGesture(
                    DragGesture(minimumDistance: 36)
                        .onEnded { value in
                            guard !isEmbedded else { return }
                            let dx = value.translation.width
                            let dy = value.translation.height
                            // Left-edge swipe right to dismiss full-screen player
                            if value.startLocation.x < 40 && dx > 75 && abs(dx) > abs(dy) * 1.3 {
                                dismiss()
                                return
                            }
                            // Vertical swipe to switch episodes on Hongguo short dramas / multi-episode videos
                            guard let eps = session?.episodes, eps.count > 1, abs(dy) > abs(dx) * 1.3 else { return }
                            if dy < -65 {
                                let nextIdx = currentEpisodeIndex + 1
                                if nextIdx < eps.count {
                                    triggerHaptic(.medium)
                                    currentEpisodeIndex = nextIdx
                                    showTempNotice("第 \(nextIdx + 1) 集 / 共 \(eps.count) 集")
                                    Task { await loadPlaySession(episodeIndex: nextIdx, qualityOverride: activeQuality, forceRefresh: true) }
                                } else {
                                    showTempNotice("已经是最后一集了")
                                }
                            } else if dy > 65 {
                                let prevIdx = currentEpisodeIndex - 1
                                if prevIdx >= 0 {
                                    triggerHaptic(.medium)
                                    currentEpisodeIndex = prevIdx
                                    showTempNotice("第 \(prevIdx + 1) 集 / 共 \(eps.count) 集")
                                    Task { await loadPlaySession(episodeIndex: prevIdx, qualityOverride: activeQuality, forceRefresh: true) }
                                } else {
                                    showTempNotice("已经是第 1 集了")
                                }
                            }
                        }
                )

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

                // Native 60fps scrolling danmaku layer (filtered by user block words & density)
                if danmakuEnabled && !isClear && !filteredDanmakuLines.isEmpty {
                    DanmakuOverlayView(
                        lines: filteredDanmakuLines,
                        isPaused: isPaused || !isActive,
                        opacity: danmakuOpacity,
                        areaFraction: danmakuArea,
                        fontSize: danmakuFontSize,
                        speedMultiplier: danmakuSpeed,
                        blockedKeywords: danmakuBlockWords,
                        dedupEnabled: danmakuDedup
                    )
                    .padding(.top, isEmbedded ? 96 : 56)
                }

                // Synced WebVTT/SRT Subtitle Overlay (1:1 Desktop subtitle support)
                if !isClear && !subtitleCues.isEmpty {
                    VStack {
                        Spacer()
                        SubtitleOverlayView(
                            text: SubtitleParser.activeText(in: subtitleCues, at: currentTime),
                            fontSize: CGFloat(subtitleFontSize)
                        )
                        .padding(.bottom, (bottomClearance ?? (isEmbedded ? 98 : 22)) + 128)
                    }
                    .allowsHitTesting(false)
                }

                if let downloadNotice {
                    VStack {
                        Text(downloadNotice)
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 8)
                            .liquidGlassCapsule(interactive: false)
                            .padding(.top, 96)
                        Spacer()
                    }
                    .allowsHitTesting(false)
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

                // Top bar: Liquid Glass Live Room anchor header OR standard VOD top bar
                VStack {
                    HStack(spacing: 8) {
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

                        if isLiveSession {
                            // Redesigned Liquid Glass Live Room Host Pill
                            HStack(spacing: 8) {
                                HStack(spacing: 5) {
                                    Circle()
                                        .fill(Color.red)
                                        .frame(width: 7, height: 7)
                                        .shadow(color: .red, radius: 4)
                                    Text("LIVE")
                                        .font(.system(size: 10, weight: .black))
                                        .foregroundStyle(.white)
                                }
                                .padding(.horizontal, 7)
                                .padding(.vertical, 3)
                                .background(Color.red.opacity(0.85), in: Capsule())

                                Button {
                                    if !(card.authorId ?? "").isEmpty {
                                        ActiveAudioPlayerRegistry.shared.pauseAll()
                                        showAuthorProfile = true
                                    }
                                } label: {
                                    VStack(alignment: .leading, spacing: 1) {
                                        Text(session?.author ?? card.author ?? "直播间")
                                            .font(.caption.weight(.bold))
                                            .foregroundStyle(.white)
                                            .lineLimit(1)
                                        Text(session?.title ?? card.title)
                                            .font(.system(size: 10))
                                            .foregroundStyle(.white.opacity(0.75))
                                            .lineLimit(1)
                                    }
                                    .frame(maxWidth: 130, alignment: .leading)
                                }
                                .buttonStyle(.plain)

                                if session?.actions.canFollow == true {
                                    let followed = session?.actions.followed == true
                                    Button {
                                        toggleFollow()
                                    } label: {
                                        Text(followed ? "已关注" : "关注")
                                            .font(.system(size: 11, weight: .bold))
                                            .foregroundStyle(.white)
                                            .padding(.horizontal, 9)
                                            .padding(.vertical, 4)
                                            .background(followed ? Color.white.opacity(0.18) : Color.douyinAccent, in: Capsule())
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                            .padding(.leading, 8)
                            .padding(.trailing, 8)
                            .padding(.vertical, 6)
                            .liquidGlassCapsule(interactive: true)
                        }

                        Spacer()
                        if isBoosting {
                            Label("\(String(format: "%.1f", boostSpeed))× 倍速播放中", systemImage: "forward.fill")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 7)
                                .liquidGlassCapsule(interactive: false, tint: .douyinAccent)
                        }
                        Spacer()

                        if isLiveSession, let quals = session?.qualities, quals.count > 1 {
                            Menu {
                                ForEach(quals) { q in
                                    Button {
                                        switchQuality(to: q.id)
                                    } label: {
                                        Label(q.label, systemImage: q.active ? "checkmark" : "sparkles.tv")
                                    }
                                }
                            } label: {
                                let label = quals.first(where: { $0.active })?.label ?? "画质"
                                HStack(spacing: 4) {
                                    Image(systemName: "4k.tv")
                                        .font(.caption2)
                                    Text(label)
                                        .font(.caption2.weight(.bold))
                                }
                                .foregroundStyle(.white)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 8)
                                .liquidGlassCapsule(interactive: true)
                            }
                        }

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
                    .padding(.horizontal, 14)
                    .padding(.top, isEmbedded ? 52 : 10)
                    Spacer()
                }

                if !isClear {
                    overlayHUD
                        .opacity(showComments ? 0 : 1)
                        .allowsHitTesting(!showComments)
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

                // True translucent glass comment drawer rendered directly over the live
                // AVPlayerSurface (no UIKit sheet dimming scrim, and no nested iOS 26
                // `.glassEffect` inside `.glassEffect` which crashes CAGlassLayer!).
                if showComments {
                    let drawerShape = UnevenRoundedRectangle(
                        topLeadingRadius: 28,
                        bottomLeadingRadius: 0,
                        bottomTrailingRadius: 0,
                        topTrailingRadius: 28,
                        style: .continuous
                    )
                    ZStack(alignment: .bottom) {
                        Color.clear
                            .contentShape(Rectangle())
                            .onTapGesture {
                                withAnimation(.spring(response: 0.30, dampingFraction: 0.86)) {
                                    showComments = false
                                    commentsExpanded = false
                                    commentsDragOffset = 0
                                }
                            }

                        commentsSheet
                            .frame(maxWidth: .infinity)
                            .frame(height: commentsExpanded ? geo.size.height * 0.88 : geo.size.height * 0.66)
                            .background {
                                ZStack {
                                    drawerShape.fill(.ultraThinMaterial)
                                    drawerShape.fill(Color.black.opacity(0.16))
                                }
                            }
                            .clipShape(drawerShape)
                            .overlay {
                                drawerShape.strokeBorder(
                                    LinearGradient(
                                        colors: [
                                            Color.white.opacity(0.42),
                                            Color.white.opacity(0.12),
                                            Color.clear
                                        ],
                                        startPoint: .top,
                                        endPoint: .bottom
                                    ),
                                    lineWidth: 0.8
                                )
                            }
                            .shadow(color: .black.opacity(0.32), radius: 18, x: 0, y: -4)
                            .offset(y: max(0, commentsDragOffset))
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                    }
                    .ignoresSafeArea(edges: .bottom)
                    .zIndex(50)
                }
            }
        }
        .sheet(isPresented: $showEpisodes) {
            episodesSheet
        }
        .fullScreenCover(item: $previewCommentGallery) { gallery in
            CommentImageLightboxView(gallery: gallery)
        }
        .fullScreenCover(item: $commentAuthorTarget) { target in
            AuthorProfileView(
                client: client,
                source: card.source,
                authorId: target.id,
                authorName: target.name
            )
        }
        .sheet(isPresented: $showShareSheet) {
            ShareSheet(items: shareItems)
        }
        .sheet(isPresented: $showLoginForVerify) {
            LoginSheetView(
                client: client,
                initialMode: card.source,
                openMainSiteForVerify: true,
                verifyPath: verifyPath
            ) {
                Task {
                    postNotice = nil
                    try? await Task.sleep(nanoseconds: 300_000_000)
                    showComments = true
                    if let cid = pendingVerifyReplyCommentID {
                        pendingVerifyReplyCommentID = nil
                        await loadMoreReplies(for: cid)
                    } else {
                        await loadComments(forceRefresh: true)
                    }
                }
            }
        }
        .fullScreenCover(isPresented: $showAuthorProfile) {
            AuthorProfileView(
                client: client,
                source: card.source,
                authorId: card.authorId ?? "",
                authorName: session?.author ?? card.author ?? ""
            )
        }
        .sheet(isPresented: $showDetailSheet) {
            MediaDetailSheet(
                client: client,
                card: card,
                onSelectEpisode: { routeID, epIdx in
                    activeRouteID = routeID
                    currentEpisodeIndex = epIdx
                    Task { await loadPlaySession(episodeIndex: epIdx, qualityOverride: activeQuality, forceRefresh: true) }
                },
                onSelectRelated: { rel in
                    relatedJumpCard = rel
                }
            )
        }
        .fullScreenCover(item: $relatedJumpCard) { rel in
            VideoPlayerView(client: client, card: rel, isEmbedded: false)
        }
        .task(id: card.uniqueKey) {
            // If player already has this video loaded (e.g. returning from Settings/Follow), just resume!
            if player.currentItem != nil && session?.id == card.id {
                if isActive {
                    ActiveAudioPlayerRegistry.shared.claim(player)
                    player.isMuted = false
                    if !isPaused {
                        player.play()
                        player.rate = playbackRate
                    }
                }
                return
            }
            playbackRate = Float(defaultSpeed > 0 ? defaultSpeed : 1.0)
            danmakuLines = []
            liveMessages = []
            showLiveChatPanel = liveChatEnabled
            if isActive {
                await loadPlaySession()
                scheduleDanmakuLoadIfNeeded()
            } else {
                player.isMuted = true
                player.pause()
            }
        }
        .onChange(of: isActive) { _, active in
            if active {
                ActiveAudioPlayerRegistry.shared.claim(player)
                player.isMuted = false
                if player.currentItem == nil && !isPlayRequestInFlight {
                    Task {
                        await loadPlaySession()
                        scheduleDanmakuLoadIfNeeded()
                    }
                } else if player.currentItem != nil && !isPaused {
                    if isLiveSession {
                        player.playImmediately(atRate: 1.0)
                    } else {
                        player.play()
                        player.rate = playbackRate
                    }
                }
            } else {
                stallRetryTask?.cancel()
                danmakuDelayTask?.cancel()
                saveAndReportProgress()
                ActiveAudioPlayerRegistry.shared.release(player)
            }
        }
        .onDisappear {
            stallRetryTask?.cancel()
            danmakuDelayTask?.cancel()
            saveAndReportProgress()
            if isEmbedded {
                // Keep AVPlayerItem buffered in memory when switching TabView (首页 -> 设置 -> 首页 = 0ms resume!)
                ActiveAudioPlayerRegistry.shared.release(player)
            } else {
                stopLiveDanmakuWS()
                cleanupPlayer()
            }
        }
    }

    private var overlayHUD: some View {
        ZStack(alignment: .bottom) {
            LinearGradient(
                colors: [.clear, .black.opacity(0.28), .black.opacity(0.72)],
                startPoint: .top,
                endPoint: .bottom
            )
            .frame(height: isLiveSession ? 290 : 220)
            .allowsHitTesting(false)

            VStack(spacing: 8) {
                Spacer()
                HStack(alignment: .bottom, spacing: 12) {
                    VStack(alignment: .leading, spacing: 6) {
                        // Live room real-time viewer chat stream + composer
                        if isLiveSession && showLiveChatPanel {
                            liveChatPanel
                        }
                        if isLiveSession && card.source == "douyin" {
                            HStack(spacing: 8) {
                                TextField("发条弹幕和主播互动…", text: $liveChatDraft)
                                    .textFieldStyle(.plain)
                                    .font(.caption)
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 8)
                                    .liquidGlassCapsule(interactive: true)
                                    .submitLabel(.send)
                                    .onSubmit {
                                        Task { await submitLiveChat() }
                                    }
                                if !liveChatDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                    Button(sendingLiveChat ? "…" : "发送") {
                                        Task { await submitLiveChat() }
                                    }
                                    .font(.caption.weight(.bold))
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 8)
                                    .liquidGlassCapsule(interactive: true, tint: .douyinAccent)
                                    .disabled(sendingLiveChat)
                                }
                            }
                            .padding(.top, 2)
                        }

                        if !isLiveSession, let author = session?.author ?? card.author, !author.isEmpty {
                            HStack(spacing: 8) {
                                Button {
                                    if !(card.authorId ?? "").isEmpty {
                                        ActiveAudioPlayerRegistry.shared.pauseAll()
                                        showAuthorProfile = true
                                    }
                                } label: {
                                    HStack(spacing: 3) {
                                        Text("@\(author)")
                                            .font(.system(size: 16, weight: .bold))
                                            .foregroundStyle(.white)
                                        if !(card.authorId ?? "").isEmpty {
                                            Image(systemName: "chevron.right")
                                                .font(.system(size: 11, weight: .bold))
                                                .foregroundStyle(.white.opacity(0.75))
                                        }
                                    }
                                    .shadow(color: .black.opacity(0.7), radius: 2, x: 0, y: 1)
                                }
                                .buttonStyle(.plain)

                                if session?.actions.canFollow == true {
                                    let followed = session?.actions.followed == true
                                    Button {
                                        toggleFollow()
                                    } label: {
                                        Text(followed ? "已关注" : "+ 关注")
                                            .font(.caption2.weight(.bold))
                                            .foregroundStyle(.white)
                                            .padding(.horizontal, 9)
                                            .padding(.vertical, 4)
                                            .liquidGlassCapsule(interactive: true, tint: followed ? nil : .douyinAccent)
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                        }
                        if !isLiveSession {
                            Text(session?.title ?? card.title)
                                .font(.system(size: 14))
                                .foregroundStyle(.white.opacity(0.92))
                                .lineLimit(2)
                                .shadow(color: .black.opacity(0.7), radius: 2, x: 0, y: 1)
                        }

                        // Quick desktop-parity chips: Episodes, Quality, Send Danmaku
                        HStack(spacing: 8) {
                            if let eps = session?.episodes, eps.count > 1 {
                                Button {
                                    showEpisodes = true
                                } label: {
                                    Label("选集 \(currentEpisodeIndex + 1)/\(eps.count)", systemImage: "list.number")
                                        .font(.caption2.weight(.semibold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 5)
                                        .liquidGlassCapsule(interactive: true)
                                }
                            }
                            if !isLiveSession, let quals = session?.qualities, quals.count > 1 {
                                Menu {
                                    ForEach(quals) { q in
                                        Button {
                                            switchQuality(to: q.id)
                                        } label: {
                                            Label(q.label, systemImage: q.active ? "checkmark" : "sparkles.tv")
                                        }
                                    }
                                } label: {
                                    let label = quals.first(where: { $0.active })?.label ?? "画质"
                                    Label(label, systemImage: "4k.tv")
                                        .font(.caption2.weight(.semibold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 5)
                                        .liquidGlassCapsule(interactive: true)
                                }
                            }
                            if !isLiveSession && card.source == "douyin" {
                                Button {
                                    withAnimation(.snappy) { showDanmakuComposer.toggle() }
                                } label: {
                                    Label("发弹幕", systemImage: "text.bubble")
                                        .font(.caption2.weight(.semibold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 5)
                                        .liquidGlassCapsule(interactive: true)
                                }
                            }
                        }
                        .padding(.top, 2)

                        if showDanmakuComposer {
                            HStack(spacing: 8) {
                                TextField("发一条友善的弹幕…", text: $danmakuDraft)
                                    .textFieldStyle(.plain)
                                    .font(.caption)
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 7)
                                    .background(Color.black.opacity(0.55), in: Capsule())
                                Button(sendingDanmaku ? "…" : "发送") {
                                    Task { await submitDanmaku() }
                                }
                                .font(.caption.weight(.bold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 12)
                                .padding(.vertical, 7)
                                .background(Color.douyinAccent, in: Capsule())
                                .disabled(danmakuDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || sendingDanmaku)
                            }
                            .padding(.top, 2)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    // Airy right action rail
                    VStack(spacing: 16) {
                        // Author avatar + quick follow badge (Douyin-style)
                        if let authorName = session?.author ?? card.author, !authorName.isEmpty {
                            let avatarStr = session?.authorAvatar ?? card.authorAvatar
                            ZStack(alignment: .bottom) {
                                Button {
                                    if !(card.authorId ?? "").isEmpty {
                                        showAuthorProfile = true
                                    }
                                } label: {
                                    commentAvatarView(url: avatarStr, author: authorName, size: 46)
                                        .overlay(Circle().strokeBorder(Color.white.opacity(0.85), lineWidth: 1.5))
                                        .shadow(color: .black.opacity(0.6), radius: 4, x: 0, y: 2)
                                }
                                .buttonStyle(.plain)

                                if session?.actions.canFollow == true && session?.actions.followed != true {
                                    Button {
                                        toggleFollow()
                                    } label: {
                                        Image(systemName: "plus")
                                            .font(.system(size: 10, weight: .black))
                                            .foregroundStyle(.white)
                                            .frame(width: 20, height: 20)
                                            .background(Color.douyinAccent, in: Circle())
                                            .overlay(Circle().strokeBorder(Color.white, lineWidth: 1.2))
                                    }
                                    .buttonStyle(.plain)
                                    .offset(y: 8)
                                }
                            }
                            .padding(.bottom, 6)
                        }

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
                            if isLiveSession {
                                railIconButton(
                                    icon: showLiveChatPanel ? "bubble.left.and.text.bubble.right.fill" : "bubble.left.and.text.bubble.right",
                                    tint: showLiveChatPanel ? .white : .white.opacity(0.55),
                                    label: liveMessages.isEmpty ? "公屏" : "\(liveMessages.count)"
                                ) {
                                    withAnimation(.snappy) { showLiveChatPanel.toggle() }
                                }
                            } else {
                                railIconButton(
                                    icon: "ellipsis.message.fill",
                                    tint: .white,
                                    label: formatCount(session?.actions.commentCount ?? 0)
                                ) {
                                    showComments = true
                                    Task { await loadComments(forceRefresh: false) }
                                }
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
                        if !hideRailSpeed && !isLiveSession {
                            Menu {
                                ForEach([Float(0.75), 1.0, 1.25, 1.5, 2.0, 2.5, 3.0], id: \.self) { rate in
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
                        // More tools menu
                        moreToolsMenu
                    }
                    .padding(.bottom, 2)
                }
                .padding(.horizontal, 14)

                if !isLiveSession && duration > 0 {
                    ThinScrubBar(currentTime: $currentTime, duration: duration) { target in
                        player.seek(to: CMTime(seconds: target, preferredTimescale: 600))
                    }
                    .padding(.horizontal, 12)
                }
            }
            .padding(.bottom, bottomClearance ?? (isEmbedded ? 98 : 22))
        }
    }

    private var moreToolsMenu: some View {
        Menu {
            Button {
                showDetailSheet = true
            } label: {
                Label("作品详情与相关推荐", systemImage: "info.circle")
            }
            if card.source == "bili" && !isLiveSession {
                Button {
                    triggerBiliTriple()
                } label: {
                    Label("B站一键三连", systemImage: "hand.thumbsup.circle.fill")
                }
            }
            if let subs = session?.subtitles, !subs.isEmpty {
                Menu("字幕选择") {
                    Button {
                        activeSubtitleID = ""
                        subtitleCues = []
                    } label: {
                        Label("关闭字幕", systemImage: activeSubtitleID.isEmpty ? "checkmark" : "captions.bubble")
                    }
                    ForEach(subs) { sub in
                        Button {
                            Task { await selectSubtitle(sub) }
                        } label: {
                            Label(sub.label, systemImage: activeSubtitleID == sub.id ? "checkmark" : "captions.bubble.fill")
                        }
                    }
                }
            }
            if let routes = session?.routes, routes.count > 1 {
                Menu("切换线路") {
                    ForEach(routes) { rt in
                        Button {
                            activeRouteID = rt.id
                            Task { await loadPlaySession(episodeIndex: currentEpisodeIndex, qualityOverride: activeQuality, forceRefresh: true) }
                        } label: {
                            Label(rt.name, systemImage: (activeRouteID == rt.id || (activeRouteID.isEmpty && rt.active == true)) ? "checkmark" : "point.3.connected.trianglepath.dotted")
                        }
                    }
                }
            }
            Menu("画面调整") {
                Button {
                    withAnimation(.snappy) { rotationAngle = (rotationAngle + 90).truncatingRemainder(dividingBy: 360) }
                } label: {
                    Label("顺时针旋转 90° (\(Int(rotationAngle))°)", systemImage: "rotate.right")
                }
                Button {
                    withAnimation(.snappy) { isMirrored.toggle() }
                } label: {
                    Label(isMirrored ? "关闭水平镜像" : "水平镜像翻转", systemImage: "arrow.left.and.right.righttriangle.left.righttriangle.right")
                }
                if rotationAngle != 0 || isMirrored {
                    Button("恢复默认画面") {
                        withAnimation(.snappy) {
                            rotationAngle = 0
                            isMirrored = false
                        }
                    }
                }
            }
            Menu(sleepMinutesRemaining > 0 ? "定时关闭（剩余 \(sleepMinutesRemaining) 分）" : "定时关闭") {
                Button("关闭定时") { setSleepTimer(minutes: 0) }
                Button("15 分钟后暂停") { setSleepTimer(minutes: 15) }
                Button("30 分钟后暂停") { setSleepTimer(minutes: 30) }
                Button("60 分钟后暂停") { setSleepTimer(minutes: 60) }
            }
            if AVPictureInPictureController.isPictureInPictureSupported() {
                Button {
                    pipBox.toggle()
                } label: {
                    Label("画中画播放 (PiP)", systemImage: "pip.enter")
                }
            }
            if !isLiveSession {
                Button {
                    if let s = session, let url = URL(string: s.streamUrl) {
                        DownloadManager.shared.enqueueDownload(
                            id: s.id,
                            source: s.source,
                            title: s.title,
                            author: s.author ?? card.author ?? "",
                            streamURL: url,
                            headers: s.headers
                        )
                        showTempNotice("已加入离线缓存，可在「我的 → 离线/本地」查看")
                    }
                } label: {
                    Label("离线缓存到本地库", systemImage: "arrow.down.to.line.circle")
                }
                Button {
                    Task { await downloadAndShareVideo() }
                } label: {
                    Label(isDownloading ? "下载中…" : "下载 / 保存到相册", systemImage: "arrow.down.circle")
                }
            }
            Button {
                presentNativeShare()
            } label: {
                Label("分享视频", systemImage: "square.and.arrow.up")
            }
            Button {
                if let url = publicShareURL() {
                    UIPasteboard.general.string = url.absoluteString
                    showTempNotice("已复制分享链接")
                }
            } label: {
                Label("复制分享链接", systemImage: "link")
            }
            Button {
                withAnimation(.snappy) { isClear.toggle() }
            } label: {
                Label(isClear ? "退出清屏" : "纯享清屏", systemImage: "sparkles")
            }
        } label: {
            VStack(spacing: 3) {
                Image(systemName: isDownloading ? "arrow.down.circle.fill" : "ellipsis.circle.fill")
                    .font(.system(size: 26, weight: .semibold))
                    .foregroundStyle(.white.opacity(0.92))
                    .shadow(color: .black.opacity(0.65), radius: 3, x: 0, y: 1)
                Text(isDownloading ? "下载中" : "更多")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(.white)
                    .shadow(color: .black.opacity(0.75), radius: 2)
            }
        }
    }

    private var liveChatPanel: some View {
        VStack(alignment: .leading, spacing: 6) {
            if liveMessages.isEmpty {
                HStack(spacing: 6) {
                    Circle().fill(Color.green).frame(width: 6, height: 6)
                    Text("已连接直播间公屏，等待实时弹幕…")
                        .font(.caption)
                        .foregroundStyle(.white.opacity(0.85))
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 7)
                .liquidGlassCapsule(interactive: false)
            } else {
                ScrollViewReader { proxy in
                    ScrollView(showsIndicators: false) {
                        LazyVStack(alignment: .leading, spacing: 6) {
                            ForEach(liveMessages) { msg in
                                HStack(alignment: .top, spacing: 4) {
                                    if let author = msg.author, !author.isEmpty {
                                        Text("\(author)")
                                            .font(.caption.weight(.bold))
                                            .foregroundStyle(Color(red: 0.62, green: 0.90, blue: 1.0))
                                    }
                                    Text(msg.text)
                                        .font(.caption)
                                        .foregroundStyle(.white.opacity(0.96))
                                }
                                .padding(.horizontal, 11)
                                .padding(.vertical, 6)
                                .liquidGlassCard(cornerRadius: 14)
                                .id(msg.id)
                            }
                        }
                    }
                    .frame(maxHeight: 175)
                    .mask(
                        LinearGradient(
                            stops: [
                                .init(color: .clear, location: 0.0),
                                .init(color: .black, location: 0.14),
                                .init(color: .black, location: 1.0)
                            ],
                            startPoint: .top,
                            endPoint: .bottom
                        )
                    )
                    .onChange(of: liveMessages.last?.id) { _, lastID in
                        if let lastID {
                            withAnimation(.easeOut(duration: 0.2)) {
                                proxy.scrollTo(lastID, anchor: .bottom)
                            }
                        }
                    }
                }
            }
        }
        .padding(.bottom, 4)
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
        VStack(spacing: 0) {
            // Draggable Liquid Glass handle bar (swipe up to expand, down to close)
            VStack(spacing: 8) {
                Capsule()
                    .fill(Color.white.opacity(0.45))
                    .frame(width: 40, height: 4.5)
                    .padding(.top, 10)

                LiquidGlassGroup(spacing: 12) {
                    HStack(spacing: 12) {
                        Button {
                            Task { await loadComments(forceRefresh: true) }
                        } label: {
                            Image(systemName: "arrow.clockwise")
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(.white)
                                .frame(width: 34, height: 34)
                                .liquidGlassCircle(interactive: true)
                        }

                        Spacer()

                        Text(commentTitle)
                            .font(.headline.weight(.bold))
                            .foregroundStyle(.white)
                            .shadow(color: .black.opacity(0.55), radius: 3)

                        Spacer()

                        Button {
                            withAnimation(.spring(response: 0.30, dampingFraction: 0.86)) {
                                showComments = false
                                commentsExpanded = false
                                commentsDragOffset = 0
                            }
                        } label: {
                            Text("关闭")
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 7)
                                .liquidGlassCapsule(interactive: true)
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 10)
            }
            .contentShape(Rectangle())
            .gesture(
                DragGesture(minimumDistance: 10)
                    .onChanged { value in
                        if value.translation.height > 0 {
                            commentsDragOffset = value.translation.height
                        }
                    }
                    .onEnded { value in
                        withAnimation(.spring(response: 0.30, dampingFraction: 0.86)) {
                            if value.translation.height > 90 {
                                showComments = false
                                commentsExpanded = false
                            } else if value.translation.height < -60 {
                                commentsExpanded = true
                            } else if value.translation.height > 30 && commentsExpanded {
                                commentsExpanded = false
                            }
                            commentsDragOffset = 0
                        }
                    }
            )

            Rectangle()
                .fill(Color.white.opacity(0.12))
                .frame(height: 0.5)

            Group {
                if loadingComments && comments.isEmpty {
                    Spacer()
                    ProgressView("加载评论中…")
                        .tint(.white)
                        .foregroundStyle(.white.opacity(0.85))
                    Spacer()
                } else if let commentError, comments.isEmpty {
                    Spacer()
                    VStack(spacing: 14) {
                        Image(systemName: "shield.lefthalf.filled")
                            .font(.largeTitle)
                            .foregroundStyle(.orange)
                        Text(commentError)
                            .font(.subheadline)
                            .foregroundStyle(.white.opacity(0.85))
                            .multilineTextAlignment(.center)
                        HStack(spacing: 10) {
                            Button("去登录 / 完成验证") {
                                showComments = false
                                showLoginForVerify = true
                            }
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 8)
                            .liquidGlassCapsule(tint: .douyinAccent)

                            Button("重试") {
                                Task { await loadComments(forceRefresh: true) }
                            }
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 8)
                            .liquidGlassCapsule()
                        }
                    }
                    .padding(24)
                    .liquidGlassCard(cornerRadius: 20)
                    .padding(.horizontal, 20)
                    Spacer()
                } else if comments.isEmpty {
                    Spacer()
                    ContentUnavailableView("暂无评论", systemImage: "bubble.left.and.bubble.right")
                        .foregroundStyle(.white.opacity(0.8))
                    Spacer()
                } else {
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 0) {
                            ForEach(comments) { c in
                                commentRow(c, isReply: false, parentID: c.id)
                                    .padding(.horizontal, 16)
                                    .padding(.vertical, 10)
                                    .onAppear {
                                        if c.id == comments.last?.id && commentHasMore && !loadingMoreComments {
                                            Task { await loadMoreComments() }
                                        }
                                    }
                                Rectangle()
                                    .fill(Color.white.opacity(0.08))
                                    .frame(height: 0.5)
                                    .padding(.leading, 58)
                                    .padding(.trailing, 16)
                            }

                            if commentHasMore {
                                HStack {
                                    Spacer()
                                    if loadingMoreComments {
                                        HStack(spacing: 8) {
                                            ProgressView().tint(.white)
                                            Text("加载更多评论中…")
                                                .font(.caption)
                                                .foregroundStyle(.white.opacity(0.7))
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
                                .padding(.vertical, 14)
                            } else {
                                HStack {
                                    Spacer()
                                    Text("已显示全部评论")
                                        .font(.caption)
                                        .foregroundStyle(.white.opacity(0.55))
                                    Spacer()
                                }
                                .padding(.vertical, 12)
                            }
                        }
                    }
                    .scrollIndicators(.hidden)
                }
            }

            commentComposerBar
        }
    }

    private func openCommentAuthor(_ c: Comment) {
        guard let aid = c.authorId, !aid.isEmpty else { return }
        commentAuthorTarget = CommentAuthorTarget(id: aid, name: c.author)
    }

    private func commentAvatarView(url: String?, author: String, size: CGFloat) -> some View {
        let initial = String(author.trimmingCharacters(in: .whitespacesAndNewlines).prefix(1))
        return Group {
            if let raw = url, !raw.isEmpty, let imgURL = URL(string: raw) {
                AsyncImage(url: imgURL) { phase in
                    if case .success(let image) = phase {
                        image.resizable().scaledToFill()
                    } else {
                        avatarPlaceholder(initial: initial, size: size)
                    }
                }
            } else {
                avatarPlaceholder(initial: initial, size: size)
            }
        }
        .frame(width: size, height: size)
        .clipShape(Circle())
        .overlay(Circle().strokeBorder(Color.white.opacity(0.24), lineWidth: 0.7))
    }

    private func avatarPlaceholder(initial: String, size: CGFloat) -> some View {
        Circle()
            .fill(LinearGradient(colors: [Color.douyinAccent.opacity(0.55), Color.white.opacity(0.18)], startPoint: .topLeading, endPoint: .bottomTrailing))
            .overlay(
                Text(initial.isEmpty ? "评" : initial)
                    .font(.system(size: size * 0.42, weight: .bold))
                    .foregroundStyle(.white)
            )
    }

    @ViewBuilder
    private func commentRow(_ c: Comment, isReply: Bool, parentID: String) -> some View {
        let isLiked = likedCommentIDs.contains(c.id)
        let displayLikes = max(0, (c.likeCount ?? 0) + (commentLikeDelta[c.id] ?? 0))
        let thread = replyThreads[c.id]
        let canOpenProfile = !(c.authorId ?? "").isEmpty

        VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .top, spacing: 10) {
                Button {
                    openCommentAuthor(c)
                } label: {
                    commentAvatarView(url: c.avatar, author: c.author, size: 34)
                }
                .buttonStyle(.plain)
                .disabled(!canOpenProfile)

                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 6) {
                        Button {
                            openCommentAuthor(c)
                        } label: {
                            Text(c.author)
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white.opacity(0.82))
                        }
                        .buttonStyle(.plain)
                        .disabled(!canOpenProfile)

                        if let t = c.timeText, !t.isEmpty {
                            Text(t)
                                .font(.caption2)
                                .foregroundStyle(.white.opacity(0.52))
                        }
                    }
                    if !c.text.isEmpty {
                        Text(renderDouyinEmojis(c.text))
                            .font(isReply ? .footnote : .subheadline)
                            .foregroundStyle(.white)
                            .fixedSize(horizontal: false, vertical: true)
                    }

                    if let pics = c.pics, !pics.isEmpty {
                        commentPicsStrip(pics)
                    }

                    HStack(spacing: 16) {
                        Button {
                            replyTarget = c
                            replyParentID = parentID
                        } label: {
                            Text("回复")
                                .font(.caption.weight(.medium))
                                .foregroundStyle(.white.opacity(0.65))
                        }
                        .buttonStyle(.plain)

                        if !isReply, let rc = c.replyCount, rc > 0 {
                            Button {
                                toggleReplies(for: c)
                            } label: {
                                HStack(spacing: 4) {
                                    Text((thread?.expanded == true) ? "收起回复" : "展开 \(rc) 条回复")
                                        .font(.caption.weight(.semibold))
                                    Image(systemName: (thread?.expanded == true) ? "chevron.up" : "chevron.down")
                                        .font(.caption2)
                                }
                                .foregroundStyle(Color.douyinAccent)
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .padding(.top, 2)
                }

                Spacer(minLength: 8)

                Button {
                    toggleCommentLike(c, isReply: isReply)
                } label: {
                    VStack(spacing: 2) {
                        Image(systemName: isLiked ? "heart.fill" : "heart")
                            .font(.subheadline)
                            .foregroundStyle(isLiked ? Color.douyinAccent : .white.opacity(0.65))
                        if displayLikes > 0 {
                            Text(formatCount(displayLikes))
                                .font(.caption2)
                                .foregroundStyle(isLiked ? Color.douyinAccent : .white.opacity(0.65))
                        }
                    }
                    .padding(.horizontal, 4)
                }
                .buttonStyle(.plain)
            }

            // Expanded nested replies
            if !isReply, let thread, thread.expanded {
                VStack(alignment: .leading, spacing: 10) {
                    if thread.isLoading && thread.items.isEmpty {
                        HStack(spacing: 6) {
                            ProgressView().controlSize(.small).tint(.white)
                            Text("加载回复中…").font(.caption).foregroundStyle(.white.opacity(0.65))
                        }
                        .padding(.leading, 44)
                    } else {
                        ForEach(thread.items) { rep in
                            replyRow(rep, parentID: c.id)
                                .padding(.leading, 44)
                        }
                        if thread.hasMore {
                            Button(thread.isLoading ? "加载中…" : "展开更多回复") {
                                Task { await loadMoreReplies(for: c.id) }
                            }
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(Color.douyinAccent)
                            .padding(.leading, 44)
                            .buttonStyle(.plain)
                        }
                    }
                }
                .padding(.top, 4)
            }
        }
    }

    @ViewBuilder
    private func replyRow(_ rep: Comment, parentID: String) -> some View {
        let isLiked = likedCommentIDs.contains(rep.id)
        let displayLikes = max(0, (rep.likeCount ?? 0) + (commentLikeDelta[rep.id] ?? 0))
        let canOpenProfile = !(rep.authorId ?? "").isEmpty

        HStack(alignment: .top, spacing: 8) {
            Button {
                openCommentAuthor(rep)
            } label: {
                commentAvatarView(url: rep.avatar, author: rep.author, size: 24)
            }
            .buttonStyle(.plain)
            .disabled(!canOpenProfile)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Button {
                        openCommentAuthor(rep)
                    } label: {
                        Text(rep.author)
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white.opacity(0.78))
                    }
                    .buttonStyle(.plain)
                    .disabled(!canOpenProfile)

                    if let t = rep.timeText, !t.isEmpty {
                        Text(t)
                            .font(.caption2)
                            .foregroundStyle(.white.opacity(0.5))
                    }
                }
                if !rep.text.isEmpty {
                    Text(renderDouyinEmojis(rep.text))
                        .font(.footnote)
                        .foregroundStyle(.white.opacity(0.95))
                        .fixedSize(horizontal: false, vertical: true)
                }
                if let pics = rep.pics, !pics.isEmpty {
                    commentPicsStrip(pics)
                }
                Button {
                    replyTarget = rep
                    replyParentID = parentID
                } label: {
                    Text("回复")
                        .font(.caption2.weight(.medium))
                        .foregroundStyle(.white.opacity(0.6))
                }
                .buttonStyle(.plain)
                .padding(.top, 1)
            }
            Spacer(minLength: 8)
            Button {
                toggleCommentLike(rep, isReply: true)
            } label: {
                VStack(spacing: 2) {
                    Image(systemName: isLiked ? "heart.fill" : "heart")
                        .font(.caption)
                        .foregroundStyle(isLiked ? Color.douyinAccent : .white.opacity(0.65))
                    if displayLikes > 0 {
                        Text(formatCount(displayLikes))
                            .font(.caption2)
                            .foregroundStyle(isLiked ? Color.douyinAccent : .white.opacity(0.65))
                    }
                }
                .padding(.horizontal, 4)
            }
            .buttonStyle(.plain)
        }
        .padding(.vertical, 2)
    }

    private var commentComposerBar: some View {
        VStack(spacing: 6) {
            Rectangle()
                .fill(Color.white.opacity(0.12))
                .frame(height: 0.5)
            if let notice = postNotice {
                HStack(spacing: 8) {
                    Text(notice)
                        .font(.caption)
                        .foregroundStyle(.orange)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if notice.contains("验证") || notice.contains("登录") {
                        Button("去完成验证") {
                            showComments = false
                            showLoginForVerify = true
                        }
                        .font(.caption.weight(.bold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 5)
                        .liquidGlassCapsule(tint: .douyinAccent)
                    }
                }
                .padding(.horizontal, 14)
            }
            if let target = replyTarget {
                HStack {
                    Text("回复 @\(target.author)")
                        .font(.caption)
                        .foregroundStyle(.white.opacity(0.75))
                    Spacer()
                    Button("取消") {
                        replyTarget = nil
                        replyParentID = ""
                    }
                    .font(.caption)
                    .foregroundStyle(Color.douyinAccent)
                }
                .padding(.horizontal, 14)
            }
            LiquidGlassGroup(spacing: 10) {
                HStack(spacing: 10) {
                    let placeholder = replyTarget.map { "回复 @\($0.author)…" } ?? "发一条友善的评论…"
                    TextField(placeholder, text: $commentDraft)
                        .textFieldStyle(.plain)
                        .font(.subheadline)
                        .foregroundStyle(.white)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 9)
                        .background(Color.white.opacity(0.14), in: Capsule())
                        .overlay(Capsule().strokeBorder(Color.white.opacity(0.22), lineWidth: 0.7))

                    Button {
                        Task { await submitComment() }
                    } label: {
                        if postingComment {
                            ProgressView().tint(.white).controlSize(.small)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 8)
                        } else {
                            Text("发送")
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 16)
                                .padding(.vertical, 9)
                        }
                    }
                    .liquidGlassCapsule(tint: .douyinAccent)
                    .disabled(commentDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || postingComment)
                }
            }
            .padding(.horizontal, 14)
            .padding(.top, 10)
            .padding(.bottom, isEmbedded ? 92 : 22)
        }
        .background(Color.black.opacity(0.18))
    }

    private func resolvedGravity(size: CGSize) -> AVLayerVideoGravity {
        if videoFitMode == "contain" {
            return .resizeAspect
        }
        if videoFitMode == "fill" && !isLiveSession {
            return .resizeAspectFill
        }
        guard smartCover, size.height > 0 else {
            return .resizeAspect
        }
        let ratio: Double?
        if videoNaturalSize.width > 0 && videoNaturalSize.height > 0 {
            ratio = Double(videoNaturalSize.width / videoNaturalSize.height)
        } else if isLiveSession {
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
            if viewRatio > ratio && ratio / viewRatio >= 0.95 {
                return .resizeAspectFill
            }
        }
        return .resizeAspect
    }

    private var filteredDanmakuLines: [String] {
        let blocks = danmakuBlockWords
            .split(whereSeparator: { $0 == "," || $0 == "，" || $0 == "\n" })
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
            .filter { !$0.isEmpty }
        let kept = blocks.isEmpty ? danmakuLines : danmakuLines.filter { line in
            let low = line.lowercased()
            return !blocks.contains { low.contains($0) }
        }
        let maxCount = max(1, Int(Double(kept.count) * min(max(danmakuDensity, 0.2), 1.0)))
        return Array(kept.prefix(maxCount))
    }

    private var episodesSheet: some View {
        NavigationStack {
            List {
                ForEach(session?.episodes ?? []) { ep in
                    let active = ep.index == currentEpisodeIndex
                    Button {
                        showEpisodes = false
                        currentEpisodeIndex = ep.index
                        Task { await loadPlaySession(episodeIndex: ep.index, qualityOverride: activeQuality, forceRefresh: true) }
                    } label: {
                        HStack {
                            Text(ep.title.isEmpty ? "第 \(ep.index + 1) 集" : ep.title)
                                .font(.subheadline.weight(active ? .bold : .regular))
                                .foregroundStyle(active ? Color.douyinAccent : .primary)
                            Spacer()
                            if active {
                                Image(systemName: "waveform")
                                    .foregroundStyle(Color.douyinAccent)
                            }
                        }
                    }
                }
            }
            .listStyle(.plain)
            .navigationTitle("选集 (\(session?.episodes?.count ?? 0))")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("关闭") { showEpisodes = false }
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationBackground(.ultraThinMaterial)
        .fullScreenCover(item: $previewCommentGallery) { gallery in
            CommentImageLightboxView(gallery: gallery)
        }
    }

    private func toggleFollow() {
        guard var s = session else { return }
        let target = !s.actions.followed
        s.actions.followed = target
        session = s
        triggerHaptic(.light)
        Task {
            try? await client.interact(
                source: card.source,
                id: card.id,
                authorId: card.authorId ?? "",
                action: "follow",
                on: target
            )
        }
    }

    private func switchQuality(to qualityID: String) {
        activeQuality = qualityID
        didAutoRetryStall = false
        saveAndReportProgress()
        showTempNotice("正在切换画质…")
        Task {
            await loadPlaySession(episodeIndex: currentEpisodeIndex, qualityOverride: qualityID, forceRefresh: true)
        }
    }

    private func submitLiveChat() async {
        let text = liveChatDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, !sendingLiveChat else { return }
        sendingLiveChat = true
        defer { sendingLiveChat = false }
        do {
            let posted = try await client.postComment(mode: card.source, videoId: card.id, text: text)
            liveChatDraft = ""
            let msg = LiveDanmakuMessage(
                author: posted.author.isEmpty ? "我" : posted.author,
                text: posted.text.isEmpty ? text : posted.text,
                color: nil
            )
            liveMessages.append(msg)
            if liveMessages.count > 40 {
                liveMessages.removeFirst(liveMessages.count - 40)
            }
            if danmakuEnabled {
                danmakuLines.append(msg.text)
            }
        } catch {
            showTempNotice("发送失败：\(error.localizedDescription)")
        }
    }

    private func submitDanmaku() async {
        let text = danmakuDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        sendingDanmaku = true
        defer { sendingDanmaku = false }
        do {
            try await client.sendDanmaku(source: card.source, id: card.id, text: text, atSec: currentTime)
            danmakuDraft = ""
            showDanmakuComposer = false
            danmakuLines.insert(text, at: 0)
            showTempNotice("弹幕已发送")
        } catch {
            showTempNotice("发送失败：\(error.localizedDescription)")
        }
    }

    private func downloadAndShareVideo() async {
        guard !isDownloading, let s = session, let url = URL(string: s.streamUrl) else { return }
        isDownloading = true
        showTempNotice("正在下载视频以保存到相册…")
        defer { isDownloading = false }
        do {
            var req = URLRequest(url: url)
            if let hdrs = s.headers {
                for (k, v) in hdrs { req.setValue(v, forHTTPHeaderField: k) }
            }
            let (tmpURL, _) = try await URLSession.shared.download(for: req)
            let safeName = card.id.replacingOccurrences(of: "/", with: "_")
            let dest = FileManager.default.temporaryDirectory.appendingPathComponent("XoDouyin-\(safeName).mp4")
            try? FileManager.default.removeItem(at: dest)
            try FileManager.default.moveItem(at: tmpURL, to: dest)
            shareItems = [dest]
            showShareSheet = true
            showTempNotice("下载完成，点击「存储视频」即可入相册")
        } catch {
            showTempNotice("下载失败：\(error.localizedDescription)")
        }
    }

    private func showTempNotice(_ text: String) {
        withAnimation(.snappy) { downloadNotice = text }
        Task {
            try? await Task.sleep(nanoseconds: 2_600_000_000)
            await MainActor.run {
                if downloadNotice == text {
                    withAnimation(.easeOut) { downloadNotice = nil }
                }
            }
        }
    }

    private func scheduleDanmakuLoadIfNeeded() {
        danmakuDelayTask?.cancel()
        guard !isLiveSession && danmakuEnabled else { return }
        danmakuDelayTask = Task(priority: .utility) {
            // Defer comment/danmaku fetch briefly so cold-start video buffering gets 100% bandwidth.
            try? await Task.sleep(nanoseconds: 1_800_000_000)
            guard !Task.isCancelled else { return }
            await MainActor.run {
                guard isActive && !isLiveSession && danmakuEnabled else { return }
                Task { await loadDanmakuFromCacheOrAPI() }
            }
        }
    }

    private func loadPlaySession(episodeIndex: Int? = nil, qualityOverride: String? = nil, forceRefresh: Bool = false) async {
        let epIdx = episodeIndex ?? currentEpisodeIndex
        let q = qualityOverride ?? (activeQuality.isEmpty ? preferredQuality : activeQuality)
        let reqKey = "\(card.uniqueKey):\(activeRouteID):\(epIdx):\(q)"
        if !forceRefresh && isPlayRequestInFlight && activePlayKey == reqKey {
            return
        }
        isPlayRequestInFlight = true
        activePlayKey = reqKey
        defer {
            if activePlayKey == reqKey {
                isPlayRequestInFlight = false
            }
        }

        isLoading = true
        hasFirstFrame = false
        loadError = nil
        if !forceRefresh {
            didAutoRetryStall = false
        }
        stopLiveDanmakuWS()
        do {
            // Always use .playback category so iPhone hardware silent switch never mutes video or live audio
            try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .moviePlayback)
            try? AVAudioSession.sharedInstance().setActive(true)
            let s = try await client.play(source: card.source, id: card.id, episodeIndex: epIdx, quality: q, routeId: activeRouteID, forceRefresh: forceRefresh)
            guard !Task.isCancelled else { return }
            session = s
            currentEpisodeIndex = s.currentEpisodeIndex ?? epIdx
            if let firstSub = s.subtitles?.first {
                Task { await selectSubtitle(firstSub) }
            } else {
                subtitleCues = []
                activeSubtitleID = ""
            }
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
            // Keep generous forward buffer for high-bitrate 2K/4K VOD so frames never stutter.
            item.preferredForwardBufferDuration = s.isLive ? 2.5 : max(5.0, bufferSeconds)
            // Tear down previous item's audio render graph before replacing so
            // switching live/VOD quality (e.g. 蓝光/高清) never loses audio on iOS.
            player.pause()
            player.replaceCurrentItem(with: nil)
            try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .moviePlayback, options: [])
            try? AVAudioSession.sharedInstance().setActive(true)
            player.replaceCurrentItem(with: item)
            player.automaticallyWaitsToMinimizeStalling = true

            // Restore local position across tab switches (or server resumePositionSec / skipIntroSec)
            let localSaved = ActiveAudioPlayerRegistry.shared.savedPosition(for: card.uniqueKey)
            let introSkip = (!s.isLive && (s.skipIntroSec ?? 0) > 2) ? Double(s.skipIntroSec ?? 0) : 0
            let targetSec = localSaved ?? (s.resumePositionSec > 2 ? Double(s.resumePositionSec) : introSkip)
            if !s.isLive && targetSec > 1.0 {
                await player.seek(to: CMTime(seconds: targetSec, preferredTimescale: 600))
                currentTime = targetSec
                if localSaved == nil && s.resumePositionSec <= 2 && introSkip > 2 {
                    showTempNotice("已自动跳过片头 \(Int(introSkip)) 秒")
                }
            }
            updateNowPlayingInfo(session: s)

            if isActive {
                ActiveAudioPlayerRegistry.shared.claim(player)
                player.isMuted = false
                player.volume = 1.0
                if s.isLive {
                    player.playImmediately(atRate: 1.0)
                } else {
                    player.play()
                    player.rate = playbackRate
                }
                isPaused = false
            } else {
                ActiveAudioPlayerRegistry.shared.release(player)
            }
            duration = Double(s.durationSec)
            attachObservers(for: item)

            if s.isLive, let wsPath = s.danmaku?.wsEndpoint, !wsPath.isEmpty {
                startLiveDanmakuWS(path: wsPath)
            }
            // Watchdog: only auto-refresh if genuinely stuck with zero playback after 12s
            // (prevents prematurely killing & reloading slow-buffering 2K/4K streams at 5s).
            stallRetryTask?.cancel()
            if !forceRefresh && !didAutoRetryStall {
                stallRetryTask = Task {
                    try? await Task.sleep(nanoseconds: 12_000_000_000)
                    guard !Task.isCancelled else { return }
                    await MainActor.run {
                        let progressing = currentTime > 0.1 || player.timeControlStatus == .playing
                        if isActive && !isPaused && !hasFirstFrame && !progressing && loadError == nil && !didAutoRetryStall {
                            didAutoRetryStall = true
                            Task {
                                await loadPlaySession(episodeIndex: epIdx, qualityOverride: q, forceRefresh: true)
                            }
                        }
                    }
                }
            }
        } catch {
            loadError = error.localizedDescription
        }
        isLoading = false
    }

    private func startLiveDanmakuWS(path: String) {
        stopLiveDanmakuWS()
        let base = client.info.apiBaseUrl
            .replacingOccurrences(of: "http://", with: "ws://")
            .replacingOccurrences(of: "https://", with: "wss://")
        let sep = path.contains("?") ? "&" : "?"
        let tokenEnc = client.info.token.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? client.info.token
        guard let url = URL(string: "\(base)\(path)\(sep)token=\(tokenEnc)") else { return }

        let task = URLSession.shared.webSocketTask(with: url)
        liveWSTask = task
        task.resume()
        liveReceiveTask = Task {
            while !Task.isCancelled {
                do {
                    let msg = try await task.receive()
                    if case .string(let text) = msg,
                       let data = text.data(using: .utf8),
                       let item = try? JSONDecoder().decode(LiveDanmakuMessage.self, from: data),
                       !item.text.isEmpty {
                        await MainActor.run {
                            liveMessages.append(item)
                            if liveMessages.count > 40 {
                                liveMessages.removeFirst(liveMessages.count - 40)
                            }
                            if danmakuEnabled {
                                danmakuLines.append(item.text)
                                if danmakuLines.count > 24 {
                                    danmakuLines.removeFirst(danmakuLines.count - 24)
                                }
                            }
                        }
                    }
                } catch {
                    break
                }
            }
        }
    }

    private func stopLiveDanmakuWS() {
        liveReceiveTask?.cancel()
        liveReceiveTask = nil
        liveWSTask?.cancel(with: .normalClosure, reason: nil)
        liveWSTask = nil
    }

    private func saveAndReportProgress() {
        guard !isLiveSession, currentTime > 1.0 else { return }
        ActiveAudioPlayerRegistry.shared.savePosition(for: card.uniqueKey, seconds: currentTime)
        let pos = Int(currentTime)
        let dur = Int(duration)
        Task(priority: .utility) {
            await client.reportProgress(card: card, positionSec: pos, durationSec: dur)
        }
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
                } else if item.status == .readyToPlay && isActive && !isPaused {
                    stallRetryTask?.cancel()
                    hasFirstFrame = true
                    isLoading = false
                    try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .moviePlayback, options: [])
                    try? AVAudioSession.sharedInstance().setActive(true)
                    ActiveAudioPlayerRegistry.shared.claim(player)
                    player.isMuted = false
                    player.volume = 1.0
                    if isLiveSession {
                        player.playImmediately(atRate: 1.0)
                    } else {
                        player.play()
                        player.rate = playbackRate
                    }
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
                    stallRetryTask?.cancel()
                    isLoading = false
                    withAnimation(.easeOut(duration: 0.15)) {
                        hasFirstFrame = true
                    }
                }
                // Notify Douyin Watched + persistent local deduper once watched >= 1.5s
                if !hasReportedWatched && isActive && time.seconds >= 1.5 {
                    hasReportedWatched = true
                    RecommendDeduper.shared.markSeen(card.uniqueKey)
                    let pos = Int(time.seconds)
                    let dur = Int(duration)
                    Task(priority: .utility) {
                        await client.reportProgress(card: card, positionSec: pos, durationSec: dur)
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
            if autoNextEpisode, let eps = session?.episodes, currentEpisodeIndex + 1 < eps.count, isActive {
                let nextIdx = currentEpisodeIndex + 1
                currentEpisodeIndex = nextIdx
                Task { await loadPlaySession(episodeIndex: nextIdx, qualityOverride: activeQuality, forceRefresh: true) }
            } else if autoLoop && isActive {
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
                ActiveAudioPlayerRegistry.shared.claim(player)
                player.play()
                if !isLiveSession {
                    player.rate = playbackRate
                }
            }
        }
    }

    private func clearObservers() {
        stallRetryTask?.cancel()
        stallRetryTask = nil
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
            ActiveAudioPlayerRegistry.shared.claim(player)
            player.isMuted = false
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
            verifyRetryInFlight = false
        } catch {
            commentError = error.localizedDescription
            if card.source == "douyin" && error.localizedDescription.contains("验证") {
                pendingVerifyReplyCommentID = nil
                verifyPath = "/aweme/v1/web/comment/list/?device_platform=webapp&aid=6383&channel=channel_pc_web&aweme_id=\(card.id)&cursor=0&count=20&item_type=0&insert_ids=&whale_cut_token=&cut_version=1&rcFT="
                if !verifyRetryInFlight {
                    verifyRetryInFlight = true
                    showComments = false
                    Task {
                        try? await Task.sleep(nanoseconds: 280_000_000)
                        showLoginForVerify = true
                    }
                } else {
                    verifyRetryInFlight = false
                }
            }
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

    private func toggleReplies(for comment: Comment) {
        var st = replyThreads[comment.id] ?? ReplyThreadState()
        st.expanded.toggle()
        replyThreads[comment.id] = st
        if st.expanded && st.items.isEmpty && !st.isLoading {
            Task { await loadMoreReplies(for: comment.id) }
        }
    }

    private func loadMoreReplies(for commentID: String) async {
        var st = replyThreads[commentID] ?? ReplyThreadState(expanded: true)
        if st.isLoading { return }
        st.isLoading = true
        st.expanded = true
        replyThreads[commentID] = st

        do {
            let page = try await client.commentReplies(
                mode: card.source,
                videoId: card.id,
                commentId: commentID,
                cursor: st.cursor
            )
            let incoming = page.items ?? []
            let seen = Set(st.items.map(\.id))
            let fresh = incoming.filter { !seen.contains($0.id) }
            st.items.append(contentsOf: fresh)
            st.cursor = page.nextCursor ?? ""
            st.hasMore = ((page.hasMore ?? false) || !st.cursor.isEmpty) && !fresh.isEmpty
            verifyRetryInFlight = false
            if st.items.isEmpty {
                st.expanded = false
                postNotice = "暂无可显示的回复"
            } else {
                postNotice = nil
            }
        } catch {
            if st.items.isEmpty {
                st.expanded = false
            }
            if card.source == "douyin" && error.localizedDescription.contains("验证") {
                pendingVerifyReplyCommentID = commentID
                verifyPath = "/aweme/v1/web/comment/list/reply/?device_platform=webapp&aid=6383&channel=channel_pc_web&item_id=\(card.id)&comment_id=\(commentID)&cut_version=1&cursor=0&count=20&item_type=0"
                if !verifyRetryInFlight {
                    verifyRetryInFlight = true
                    postNotice = "正在自动唤起抖音官方验证（验证过一次后将自动通过并返回）…"
                    showComments = false
                    Task {
                        try? await Task.sleep(nanoseconds: 280_000_000)
                        showLoginForVerify = true
                    }
                } else {
                    verifyRetryInFlight = false
                    postNotice = "验证已同步，抖音暂未返回回复，请稍后点「展开」再试"
                }
            } else {
                postNotice = "加载回复失败：\(error.localizedDescription)"
            }
            st.hasMore = false
        }
        st.isLoading = false
        replyThreads[commentID] = st
    }

    private func commentPicsStrip(_ pics: [CommentPic]) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(Array(pics.enumerated()), id: \.offset) { idx, pic in
                    let raw = pic.thumb.isEmpty ? pic.full : pic.thumb
                    let isAnim = (pic.animated == true) || raw.lowercased().contains(".gif")
                    let hasLive = !(pic.liveVideo ?? "").isEmpty
                    Button {
                        previewCommentGallery = CommentPicGallery(pics: pics, initialIndex: idx)
                    } label: {
                        Color.white.opacity(0.08)
                            .frame(width: 84, height: 84)
                            .overlay {
                                if isAnim {
                                    AnimatedImageView(urlString: raw, contentMode: .scaleAspectFill, maxPixelSize: 220)
                                } else {
                                    AsyncImage(url: URL(string: raw)) { phase in
                                        if case .success(let image) = phase {
                                            image.resizable().scaledToFill()
                                        } else {
                                            ProgressView().controlSize(.mini).tint(.white.opacity(0.6))
                                        }
                                    }
                                }
                            }
                            .overlay(alignment: .topLeading) {
                                if hasLive {
                                    HStack(spacing: 2) {
                                        Image(systemName: "livephoto")
                                            .font(.system(size: 8, weight: .bold))
                                        Text("实况")
                                            .font(.system(size: 8, weight: .bold))
                                    }
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 5)
                                    .padding(.vertical, 2)
                                    .background(Color.black.opacity(0.62), in: Capsule())
                                    .padding(4)
                                } else if isAnim {
                                    Text("动图")
                                        .font(.system(size: 8, weight: .bold))
                                        .foregroundStyle(.white)
                                        .padding(.horizontal, 5)
                                        .padding(.vertical, 2)
                                        .background(Color.black.opacity(0.62), in: Capsule())
                                        .padding(4)
                                }
                            }
                            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                    .strokeBorder(Color.white.opacity(0.14), lineWidth: 0.5)
                            )
                    }
                    .buttonStyle(.borderless)
                }
            }
            .padding(.vertical, 2)
        }
    }

    private func renderDouyinEmojis(_ raw: String) -> String {
        guard raw.contains("[") else { return raw }
        let table: [String: String] = [
            "[捂脸]": "🤦", "[捂脸哭]": "🤦‍♂️😭", "[呲牙]": "😁", "[赞]": "👍",
            "[黑脸]": "🌚", "[翻白眼]": "🙄", "[撇嘴]": "😒", "[抓狂]": "😫",
            "[强]": "👍", "[赞同]": "👍", "[笑哭]": "😂", "[破涕为笑]": "😂",
            "[流泪]": "😭", "[泪奔]": "😭", "[大哭]": "😭", "[比心]": "🫶",
            "[爱心]": "❤️", "[送心]": "💖", "[心碎]": "💔", "[玫瑰]": "🌹",
            "[色]": "😍", "[调皮]": "😜", "[奸笑]": "😏", "[偷笑]": "🤭",
            "[大笑]": "😄", "[微笑]": "🙂", "[憨笑]": "😄", "[鼓掌]": "👏",
            "[666]": "🤙", "[钱]": "💰", "[火]": "🔥", "[狗头]": "🐶",
            "[惊呆]": "😲", "[惊讶]": "😮", "[发怒]": "😡", "[抱抱]": "🤗",
            "[思考]": "🤔", "[疑问]": "❓", "[害羞]": "😳", "[吐舌]": "😛",
            "[酷拽]": "😎", "[机智]": "🤓", "[灵机一动]": "💡", "[来看我]": "👀",
            "[一起加油]": "💪", "[加油]": "💪", "[耶]": "✌️", "[舔屏]": "🤤",
            "[撇嘴]": "😒", "[可爱]": "🥰", "[石化]": "🗿", "[吃瓜]": "🍉",
            "[翻白眼]": "🙄", "[ok]": "👌", "[OK]": "👌", "[拳头]": "✊",
            "[握手]": "🤝", "[太阳]": "☀️", "[月亮]": "🌙", "[蛋糕]": "🎂",
            "[礼物]": "🎁", "[烟花]": "🎆", "[庆祝]": "🎉", "[祈祷]": "🙏",
            "[泣不成声]": "😭", "[尬笑]": "😅", "[汗]": "😓", "[晕]": "😵",
            "[酷]": "😎", "[亲亲]": "😘", "[飞吻]": "😘", "[坏笑]": "😈",
            "[呆无辜]": "🥺", "[委屈]": "🥺", "[震惊]": "😱", "[吐血]": "🤮"
        ]
        var result = raw
        for (token, emoji) in table {
            if result.contains(token) {
                result = result.replacingOccurrences(of: token, with: emoji)
            }
        }
        return result
    }

    private func toggleCommentLike(_ c: Comment, isReply: Bool) {
        let willLike = !likedCommentIDs.contains(c.id)
        if willLike {
            likedCommentIDs.insert(c.id)
            commentLikeDelta[c.id, default: 0] += 1
        } else {
            likedCommentIDs.remove(c.id)
            commentLikeDelta[c.id, default: 0] -= 1
        }
        triggerHaptic(.light)
        Task {
            do {
                try await client.likeComment(
                    mode: card.source,
                    videoId: card.id,
                    commentId: c.id,
                    isReply: isReply,
                    on: willLike
                )
            } catch {
                postNotice = error.localizedDescription
            }
        }
    }

    private func submitComment() async {
        let text = commentDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        postingComment = true
        postNotice = nil
        defer { postingComment = false }
        let parent = replyParentID
        let replyToReply = (replyTarget?.id != nil && replyTarget?.id != parent) ? (replyTarget?.id ?? "") : ""
        do {
            let posted = try await client.postComment(
                mode: card.source,
                videoId: card.id,
                text: text,
                replyId: parent,
                replyToReplyId: replyToReply
            )
            commentDraft = ""
            if parent.isEmpty {
                comments.insert(posted, at: 0)
            } else {
                var st = replyThreads[parent] ?? ReplyThreadState(expanded: true)
                st.expanded = true
                st.items.insert(posted, at: 0)
                replyThreads[parent] = st
            }
            replyTarget = nil
            replyParentID = ""
            triggerHaptic(.medium)
        } catch {
            postNotice = "发送失败：\(error.localizedDescription)"
        }
    }

    private func selectSubtitle(_ sub: SubtitleTrack) async {
        activeSubtitleID = sub.id
        do {
            let raw = try await client.fetchSubtitleText(urlString: sub.url)
            let parsed = SubtitleParser.parse(raw)
            subtitleCues = parsed
            showTempNotice(parsed.isEmpty ? "字幕加载为空" : "已启用字幕：\(sub.label)")
        } catch {
            subtitleCues = []
            showTempNotice("字幕加载失败")
        }
    }

    private func triggerBiliTriple() {
        triggerHaptic(.heavy)
        showTempNotice("正在执行 B站一键三连…")
        Task {
            let aid = card.authorId ?? ""
            try? await client.interact(source: "bili", id: card.id, authorId: aid, action: "like", on: true)
            try? await client.interact(source: "bili", id: card.id, authorId: aid, action: "coin", on: true)
            try? await client.interact(source: "bili", id: card.id, authorId: aid, action: "collect", on: true)
            await MainActor.run {
                session?.actions.liked = true
                session?.actions.collected = true
                showTempNotice("B站一键三连成功！")
            }
        }
    }

    private func setSleepTimer(minutes: Int) {
        sleepTimerTask?.cancel()
        sleepTimerTask = nil
        sleepMinutesRemaining = minutes
        guard minutes > 0 else {
            showTempNotice("已取消定时关闭")
            return
        }
        showTempNotice("将在 \(minutes) 分钟后自动暂停播放")
        sleepTimerTask = Task {
            var left = minutes
            while left > 0 && !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 60_000_000_000)
                if Task.isCancelled { return }
                left -= 1
                await MainActor.run {
                    sleepMinutesRemaining = left
                    if left == 0 {
                        player.pause()
                        isPaused = true
                        showTempNotice("定时关闭已到，已暂停播放")
                    }
                }
            }
        }
    }

    private func updateNowPlayingInfo(session: PlaySession) {
        var info: [String: Any] = [
            MPMediaItemPropertyTitle: session.title,
            MPMediaItemPropertyArtist: session.author ?? card.author ?? "XoDouyin",
            MPNowPlayingInfoPropertyPlaybackRate: isPaused ? 0.0 : Double(playbackRate),
            MPNowPlayingInfoPropertyIsLiveStream: session.isLive
        ]
        if !session.isLive && session.durationSec > 0 {
            info[MPMediaItemPropertyPlaybackDuration] = Double(session.durationSec)
            info[MPNowPlayingInfoPropertyElapsedPlaybackTime] = currentTime
        }
        MPNowPlayingInfoCenter.default().nowPlayingInfo = info
    }

    private func publicShareURL() -> URL? {
        let id = card.id
        switch card.source {
        case "douyin":
            if id.hasPrefix("live:") {
                let rid = String(id.dropFirst(5))
                return URL(string: "https://live.douyin.com/\(rid)")
            }
            return URL(string: "https://www.douyin.com/video/\(id)")
        case "bili":
            if id.hasPrefix("BV") { return URL(string: "https://www.bilibili.com/video/\(id)") }
            return URL(string: "https://www.bilibili.com/")
        case "youtube":
            return URL(string: "https://www.youtube.com/watch?v=\(id)")
        case "tiktok":
            return URL(string: "https://www.tiktok.com/@/video/\(id)")
        case "hongguo":
            return URL(string: "https://hongguoduanju.com/")
        default:
            if let s = session, !s.streamUrl.contains("127.0.0.1"), let u = URL(string: s.streamUrl) {
                return u
            }
            return nil
        }
    }

    private func presentNativeShare() {
        let title = session?.title ?? card.title
        let author = session?.author ?? card.author ?? ""
        var items: [Any] = []
        let caption = author.isEmpty ? title : "\(title) - @\(author)"
        if !caption.isEmpty { items.append(caption) }
        if let url = publicShareURL() { items.append(url) }
        guard !items.isEmpty else {
            showTempNotice("当前内容暂不支持分享")
            return
        }
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        let rootVC = scenes
            .first(where: { $0.activationState == .foregroundActive })?
            .windows
            .first(where: { $0.isKeyWindow })?
            .rootViewController
            ?? scenes.flatMap(\.windows).first?.rootViewController
        var topVC = rootVC
        while let presented = topVC?.presentedViewController {
            topVC = presented
        }
        if let topVC {
            let av = UIActivityViewController(activityItems: items, applicationActivities: nil)
            if let pop = av.popoverPresentationController {
                pop.sourceView = topVC.view
                pop.sourceRect = CGRect(x: topVC.view.bounds.midX, y: topVC.view.bounds.midY, width: 1, height: 1)
                pop.permittedArrowDirections = []
            }
            topVC.present(av, animated: true)
        } else {
            shareItems = items
            showShareSheet = true
        }
    }

    private func formatCount(_ n: Int64) -> String {
        if n <= 0 { return "" }
        if n >= 10_000 { return String(format: "%.1f万", Double(n) / 10_000.0) }
        return "\(n)"
    }
}
