//! Smooth-Compatible Windows System Media Transport Controls (`windows-rs`).
//!
//! Pushes playback status, title, artist, AND high-resolution PNG brand logo /
//! cover artwork via `InMemoryRandomAccessStream` + `RandomAccessStreamReference`
//! so `fursonek/smooth` and the Windows media flyout display XoDouyin's crisp
//! logo instead of the fallback "X" glyph.

use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SmtcUpdateRequest {
    pub title: String,
    #[serde(default)]
    pub artist: String,
    #[serde(default)]
    pub playing: bool,
    #[serde(default)]
    pub artwork_mode: String, // "logo" | "mode_logo" | "cover"
    #[serde(default)]
    pub artwork_png_base64: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SmtcProbe {
    pub ready: bool,
    pub smooth_compatible: bool,
    pub error: String,
}

#[cfg(target_os = "windows")]
pub fn probe_smtc() -> SmtcProbe {
    use windows::Media::Playback::MediaPlayer;
    use windows::Win32::System::WinRT::{RoInitialize, RO_INIT_MULTITHREADED};

    let _ = unsafe { RoInitialize(RO_INIT_MULTITHREADED) };
    match MediaPlayer::new() {
        Ok(player) => match player.SystemMediaTransportControls() {
            Ok(_) => SmtcProbe {
                ready: true,
                smooth_compatible: true,
                error: String::new(),
            },
            Err(e) => SmtcProbe {
                ready: false,
                smooth_compatible: false,
                error: format!("SMTC handle unavailable: {e}"),
            },
        },
        Err(e) => SmtcProbe {
            ready: false,
            smooth_compatible: false,
            error: format!("WinRT MediaPlayer unavailable: {e}"),
        },
    }
}

#[cfg(target_os = "windows")]
pub fn push_smtc_update(req: &SmtcUpdateRequest) -> Result<(), String> {
    use base64::Engine;
    use windows::core::HSTRING;
    use windows::Media::Playback::MediaPlayer;
    use windows::Media::{MediaPlaybackStatus, MediaPlaybackType};
    use windows::Storage::Streams::{
        DataWriter, InMemoryRandomAccessStream, RandomAccessStreamReference,
    };
    use windows::Win32::System::WinRT::{RoInitialize, RO_INIT_MULTITHREADED};

    let _ = unsafe { RoInitialize(RO_INIT_MULTITHREADED) };
    let player = MediaPlayer::new().map_err(|e| format!("MediaPlayer::new: {e}"))?;
    let smtc = player
        .SystemMediaTransportControls()
        .map_err(|e| format!("SMTC: {e}"))?;
    let _ = smtc.SetIsEnabled(true);
    let _ = smtc.SetIsPlayEnabled(true);
    let _ = smtc.SetIsPauseEnabled(true);
    let _ = smtc.SetIsNextEnabled(true);
    let _ = smtc.SetIsPreviousEnabled(true);
    let _ = smtc.SetPlaybackStatus(if req.playing {
        MediaPlaybackStatus::Playing
    } else {
        MediaPlaybackStatus::Paused
    });

    let updater = smtc
        .DisplayUpdater()
        .map_err(|e| format!("DisplayUpdater: {e}"))?;
    let _ = updater.SetType(MediaPlaybackType::Video);
    if let Ok(vp) = updater.VideoProperties() {
        let _ = vp.SetTitle(&HSTRING::from(req.title.as_str()));
        let _ = vp.SetSubtitle(&HSTRING::from(req.artist.as_str()));
    }
    if let Ok(mp) = updater.MusicProperties() {
        let _ = mp.SetTitle(&HSTRING::from(req.title.as_str()));
        let _ = mp.SetArtist(&HSTRING::from(req.artist.as_str()));
    }

    if !req.artwork_png_base64.trim().is_empty() {
        if let Ok(png_bytes) = base64::engine::general_purpose::STANDARD
            .decode(req.artwork_png_base64.trim())
        {
            if !png_bytes.is_empty() {
                if let Ok(stream) = InMemoryRandomAccessStream::new() {
                    if let Ok(writer) = DataWriter::CreateDataWriter(&stream) {
                        if writer.WriteBytes(&png_bytes).is_ok() {
                            if let Ok(op) = writer.StoreAsync() {
                                let _ = op.get();
                            }
                            if let Ok(op) = writer.FlushAsync() {
                                let _ = op.get();
                            }
                            let _ = writer.DetachStream();
                            let _ = stream.Seek(0);
                            if let Ok(thumb) = RandomAccessStreamReference::CreateFromStream(&stream)
                            {
                                let _ = updater.SetThumbnail(&thumb);
                            }
                        }
                    }
                }
            }
        }
    }

    updater.Update().map_err(|e| format!("SMTC Update: {e}"))?;
    Ok(())
}

#[cfg(not(target_os = "windows"))]
pub fn probe_smtc() -> SmtcProbe {
    SmtcProbe {
        ready: false,
        smooth_compatible: false,
        error: "Windows SMTC is Windows-only".into(),
    }
}

#[cfg(not(target_os = "windows"))]
pub fn push_smtc_update(_req: &SmtcUpdateRequest) -> Result<(), String> {
    Err("Windows SMTC is Windows-only".into())
}
