//! Pure-Rust real-time Audio DSP pipeline for `xo-player`:
//! - **10-Band ISO Parametric Equalizer** (31, 62, 125, 250, 500, 1k, 2k, 4k, 8k, 16k Hz)
//!   using Direct Form II Transposed RBJ peaking biquads, aligned with Desktop Go presets.
//! - **WSOLA Pitch-Preserving Time-Scale Modifier (变速不变调)** supporting `0.25x..4.0x`
//!   stereo interleaved `f32` PCM without vocal pitch distortion.
//! - **Soft Headroom Limiter (`tanh`)** preventing clipping under heavy EQ / volume boost.

use std::f64::consts::PI;

use serde::{Deserialize, Serialize};

pub const EQ_BAND_COUNT: usize = 10;
pub const EQ_BAND_FREQS: [f64; EQ_BAND_COUNT] = [
    31.0, 62.0, 125.0, 250.0, 500.0, 1000.0, 2000.0, 4000.0, 8000.0, 16000.0,
];
pub const EQ_MIN_GAIN_DB: f64 = -12.0;
pub const EQ_MAX_GAIN_DB: f64 = 12.0;
pub const EQ_MIN_PREAMP_DB: f64 = -6.0;
pub const EQ_MAX_PREAMP_DB: f64 = 6.0;
const EQ_DEFAULT_Q: f64 = 1.4142135623730951; // 1-octave ISO Q

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
#[serde(rename_all = "camelCase")]
pub struct EqConfig {
    pub enabled: bool,
    #[serde(default)]
    pub preset: String,
    #[serde(default)]
    pub preamp_db: f64,
    #[serde(default)]
    pub bands: [f64; EQ_BAND_COUNT],
}

impl Default for EqConfig {
    fn default() -> Self {
        Self {
            enabled: false,
            preset: "flat".into(),
            preamp_db: 0.0,
            bands: [0.0; EQ_BAND_COUNT],
        }
    }
}

/// Resolves a curated Desktop EQ preset by ID (`harman`, `spatial`, `hifi`, `bass`, `vocal`, `cinema`, `pop`, `acg`, `electronic`, `live`).
pub fn preset_by_id(id: &str) -> Option<EqConfig> {
    let (preamp, bands) = match id.trim().to_ascii_lowercase().as_str() {
        "harman" => (-1.5, [3.5, 4.0, 2.5, 0.5, -0.5, 0.5, 2.0, 3.0, 2.0, 1.0]),
        "spatial" => (-2.0, [4.5, 3.5, 1.5, -1.0, -1.0, 1.5, 3.0, 4.5, 4.0, 3.5]),
        "hifi" => (-1.0, [2.0, 2.0, 1.0, 0.0, -0.5, 0.0, 1.0, 2.0, 2.5, 2.0]),
        "bass" => (-2.5, [7.0, 6.0, 4.5, 1.5, 0.0, -0.5, 0.0, 1.0, 1.5, 1.0]),
        "vocal" => (-1.0, [-3.0, -2.0, -0.5, 1.5, 3.5, 4.5, 4.0, 2.5, 0.5, -1.0]),
        "cinema" => (-2.0, [5.0, 4.0, 2.0, -1.0, -1.5, 1.0, 3.0, 4.0, 3.5, 2.5]),
        "pop" => (-1.5, [-1.0, 1.5, 3.5, 4.0, 2.0, 0.0, -1.0, 1.5, 3.0, 3.5]),
        "acg" => (-1.5, [3.0, 2.0, 0.5, -0.5, 1.0, 2.5, 3.5, 4.0, 4.5, 3.0]),
        "electronic" => (-2.0, [5.5, 4.5, 2.0, 0.0, -2.0, 1.0, 2.5, 3.5, 4.5, 5.0]),
        "live" => (-1.5, [2.5, 3.0, 1.5, 0.5, -0.5, 1.0, 2.5, 3.0, 2.5, 1.5]),
        "flat" => (0.0, [0.0; EQ_BAND_COUNT]),
        _ => return None,
    };
    Some(EqConfig {
        enabled: id != "flat",
        preset: id.to_string(),
        preamp_db: preamp,
        bands,
    })
}

#[derive(Debug, Clone, Copy)]
struct BiquadCoeffs {
    b0: f64,
    b1: f64,
    b2: f64,
    a1: f64,
    a2: f64,
}

impl BiquadCoeffs {
    fn unity() -> Self {
        Self {
            b0: 1.0,
            b1: 0.0,
            b2: 0.0,
            a1: 0.0,
            a2: 0.0,
        }
    }

    fn peaking(sample_rate: f64, freq: f64, q: f64, gain_db: f64) -> Self {
        if gain_db.abs() < 1e-4 || freq <= 0.0 || freq >= sample_rate * 0.48 {
            return Self::unity();
        }
        let a = 10.0_f64.powf(gain_db / 40.0);
        let omega = 2.0 * PI * freq / sample_rate;
        let sin_w = omega.sin();
        let cos_w = omega.cos();
        let alpha = sin_w / (2.0 * q);

        let b0 = 1.0 + alpha * a;
        let b1 = -2.0 * cos_w;
        let b2 = 1.0 - alpha * a;
        let a0 = 1.0 + alpha / a;
        let a1 = -2.0 * cos_w;
        let a2 = 1.0 - alpha / a;

        Self {
            b0: b0 / a0,
            b1: b1 / a0,
            b2: b2 / a0,
            a1: a1 / a0,
            a2: a2 / a0,
        }
    }
}

#[derive(Debug, Clone, Copy, Default)]
struct BiquadState {
    z1: f64,
    z2: f64,
}

impl BiquadState {
    #[inline]
    fn tick(&mut self, x: f64, c: &BiquadCoeffs) -> f64 {
        let y = c.b0 * x + self.z1;
        self.z1 = c.b1 * x - c.a1 * y + self.z2;
        self.z2 = c.b2 * x - c.a2 * y;
        y
    }
}

/// 10-Band Stereo/Multi-Channel Parametric Equalizer with preamp & soft headroom limiter.
pub struct TenBandEq {
    sample_rate: f64,
    channels: usize,
    cfg: EqConfig,
    preamp_lin: f64,
    coeffs: [BiquadCoeffs; EQ_BAND_COUNT],
    states: Vec<[BiquadState; EQ_BAND_COUNT]>,
}

impl TenBandEq {
    pub fn new(sample_rate: u32, channels: usize, cfg: EqConfig) -> Self {
        let ch = channels.clamp(1, 8);
        let mut eq = Self {
            sample_rate: (sample_rate.max(8000)) as f64,
            channels: ch,
            cfg: EqConfig::default(),
            preamp_lin: 1.0,
            coeffs: [BiquadCoeffs::unity(); EQ_BAND_COUNT],
            states: vec![[BiquadState::default(); EQ_BAND_COUNT]; ch],
        };
        eq.set_config(cfg);
        eq
    }

    pub fn set_config(&mut self, mut cfg: EqConfig) {
        cfg.preamp_db = cfg.preamp_db.clamp(EQ_MIN_PREAMP_DB, EQ_MAX_PREAMP_DB);
        for g in &mut cfg.bands {
            *g = g.clamp(EQ_MIN_GAIN_DB, EQ_MAX_GAIN_DB);
        }
        self.preamp_lin = 10.0_f64.powf(cfg.preamp_db / 20.0);
        for (i, &freq) in EQ_BAND_FREQS.iter().enumerate() {
            self.coeffs[i] = BiquadCoeffs::peaking(self.sample_rate, freq, EQ_DEFAULT_Q, cfg.bands[i]);
        }
        self.cfg = cfg;
    }

    pub fn config(&self) -> &EqConfig {
        &self.cfg
    }

    pub fn reset(&mut self) {
        for ch in &mut self.states {
            for st in ch.iter_mut() {
                *st = BiquadState::default();
            }
        }
    }

    /// Processes interleaved `f32` PCM samples in-place, applying 10-band EQ + volume boost + soft limiter.
    pub fn process_in_place(&mut self, interleaved: &mut [f32], volume_gain: f32) {
        let gain = volume_gain.clamp(0.0, 4.0) as f64;
        if !self.cfg.enabled {
            if (gain - 1.0).abs() < 1e-5 {
                return;
            }
            for s in interleaved.iter_mut() {
                *s = soft_limit((*s as f64) * gain) as f32;
            }
            return;
        }
        let ch_count = self.channels;
        let total_gain = self.preamp_lin * gain;
        for frame in interleaved.chunks_exact_mut(ch_count) {
            for (ch, sample) in frame.iter_mut().enumerate() {
                let mut x = (*sample as f64) * total_gain;
                let st = &mut self.states[ch];
                for band in 0..EQ_BAND_COUNT {
                    x = st[band].tick(x, &self.coeffs[band]);
                }
                *sample = soft_limit(x) as f32;
            }
        }
    }
}

#[inline]
fn soft_limit(x: f64) -> f64 {
    if x.abs() <= 0.92 {
        x
    } else {
        let sign = x.signum();
        let excess = x.abs() - 0.92;
        sign * (0.92 + 0.08 * (excess / 0.08).tanh())
    }
}

/// WSOLA (Waveform Similarity Overlap-Add) pitch-preserving time-scale processor (`0.25x..4.0x`).
///
/// Preserves natural voice pitch across speed changes by aligning overlapping Hann-windowed
/// frames using maximum normalized cross-correlation before synthesis overlap-add.
pub struct WsolaTempo {
    channels: usize,
    tempo: f64,
    win_len: usize,
    hop_out: usize,
    search_radius: usize,
    window: Vec<f32>,
    input_buf: Vec<f32>,
    overlap_buf: Vec<f32>,
}

impl WsolaTempo {
    pub fn new(sample_rate: u32, channels: usize, tempo: f64) -> Self {
        let ch = channels.clamp(1, 8);
        // 40 ms analysis window, 20 ms synthesis hop, 10 ms similarity search radius.
        let win_len = ((sample_rate as usize) * 40 / 1000).max(256) & !1;
        let hop_out = win_len / 2;
        let search_radius = (win_len / 4).max(32);
        let window: Vec<f32> = (0..win_len)
            .map(|i| {
                let phase = (i as f64) / (win_len as f64);
                (0.5 * (1.0 - (2.0 * PI * phase).cos())) as f32
            })
            .collect();
        Self {
            channels: ch,
            tempo: tempo.clamp(0.25, 4.0),
            win_len,
            hop_out,
            search_radius,
            window,
            input_buf: Vec::new(),
            overlap_buf: vec![0.0; hop_out * ch],
        }
    }

    pub fn set_tempo(&mut self, tempo: f64) {
        self.tempo = tempo.clamp(0.25, 4.0);
    }

    pub fn tempo(&self) -> f64 {
        self.tempo
    }

    pub fn reset(&mut self) {
        self.input_buf.clear();
        self.overlap_buf.fill(0.0);
    }

    /// Feeds interleaved `f32` frames and returns pitch-preserved time-scaled interleaved `f32` frames.
    pub fn process(&mut self, interleaved: &[f32]) -> Vec<f32> {
        if (self.tempo - 1.0).abs() < 1e-3 {
            return interleaved.to_vec();
        }
        self.input_buf.extend_from_slice(interleaved);
        let ch = self.channels;
        let hop_in = ((self.hop_out as f64) * self.tempo).round().max(1.0) as usize;
        let needed_frames = self.win_len + self.search_radius + hop_in;
        let mut out = Vec::new();

        while self.input_buf.len() / ch >= needed_frames {
            let best_offset = self.find_best_offset();
            // Synthesize `hop_out` frames by overlap-adding previous tail + windowed current head.
            for i in 0..self.hop_out {
                let w = self.window[i];
                let src_base = (best_offset + i) * ch;
                let ov_base = i * ch;
                for c in 0..ch {
                    let s = self.overlap_buf[ov_base + c] + self.input_buf[src_base + c] * w;
                    out.push(s);
                }
            }
            // Store windowed second half into `overlap_buf` for the next hop.
            for i in 0..self.hop_out {
                let w = self.window[self.hop_out + i];
                let src_base = (best_offset + self.hop_out + i) * ch;
                let ov_base = i * ch;
                for c in 0..ch {
                    self.overlap_buf[ov_base + c] = self.input_buf[src_base + c] * w;
                }
            }
            // Advance input buffer by `hop_in` frames.
            let drop_samples = hop_in * ch;
            self.input_buf.drain(0..drop_samples);
        }
        out
    }

    fn find_best_offset(&self) -> usize {
        let ch = self.channels;
        let cmp_len = self.hop_out.min(256);
        let mut best_off = 0usize;
        let mut best_corr = f64::NEG_INFINITY;
        // Stride by 2 for fast real-time search with negligible phase impact.
        for off in (0..=self.search_radius).step_by(2) {
            let mut dot = 0.0f64;
            let mut norm_a = 1e-12f64;
            let mut norm_b = 1e-12f64;
            for i in 0..cmp_len {
                let a = self.overlap_buf[i * ch] as f64;
                let b = self.input_buf[(off + i) * ch] as f64;
                dot += a * b;
                norm_a += a * a;
                norm_b += b * b;
            }
            let corr = dot / (norm_a * norm_b).sqrt();
            if corr > best_corr {
                best_corr = corr;
                best_off = off;
            }
        }
        best_off
    }
}

/// Complete real-time audio processing chain combining WSOLA tempo + 10-band EQ + volume limiter.
pub struct AudioDspChain {
    pub eq: TenBandEq,
    pub tempo: WsolaTempo,
    pub volume: f32,
}

impl AudioDspChain {
    pub fn new(sample_rate: u32, channels: usize) -> Self {
        Self {
            eq: TenBandEq::new(sample_rate, channels, EqConfig::default()),
            tempo: WsolaTempo::new(sample_rate, channels, 1.0),
            volume: 1.0,
        }
    }

    pub fn process(&mut self, interleaved: &[f32]) -> Vec<f32> {
        let mut out = self.tempo.process(interleaved);
        self.eq.process_in_place(&mut out, self.volume);
        out
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn rms(samples: &[f32]) -> f64 {
        let sum: f64 = samples.iter().map(|&s| (s as f64) * (s as f64)).sum();
        (sum / samples.len().max(1) as f64).sqrt()
    }

    #[test]
    fn ten_band_eq_boosts_target_1khz_frequency_accurately() {
        let sr = 48_000u32;
        let mut cfg = EqConfig {
            enabled: true,
            preset: "custom".into(),
            preamp_db: 0.0,
            bands: [0.0; EQ_BAND_COUNT],
        };
        cfg.bands[5] = 6.0; // +6 dB at 1000 Hz (~2x amplitude)
        let mut eq = TenBandEq::new(sr, 2, cfg);

        let frames = 4800usize;
        let mut pcm = Vec::with_capacity(frames * 2);
        for i in 0..frames {
            let s = (0.15 * (2.0 * PI * 1000.0 * (i as f64) / (sr as f64)).sin()) as f32;
            pcm.push(s);
            pcm.push(s);
        }
        let before = rms(&pcm[frames..]);
        eq.process_in_place(&mut pcm, 1.0);
        let after = rms(&pcm[frames..]); // measure steady-state second half
        let ratio_db = 20.0 * (after / before).log10();
        assert!(
            (ratio_db - 6.0).abs() < 0.6,
            "expected ~+6.0 dB boost at 1 kHz, got {ratio_db:.2} dB"
        );
    }

    #[test]
    fn wsola_2x_tempo_halves_duration_while_preserving_pitch() {
        let sr = 48_000u32;
        let freq = 440.0;
        let frames = 48_000usize; // 1.0 s of 440 Hz stereo sine
        let mut pcm = Vec::with_capacity(frames * 2);
        for i in 0..frames {
            let s = (0.4 * (2.0 * PI * freq * (i as f64) / (sr as f64)).sin()) as f32;
            pcm.push(s);
            pcm.push(s);
        }

        let mut wsola = WsolaTempo::new(sr, 2, 2.0);
        let out = wsola.process(&pcm);
        let out_frames = out.len() / 2;
        // 1.0 s at 2.0x should yield ~0.46..0.52 s (excluding buffered tail window).
        assert!(
            out_frames > 20_000 && out_frames < 26_000,
            "unexpected 2x WSOLA frame count: {out_frames}"
        );

        // Estimate pitch via positive zero-crossings on left channel: should stay close to 440 Hz, NOT 880 Hz!
        let mut crossings = 0usize;
        let mut prev = 0.0f32;
        for f in 1000..(out_frames - 1000) {
            let cur = out[f * 2];
            if prev <= 0.0 && cur > 0.0 {
                crossings += 1;
            }
            prev = cur;
        }
        let measured_hz = (crossings as f64) * (sr as f64) / ((out_frames - 2000) as f64);
        assert!(
            (measured_hz - 440.0).abs() < 35.0,
            "expected preserved pitch ~440 Hz at 2x speed, measured {measured_hz:.1} Hz"
        );
    }

    #[test]
    fn curated_eq_presets_match_desktop_specs() {
        let harman = preset_by_id("harman").expect("harman preset");
        assert!(harman.enabled);
        assert_eq!(harman.preamp_db, -1.5);
        assert_eq!(harman.bands[0], 3.5);
        assert_eq!(harman.bands[7], 3.0);
    }
}
