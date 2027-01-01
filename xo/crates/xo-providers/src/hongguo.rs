//! Native Rust Hongguo Short Drama provider (`hongguo`):
//! - Short-drama catalog feed (`recommend`, `theater`, `new`, `follow`)
//! - Full search, series detail with multi-episode `Route` list, and episode stream proxy registration
//! - Decodes Hongguo `video_model` JSON payloads (`main_url` + `backup_url_1` + multi-definition selector)

use std::collections::BTreeMap;
use std::sync::Arc;

use async_trait::async_trait;
use chrono::Utc;
use serde_json::Value;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, DetailResponse, Episode, FeedPage, HubItem, InteractRequest,
    InteractResponse, MediaCard, Mode, ModeInfo, PlayRequest, PlaySession, QualityOption, Route,
    SearchResponse, SuggestResponse,
};
use xo_storage::XoStorage;

use crate::{tab, ModeProvider, ProviderResult};

const HG_API_ORIGIN: &str = "https://api5-normal-sinfonlinea.fqnovel.com";
const HG_WEB_ORIGIN: &str = "https://hongguoduanju.com";

pub struct HongguoProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
}

impl HongguoProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        Self { media, storage }
    }

    fn cookie_header(&self) -> Option<String> {
        self.storage
            .vault
            .get(&Mode::Hongguo)
            .map(|s| s.cookie_header)
            .filter(|c| !c.trim().is_empty())
    }

    async fn get_json(&self, url: &str) -> ProviderResult<Value> {
        let mut req = self
            .media
            .client()
            .get(url)
            .header("Referer", format!("{HG_WEB_ORIGIN}/"));
        if let Some(c) = self.cookie_header() {
            req = req.header("Cookie", c);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("hongguo request failed: {e}")))?;
        resp.json::<Value>()
            .await
            .map_err(|e| ApiError::upstream(format!("hongguo json decode failed: {e}")))
    }
}

#[async_trait]
impl ModeProvider for HongguoProvider {
    fn mode(&self) -> Mode {
        Mode::Hongguo
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: Mode::Hongguo,
            name: "红果".into(),
            label: "红果短剧".into(),
            group: Some("hongguo".into()),
            accent_color: "#ff5a36".into(),
            is_vertical: true,
            ready: true,
            signed_in,
            needs_login: false,
            needs_proxy: false,
            capabilities: vec![
                "feed".into(),
                "search".into(),
                "detail".into(),
                "play".into(),
                "episodes".into(),
            ],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        vec![
            tab("recommend", "推荐剧场", "grid"),
            tab("theater", "热播榜", "grid"),
            tab("new", "新剧上线", "grid"),
            tab("follow", "追剧历史", "grid"),
        ]
    }

    async fn feed(
        &self,
        channel: &str,
        cursor: &str,
        _filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
        if channel == "follow" {
            let items: Vec<MediaCard> = self
                .storage
                .list_history(Some(&Mode::Hongguo), None)
                .into_iter()
                .map(|h| MediaCard {
                    source: Mode::Hongguo,
                    id: h.id,
                    title: h.title,
                    author: h.author,
                    cover: h.cover,
                    aspect: "3:4".into(),
                    is_vertical: true,
                    progress_sec: h.position_sec,
                    duration_sec: h.duration_sec,
                    episode: h.episode,
                    watched_at: Some(h.updated_at),
                    ..Default::default()
                })
                .collect();
            return Ok(FeedPage {
                items,
                has_more: false,
                ..Default::default()
            });
        }

        let offset: u32 = cursor.parse().unwrap_or(0);
        let tab_type = match channel {
            "theater" => 2,
            "new" => 3,
            _ => 1,
        };
        let url = format!(
            "{HG_API_ORIGIN}/novel/player/video_feed/v1/?aid=1967&channel=0&tab_type={tab_type}&offset={offset}&count=20"
        );
        let v = self.get_json(&url).await?;
        let items = parse_hongguo_series_list(&v);
        Ok(FeedPage {
            has_more: !items.is_empty(),
            next_cursor: (offset + items.len() as u32).to_string(),
            items,
            ..Default::default()
        })
    }

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        let url = format!(
            "{HG_API_ORIGIN}/novel/player/video_detail/v1/?aid=1967&series_id={id}&book_id={id}"
        );
        let v = self.get_json(&url).await?;
        let data = &v["data"];
        let title = first_str(data, &["series_name", "book_name", "title"])
            .unwrap_or_else(|| format!("红果短剧 {id}"));
        let cover = first_str(data, &["series_cover", "thumb_url", "cover"]).unwrap_or_default();
        let desc = first_str(data, &["series_intro", "abstract", "description"]).unwrap_or_default();
        let total = data["episode_cnt"]
            .as_i64()
            .or_else(|| data["serial_count"].as_i64())
            .unwrap_or(0) as i32;

        let mut episodes = Vec::new();
        if let Some(arr) = data["video_list"]
            .as_array()
            .or_else(|| data["episode_list"].as_array())
        {
            for (idx, ep) in arr.iter().enumerate() {
                let ep_num = ep["episode_no"]
                    .as_i64()
                    .or_else(|| ep["vid_index"].as_i64())
                    .unwrap_or((idx + 1) as i64) as i32;
                let item_id = first_str(ep, &["item_id", "video_id", "id"])
                    .unwrap_or_else(|| format!("{id}:{ep_num}"));
                let ep_title = first_str(ep, &["title", "episode_title"])
                    .unwrap_or_else(|| format!("第 {ep_num} 集"));
                let dur = ep["duration"].as_i64().unwrap_or(0) as i32;
                let mut extra = BTreeMap::new();
                if let Some(model) = ep["video_model"].as_str() {
                    extra.insert("videoModel".into(), Value::from(model.to_string()));
                }
                if let Some(u) = first_str(ep, &["main_url", "play_url"]) {
                    extra.insert("playUrl".into(), Value::from(u));
                }
                episodes.push(Episode {
                    index: ep_num,
                    id: item_id,
                    title: ep_title,
                    r#ref: ep["item_id"].as_str().and_then(|s| s.parse().ok()).unwrap_or(0),
                    duration_sec: dur,
                    url: String::new(),
                    extra,
                    watched: false,
                });
            }
        }

        let resume = self
            .storage
            .list_history(Some(&Mode::Hongguo), None)
            .into_iter()
            .find(|h| h.id == id);

        Ok(DetailResponse {
            card: MediaCard {
                source: Mode::Hongguo,
                id: id.to_string(),
                title,
                cover,
                aspect: "3:4".into(),
                is_vertical: true,
                total_episodes: total.max(episodes.len() as i32),
                ..Default::default()
            },
            description: desc,
            routes: vec![Route {
                id: "default".into(),
                name: "红果官方线路".into(),
                episodes,
            }],
            resume_route_id: "default".into(),
            resume_episode_index: resume.as_ref().map(|r| r.episode).unwrap_or(1),
            resume_position_sec: resume.as_ref().map(|r| r.position_sec).unwrap_or(0),
            can_collect: true,
            ..Default::default()
        })
    }

    async fn search(&self, query: &str, cursor: &str) -> ProviderResult<SearchResponse> {
        let q = query.trim();
        let offset: u32 = cursor.parse().unwrap_or(0);
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!(
            "{HG_API_ORIGIN}/reading/bookapi/search/tab/v/?aid=1967&tab_type=11&query={enc}&offset={offset}&count=20"
        );
        let v = self.get_json(&url).await?;
        let items = parse_hongguo_series_list(&v);
        Ok(SearchResponse {
            query: q.to_string(),
            has_more: !items.is_empty(),
            next_cursor: (offset + items.len() as u32).to_string(),
            items,
            recent: Vec::new(),
        })
    }

    async fn suggest(&self, query: &str) -> ProviderResult<SuggestResponse> {
        let q = query.trim();
        if q.is_empty() {
            return Ok(SuggestResponse::default());
        }
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!(
            "{HG_API_ORIGIN}/reading/bookapi/search/sug/v/?aid=1967&tab_type=11&query={enc}"
        );
        let mut words = Vec::new();
        if let Ok(v) = self.get_json(&url).await {
            if let Some(arr) = v["data"]["sug_list"]
                .as_array()
                .or_else(|| v["data"]["list"].as_array())
            {
                for item in arr {
                    if let Some(w) = first_str(item, &["word", "query", "book_name", "title"]) {
                        words.push(w);
                    }
                }
            }
        }
        Ok(SuggestResponse {
            query: q.to_string(),
            words,
        })
    }

    async fn interact(&self, req: &InteractRequest) -> ProviderResult<InteractResponse> {
        let action = req.action.trim().to_ascii_lowercase();
        match action.as_str() {
            "collect" | "follow" => {
                self.storage
                    .upsert_bookmark(HubItem {
                        source: Mode::Hongguo,
                        id: req.id.clone(),
                        title: req.target_id.clone(),
                        updated_at: Utc::now(),
                        ..Default::default()
                    })
                    .map_err(|e| ApiError::internal(e.to_string()))?;
                Ok(InteractResponse {
                    ok: true,
                    action,
                    message: "已加入红果追剧列表".into(),
                })
            }
            "uncollect" | "unfollow" => {
                self.storage
                    .delete_bookmark(&Mode::Hongguo, &req.id)
                    .map_err(|e| ApiError::internal(e.to_string()))?;
                Ok(InteractResponse {
                    ok: true,
                    action,
                    message: "已移出红果追剧列表".into(),
                })
            }
            other => Err(ApiError::bad_request(format!(
                "unsupported hongguo interact action '{other}'"
            ))),
        }
    }

    async fn play(&self, req: &PlayRequest, media_base_url: &str) -> ProviderResult<PlaySession> {
        let mut candidates: Vec<HongguoStream> = Vec::new();
        if let Some(model_raw) = req.extra.get("videoModel").and_then(|v| v.as_str()) {
            candidates = parse_hongguo_video_model(model_raw);
        }
        if candidates.is_empty() {
            if let Some(direct) = req
                .extra
                .get("playUrl")
                .and_then(|v| v.as_str())
                .filter(|s| s.starts_with("http"))
            {
                candidates.push(HongguoStream {
                    definition: "1080p".into(),
                    codec: "h264".into(),
                    width: 1080,
                    height: 1920,
                    main_url: direct.to_string(),
                    backup_url: None,
                });
            }
        }
        if candidates.is_empty() {
            let item_id = req
                .extra
                .get("itemId")
                .and_then(|v| v.as_str())
                .unwrap_or(&req.id);
            let url = format!(
                "{HG_API_ORIGIN}/novel/player/video_model/v1/?aid=1967&item_id={item_id}"
            );
            let v = self.get_json(&url).await?;
            if let Some(model_raw) = v["data"]["video_model"].as_str() {
                candidates = parse_hongguo_video_model(model_raw);
            }
        }

        if candidates.is_empty() {
            return Err(ApiError::not_found(format!(
                "hongguo playable stream unavailable for {}",
                req.id
            )));
        }

        // Prefer highest resolution (1080p > 720p > 540p) with optional quality override.
        candidates.sort_by(|a, b| b.height.cmp(&a.height));
        let chosen = if !req.quality.is_empty() {
            candidates
                .iter()
                .find(|c| c.definition.eq_ignore_ascii_case(&req.quality))
                .unwrap_or(&candidates[0])
        } else {
            &candidates[0]
        };

        let mut fallbacks = Vec::new();
        if let Some(b) = &chosen.backup_url {
            if !b.is_empty() && b != &chosen.main_url {
                fallbacks.push(b.clone());
            }
        }
        for c in &candidates {
            if c.main_url != chosen.main_url && !fallbacks.contains(&c.main_url) {
                fallbacks.push(c.main_url.clone());
            }
        }

        let mut headers = BTreeMap::new();
        headers.insert("Referer".into(), format!("{HG_WEB_ORIGIN}/"));
        let sid = self
            .media
            .register_stream(chosen.main_url.clone(), fallbacks, headers.clone());

        let qualities = candidates
            .iter()
            .map(|c| QualityOption {
                id: c.definition.clone(),
                label: c.definition.to_uppercase(),
                width: c.width,
                height: c.height,
                fps: 30.0,
                codec: c.codec.clone(),
            })
            .collect();

        Ok(PlaySession {
            session_id: sid.clone(),
            source: Mode::Hongguo,
            id: req.id.clone(),
            title: req
                .extra
                .get("title")
                .and_then(|v| v.as_str())
                .unwrap_or("红果短剧")
                .to_string(),
            stream_url: format!("{media_base_url}/media/{sid}"),
            audio_url: None,
            format: if chosen.main_url.contains(".m3u8") { "hls" } else { "mp4" }.into(),
            is_live: false,
            duration_sec: 0,
            start_sec: 0,
            quality: chosen.definition.clone(),
            qualities,
            subtitles: Vec::new(),
            headers,
            danmaku_supported: false,
        })
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct HongguoStream {
    pub definition: String,
    pub codec: String,
    pub width: i32,
    pub height: i32,
    pub main_url: String,
    pub backup_url: Option<String>,
}

/// Parses Hongguo's nested JSON `video_model` payload into ranked playable streams.
pub fn parse_hongguo_video_model(raw: &str) -> Vec<HongguoStream> {
    let Ok(v) = serde_json::from_str::<Value>(raw) else {
        return Vec::new();
    };
    let mut out = Vec::new();
    if let Some(list) = v["video_list"].as_array() {
        for item in list {
            let main_url = item["main_url"].as_str().unwrap_or("").trim().to_string();
            if !main_url.starts_with("http") {
                continue;
            }
            let backup_url = item["backup_url_1"]
                .as_str()
                .filter(|s| s.starts_with("http"))
                .map(|s| s.to_string());
            let meta = &item["video_meta"];
            let def = meta["definition"]
                .as_str()
                .or_else(|| item["definition"].as_str())
                .unwrap_or("720p")
                .to_string();
            let codec = meta["codec_type"]
                .as_str()
                .or_else(|| item["codec_type"].as_str())
                .unwrap_or("h264")
                .to_string();
            let width = meta["vwidth"].as_i64().unwrap_or(720) as i32;
            let height = meta["vheight"].as_i64().unwrap_or(1280) as i32;
            out.push(HongguoStream {
                definition: def,
                codec,
                width,
                height,
                main_url,
                backup_url,
            });
        }
    }
    out
}

fn parse_hongguo_series_list(v: &Value) -> Vec<MediaCard> {
    let mut out = Vec::new();
    let arr = v["data"]["cell_list"]
        .as_array()
        .or_else(|| v["data"]["search_tabs"][0]["data"].as_array())
        .or_else(|| v["data"]["list"].as_array());
    let Some(list) = arr else {
        return out;
    };
    for raw in list {
        let obj = if raw["book_data"][0].is_object() {
            &raw["book_data"][0]
        } else if raw["series_info"].is_object() {
            &raw["series_info"]
        } else {
            raw
        };
        let Some(id) = first_str(obj, &["series_id", "book_id", "book_id_str", "id"]) else {
            continue;
        };
        let title = first_str(obj, &["series_name", "book_name", "title"]).unwrap_or_default();
        if title.is_empty() {
            continue;
        }
        let cover = first_str(obj, &["series_cover", "thumb_url", "cover"]).unwrap_or_default();
        let subtitle = first_str(obj, &["sub_info", "category", "abstract"]).unwrap_or_default();
        let total = obj["episode_cnt"]
            .as_i64()
            .or_else(|| obj["serial_count"].as_i64())
            .unwrap_or(0) as i32;
        out.push(MediaCard {
            source: Mode::Hongguo,
            id,
            title,
            subtitle,
            author: first_str(obj, &["author", "producer_name"]).unwrap_or_default(),
            cover,
            aspect: "3:4".into(),
            badge: if total > 0 {
                format!("全{total}集")
            } else {
                "短剧".into()
            },
            score: first_str(obj, &["score"]).unwrap_or_default(),
            total_episodes: total,
            is_vertical: true,
            ..Default::default()
        });
    }
    out
}

fn first_str(v: &Value, keys: &[&str]) -> Option<String> {
    for k in keys {
        if let Some(s) = v[*k].as_str() {
            let trimmed = s.trim();
            if !trimmed.is_empty() {
                return Some(trimmed.to_string());
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_hongguo_video_model_multi_definition() {
        let model = r#"{"status":10,"video_list":[
            {"main_url":"https://cdn.example/540.mp4","video_meta":{"definition":"540p","codec_type":"h264","vwidth":540,"vheight":960}},
            {"main_url":"https://cdn.example/1080.mp4","backup_url_1":"https://bak.example/1080.mp4","video_meta":{"definition":"1080p","codec_type":"hevc","vwidth":1080,"vheight":1920}}
        ]}"#;
        let streams = parse_hongguo_video_model(model);
        assert_eq!(streams.len(), 2);
        assert_eq!(streams[1].definition, "1080p");
        assert_eq!(streams[1].height, 1920);
        assert_eq!(
            streams[1].backup_url.as_deref(),
            Some("https://bak.example/1080.mp4")
        );
    }
}
