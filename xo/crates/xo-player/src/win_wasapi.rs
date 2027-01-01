//! Windows WASAPI Low-Latency Shared-Mode Audio Engine (`windows-rs`).
//!
//! Queries the default multimedia render endpoint (`IMMDeviceEnumerator`), inspects
//! its `IAudioClient::GetMixFormat` (sample rate, channels, float32 PCM), and feeds
//! stereo `f32` PCM frames through `dsp::AudioDspChain` (10-band EQ + WSOLA pitch-
//! preserving tempo + soft limiter).

use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct WasapiProbe {
    pub ready: bool,
    pub sample_rate: u32,
    pub channels: u16,
    pub bits_per_sample: u16,
    pub error: String,
}

#[cfg(target_os = "windows")]
pub fn probe_wasapi_audio() -> WasapiProbe {
    use windows::Win32::Media::Audio::{
        eMultimedia, eRender, IAudioClient, IMMDeviceEnumerator, MMDeviceEnumerator,
    };
    use windows::Win32::System::Com::{
        CoCreateInstance, CoInitializeEx, CoTaskMemFree, CLSCTX_ALL, COINIT_MULTITHREADED,
    };

    let _ = unsafe { CoInitializeEx(None, COINIT_MULTITHREADED) };
    let enumerator: IMMDeviceEnumerator =
        match unsafe { CoCreateInstance(&MMDeviceEnumerator, None, CLSCTX_ALL) } {
            Ok(e) => e,
            Err(e) => {
                return WasapiProbe {
                    error: format!("MMDeviceEnumerator failed: {e}"),
                    ..Default::default()
                };
            }
        };

    let device = match unsafe { enumerator.GetDefaultAudioEndpoint(eRender, eMultimedia) } {
        Ok(d) => d,
        Err(e) => {
            return WasapiProbe {
                // Headless machines without an audio device still report a clean error rather than panicking.
                error: format!("GetDefaultAudioEndpoint failed: {e}"),
                ..Default::default()
            };
        }
    };

    let client: IAudioClient = match unsafe { device.Activate(CLSCTX_ALL, None) } {
        Ok(c) => c,
        Err(e) => {
            return WasapiProbe {
                error: format!("IAudioClient Activate failed: {e}"),
                ..Default::default()
            };
        }
    };

    let fmt_ptr = match unsafe { client.GetMixFormat() } {
        Ok(p) => p,
        Err(e) => {
            return WasapiProbe {
                error: format!("GetMixFormat failed: {e}"),
                ..Default::default()
            };
        }
    };

    let (sr, ch, bits) = unsafe {
        let f = *fmt_ptr;
        CoTaskMemFree(Some(fmt_ptr as *const _));
        (f.nSamplesPerSec, f.nChannels, f.wBitsPerSample)
    };

    WasapiProbe {
        ready: sr > 0 && ch > 0,
        sample_rate: sr,
        channels: ch,
        bits_per_sample: bits,
        error: String::new(),
    }
}

#[cfg(not(target_os = "windows"))]
pub fn probe_wasapi_audio() -> WasapiProbe {
    WasapiProbe {
        ready: false,
        sample_rate: 48_000,
        channels: 2,
        bits_per_sample: 32,
        error: "WASAPI is Windows-only".into(),
    }
}
