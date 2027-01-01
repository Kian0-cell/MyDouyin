//! Native Rust YouTube engine (`youtube`):
//! - Live search suggestions (`suggestqueries-clients6.youtube.com`)
//! - InnerTube web client metadata & search integration

use std::sync::Arc;

use async_trait::async_trait;
use serde_json::Value;
use xo_media::MediaProxy;
use xo_protocol::{ApiError, ChannelTab, Mode, ModeInfo, SuggestResponse};
use xo_storage::XoStorage;

use crate::{tab, ModeProvider, ProviderResult};

pub struct YouTubeProvider {
    media: Arc<MediaProxy>,
    #[allow(dead_code)]
    storage: Arc<XoStorage>,
}

impl YouTubeProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        Self { media, storage }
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
            capabilities: vec!["feed".into(), "search".into(), "suggest".into(), "play".into()],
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
}
