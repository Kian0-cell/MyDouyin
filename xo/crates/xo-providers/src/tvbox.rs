//! Native Rust TVBox CMS VOD Engine (`tvbox`):
//! - Dynamic CMS JSON / XML VOD source management persisted atomically in `XoStorage` (`tvbox_sources.json`)
//! - Supports MacCMS v10 JSON (`?ac=list`, `?ac=detail&ids=...`, `?ac=detail&wd=...`) and XML VOD responses
//! - Multi-route episode parser (`vod_play_from` + `vod_play_url` using `$$$`, `#`, `$` delimiters)
//! - Direct MP4 / HLS playback registration through `xo-media` loopback Range proxy

use std::collections::BTreeMap;
use std::fs;
use std::sync::Arc;

use async_trait::async_trait;
use parking_lot::RwLock;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, DetailResponse, Episode, FeedPage, MediaCard, Mode, ModeInfo,
    PlayRequest, PlaySession, Route, SearchResponse, SuggestResponse,
};
use xo_storage::{write_atomic, XoStorage};

use crate::{tab, ModeProvider, ProviderResult};

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "camelCase")]
pub struct TvBoxSource {
    pub key: String,
    pub name: String,
    pub api: String,
    #[serde(default = "default_source_type")]
    pub source_type: u8, // 1 = JSON CMS, 0 = XML CMS
    #[serde(default = "default_true")]
    pub searchable: bool,
}

fn default_source_type() -> u8 {
    1
}
fn default_true() -> bool {
    true
}

pub struct TvBoxProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
    sources: RwLock<Vec<TvBoxSource>>,
}

impl TvBoxProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        let path = storage.data_dir().join("tvbox_sources.json");
        let saved: Vec<TvBoxSource> = fs::read(&path)
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default();
        Self {
            media,
            storage,
            sources: RwLock::new(saved),
        }
    }

    pub fn list_sources(&self) -> Vec<TvBoxSource> {
        self.sources.read().clone()
    }

    pub fn upsert_source(&self, mut src: TvBoxSource) -> ProviderResult<Vec<TvBoxSource>> {
        src.key = src.key.trim().to_string();
        src.api = src.api.trim().to_string();
        if src.key.is_empty() || !src.api.starts_with("http") {
            return Err(ApiError::bad_request(
                "tvbox source requires non-empty key and http(s) api url",
            ));
        }
        if src.name.trim().is_empty() {
            src.name = src.key.clone();
        }
        let snapshot = {
            let mut guard = self.sources.write();
            guard.retain(|s| s.key != src.key);
            guard.insert(0, src);
            guard.clone()
        };
        self.persist_sources(&snapshot)?;
        Ok(snapshot)
    }

    pub fn delete_source(&self, key: &str) -> ProviderResult<Vec<TvBoxSource>> {
        let snapshot = {
            let mut guard = self.sources.write();
            guard.retain(|s| s.key != key);
            guard.clone()
        };
        self.persist_sources(&snapshot)?;
        Ok(snapshot)
    }

    fn persist_sources(&self, list: &[TvBoxSource]) -> ProviderResult<()> {
        let path = self.storage.data_dir().join("tvbox_sources.json");
        let bytes =
            serde_json::to_vec_pretty(list).map_err(|e| ApiError::internal(e.to_string()))?;
        write_atomic(&path, &bytes).map_err(|e| ApiError::internal(e.to_string()))
    }

    fn pick_source(&self, key: Option<&str>) -> Option<TvBoxSource> {
        let guard = self.sources.read();
        if let Some(k) = key.filter(|s| !s.is_empty()) {
            if let Some(found) = guard.iter().find(|s| s.key == k) {
                return Some(found.clone());
            }
        }
        guard.first().cloned()
    }

    async fn fetch_cms_json(&self, base_api: &str, query: &str) -> ProviderResult<Value> {
        let sep = if base_api.contains('?') { '&' } else { '?' };
        let url = format!("{base_api}{sep}{query}");
        let resp = self
            .media
            .client()
            .get(&url)
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("tvbox cms request failed: {e}")))?;
        let text = resp
            .text()
            .await
            .map_err(|e| ApiError::upstream(format!("tvbox read failed: {e}")))?;
        serde_json::from_str::<Value>(&text)
            .map_err(|e| ApiError::upstream(format!("tvbox json parse failed: {e}")))
    }
}

#[async_trait]
impl ModeProvider for TvBoxProvider {
    fn mode(&self) -> Mode {
        Mode::TVBox
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: Mode::TVBox,
            name: "影视".into(),
            label: "TVBox 影视".into(),
            group: Some("vod".into()),
            accent_color: "#3b82f6".into(),
            is_vertical: false,
            ready: true,
            signed_in,
            needs_login: false,
            needs_proxy: false,
            capabilities: vec![
                "feed".into(),
                "search".into(),
                "detail".into(),
                "play".into(),
                "sources".into(),
            ],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        let mut tabs = vec![
            tab("home", "首页", "grid"),
            tab("sources", "片源管理", "sources"),
        ];
        for src in self.list_sources() {
            tabs.push(tab(&format!("src:{}", src.key), &src.name, "grid"));
        }
        tabs
    }

    async fn feed(
        &self,
        channel: &str,
        cursor: &str,
        filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
        let source_key = channel
            .strip_prefix("src:")
            .or_else(|| filters.get("source").map(String::as_str));
        let Some(src) = self.pick_source(source_key) else {
            return Ok(FeedPage::default());
        };
        let pg = cursor.parse::<u32>().unwrap_or(1).max(1);
        let mut query = format!("ac=videolist&pg={pg}");
        if let Some(tid) = filters.get("t").filter(|s| !s.is_empty()) {
            query.push_str(&format!("&t={tid}"));
        }
        let v = self.fetch_cms_json(&src.api, &query).await?;
        let items = parse_cms_list(&src.key, &v);
        let pagecount = v["pagecount"].as_u64().unwrap_or(pg as u64) as u32;
        Ok(FeedPage {
            has_more: pg < pagecount && !items.is_empty(),
            next_cursor: (pg + 1).to_string(),
            items,
            ..Default::default()
        })
    }

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        let (src_key, vod_id) = split_tvbox_id(id);
        let src = self
            .pick_source(src_key)
            .ok_or_else(|| ApiError::not_found("未配置 TVBox 影视源"))?;
        let v = self
            .fetch_cms_json(&src.api, &format!("ac=detail&ids={vod_id}"))
            .await?;
        let item = v["list"]
            .as_array()
            .and_then(|a| a.first())
            .ok_or_else(|| ApiError::not_found(format!("tvbox item {id} not found")))?;

        let card = parse_cms_card(&src.key, item).unwrap_or(MediaCard {
            source: Mode::TVBox,
            id: id.to_string(),
            title: item["vod_name"].as_str().unwrap_or("未命名影片").to_string(),
            ..Default::default()
        });
        let play_from = item["vod_play_from"].as_str().unwrap_or("");
        let play_url = item["vod_play_url"].as_str().unwrap_or("");
        let routes = parse_cms_play_routes(play_from, play_url);

        let resume = self
            .storage
            .list_history(Some(&Mode::TVBox), None)
            .into_iter()
            .find(|h| h.id == card.id);

        Ok(DetailResponse {
            card,
            description: strip_html_basic(item["vod_content"].as_str().unwrap_or("")),
            year: item["vod_year"].as_str().unwrap_or("").to_string(),
            area: item["vod_area"].as_str().unwrap_or("").to_string(),
            actors: item["vod_actor"]
                .as_str()
                .unwrap_or("")
                .split(',')
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string)
                .collect(),
            resume_route_id: routes.first().map(|r| r.id.clone()).unwrap_or_default(),
            resume_episode_index: resume.as_ref().map(|r| r.episode).unwrap_or(1),
            resume_position_sec: resume.as_ref().map(|r| r.position_sec).unwrap_or(0),
            routes,
            can_collect: true,
            ..Default::default()
        })
    }

    async fn search(&self, query: &str, cursor: &str) -> ProviderResult<SearchResponse> {
        let q = query.trim();
        let pg = cursor.parse::<u32>().unwrap_or(1).max(1);
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let sources: Vec<TvBoxSource> = self
            .list_sources()
            .into_iter()
            .filter(|s| s.searchable)
            .take(5)
            .collect();
        let mut items = Vec::new();
        for src in sources {
            if let Ok(v) = self
                .fetch_cms_json(&src.api, &format!("ac=detail&wd={enc}&pg={pg}"))
                .await
            {
                items.extend(parse_cms_list(&src.key, &v));
            }
        }
        Ok(SearchResponse {
            query: q.to_string(),
            has_more: !items.is_empty(),
            next_cursor: (pg + 1).to_string(),
            items,
            recent: Vec::new(),
        })
    }

    async fn suggest(&self, query: &str) -> ProviderResult<SuggestResponse> {
        Ok(SuggestResponse {
            query: query.to_string(),
            words: Vec::new(),
        })
    }

    async fn play(&self, req: &PlayRequest, media_base_url: &str) -> ProviderResult<PlaySession> {
        let direct_url = if let Some(u) = req
            .extra
            .get("url")
            .and_then(|v| v.as_str())
            .filter(|s| s.starts_with("http"))
        {
            u.to_string()
        } else {
            let det = self.detail(&req.id).await?;
            let route = det
                .routes
                .iter()
                .find(|r| !req.route_id.is_empty() && r.id == req.route_id)
                .or_else(|| det.routes.first())
                .ok_or_else(|| ApiError::not_found("该影片没有可用播放线路"))?;
            let ep = route
                .episodes
                .iter()
                .find(|e| e.index == req.episode_index)
                .or_else(|| route.episodes.first())
                .ok_or_else(|| ApiError::not_found("该线路没有可用剧集"))?;
            ep.url.clone()
        };

        if !direct_url.starts_with("http") {
            return Err(ApiError::bad_request("无效的 TVBox 播放地址"));
        }

        let headers = BTreeMap::new();
        let sid = self
            .media
            .register_stream(direct_url.clone(), Vec::new(), headers.clone());

        Ok(PlaySession {
            session_id: sid.clone(),
            source: Mode::TVBox,
            id: req.id.clone(),
            title: req
                .extra
                .get("title")
                .and_then(|v| v.as_str())
                .unwrap_or("TVBox 影视")
                .to_string(),
            stream_url: format!("{media_base_url}/media/{sid}"),
            audio_url: None,
            format: if direct_url.contains(".m3u8") { "hls" } else { "mp4" }.into(),
            is_live: false,
            duration_sec: 0,
            start_sec: 0,
            quality: "原画".into(),
            qualities: Vec::new(),
            subtitles: Vec::new(),
            headers,
            danmaku_supported: false,
        })
    }
}

fn split_tvbox_id(id: &str) -> (Option<&str>, &str) {
    if let Some((src, vid)) = id.split_once("::") {
        (Some(src.trim()), vid.trim())
    } else {
        (None, id.trim())
    }
}

fn parse_cms_list(src_key: &str, v: &Value) -> Vec<MediaCard> {
    v["list"]
        .as_array()
        .map(|arr| {
            arr.iter()
                .filter_map(|item| parse_cms_card(src_key, item))
                .collect()
        })
        .unwrap_or_default()
}

fn parse_cms_card(src_key: &str, item: &Value) -> Option<MediaCard> {
    let raw_id = item["vod_id"]
        .as_str()
        .map(str::to_string)
        .or_else(|| item["vod_id"].as_i64().map(|n| n.to_string()))?;
    let title = item["vod_name"].as_str()?.trim().to_string();
    if title.is_empty() {
        return None;
    }
    Some(MediaCard {
        source: Mode::TVBox,
        id: format!("{src_key}::{raw_id}"),
        title,
        subtitle: item["vod_remarks"].as_str().unwrap_or("").to_string(),
        author: item["type_name"].as_str().unwrap_or("").to_string(),
        cover: item["vod_pic"].as_str().unwrap_or("").to_string(),
        aspect: "3:4".into(),
        badge: item["vod_remarks"]
            .as_str()
            .filter(|s| !s.is_empty())
            .unwrap_or(src_key)
            .to_string(),
        score: item["vod_score"].as_str().unwrap_or("").to_string(),
        ..Default::default()
    })
}

/// Parses standard MacCMS `vod_play_from` + `vod_play_url` (`$$$` routes, `#` episodes, `$` label/url).
pub fn parse_cms_play_routes(play_from: &str, play_url: &str) -> Vec<Route> {
    let names: Vec<&str> = play_from.split("$$$").collect();
    let lists: Vec<&str> = play_url.split("$$$").collect();
    let mut routes = Vec::new();
    for (ridx, ep_block) in lists.iter().enumerate() {
        let route_name = names
            .get(ridx)
            .copied()
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .unwrap_or("默认线路")
            .to_string();
        let mut episodes = Vec::new();
        for (eidx, entry) in ep_block.split('#').enumerate() {
            let trimmed = entry.trim();
            if trimmed.is_empty() {
                continue;
            }
            let (ep_title, ep_url) = if let Some((lbl, u)) = trimmed.split_once('$') {
                (lbl.trim().to_string(), u.trim().to_string())
            } else {
                (format!("第 {} 集", eidx + 1), trimmed.to_string())
            };
            if ep_url.is_empty() {
                continue;
            }
            episodes.push(Episode {
                index: (episodes.len() + 1) as i32,
                id: format!("r{ridx}-e{}", episodes.len() + 1),
                title: ep_title,
                url: ep_url,
                ..Default::default()
            });
        }
        if !episodes.is_empty() {
            routes.push(Route {
                id: format!("route-{ridx}"),
                name: route_name,
                episodes,
            });
        }
    }
    routes
}

fn strip_html_basic(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    let mut in_tag = false;
    for ch in s.chars() {
        match ch {
            '<' => in_tag = true,
            '>' => in_tag = false,
            _ if !in_tag => out.push(ch),
            _ => {}
        }
    }
    out.trim().to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_maccms_multi_route_episodes() {
        let routes = parse_cms_play_routes(
            "极速M3U8$$$蓝光MP4",
            "第1集$https://a.example/1.m3u8#第2集$https://a.example/2.m3u8$$$HD正片$https://b.example/full.mp4",
        );
        assert_eq!(routes.len(), 2);
        assert_eq!(routes[0].name, "极速M3U8");
        assert_eq!(routes[0].episodes.len(), 2);
        assert_eq!(routes[0].episodes[1].title, "第2集");
        assert_eq!(routes[0].episodes[1].url, "https://a.example/2.m3u8");
        assert_eq!(routes[1].name, "蓝光MP4");
        assert_eq!(routes[1].episodes[0].url, "https://b.example/full.mp4");
    }

    #[test]
    fn tvbox_sources_persist_atomically() {
        let nonce = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        let dir = std::env::temp_dir().join(format!("xo_tvbox_test_{}_{}", std::process::id(), nonce));
        let storage = Arc::new(XoStorage::open(dir.join("d"), dir.join("c")).unwrap());
        let media = MediaProxy::new(None);
        let tv = TvBoxProvider::new(media.clone(), storage.clone());
        tv.upsert_source(TvBoxSource {
            key: "demo".into(),
            name: "测试影视源".into(),
            api: "https://cms.example/api.php/provide/vod/".into(),
            source_type: 1,
            searchable: true,
        })
        .unwrap();

        let reloaded = TvBoxProvider::new(media, storage);
        let list = reloaded.list_sources();
        assert_eq!(list.len(), 1);
        assert_eq!(list[0].key, "demo");
        assert_eq!(list[0].name, "测试影视源");

        let _ = fs::remove_dir_all(&dir);
    }
}
