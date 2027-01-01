//! Native Rust YouTube InnerTube engine (`youtube`):
//! - Live search suggestions (`suggestqueries-clients6.youtube.com`)
//! - InnerTube `/youtubei/v1/search` full video search
//! - InnerTube `/youtubei/v1/player` (ANDROID/WEB client) resolving direct MP4/WebM streams,
//!   4K/2K/1080P/720P quality options, and official subtitle tracks routed through `xo-media`

use std::collections::BTreeMap;
use std::sync::Arc;

use async_trait::async_trait;
use serde_json::{json, Value};
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, DetailResponse, MediaCard, Mode, ModeInfo, PlayRequest, PlaySession,
    QualityOption, SearchResponse, SubtitleTrack, SuggestResponse,
};
use xo_storage::XoStorage;

use crate::{tab, ModeProvider, ProviderResult};

const INNERTUBE_BASE: &str = "https://www.youtube.com/youtubei/v1";

pub struct YouTubeProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
}

impl YouTubeProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        Self { media, storage }
    }

    fn cookie_header(&self) -> Option<String> {
        self.storage
            .vault
            .get(&Mode::YouTube)
            .map(|s| s.cookie_header)
            .filter(|c| !c.trim().is_empty())
    }

    async fn innertube_post(&self, path: &str, body: Value) -> ProviderResult<Value> {
        let url = format!("{INNERTUBE_BASE}/{path}?prettyPrint=false");
        let mut req = self
            .media
            .client()
            .post(&url)
            .header("Origin", "https://www.youtube.com")
            .header("Referer", "https://www.youtube.com/")
            .json(&body);
        if let Some(cookie) = self.cookie_header() {
            req = req.header("Cookie", cookie);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("youtube innertube failed: {e}")))?;
        resp.json::<Value>()
            .await
            .map_err(|e| ApiError::upstream(format!("youtube innertube decode failed: {e}")))
    }

    fn web_context() -> Value {
        json!({
            "client": {
                "clientName": "WEB",
                "clientVersion": "2.20260401.00.00",
                "hl": "zh-CN",
                "gl": "US"
            }
        })
    }

    fn android_context() -> Value {
        json!({
            "client": {
                "clientName": "ANDROID",
                "clientVersion": "19.29.37",
                "androidSdkVersion": 34,
                "hl": "zh-CN",
                "gl": "US"
            }
        })
    }
}

#[async_trait]
impl ModeProvider for YouTubeProvider {
    fn mode(&self) -> Mode {
        Mode::YouTube
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: Mode::YouTube,
            name: "YouTube".into(),
            label: "YouTube".into(),
            group: Some("video".into()),
            accent_color: "#ff0033".into(),
            is_vertical: false,
            ready: true,
            signed_in,
            needs_login: false,
            needs_proxy: true,
            capabilities: vec![
                "feed".into(),
                "search".into(),
                "suggest".into(),
                "detail".into(),
                "play".into(),
                "subtitles".into(),
            ],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        vec![
            tab("home", "首页", "grid"),
            tab("subscriptions", "订阅", "grid"),
            tab("trending", "热门", "grid"),
        ]
    }

    async fn suggest(&self, query: &str) -> ProviderResult<SuggestResponse> {
        let q = query.trim();
        if q.is_empty() {
            return Ok(SuggestResponse {
                query: String::new(),
                words: Vec::new(),
            });
        }
        let encoded: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!(
            "https://suggestqueries-clients6.youtube.com/complete/search?client=youtube&ds=yt&q={encoded}&jsonp=xo"
        );
        let text = self
            .media
            .client()
            .get(&url)
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("youtube suggest failed: {e}")))?
            .text()
            .await
            .map_err(|e| ApiError::upstream(format!("youtube suggest body failed: {e}")))?;

        let words = parse_youtube_jsonp_suggest(&text);
        Ok(SuggestResponse {
            query: q.to_string(),
            words,
        })
    }

    async fn search(&self, query: &str, _cursor: &str) -> ProviderResult<SearchResponse> {
        let q = query.trim();
        let payload = json!({
            "context": Self::web_context(),
            "query": q,
        });
        let v = self.innertube_post("search", payload).await?;
        let mut items = Vec::new();
        collect_video_renderers(&v, &mut items);
        Ok(SearchResponse {
            query: q.to_string(),
            has_more: !items.is_empty(),
            items,
            ..Default::default()
        })
    }

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        let payload = json!({
            "context": Self::android_context(),
            "videoId": id,
            "contentCheckOk": true,
            "racyCheckOk": true,
        });
        let v = self.innertube_post("player", payload).await?;
        let vd = &v["videoDetails"];
        if vd.is_null() {
            return Err(ApiError::not_found(format!("YouTube video {id} not found")));
        }
        let cover = vd["thumbnail"]["thumbnails"]
            .as_array()
            .and_then(|a| a.last())
            .and_then(|t| t["url"].as_str())
            .unwrap_or("")
            .to_string();
        let duration_sec = vd["lengthSeconds"]
            .as_str()
            .and_then(|s| s.parse::<i32>().ok())
            .unwrap_or(0);
        let card = MediaCard {
            source: Mode::YouTube,
            id: id.to_string(),
            title: vd["title"].as_str().unwrap_or("").to_string(),
            author: vd["author"].as_str().unwrap_or("").to_string(),
            author_id: vd["channelId"].as_str().unwrap_or("").to_string(),
            cover,
            aspect: "16:9".into(),
            duration_sec,
            is_live: vd["isLiveContent"].as_bool().unwrap_or(false),
            ..Default::default()
        };
        Ok(DetailResponse {
            description: vd["shortDescription"].as_str().unwrap_or("").to_string(),
            card,
            can_collect: true,
            can_follow: true,
            ..Default::default()
        })
    }

    async fn play(&self, req: &PlayRequest, media_base_url: &str) -> ProviderResult<PlaySession> {
        let payload = json!({
            "context": Self::android_context(),
            "videoId": req.id,
            "contentCheckOk": true,
            "racyCheckOk": true,
        });
        let v = self.innertube_post("player", payload).await?;
        let parsed = parse_innertube_player(&req.id, &v)
            .ok_or_else(|| ApiError::upstream("YouTube InnerTube returned no playable streams"))?;

        let mut headers = BTreeMap::new();
        headers.insert("Origin".into(), "https://www.youtube.com".into());
        headers.insert("Referer".into(), "https://www.youtube.com/".into());
        let sid = self
            .media
            .register_stream(parsed.stream_url, Vec::new(), headers.clone());
        let audio_url = parsed.audio_url.map(|au| {
            let asid = self.media.register_stream(au, Vec::new(), headers.clone());
            format!("{media_base_url}/media/{asid}")
        });
        Ok(PlaySession {
            session_id: sid.clone(),
            source: Mode::YouTube,
            id: req.id.clone(),
            title: parsed.title,
            stream_url: format!("{media_base_url}/media/{sid}"),
            audio_url,
            format: if parsed.is_hls { "hls".into() } else { "mp4".into() },
            is_live: parsed.is_live,
            duration_sec: parsed.duration_sec,
            quality: parsed.quality,
            qualities: parsed.qualities,
            subtitles: parsed.subtitles,
            headers,
            danmaku_supported: false,
            ..Default::default()
        })
    }
}

pub struct ParsedInnerTubePlay {
    pub title: String,
    pub stream_url: String,
    pub audio_url: Option<String>,
    pub is_live: bool,
    pub is_hls: bool,
    pub duration_sec: i32,
    pub quality: String,
    pub qualities: Vec<QualityOption>,
    pub subtitles: Vec<SubtitleTrack>,
}

/// Extracts best stream URL, separate audio URL (when adaptive), qualities, and official captions.
pub fn parse_innertube_player(video_id: &str, v: &Value) -> Option<ParsedInnerTubePlay> {
    let vd = &v["videoDetails"];
    let title = vd["title"].as_str().unwrap_or(video_id).to_string();
    let is_live = vd["isLiveContent"].as_bool().unwrap_or(false);
    let duration_sec = vd["lengthSeconds"]
        .as_str()
        .and_then(|s| s.parse::<i32>().ok())
        .unwrap_or(0);

    let sd = &v["streamingData"];
    let mut qualities = Vec::new();
    let mut best_video: Option<(i32, String, String)> = None;
    let mut best_audio: Option<(i64, String)> = None;
    let mut best_muxed: Option<(i32, String, String)> = None;

    if let Some(formats) = sd["formats"].as_array() {
        for f in formats {
            let Some(u) = f["url"].as_str() else { continue };
            let h = f["height"].as_i64().unwrap_or(0) as i32;
            let w = f["width"].as_i64().unwrap_or(0) as i32;
            let label = f["qualityLabel"]
                .as_str()
                .map(String::from)
                .unwrap_or_else(|| format!("{h}P"));
            qualities.push(QualityOption {
                id: f["itag"].as_i64().unwrap_or(0).to_string(),
                label: label.clone(),
                width: w,
                height: h,
                fps: f["fps"].as_f64().unwrap_or(30.0) as f32,
                codec: f["mimeType"].as_str().unwrap_or("video/mp4").to_string(),
            });
            if best_muxed.as_ref().map(|b| h > b.0).unwrap_or(true) {
                best_muxed = Some((h, label, u.to_string()));
            }
        }
    }

    if let Some(adaptive) = sd["adaptiveFormats"].as_array() {
        for f in adaptive {
            let Some(u) = f["url"].as_str() else { continue };
            let mime = f["mimeType"].as_str().unwrap_or("");
            if mime.starts_with("video/mp4") || mime.starts_with("video/webm") {
                let h = f["height"].as_i64().unwrap_or(0) as i32;
                let w = f["width"].as_i64().unwrap_or(0) as i32;
                let label = f["qualityLabel"]
                    .as_str()
                    .map(String::from)
                    .unwrap_or_else(|| format!("{h}P"));
                qualities.push(QualityOption {
                    id: f["itag"].as_i64().unwrap_or(0).to_string(),
                    label: label.clone(),
                    width: w,
                    height: h,
                    fps: f["fps"].as_f64().unwrap_or(30.0) as f32,
                    codec: mime.to_string(),
                });
                if best_video.as_ref().map(|b| h > b.0).unwrap_or(true) {
                    best_video = Some((h, label, u.to_string()));
                }
            } else if mime.starts_with("audio/mp4") || mime.starts_with("audio/webm") {
                let br = f["bitrate"].as_i64().unwrap_or(0);
                if best_audio.as_ref().map(|b| br > b.0).unwrap_or(true) {
                    best_audio = Some((br, u.to_string()));
                }
            }
        }
    }

    let mut subtitles = Vec::new();
    if let Some(tracks) = v["captions"]["playerCaptionsTracklistRenderer"]["captionTracks"].as_array() {
        for tr in tracks {
            if let Some(base_url) = tr["baseUrl"].as_str() {
                subtitles.push(SubtitleTrack {
                    id: tr["vssId"].as_str().unwrap_or("").to_string(),
                    lang: tr["languageCode"].as_str().unwrap_or("").to_string(),
                    label: tr["name"]["simpleText"]
                        .as_str()
                        .unwrap_or("字幕")
                        .to_string(),
                    url: base_url.to_string(),
                    format: "vtt".into(),
                });
            }
        }
    }

    if let Some(hls) = sd["hlsManifestUrl"].as_str() {
        return Some(ParsedInnerTubePlay {
            title,
            stream_url: hls.to_string(),
            audio_url: None,
            is_live,
            is_hls: true,
            duration_sec,
            quality: "Auto".into(),
            qualities,
            subtitles,
        });
    }

    if let (Some((_, q, vu)), Some((_, au))) = (best_video, best_audio) {
        return Some(ParsedInnerTubePlay {
            title,
            stream_url: vu,
            audio_url: Some(au),
            is_live,
            is_hls: false,
            duration_sec,
            quality: q,
            qualities,
            subtitles,
        });
    }

    let (_, q, mu) = best_muxed?;
    Some(ParsedInnerTubePlay {
        title,
        stream_url: mu,
        audio_url: None,
        is_live,
        is_hls: false,
        duration_sec,
        quality: q,
        qualities,
        subtitles,
    })
}

fn collect_video_renderers(val: &Value, out: &mut Vec<MediaCard>) {
    match val {
        Value::Object(map) => {
            if let Some(vr) = map.get("videoRenderer") {
                if let Some(id) = vr["videoId"].as_str() {
                    let title = vr["title"]["runs"][0]["text"]
                        .as_str()
                        .or_else(|| vr["title"]["simpleText"].as_str())
                        .unwrap_or("")
                        .to_string();
                    let author = vr["ownerText"]["runs"][0]["text"]
                        .as_str()
                        .unwrap_or("")
                        .to_string();
                    let cover = vr["thumbnail"]["thumbnails"]
                        .as_array()
                        .and_then(|a| a.last())
                        .and_then(|t| t["url"].as_str())
                        .unwrap_or("")
                        .to_string();
                    out.push(MediaCard {
                        source: Mode::YouTube,
                        id: id.to_string(),
                        title,
                        author,
                        cover,
                        aspect: "16:9".into(),
                        ..Default::default()
                    });
                }
            }
            for v in map.values() {
                if out.len() >= 30 {
                    break;
                }
                collect_video_renderers(v, out);
            }
        }
        Value::Array(arr) => {
            for v in arr {
                if out.len() >= 30 {
                    break;
                }
                collect_video_renderers(v, out);
            }
        }
        _ => {}
    }
}

pub fn parse_youtube_jsonp_suggest(raw: &str) -> Vec<String> {
    let trimmed = raw.trim();
    let json_slice = if let (Some(l), Some(r)) = (trimmed.find('('), trimmed.rfind(')')) {
        &trimmed[l + 1..r]
    } else {
        trimmed
    };
    let Ok(val) = serde_json::from_str::<Value>(json_slice) else {
        return Vec::new();
    };
    let mut out = Vec::new();
    if let Some(arr) = val.get(1).and_then(|v| v.as_array()) {
        for item in arr {
            if let Some(w) = item.get(0).and_then(|s| s.as_str()) {
                out.push(w.to_string());
            }
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn youtube_jsonp_suggest_parses_cleanly() {
        let sample = r#"xo(["rust",[["rust tutorial",0,[]],["rust async",0,[]]]])"#;
        assert_eq!(
            parse_youtube_jsonp_suggest(sample),
            vec!["rust tutorial", "rust async"]
        );
    }

    #[test]
    fn innertube_player_parses_adaptive_4k_and_captions() {
        let sample = json!({
            "videoDetails": {
                "title": "4K HDR Demo",
                "lengthSeconds": "240",
                "isLiveContent": false
            },
            "streamingData": {
                "adaptiveFormats": [
                    { "itag": 313, "width": 3840, "height": 2160, "fps": 60, "qualityLabel": "2160p60", "mimeType": "video/webm; codecs=vp9", "url": "https://rr1.googlevideo.com/v4k" },
                    { "itag": 140, "bitrate": 128000, "mimeType": "audio/mp4; codecs=mp4a.40.2", "url": "https://rr1.googlevideo.com/a140" }
                ]
            },
            "captions": {
                "playerCaptionsTracklistRenderer": {
                    "captionTracks": [
                        { "vssId": ".zh", "languageCode": "zh-Hans", "name": { "simpleText": "中文（简体）" }, "baseUrl": "https://www.youtube.com/api/timedtext?v=abc" }
                    ]
                }
            }
        });
        let p = parse_innertube_player("abc", &sample).expect("parsed");
        assert_eq!(p.quality, "2160p60");
        assert_eq!(p.stream_url, "https://rr1.googlevideo.com/v4k");
        assert_eq!(p.audio_url.as_deref(), Some("https://rr1.googlevideo.com/a140"));
        assert_eq!(p.subtitles.len(), 1);
        assert_eq!(p.subtitles[0].lang, "zh-Hans");
    }
}
