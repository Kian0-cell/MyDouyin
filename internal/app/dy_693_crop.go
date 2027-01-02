package app

import (
	"image"
	"time"

	"douyin/internal/media"
	"douyin/internal/xo"
	"github.com/egoist/mygo/ui"
)

// Scan from each edge against its own background color. A logo can occupy
// up to an eighth of a line. Two consecutive changed lines end a bar.
func detectContentBounds(img *image.RGBA) image.Rectangle {
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	if min(w, h) < 24 {
		return r
	}
	bar := func(vertical, reverse bool) int {
		depth, span := h, w
		if vertical {
			depth, span = w, h
		}
		pixel := func(d, s int) int {
			if reverse {
				d = depth - 1 - d
			}
			if vertical {
				d, s = s, d
			}
			return d*img.Stride + s*4
		}
		base := pixel(0, span/2)
		step, across := (depth+255)/256, (span+95)/96
		changed := false
		for d := 0; d < depth; d += step {
			different := 0
			for s := 0; s < span; s += across {
				i := pixel(d, s)
				for k := range 3 {
					delta := int(img.Pix[i+k]) - int(img.Pix[base+k])
					if delta < -16 || delta > 16 {
						different++
						break
					}
				}
			}
			active := different*across*8 > span
			if changed && active {
				if d-step < max(2, depth/50) {
					return 0
				}
				return d - step
			}
			changed = active
		}
		return 0
	}
	box := r
	box.Min.X += bar(true, false)
	box.Max.X -= bar(true, true)
	box.Min.Y += bar(false, false)
	box.Max.Y -= bar(false, true)
	if box.Dx()*4 < w || box.Dy()*4 < h || box.Dx()*box.Dy()*8 < w*h {
		return r
	}
	return box
}

type dyCropState struct {
	player                   videoPlayer
	next                     time.Time
	pending                  <-chan *image.RGBA
	frame, active, candidate image.Rectangle
}

func (s *dyCropState) observe(img *image.RGBA) {
	if img == nil || img.Bounds().Empty() {
		return
	}
	if img.Bounds() != s.frame {
		s.frame, s.active, s.candidate = img.Bounds(), img.Bounds(), image.Rectangle{}
	}
	box := detectContentBounds(img)
	near := func(b image.Rectangle) bool {
		margin := max(1, min(s.frame.Dx(), s.frame.Dy())/64)
		return !b.Empty() && box.In(b.Inset(-margin)) && b.In(box.Inset(-margin))
	}
	switch {
	case near(s.active):
		s.candidate = image.Rectangle{}
	case near(s.candidate):
		s.active, s.candidate = box, image.Rectangle{}
	default:
		s.candidate = box
	}
}

func (s *dyCropState) sample(c *ui.Context, vp videoPlayer) bool {
	if s.pending != nil {
		select {
		case img := <-s.pending:
			s.pending = nil
			s.observe(img)
		default:
			c.After(50 * time.Millisecond)
			return true
		}
	}
	if c.Now().Before(s.next) {
		c.After(s.next.Sub(c.Now()))
		return true
	}
	s.next = c.Now().Add(1200 * time.Millisecond)
	p, ok := vp.(*streamPlayer)
	if !ok {
		return false
	}
	if src, ok := p.engine.(*media.SourcePlayer); ok {
		s.observe(src.CurrentImage())
		c.After(s.next.Sub(c.Now()))
		return true
	}
	reader, ok := any(p.live).(interface{ SampleFrame() *image.RGBA })
	if !ok || p.live == nil {
		return false
	}
	// Switching players or leaving smart mode discards this channel. A late
	// AVPlayer sample can neither block nor alter the next video's framing.
	result := make(chan *image.RGBA, 1)
	s.pending = result
	go func() { result <- reader.SampleFrame() }()
	c.After(50 * time.Millisecond)
	return true
}

func (a *app) renderSmartCrop(c *ui.Context, vp videoPlayer, viewport ui.Element, radius float32) bool {
	st := a.dyZoom()
	s := st.crop
	if s.player != vp {
		*s = dyCropState{player: vp}
	}
	if !s.sample(c, vp) {
		a.resetVideoZoom()
		a.toast = tl("当前播放器不支持智能去黑边，请手动缩放")
		return false
	}
	st.zoom, st.panX, st.panY = 1, 0, 0
	if s.active == s.frame || !viewport.Valid() {
		return false
	}
	stage := viewport.LayoutBounds()
	w, h := vp.Size()
	if min(stage.W, stage.H) <= 0 || min(w, h) <= 0 {
		return false
	}
	box, size := s.active.Sub(s.frame.Min), s.frame.Size()
	o := a.videoRotation.of(vp) // the box as the picture shows: mirrored, then turned
	if o.flipH {
		box = image.Rect(size.X-box.Max.X, box.Min.Y, size.X-box.Min.X, box.Max.Y)
	}
	if o.flipV {
		box = image.Rect(box.Min.X, size.Y-box.Max.Y, box.Max.X, size.Y-box.Min.Y)
	}
	for range o.turns {
		box = image.Rect(size.Y-box.Max.Y, box.Min.X, size.Y-box.Min.Y, box.Max.X)
		size.X, size.Y = size.Y, size.X
		w, h = h, w
	}
	// Fit the content, then clip the full-size video to it. Even when one
	// dimension has spare room, encoded gray margins must stay invisible.
	fw, fh := float32(w), float32(h)
	sx, sy := fw/float32(size.X), fh/float32(size.Y)
	cw, ch := float32(box.Dx())*sx, float32(box.Dy())*sy
	scale := min(stage.W/cw, stage.H/ch)
	left, top := float32(box.Min.X)*sx, float32(box.Min.Y)*sy
	st.zoom = scale / min(stage.W/fw, stage.H/fh)
	st.panX, st.panY = ((fw-cw)/2-left)*scale, ((fh-ch)/2-top)*scale
	clip := ui.Box(c.Key("dy-crop")).Absolute().Clip().PassThrough().
		Left((stage.W-cw*scale)/2).Top((stage.H-ch*scale)/2).Size(cw*scale, ch*scale)
	clip.Children(func() {
		a.mainVideo.videoFit(c, vp, ui.Contain, clip, radius).Fit(ui.Contain).
			Absolute().Left(-left*scale).Top(-top*scale).Size(fw*scale, fh*scale)
	})
	return true
}

// renderAutoLandscapeCrop automatically detects and removes baked-in black/gray
// bars on landscape videos when Smart Borderless 4.0 (smart_full / force_cover)
// is active and no side sheet is open. Portrait videos are strictly untouched.
// Always uses uniform aspect-locked scaling (0% stretching) and silently falls
// back to normal ui.Cover when no baked-in bars exist or sampling is unavailable.
func (a *app) renderAutoLandscapeCrop(c *ui.Context, vp videoPlayer, viewport ui.Element, radius float32) bool {
	mode := a.borderlessMode()
	if (mode != borderlessSmartFull && mode != borderlessForceCover) || a.sidePanelCoversStage() {
		return false
	}
	if !viewport.Valid() || vp == nil {
		return false
	}
	w, h := vp.Size()
	// Strictly never alter portrait or square videos!
	if w <= 0 || h <= 0 || h >= w {
		return false
	}
	stage := viewport.Bounds()
	if stage.W <= 0 || stage.H <= 0 {
		stage = viewport.LayoutBounds()
	}
	if stage.W <= 0 || stage.H <= 0 || stage.W <= stage.H {
		return false
	}

	s := &a.autoCrop
	if s.player != vp {
		*s = dyCropState{player: vp}
	}
	// Sample quietly at a gentle 2.0s cadence (zero toast if backend cannot sample).
	if s.pending != nil {
		select {
		case img := <-s.pending:
			s.pending = nil
			s.observe(img)
		default:
			c.After(80 * time.Millisecond)
		}
	} else if !c.Now().Before(s.next) {
		s.next = c.Now().Add(2000 * time.Millisecond)
		if p, ok := vp.(*streamPlayer); ok {
			if src, ok := p.engine.(*media.SourcePlayer); ok {
				s.observe(src.CurrentImage())
			} else if reader, ok := any(p.live).(interface{ SampleFrame() *image.RGBA }); ok && p.live != nil {
				result := make(chan *image.RGBA, 1)
				s.pending = result
				go func() { result <- reader.SampleFrame() }()
				c.After(80 * time.Millisecond)
			}
		}
	}

	if s.active.Empty() || s.active == s.frame {
		return false
	}
	box, size := s.active.Sub(s.frame.Min), s.frame.Size()
	if size.X <= 0 || size.Y <= 0 {
		return false
	}
	// Only activate when real baked-in bars account for >= 4% along width or height.
	barWFrac := float32(size.X-box.Dx()) / float32(size.X)
	barHFrac := float32(size.Y-box.Dy()) / float32(size.Y)
	if barWFrac < 0.04 && barHFrac < 0.04 {
		return false
	}

	o := a.videoRotation.of(vp)
	if o.flipH {
		box = image.Rect(size.X-box.Max.X, box.Min.Y, size.X-box.Min.X, box.Max.Y)
	}
	if o.flipV {
		box = image.Rect(box.Min.X, size.Y-box.Max.Y, box.Max.X, size.Y-box.Min.Y)
	}
	for range o.turns {
		box = image.Rect(size.Y-box.Max.Y, box.Min.X, size.Y-box.Min.Y, box.Max.X)
		size.X, size.Y = size.Y, size.X
		w, h = h, w
	}
	fw, fh := float32(w), float32(h)
	sx, sy := fw/float32(size.X), fh/float32(size.Y)
	cw, ch := float32(box.Dx())*sx, float32(box.Dy())*sy
	if cw <= 0 || ch <= 0 || ch >= cw {
		return false
	}
	baseScale := min(stage.W/fw, stage.H/fh)
	fitScale := min(stage.W/cw, stage.H/ch)
	coverScale := max(stage.W/cw, stage.H/ch)
	// Trim baked-in black bars cleanly. In smart_full, avoid cropping top/bottom
	// content by using non-linear GPU panorama (xo.SetSmartWarp) when remaining
	// gap <= 1.25; in force_cover, zoom uniformly edge-to-edge.
	targetScaleX, targetScaleY := fitScale, fitScale
	if mode == borderlessForceCover {
		targetScaleX, targetScaleY = coverScale, coverScale
	} else if mode == borderlessSmartFull && fitScale > 0 && coverScale/fitScale <= 1.25 {
		targetScaleX = stage.W / cw
		targetScaleY = stage.H / ch
	}
	targetRelX, targetRelY := float32(1), float32(1)
	if baseScale > 0 {
		targetRelX = targetScaleX / baseScale
		targetRelY = targetScaleY / baseScale
	}
	anim := ui.Animation{Duration: 260 * time.Millisecond, Ease: smoothstep}
	animRelX := viewport.AnimateTo("sbf-rw", targetRelX, anim)
	animRelY := viewport.AnimateTo("sbf-rh", targetRelY, anim)
	scaleX, scaleY := baseScale*animRelX, baseScale*animRelY
	warpX, warpY := float32(1), float32(1)
	if scaleY > 0 && scaleX > scaleY*1.001 {
		warpX = scaleX / scaleY
	} else if scaleX > 0 && scaleY > scaleX*1.001 {
		warpY = scaleY / scaleX
	}
	xo.SetSmartWarp(warpX, warpY)

	left, top := float32(box.Min.X)*sx, float32(box.Min.Y)*sy
	tx := float32(1)
	if targetRelX > 1.001 {
		tx = max(0, min(1, (animRelX-1)/(targetRelX-1)))
	}
	ty := float32(1)
	if targetRelY > 1.001 {
		ty = max(0, min(1, (animRelY-1)/(targetRelY-1)))
	}
	clipW, clipH := cw*scaleX, ch*scaleY
	fullW, fullH := fw*scaleX, fh*scaleY
	oxContain := (stage.W - fullW) / 2
	oyContain := (stage.H - fullH) / 2
	oxCrop := (stage.W-clipW)/2 - left*scaleX
	oyCrop := (stage.H-clipH)/2 - top*scaleY
	ox := oxContain + (oxCrop-oxContain)*tx
	oy := oyContain + (oyCrop-oyContain)*ty
	clip := ui.Box(c.Key("dy-auto-crop")).Absolute().Top(0).Left(0).Size(stage.W, stage.H).Clip().PassThrough()
	clip.Children(func() {
		a.mainVideo.videoFit(c, vp, ui.FillBox, clip, radius).Fit(ui.FillBox).
			Absolute().Left(ox).Top(oy).Size(fullW, fullH)
	})
	return true
}
