//! Zero-AI Native Windows WinRT Hard-Subtitle OCR Engine (`windows-rs`).
//!
//! Uses `Windows::Media::Ocr::OcrEngine` (preferring `zh-Hans-CN` -> `zh-CN` ->
//! user profile languages) directly on RGBA8 frame slices wrapped in a WinRT
//! `SoftwareBitmap` — zero external models, zero subprocesses, < 15 ms per band.

use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct OcrProbe {
    pub ready: bool,
    pub language: String,
    pub error: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct OcrRecognizeRequest {
    pub width: u32,
    pub height: u32,
    pub rgba_base64: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct OcrRecognizeResult {
    pub text: String,
    pub lines: Vec<String>,
    pub language: String,
}

#[cfg(target_os = "windows")]
fn create_best_ocr_engine() -> Result<(windows::Media::Ocr::OcrEngine, String), String> {
    use windows::core::HSTRING;
    use windows::Globalization::Language;
    use windows::Media::Ocr::OcrEngine;
    use windows::Win32::System::WinRT::{RoInitialize, RO_INIT_MULTITHREADED};

    let _ = unsafe { RoInitialize(RO_INIT_MULTITHREADED) };
    for tag in ["zh-Hans-CN", "zh-CN", "en-US"] {
        if let Ok(lang) = Language::CreateLanguage(&HSTRING::from(tag)) {
            if let Ok(engine) = OcrEngine::TryCreateFromLanguage(&lang) {
                return Ok((engine, tag.to_string()));
            }
        }
    }
    let engine = OcrEngine::TryCreateFromUserProfileLanguages()
        .map_err(|e| format!("WinRT OcrEngine unavailable: {e}"))?;
    let lang = engine
        .RecognizerLanguage()
        .and_then(|l| l.LanguageTag())
        .map(|s| s.to_string())
        .unwrap_or_else(|_| "profile".into());
    Ok((engine, lang))
}

#[cfg(target_os = "windows")]
pub fn probe_winrt_ocr() -> OcrProbe {
    match create_best_ocr_engine() {
        Ok((_, lang)) => OcrProbe {
            ready: true,
            language: lang,
            error: String::new(),
        },
        Err(err) => OcrProbe {
            ready: false,
            language: String::new(),
            error: err,
        },
    }
}

#[cfg(target_os = "windows")]
pub fn recognize_rgba8(width: u32, height: u32, rgba: &[u8]) -> Result<OcrRecognizeResult, String> {
    use windows::Graphics::Imaging::{BitmapPixelFormat, SoftwareBitmap};
    use windows::Storage::Streams::DataWriter;

    let expected = (width as usize)
        .checked_mul(height as usize)
        .and_then(|n| n.checked_mul(4))
        .ok_or_else(|| "OCR image dimensions overflow".to_string())?;
    if width == 0 || height == 0 || rgba.len() < expected {
        return Err(format!(
            "invalid RGBA8 buffer: got {} bytes, need {} ({}x{})",
            rgba.len(),
            expected,
            width,
            height
        ));
    }

    let (engine, language) = create_best_ocr_engine()?;
    let writer = DataWriter::new().map_err(|e| format!("DataWriter::new: {e}"))?;
    writer
        .WriteBytes(&rgba[..expected])
        .map_err(|e| format!("WriteBytes: {e}"))?;
    let ibuf = writer
        .DetachBuffer()
        .map_err(|e| format!("DetachBuffer: {e}"))?;
    let bitmap = SoftwareBitmap::CreateCopyFromBuffer(
        &ibuf,
        BitmapPixelFormat::Rgba8,
        width as i32,
        height as i32,
    )
    .map_err(|e| format!("SoftwareBitmap: {e}"))?;

    let op = engine
        .RecognizeAsync(&bitmap)
        .map_err(|e| format!("RecognizeAsync: {e}"))?;
    let res = op.get().map_err(|e| format!("RecognizeAsync get: {e}"))?;

    let mut lines = Vec::new();
    if let Ok(list) = res.Lines() {
        let len = list.Size().unwrap_or(0);
        for i in 0..len {
            if let Ok(line) = list.GetAt(i) {
                if let Ok(txt) = line.Text() {
                    let cleaned = txt.to_string().trim().to_string();
                    if !cleaned.is_empty() {
                        lines.push(cleaned);
                    }
                }
            }
        }
    }
    let text = lines.join("\n");
    Ok(OcrRecognizeResult {
        text,
        lines,
        language,
    })
}

#[cfg(not(target_os = "windows"))]
pub fn probe_winrt_ocr() -> OcrProbe {
    OcrProbe {
        ready: false,
        language: String::new(),
        error: "WinRT OCR is Windows-only".into(),
    }
}

#[cfg(not(target_os = "windows"))]
pub fn recognize_rgba8(
    _width: u32,
    _height: u32,
    _rgba: &[u8],
) -> Result<OcrRecognizeResult, String> {
    Err("WinRT OCR is Windows-only".into())
}
