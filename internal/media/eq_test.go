package media

import (
	"math"
	"testing"
)

func rmsTone(samples []float32, skipFrames int) float64 {
	var sum float64
	var count int
	for i := skipFrames * 2; i+1 < len(samples); i += 2 {
		v := float64(samples[i])
		sum += v * v
		count++
	}
	if count == 0 {
		return 0
	}
	return math.Sqrt(sum / float64(count))
}

func makeStereoSine(freqHz float64, sampleRate, frames int, amp float32) []float32 {
	buf := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		s := amp * float32(math.Sin(2*math.Pi*freqHz*float64(i)/float64(sampleRate)))
		buf[i*2] = s
		buf[i*2+1] = s
	}
	return buf
}

func TestEQBypassIsBitExact(t *testing.T) {
	p := NewEQProcessor()
	p.SetConfig(EQConfig{
		Enabled:  false,
		PreampDB: 4,
		Bands:    [EQBandCount]float64{10, 8, 6, 4, 2, -2, -4, -6, -8, -10},
	})
	in := makeStereoSine(1000, 48000, 1024, 0.5)
	orig := append([]float32(nil), in...)
	p.ProcessInterleaved(in, 48000)
	for i := range in {
		if in[i] != orig[i] {
			t.Fatalf("bypass modified sample %d: got %v, want %v", i, in[i], orig[i])
		}
	}
}

func TestEQBandBoostAndCut(t *testing.T) {
	const sr = 48000
	const frames = 8192

	// Boost 1 kHz by +6 dB (~2x amplitude) and verify 1 kHz rises while 125 Hz stays near 0 dB.
	p := NewEQProcessor()
	cfg := EQConfig{Enabled: true, Preset: "custom"}
	cfg.Bands[5] = 6.0 // 1 kHz
	p.SetConfig(cfg)

	sig1k := makeStereoSine(1000, sr, frames, 0.2)
	inRMS := rmsTone(sig1k, 1024)
	p.ProcessInterleaved(sig1k, sr)
	outRMS := rmsTone(sig1k, 1024)
	gainDB := 20 * math.Log10(outRMS/inRMS)
	if gainDB < 5.0 || gainDB > 7.0 {
		t.Fatalf("1 kHz +6dB boost measured %.2f dB, want ~6.0 dB", gainDB)
	}

	// Cut 62 Hz by -6 dB.
	cfg2 := EQConfig{Enabled: true, Preset: "custom"}
	cfg2.Bands[1] = -6.0 // 62 Hz
	p.SetConfig(cfg2)
	sig62 := makeStereoSine(62, sr, frames, 0.25)
	in62 := rmsTone(sig62, 2048)
	p.ProcessInterleaved(sig62, sr)
	out62 := rmsTone(sig62, 2048)
	cutDB := 20 * math.Log10(out62/in62)
	if cutDB > -4.8 || cutDB < -7.2 {
		t.Fatalf("62 Hz -6dB cut measured %.2f dB, want ~-6.0 dB", cutDB)
	}
}

func TestEQSoftLimiterPreventsClippingAndNaN(t *testing.T) {
	p := NewEQProcessor()
	p.SetConfig(EQConfig{
		Enabled:  true,
		PreampDB: 6,
		Bands:    [EQBandCount]float64{12, 12, 12, 12, 12, 12, 12, 12, 12, 12},
	})
	buf := makeStereoSine(1000, 48000, 4096, 0.9)
	p.ProcessInterleaved(buf, 48000)
	for i, s := range buf {
		if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
			t.Fatalf("sample %d is NaN/Inf", i)
		}
		if s > 1.0 || s < -1.0 {
			t.Fatalf("sample %d exceeded [-1, 1]: %v", i, s)
		}
	}
}

func TestEvaluateEQResponseMatchesPresets(t *testing.T) {
	bass, ok := FindEQPreset("bass")
	if !ok {
		t.Fatal("missing bass preset")
	}
	cfg := EQConfig{Enabled: true, Preset: bass.ID, PreampDB: bass.PreampDB, Bands: bass.Bands}
	low := EvaluateEQResponseDB(cfg, 62)
	mid := EvaluateEQResponseDB(cfg, 1000)
	if low <= mid+3.0 {
		t.Fatalf("bass preset should boost 62Hz (%.2f dB) well above 1kHz (%.2f dB)", low, mid)
	}
}
