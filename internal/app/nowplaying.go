package app

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	_ "golang.org/x/image/webp"

	"douyin/internal/xo"
)

// SMTC / Smooth artwork modes: users can pick XoDouyin's brand logo (default,
// guarantees Smooth and Windows SMTC show our logo instead of a fallback "X"),
// follow the active platform's logo, or display the live video cover with
// instant logo fallback.
const (
	smtcArtLogo     = "logo"
	smtcArtModeLogo = "mode_logo"
	smtcArtCover    = "cover"
)

func normalizeSMTCArtworkMode(m string) string {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case smtcArtModeLogo:
		return smtcArtModeLogo
	case smtcArtCover:
		return smtcArtCover
	default:
		return smtcArtLogo
	}
}

// mediaSession is a player as the system's media controls show and drive it.
type mediaSession struct {
	title, artist, album string
	artworkURL           string // optional video/show cover URL for SMTC / Smooth cover mode
	at, dur              time.Duration // dur is 0 for a live stream, which shows no progress
	rate                 float64
	playing              bool
	toggle               func()
	stop                 func()              // nil where the player has no stop
	step                 func(d int)         // nil without another episode, track or video
	canPrev, canNext     bool                // where step goes
	seek                 func(time.Duration) // nil for a live stream
	swiped               bool                // one of a feed, told once it stays (nowPlayingSettle)
}

// nowPlayingCoverCache keeps the most recently fetched SMTC cover image bytes
// off the UI thread so cover mode upgrades seamlessly without blocking frames.
type nowPlayingCoverCache struct {
	mu       sync.Mutex
	url      string
	bytes    []byte
	fetching string
}

var nowPlayingCoverHTTP = &http.Client{Timeout: 6 * time.Second}

// nowPlayingHost is the subset of *mygo.NowPlayingModule the app uses, which
// a test replaces.
type nowPlayingHost interface {
	Set(mygo.NowPlayingInfo)
	SetPlayback(mygo.PlaybackState, time.Duration)
	Clear()
	OnCommand(func(mygo.MediaCommand, time.Duration)) (off func())
}

// nowPlayingSystem is the host of an app given none: tests keep off the system's.
var nowPlayingSystem nowPlayingHost = mygo.NowPlaying

// nowPlayingShown is what the system was last told, to tell it again only
// what changed: the track's metadata, the state, or a position that jumped.
type nowPlayingShown struct {
	host  nowPlayingHost // nil uses nowPlayingSystem
	off   func()         // the command handler, while the system shows a session
	meta  nowPlayingMeta
	state mygo.PlaybackState
	at    time.Duration // the position as told, at since
	since time.Time
	cover nowPlayingCoverCache

	next   nowPlayingMeta // a swiped feed's video not told yet, showing from nextAt
	nextAt time.Time
}

type nowPlayingMeta struct {
	title, artist, album string
	artworkKey           string
	dur                  time.Duration
	rate                 float64
	commands             mygo.MediaCommand
}

// nowPlayingDrift is how far the position may stray from where the system
// counts it to be before it is told again: a seek, a stall or a reload.
const nowPlayingDrift = 2 * time.Second

// nowPlayingSettle is how long a video swiped to has to stay before the
// system is told of it. Windows passes each on to a Bluetooth speaker, and one
// (天猫精灵 X5) dropped its connection after a few videos (#1613).
const nowPlayingSettle = time.Second

// What the system is told of a track, in bytes of UTF-8. A caption runs to
// thousands, and Windows keeps all of it. Together these fit the 512 bytes of
// one AVRCP packet, so that a speaker need not put the answer together from
// several (#1613).
const (
	nowPlayingTitleMax  = 240
	nowPlayingArtistMax = 90
	nowPlayingAlbumMax  = 60
)

// nowPlayingText is s on one line, without control characters, in limit bytes.
func nowPlayingText(s string, limit int) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, ""), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(s) <= limit {
		return s
	}
	cut := limit - len("…")
	for !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " \u200d\ufe0f") + "…"
}

func (n *nowPlayingShown) hostOrDefault() nowPlayingHost {
	if n.host != nil {
		return n.host
	}
	return nowPlayingSystem
}

// syncNowPlaying tells the system what mediaSession finds, if it changed.
// view runs it each frame; what changes playback while no frame comes, as
// Ximalaya in the tray, runs it too.
func (a *app) syncNowPlaying() {
	if len(a.hostApp().windows) > 0 && a.mediaWindow() != a {
		a.dropNowPlaying()
		return
	}
	n := &a.nowPlaying
	host := n.hostOrDefault()
	if a.systemMediaControlsOff {
		if n.off != nil {
			n.off()
			n.off = nil
			host.Clear()
		}
		return
	}
	s, ok := a.mediaSession()
	if !ok {
		if n.off != nil {
			n.off()
			n.off = nil
			host.Clear()
		}
		return
	}
	state := onOff(s.playing, mygo.PlaybackPlaying, mygo.PlaybackPaused)
	artKey, artBytes := a.nowPlayingArtwork(s)
	meta := nowPlayingMeta{
		title: nowPlayingText(s.title, nowPlayingTitleMax), artist: nowPlayingText(s.artist, nowPlayingArtistMax),
		album: nowPlayingText(s.album, nowPlayingAlbumMax), artworkKey: artKey, dur: s.dur, rate: s.rate, commands: s.commands(),
	}
	now := a.clockNow()
	if n.off == nil || meta == n.meta {
		n.next = nowPlayingMeta{}
	} else if s.swiped {
		if meta != n.next {
			n.next, n.nextAt = meta, now
			time.AfterFunc(nowPlayingSettle, func() { a.postQuiet(a.syncNowPlaying) })
		}
		if now.Sub(n.nextAt) < nowPlayingSettle {
			return
		}
	}
	switch {
	case n.off == nil || meta != n.meta:
		if n.off == nil {
			n.off = host.OnCommand(a.mediaCommand)
		}
		host.Set(mygo.NowPlayingInfo{
			Title: rawStr(meta.title), Artist: meta.artist, Album: meta.album,
			Artwork:  artBytes,
			Duration: s.dur, Position: s.at, Rate: s.rate, State: state, Commands: meta.commands,
		})
		a.mirrorNowPlayingToXoPlayer(meta.title, meta.artist, s.playing, artBytes)
	case state != n.state || n.jumped(s.at, now, runtime.GOOS == "windows"):
		host.SetPlayback(state, s.at)
		if state != n.state {
			a.mirrorNowPlayingToXoPlayer(meta.title, meta.artist, s.playing, artBytes)
		}
	default:
		return
	}
	n.meta, n.state, n.at, n.since = meta, state, s.at, now
}

func (a *app) mirrorNowPlayingToXoPlayer(title, artist string, playing bool, artBytes []byte) {
	if runtime.GOOS != "windows" || !a.xoRustPlayerEnabled() || !xo.Default().Active() {
		return
	}
	mode := normalizeSMTCArtworkMode(a.smtcArtworkMode)
	artCopy := append([]byte(nil), artBytes...)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = xo.Default().PushPlayerSMTC(ctx, title, artist, playing, mode, artCopy)
	}()
}

// nowPlayingModeLogoPNG returns the embedded PNG logo for mode m, always
// falling back to XoDouyin's main logoPNG so SMTC / Smooth never renders "X".
func nowPlayingModeLogoPNG(m appMode) (string, []byte) {
	switch m {
	case modeBili:
		return "mode:bili", biliLogoPNG
	case modeYouTube:
		return "mode:youtube", youtubeLogoPNG
	case modeHongguo:
		return "mode:hongguo", hongguoLogoPNG
	case modeTikTok:
		return "mode:tiktok", tiktokLogoPNG
	case modeTVBox:
		return "mode:tvbox", tvboxLogoPNG
	case modeXimalaya:
		return "mode:ximalaya", ximalayaLogoPNG
	case modeRenren:
		return "mode:renren", renrenLogoPNG
	case modeFanqie:
		return "mode:fanqie", fanqieLogoPNG
	default:
		return "logo:app", logoPNG
	}
}

// nowPlayingArtwork resolves the PNG/JPEG bytes sent to Windows SMTC / Smooth,
// macOS Now Playing, and Linux MPRIS according to the user's chosen artwork mode.
func (a *app) nowPlayingArtwork(s mediaSession) (string, []byte) {
	switch normalizeSMTCArtworkMode(a.smtcArtworkMode) {
	case smtcArtModeLogo:
		return nowPlayingModeLogoPNG(a.mode)
	case smtcArtCover:
		u := strings.TrimSpace(s.artworkURL)
		if u != "" && (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
			cc := &a.nowPlaying.cover
			cc.mu.Lock()
			if cc.url == u && len(cc.bytes) > 0 {
				b := cc.bytes
				cc.mu.Unlock()
				return "cover:" + u, b
			}
			needFetch := cc.fetching != u
			if needFetch {
				cc.fetching = u
			}
			cc.mu.Unlock()
			if needFetch {
				a.fetchNowPlayingCover(u)
			}
		}
		return "logo:app", logoPNG
	default:
		return "logo:app", logoPNG
	}
}

// fetchNowPlayingCover downloads a cover URL off the UI thread and normalizes
// WebP/GIF/other formats to standard PNG so Windows WIC (used by Smooth and
// Windows SMTC) always decodes it cleanly.
func (a *app) fetchNowPlayingCover(u string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", "Mozilla/5.0")
		resp, err := nowPlayingCoverHTTP.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil || len(raw) < 16 {
			return
		}
		out := normalizeSMTCImageBytes(raw)
		if len(out) == 0 {
			return
		}
		cc := &a.nowPlaying.cover
		cc.mu.Lock()
		if cc.fetching == u {
			cc.url = u
			cc.bytes = out
		}
		cc.mu.Unlock()
		a.post(func() {
			if normalizeSMTCArtworkMode(a.smtcArtworkMode) == smtcArtCover {
				a.syncNowPlaying()
			}
		})
	}()
}

// normalizeSMTCImageBytes keeps native PNG/JPEG bytes as-is and transcodes
// WebP/GIF into PNG so Windows WIC & Smooth decode every cover reliably.
func normalizeSMTCImageBytes(raw []byte) []byte {
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return raw
	}
	if len(raw) >= 3 && raw[0] == 0xff && raw[1] == 0xd8 && raw[2] == 0xff {
		return raw
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

func (a *app) setSMTCArtworkMode(mode string) {
	a.smtcArtworkMode = normalizeSMTCArtworkMode(mode)
	a.syncNowPlaying()
	a.syncXoRustPlayer()
}

func (a *app) modeCoverURL() string {
	switch a.mode {
	case modeBili:
		if a.bili != nil && a.bili.player != nil {
			return a.bili.player.video.Cover
		}
	case modeYouTube:
		if a.yt != nil && a.yt.player != nil {
			return a.yt.player.video.Cover
		}
	case modeHongguo:
		if a.hg != nil && a.hg.player != nil {
			return a.hg.player.series.CoverURL
		}
	}
	return ""
}

// counted is where the system counts playback to be now.
func (n *nowPlayingShown) counted(now time.Time) time.Duration {
	if n.state != mygo.PlaybackPlaying {
		return n.at
	}
	return n.at + time.Duration(float64(now.Sub(n.since))*max(n.meta.rate, 0))
}

// jumped is whether playback is at a place the system does not count it to be.
// With loops, a video starting over is none: mygo's SetPlayback writes the
// title again too, which Windows reports as another track even when it is the
// same (5 of 5, Windows 11, 2026-12-26), so a short video told a Bluetooth
// speaker of a new track each time round (#1613).
func (n *nowPlayingShown) jumped(at time.Duration, now time.Time, loops bool) bool {
	if n.meta.dur <= 0 {
		return false
	}
	d := absDuration(at - n.counted(now))
	if loops {
		d %= n.meta.dur
		d = min(d, n.meta.dur-d)
	}
	return d > nowPlayingDrift
}

func absDuration(d time.Duration) time.Duration { return max(d, -d) }

func (s mediaSession) commands() mygo.MediaCommand {
	c := mygo.MediaPlay | mygo.MediaPause
	if s.stop != nil {
		c |= mygo.MediaStop
	}
	if s.step != nil && s.canPrev {
		c |= mygo.MediaPrevious
	}
	if s.step != nil && s.canNext {
		c |= mygo.MediaNext
	}
	if s.seek != nil && s.dur > 0 {
		c |= mygo.MediaSeek
	}
	return c
}

// mediaCommand does a command of the media keys or the system's controls,
// which mygo calls on the main thread, to the session as it is now.
func (a *app) mediaCommand(cmd mygo.MediaCommand, pos time.Duration) {
	if a.systemMediaControlsOff {
		return
	}
	s, ok := a.mediaSession()
	if !ok {
		return
	}
	switch cmd {
	case mygo.MediaPlay, mygo.MediaPause:
		if s.playing == (cmd == mygo.MediaPlay) {
			return
		}
		a.blurResume = nil // the user decided, as 全局播放 / 暂停 does (#531)
		s.toggle()
	case mygo.MediaStop:
		if s.stop == nil {
			return
		}
		s.stop()
	case mygo.MediaNext, mygo.MediaPrevious:
		d := onOff(cmd == mygo.MediaNext, 1, -1)
		if s.step == nil || !onOff(d > 0, s.canNext, s.canPrev) {
			return
		}
		s.step(d)
	case mygo.MediaSeek:
		if s.seek == nil || s.dur <= 0 {
			return
		}
		s.seek(pos)
	default:
		return
	}
	a.syncNowPlaying()
	a.syncFollowAway()
	a.syncAwake()
	a.redraw()
}

// mediaSession is the player the media keys go to, false while none is.
// A video playing in the main pane comes first, then the audiobook, which
// plays on from other modes, then a paused video. 老板键 and 隐身 hide the app, from the system's controls too.
func (a *app) mediaSession() (mediaSession, bool) {
	if a.quitting || a.bossHidden || a.stealth.hidMain {
		return mediaSession{}, false
	}
	video, ok := a.videoSession()
	if ok && video.playing {
		return video, true
	}
	if _, s, ok := a.bookSession(); ok {
		return s, true
	}
	return video, ok
}

// videoSession is the main pane's video player, false while it shows none.
func (a *app) videoSession() (mediaSession, bool) {
	if a.isShortVideo() {
		return a.shortVideoSession()
	}
	shows := a.hgPlaying() || a.biliPlaying() || a.biliLivePlaying() || a.ytPlaying() || a.rrPlaying() ||
		a.tvPlaying() || a.tvLivePlaying() || a.pluginPlaying() || a.mode == modeLive && a.livePlaying()
	if !shows {
		return mediaSession{}, false
	}
	sp, ok := a.playback(a.mode)
	if !ok || sp.toggle == nil {
		return mediaSession{}, false
	}
	album := a.modeTitle(a.mode)
	s := mediaSession{
		title: firstNonEmptyStr(sp.title, album), artist: firstNonEmptyStr(sp.artist, album), album: album,
		artworkURL: a.modeCoverURL(),
		playing: !sp.paused, toggle: sp.toggle, step: sp.step, canPrev: sp.canPrev, canNext: sp.canNext, rate: 1,
	}
	if !sp.live {
		s.at, s.dur, s.seek, s.rate = sp.at, sp.dur, sp.seek, a.rateOf(a.mode)
	}
	return s, true
}

func (a *app) setSystemMediaControls(on bool) {
	a.systemMediaControlsOff = !on
	a.syncNowPlaying()
}

// shortVideoSession is the Douyin or TikTok video showing: the feed's, or
// a search result playing in the single-column list (#744).
func (a *app) shortVideoSession() (mediaSession, bool) {
	if ms, ok := a.dyMusicSession(); ok {
		return ms, true
	}
	s, inline := a.searchInline, a.searchInline != nil
	if !inline {
		s = a.shownVideo()
	}
	if s == nil {
		return mediaSession{}, false
	}
	album := a.modeTitle(a.mode)
	v := s.v
	ms := mediaSession{
		title:      firstNonEmptyStr(strings.Join(strings.Fields(v.Desc), " "), album),
		artist:     firstNonEmptyStr(v.Author, album),
		album:      album,
		artworkURL: v.Cover,
		rate:       1,
		playing:    !a.paused,
		toggle:     a.toggle,
	}
	if v.Live == nil && !v.IsAlbum() {
		ms.at, ms.dur, ms.rate = s.at(), v.Duration, a.rateOf(a.mode)
		ms.seek = func(t time.Duration) { a.seek(s, t) }
	}
	if !inline { // the feed goes on both ways as ↑ and ↓ do, which load more at its ends
		ms.step, ms.canPrev, ms.canNext, ms.swiped = a.step, true, true, true
	}
	return ms, true
}
