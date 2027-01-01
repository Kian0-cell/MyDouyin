//! Native Rust Douyin provider (`douyin`):
//! - Hot search board & search suggestions
//! - Encrypted cookie/session integration (`XoStorage::vault`)
//! - Media card normalization & loopback proxy registration for playback

use std::collections::BTreeMap;
use std::sync::Arc;

use async_trait::async_trait;
use serde_json::Value;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, FeedPage, MediaCard, Mode, ModeInfo, PlayRequest, PlaySession,
    QualityOption, SearchResponse, SuggestResponse,
};
use xo_storage::XoStorage;

use crate::{tab, ModeProvider, ProviderResult};

pub struct DouyinProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
}

impl DouyinProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        Self { media, storage }
    }

    fn cookie_header(&self) -> Option<String> {
        self.storage
            .vault
            .get(&Mode::Douyin)
            .map(|s| s.cookie_header)
            .filter(|c| !c.trim().is_empty())
    }

    async fn get_json(&self, url: &str) -> ProviderResult<Value> {
        let mut req = self
            .media
            .client()
            .get(url)
            .header("Referer", "https://www.douyin.com/");
        if let Some(cookie) = self.cookie_header() {
            req = req.header("Cookie", cookie);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("douyin request failed: {e}")))?;
        resp.json::<Value>()
            .await
            .map_err(|e| ApiError::upstream(format!("douyin json decode failed: {e}")))
    }

    /// Fetches Douyin real-time trending hot search words.
    pub async fn hot_search_words(&self) -> ProviderResult<Vec<String>> {
        let url = "https://www.douyin.com/aweme/v1/web/hot/search/list/?device_platform=webapp&aid=6383&channel=channel_pc_web";
        let v = self.get_json(url).await?;
        let mut words = Vec::new();
        if let Some(list) = v["data"]["word_list"].as_array() {
            for item in list {
                if let Some(w) = item["word"].as_str() {
                    if !w.trim().is_empty() {
                        words.push(w.to_string());
                    }
                }
            }
        }
        Ok(words)
    }
}

#[async_trait]
impl ModeProvider for DouyinProvider {
    fn mode(&self) -> Mode {
        Mode::Douyin
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: Mode::Douyin,
            name: "抖音".into(),
            label: "抖音".into(),
            group: Some("short".into()),
            accent_color: "#fe2c55".into(),
            is_vertical: true,
            ready: true,
            signed_in,
            needs_login: false,
            needs_proxy: false,
            capabilities: vec![
                "feed".into(),
                "search".into(),
                "suggest".into(),
                "live".into(),
                "comments".into(),
                "play".into(),
            ],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        vec![
            tab("recommend", "推荐", "short_feed"),
            tab("featured", "精选", "grid"),
            tab("follow", "关注", "short_feed"),
            tab("live", "直播", "live"),
            tab("mine", "我的", "mine"),
        ]
    }

    async fn feed(
        &self,
        channel: &str,
        cursor: &str,
        _filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
        let mut url = format!(
            "https://www.douyin.com/aweme/v1/web/tab/feed/?device_platform=webapp&aid=6383&channel=channel_pc_web&count=12&refresh_index={}",
            cursor.parse::<u32>().unwrap_or(1).max(1)
        );
        if channel == "featured" {
            url = "https://www.douyin.com/aweme/v1/web/channel/feed/?device_platform=webapp&aid=6383&channel=channel_pc_web&tag_id=300201&count=16".into();
        }
        let v = self.get_json(&url).await?;
        let items: Vec<MediaCard> = v["aweme_list"]
            .as_array()
            .map(|arr| arr.iter().filter_map(parse_douyin_aweme).collect())
            .unwrap_or_default();
        let next = cursor.parse::<u32>().unwrap_or(1) + 1;
        Ok(FeedPage {
            has_more: !items.is_empty(),
            next_cursor: next.to_string(),
            items,
            ..Default::default()
        })
    }

    async fn suggest(&self, query: &str) -> ProviderResult<SuggestResponse> {
        let q = query.trim();
        if q.is_empty() {
            let hot = self.hot_search_words().await.unwrap_or_default();
            return Ok(SuggestResponse {
                query: String::new(),
                words: hot.into_iter().take(12).collect(),
            });
        }
        Ok(SuggestResponse {
            query: q.to_string(),
            words: Vec::new(),
        })
    }

    async fn search(&self, query: &str, _cursor: &str) -> ProviderResult<SearchResponse> {
        Ok(SearchResponse {
            query: query.trim().to_string(),
            ..Default::default()
        })
    }

    async fn play(&self, req: &PlayRequest, media_base_url: &str) -> ProviderResult<PlaySession> {
        let direct = req
            .extra
            .get("playUrl")
            .and_then(|v| v.as_str())
            .ok_or_else(|| ApiError::bad_request("missing playUrl in Douyin play request"))?
            .to_string();
        let mut headers = BTreeMap::new();
        headers.insert("Referer".into(), "https://www.douyin.com/".into());
        if let Some(cookie) = self.cookie_header() {
            headers.insert("Cookie".into(), cookie);
        }
        let sid = self.media.register_stream(direct, Vec::new(), headers.clone());
        Ok(PlaySession {
            session_id: sid.clone(),
            source: Mode::Douyin,
            id: req.id.clone(),
            title: req
                .extra
                .get("title")
                .and_then(|v| v.as_str())
                .unwrap_or("")
                .to_string(),
            stream_url: format!("{media_base_url}/media/{sid}"),
            format: "mp4".into(),
            quality: "1080P".into(),
            qualities: vec![QualityOption {
                id: "1080p".into(),
                label: "1080P".into(),
                width: 1080,
                height: 1920,
                fps: 30.0,
                codec: "h264".into(),
            }],
            headers,
            danmaku_supported: true,
            ..Default::default()
        })
    }
}

fn parse_douyin_aweme(raw: &Value) -> Option<MediaCard> {
    let id = raw["aweme_id"].as_str()?.to_string();
    let desc = raw["desc"].as_str().unwrap_or("").to_string();
    let author = raw["author"]["nickname"].as_str().unwrap_or("").to_string();
    let author_id = raw["author"]["sec_uid"].as_str().unwrap_or("").to_string();
    let cover = raw["video"]["cover"]["url_list"][0]
        .as_str()
        .unwrap_or("")
        .to_string();
    let play_url = raw["video"]["play_addr"]["url_list"][0]
        .as_str()
        .unwrap_or("")
        .to_string();
    let w = raw["video"]["width"].as_i64().unwrap_or(1080);
    let h = raw["video"]["height"].as_i64().unwrap_or(1920);
    let duration_sec = (raw["duration"].as_i64().unwrap_or(0) / 1000) as i32;
    let mut extra = BTreeMap::new();
    if !play_url.is_empty() {
        extra.insert("playUrl".into(), Value::from(play_url));
    }
    Some(MediaCard {
        source: Mode::Douyin,
        id,
        title: desc,
        author,
        author_id,
        cover,
        aspect: if h >= w { "9:16".into() } else { "16:9".into() },
        duration_sec,
        is_vertical: h >= w,
        extra,
        ..Default::default()
    })
}
