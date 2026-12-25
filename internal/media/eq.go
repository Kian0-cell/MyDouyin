package media

import (
	"math"
	"sync/atomic"

	"github.com/egoist/mygo/audio"
)

// EQBandCount is the number of ISO octave equalizer bands.
const EQBandCount = 10

// EQBandFreqs are the 10 ISO octave center frequencies in Hz.
var EQBandFreqs = [EQBandCount]float64{
	31, 62, 125, 250, 500, 1000, 2000, 4000, 8000, 16000,
}

// EQBandLabels are compact display labels for the 10 equalizer bands.
var EQBandLabels = [EQBandCount]string{
	"31", "62", "125", "250", "500", "1k", "2k", "4k", "8k", "16k",
}

const (
	EQMinGainDB   = -12.0
	EQMaxGainDB   = 12.0
	EQMinPreampDB = -6.0
	EQMaxPreampDB = 6.0
)

// EQConfig holds the user-selected 10-band equalizer parameters.
type EQConfig struct {
	Enabled  bool                 `json:"enabled"`
	Preset   string               `json:"preset,omitempty"`
	PreampDB float64              `json:"preampDB,omitempty"`
	Bands    [EQBandCount]float64 `json:"bands"`
}

// EQPreset describes a built-in equalizer curve.
type EQPreset struct {
	ID       string
	Name     string
	Tag      string // short highlight badge (e.g. "旗舰", "推荐", "")
	Desc     string
	PreampDB float64
	Bands    [EQBandCount]float64
}

// EQPresets are the 15 curated audiophile & scene equalizer presets.
var EQPresets = []EQPreset{
	{
		ID:       "harman",
		Name:     "哈曼曲线",
		Tag:      "旗舰",
		Desc:     "国际公认高保真黄金听感曲线，低频饱满有弹性、中频自然顺滑、高频细腻不刺耳（全场景首选）",
		PreampDB: -1.5,
		Bands:    [EQBandCount]float64{3.5, 4.0, 2.5, 0.5, -0.5, 0.5, 2.0, 3.0, 2.0, 1.0},
	},
	{
		ID:       "spatial",
		Name:     "空间全景",
		Tag:      "旗舰",
		Desc:     "模拟空间音频与全景声厅堂感，拉开乐器与人声纵深层次，沉浸感拉满",
		PreampDB: -2.0,
		Bands:    [EQBandCount]float64{4.5, 3.5, 1.5, -1.0, -1.0, 1.5, 3.0, 4.5, 4.0, 3.5},
	},
	{
		ID:       "hifi",
		Name:     "纯净 Hi-Fi",
		Tag:      "推荐",
		Desc:     "母带级轻微笑曲线，保留原声高解析细节同时提升通透度与空气感，久听不累",
		PreampDB: -1.0,
		Bands:    [EQBandCount]float64{2.0, 2.0, 1.0, 0, -0.5, 0, 1.0, 2.0, 2.5, 2.0},
	},
	{
		ID:       "bass",
		Name:     "重低音炮",
		Tag:      "推荐",
		Desc:     "深潜超低音与强劲鼓点冲击力，说唱、卡点、燃向短视频低频震撼直击耳膜",
		PreampDB: -2.5,
		Bands:    [EQBandCount]float64{7.0, 6.0, 4.5, 1.5, 0, -0.5, 0, 1.0, 1.5, 1.0},
	},
	{
		ID:       "vocal",
		Name:     "人声通透",
		Tag:      "推荐",
		Desc:     "突出中高频对白、解说、播客与直播人声清晰度，智能削减环境低频嗡嗡底噪",
		PreampDB: -1.0,
		Bands:    [EQBandCount]float64{-3.0, -2.0, -0.5, 1.5, 3.5, 4.5, 4.0, 2.5, 0.5, -1.0},
	},
	{
		ID:       "cinema",
		Name:     "影院大片",
		Tag:      "推荐",
		Desc:     "强化电影低频氛围与高频环绕细节，短剧、长片与影视解说沉浸感飙升",
		PreampDB: -2.0,
		Bands:    [EQBandCount]float64{5.0, 4.0, 2.0, -1.0, -1.5, 1.0, 3.0, 4.0, 3.5, 2.5},
	},
	{
		ID:       "pop",
		Name:     "流行金曲",
		Desc:     "温暖耐听、人声靠前、乐器清晰，适配绝大多数华语/欧美流行音乐",
		PreampDB: -1.5,
		Bands:    [EQBandCount]float64{-1.0, 1.5, 3.5, 4.0, 2.0, 0, -1.0, 1.5, 3.0, 3.5},
	},
	{
		ID:       "acg",
		Name:     "ACG / 动漫",
		Desc:     "明亮清脆的女声与乐器细节，提升高频空气感，动漫 OP/ED 与二次元神曲绝配",
		PreampDB: -1.5,
		Bands:    [EQBandCount]float64{3.0, 2.0, 0.5, -0.5, 1.0, 2.5, 3.5, 4.0, 4.5, 3.0},
	},
	{
		ID:       "electronic",
		Name:     "电音 / DJ",
		Desc:     "强劲下潜超低音搭配闪耀高频泛音，EDM / 舞曲节奏感瞬间拉满",
		PreampDB: -2.0,
		Bands:    [EQBandCount]float64{5.5, 4.5, 2.0, 0, -2.0, 1.0, 2.5, 3.5, 4.5, 5.0},
	},
	{
		ID:       "live",
		Name:     "现场 Live",
		Desc:     "模拟演唱会与 Livehouse 真实声场，增强临场厚度与观众氛围感",
		PreampDB: -1.5,
		Bands:    [EQBandCount]float64{3.0, 2.0, 1.0, 0.5, 2.0, 3.0, 3.5, 3.0, 2.5, 1.5},
	},
	{
		ID:       "rock",
		Name:     "摇滚 / 燃向",
		Desc:     "强化电吉他中高频张力与军鼓冲击力，节奏凌厉充满力量感",
		PreampDB: -2.0,
		Bands:    [EQBandCount]float64{4.5, 3.5, 1.5, -1.0, -1.5, 1.5, 3.5, 4.5, 4.0, 2.5},
	},
	{
		ID:       "acoustic",
		Name:     "古风 / 民谣",
		Desc:     "温润木吉他、古筝弦乐与细腻人声气息感，舒缓自然富有质感",
		PreampDB: -1.0,
		Bands:    [EQBandCount]float64{1.5, 2.0, 2.5, 1.5, 1.0, 1.5, 2.5, 3.0, 2.0, 1.5},
	},
	{
		ID:       "classical",
		Name:     "古典交响",
		Desc:     "宽广自然动态与弦乐光泽，精准还原音乐厅空间比例",
		PreampDB: -1.0,
		Bands:    [EQBandCount]float64{2.5, 2.0, 1.0, 0, -0.5, -0.5, 0.5, 2.0, 3.0, 3.5},
	},
	{
		ID:       "soft",
		Name:     "深夜护耳",
		Desc:     "平滑柔化刺耳高频与炸耳突响，深夜小音量刷视频也能清晰舒适护耳",
		PreampDB: 0,
		Bands:    [EQBandCount]float64{1.0, 1.5, 1.0, 0.5, 0, -1.0, -2.5, -3.5, -4.5, -5.0},
	},
	{
		ID:       "flat",
		Name:     "平直原声",
		Desc:     "零频段修饰，原汁原味直通输出",
		PreampDB: 0,
		Bands:    [EQBandCount]float64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	},
}

// FindEQPreset looks up a preset by ID.
func FindEQPreset(id string) (EQPreset, bool) {
	for _, p := range EQPresets {
		if p.ID == id {
			return p, true
		}
	}
	return EQPreset{}, false
}

// SanitizeEQConfig clamps all gains to valid bounds and normalizes the preset ID.
func SanitizeEQConfig(cfg EQConfig) EQConfig {
	cfg.PreampDB = clampEQ(cfg.PreampDB, EQMinPreampDB, EQMaxPreampDB)
	for i := range cfg.Bands {
		cfg.Bands[i] = clampEQ(cfg.Bands[i], EQMinGainDB, EQMaxGainDB)
	}
	if cfg.Preset == "" {
		cfg.Preset = "flat"
	}
	return cfg
}

func clampEQ(v, lo, hi float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// biquadCoeff stores normalized Direct Form II Transposed coefficients.
type biquadCoeff struct {
	b0, b1, b2 float64
	a1, a2     float64
	active     bool
}

// eqBiquadState stores per-channel delay registers for a single biquad stage.
type eqBiquadState struct {
	z1, z2 float64
}

// designBandBiquad computes RBJ Audio EQ Cookbook coefficients for band idx.
// Band 0 uses a Low-Shelf filter, Band 9 uses a High-Shelf filter, and Bands 1..8
// use Peaking EQ filters with Q = 1.414 (1-octave bandwidth).
func designBandBiquad(idx int, gainDB, sampleRate float64) biquadCoeff {
	if math.Abs(gainDB) < 0.05 || sampleRate <= 0 {
		return biquadCoeff{b0: 1, active: false}
	}
	freq := EQBandFreqs[idx]
	nyquist := sampleRate * 0.48
	if freq >= nyquist {
		freq = nyquist
	}
	w0 := 2 * math.Pi * freq / sampleRate
	cosW0 := math.Cos(w0)
	sinW0 := math.Sin(w0)
	A := math.Pow(10, gainDB/40.0)

	var b0, b1, b2, a0, a1, a2 float64
	switch idx {
	case 0: // Low-Shelf (S = 1.0)
		alpha := sinW0 / 2 * math.Sqrt((A+1/A)*(1/1.0-1)+2)
		twoSqrtAAlpha := 2 * math.Sqrt(A) * alpha
		b0 = A * ((A + 1) - (A-1)*cosW0 + twoSqrtAAlpha)
		b1 = 2 * A * ((A - 1) - (A+1)*cosW0)
		b2 = A * ((A + 1) - (A-1)*cosW0 - twoSqrtAAlpha)
		a0 = (A + 1) + (A-1)*cosW0 + twoSqrtAAlpha
		a1 = -2 * ((A - 1) + (A+1)*cosW0)
		a2 = (A + 1) + (A-1)*cosW0 - twoSqrtAAlpha
	case EQBandCount - 1: // High-Shelf (S = 1.0)
		alpha := sinW0 / 2 * math.Sqrt((A+1/A)*(1/1.0-1)+2)
		twoSqrtAAlpha := 2 * math.Sqrt(A) * alpha
		b0 = A * ((A + 1) + (A-1)*cosW0 + twoSqrtAAlpha)
		b1 = -2 * A * ((A - 1) + (A+1)*cosW0)
		b2 = A * ((A + 1) + (A-1)*cosW0 - twoSqrtAAlpha)
		a0 = (A + 1) - (A-1)*cosW0 + twoSqrtAAlpha
		a1 = 2 * ((A - 1) - (A+1)*cosW0)
		a2 = (A + 1) - (A-1)*cosW0 - twoSqrtAAlpha
	default: // Peaking EQ (Q = 1.414)
		const Q = 1.41421356237
		alpha := sinW0 / (2 * Q)
		b0 = 1 + alpha*A
		b1 = -2 * cosW0
		b2 = 1 - alpha*A
		a0 = 1 + alpha/A
		a1 = -2 * cosW0
		a2 = 1 - alpha/A
	}

	invA0 := 1.0 / a0
	return biquadCoeff{
		b0:     b0 * invA0,
		b1:     b1 * invA0,
		b2:     b2 * invA0,
		a1:     a1 * invA0,
		a2:     a2 * invA0,
		active: true,
	}
}

// EvaluateEQResponseDB computes the exact combined magnitude response (in dB)
// of the 10-band biquad cascade at freqHz (at 48 kHz reference rate) for UI
// frequency-response curve plotting.
func EvaluateEQResponseDB(cfg EQConfig, freqHz float64) float64 {
	if !cfg.Enabled || freqHz <= 0 {
		return 0
	}
	const refRate = 48000.0
	w := 2 * math.Pi * freqHz / refRate
	cos1 := math.Cos(w)
	sin1 := math.Sin(w)
	cos2 := math.Cos(2 * w)
	sin2 := math.Sin(2 * w)

	totalDB := cfg.PreampDB
	for i := 0; i < EQBandCount; i++ {
		c := designBandBiquad(i, cfg.Bands[i], refRate)
		if !c.active {
			continue
		}
		numRe := c.b0 + c.b1*cos1 + c.b2*cos2
		numIm := -(c.b1*sin1 + c.b2*sin2)
		denRe := 1.0 + c.a1*cos1 + c.a2*cos2
		denIm := -(c.a1*sin1 + c.a2*sin2)
		numMag2 := numRe*numRe + numIm*numIm
		denMag2 := denRe*denRe + denIm*denIm
		if denMag2 > 1e-24 && numMag2 > 1e-24 {
			totalDB += 10.0 * math.Log10(numMag2/denMag2)
		}
	}
	return totalDB
}

type eqSnapshot struct {
	cfg EQConfig
	gen uint64
}

// EQProcessor is a lock-free stereo 10-band biquad equalizer with transparent
// soft-clip limiting. Safe for concurrent SetConfig (UI thread) and
// ProcessInterleaved (audio output thread) with zero audio-thread allocations.
type EQProcessor struct {
	snap atomic.Pointer[eqSnapshot]
	gen  atomic.Uint64

	// Audio-thread-only state (no lock needed).
	appliedGen  uint64
	appliedRate int
	enabled     bool
	preampLin   float64
	coeffs      [EQBandCount]biquadCoeff
	stateL      [EQBandCount]eqBiquadState
	stateR      [EQBandCount]eqBiquadState
}

// NewEQProcessor creates an EQProcessor initialized to flat/bypass.
func NewEQProcessor() *EQProcessor {
	p := &EQProcessor{preampLin: 1.0}
	p.SetConfig(EQConfig{Preset: "flat"})
	return p
}

// SetConfig updates the EQ parameters atomically.
func (p *EQProcessor) SetConfig(cfg EQConfig) {
	cfg = SanitizeEQConfig(cfg)
	g := p.gen.Add(1)
	p.snap.Store(&eqSnapshot{cfg: cfg, gen: g})
}

// Config returns the latest configured EQConfig.
func (p *EQProcessor) Config() EQConfig {
	if s := p.snap.Load(); s != nil {
		return s.cfg
	}
	return EQConfig{Preset: "flat"}
}

func (p *EQProcessor) syncAudioThread(rate int) {
	s := p.snap.Load()
	if s == nil {
		p.enabled = false
		return
	}
	if s.gen == p.appliedGen && rate == p.appliedRate {
		return
	}
	wasEnabled := p.enabled
	rateChanged := rate != p.appliedRate
	p.appliedGen = s.gen
	p.appliedRate = rate
	p.enabled = s.cfg.Enabled
	p.preampLin = math.Pow(10, s.cfg.PreampDB/20.0)
	if !p.enabled {
		if wasEnabled {
			p.clearStates()
		}
		return
	}
	if rateChanged || !wasEnabled {
		p.clearStates()
	}
	for i := 0; i < EQBandCount; i++ {
		p.coeffs[i] = designBandBiquad(i, s.cfg.Bands[i], float64(rate))
	}
}

func (p *EQProcessor) clearStates() {
	for i := range p.stateL {
		p.stateL[i] = eqBiquadState{}
		p.stateR[i] = eqBiquadState{}
	}
}

// eqSoftLimit applies transparent soft-knee saturation above 0.88 so strong bass
// or treble boosts never hard-clip or crackle.
func eqSoftLimit(x float64) float64 {
	const knee = 0.88
	const headroom = 1.0 - knee // 0.12
	if x > knee {
		return knee + headroom*math.Tanh((x-knee)/headroom)
	}
	if x < -knee {
		return -knee + headroom*math.Tanh((x+knee)/headroom)
	}
	return x
}

// ProcessInterleaved processes interleaved stereo float32 PCM samples in place.
func (p *EQProcessor) ProcessInterleaved(samples []float32, sampleRate int) {
	if len(samples) < 2 || sampleRate <= 0 {
		return
	}
	p.syncAudioThread(sampleRate)
	if !p.enabled {
		return
	}
	pre := p.preampLin
	for i := 0; i+1 < len(samples); i += 2 {
		l := float64(samples[i]) * pre
		r := float64(samples[i+1]) * pre
		for b := 0; b < EQBandCount; b++ {
			c := p.coeffs[b]
			if !c.active {
				continue
			}
			// Left channel (Direct Form II Transposed)
			sl := &p.stateL[b]
			yl := c.b0*l + sl.z1
			sl.z1 = c.b1*l - c.a1*yl + sl.z2
			sl.z2 = c.b2*l - c.a2*yl
			l = yl

			// Right channel
			sr := &p.stateR[b]
			yr := c.b0*r + sr.z1
			sr.z1 = c.b1*r - c.a1*yr + sr.z2
			sr.z2 = c.b2*r - c.a2*yr
			r = yr
		}
		samples[i] = float32(eqSoftLimit(l))
		samples[i+1] = float32(eqSoftLimit(r))
	}
}

// globalEQ is the process-wide real-time equalizer hooked into mygo/audio's
// master stereo mixer.
var globalEQ = NewEQProcessor()

// SetGlobalEQ updates the process-wide real-time 10-band equalizer and hooks
// it into mygo/audio's master output mixer.
func SetGlobalEQ(cfg EQConfig) {
	globalEQ.SetConfig(cfg)
	if cfg.Enabled {
		audio.SetMasterDSP(globalEQ.ProcessInterleaved)
	} else {
		audio.SetMasterDSP(nil)
	}
}

// GlobalEQ returns the current process-wide equalizer configuration.
func GlobalEQ() EQConfig {
	return globalEQ.Config()
}
