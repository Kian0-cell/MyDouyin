//! Native Rust Ximalaya Audiobook / Podcast provider (`ximalaya`):
//! - Channels: 推荐有声书 / 畅销榜单 / 分类发现 / 收听历史
//! - Feed: `/revision/category/v2/albums`, `/revision/rank/v3/element`, and local listen history
//! - Search & Suggest: `/revision/search?core=album` & `/revision/suggest`
//! - Detail: `/revision/album/v1/simple` + `/revision/album/v1/getTracksList`
//! - Playback: `/revision/play/v1/audio` (+ mobile fallback) proxied through `xo-media`
//! - Comments & Track Manuscript (`chapter`) + local bookmark `interact`

use std::collections::BTreeMap;
use std::sync::Arc;

use async_trait::async_trait;
use chrono::{DateTime, Utc};
use serde_json::{json, Value};
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, CommentItem, CommentsPage, DetailResponse, Episode, FeedPage, HubItem,
    InteractRequest, InteractResponse, MediaCard, Mode, ModeInfo, PlayRequest, PlaySession,
    QualityOption, Route, SearchResponse, SuggestResponse,
};
use xo_storage::XoStorage;

use crate::{tab, ModeProvider, ProviderResult};

const XM_WWW: &str = "https://www.ximalaya.com";
const XM_MOBILE: &str = "https://mobile.ximalaya.com";

pub struct XimalayaProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
}

impl XimalayaProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        Self { media, storage }
    }

    fn cookie_header(&self) -> Option<String> {
        self.storage
            .vault
            .get(&Mode::Ximalaya)
            .map(|s| s.cookie_header)
            .filter(|c| !c.trim().is_empty())
    }

    async fn get_json(&self, url: &str) -> ProviderResult<Value> {
        let mut req = self
            .media
            .client()
            .get(url)
            .header("Referer", format!("{XM_WWW}/"));
        if let Some(c) = self.cookie_header() {
            req = req.header("Cookie", c);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("ximalaya request failed: {e}")))?;
        resp.json::<Value>()
            .await
            .map_err(|e| ApiError::upstream(format!("ximalaya json decode failed: {e}")))
    }
}

#[async_trait]
impl ModeProvider for XimalayaProvider {
    fn mode(&self) -> Mode {
        Mode::Ximalaya
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: Mode::Ximalaya,
            name: "喜马拉雅".into(),
            label: "喜马拉雅".into(),
            group: Some("read".into()),
            accent_color: "#f86442".into(),
            is_vertical: false,
            ready: true,
            signed_in,
            needs_login: false,
            needs_proxy: false,
            capabilities: vec![
                "feed".into(),
                "search".into(),
                "suggest".into(),
                "detail".into(),
                "play".into(),
                "comments".into(),
                "reader".into(),
            ],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        vec![
            tab("recommend", "推荐有声", "grid"),
            tab("rank", "畅销榜单", "grid"),
            tab("youshengshu", "有声书", "grid"),
            tab("xiangsheng", "相声评书", "grid"),
            tab("history", "收听历史", "grid"),
        ]
    }

    async fn feed(
        &self,
        channel: &str,
        cursor: &str,
        filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
        if channel == "history" {
            let items = self
                .storage
                .list_history(Some(&Mode::Ximalaya), None)
                .into_iter()
                .map(|h| MediaCard {
                    source: Mode::Ximalaya,
                    id: h.id,
                    title: h.title,
                    author: h.author,
                    cover: h.cover,
                    aspect: "1:1".into(),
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

        if channel == "rank" {
            let ranking_id = filters
                .get("rankingId")
                .map(String::as_str)
                .unwrap_or("100006");
            let url = format!("{XM_WWW}/revision/rank/v3/element?rankingId={ranking_id}");
            let v = self.get_json(&url).await?;
            let items = parse_xm_album_list(&v["data"]["rankList"][0]["albums"]);
            return Ok(FeedPage {
                items,
                has_more: false,
                ..Default::default()
            });
        }

        let page: u32 = cursor.parse().unwrap_or(1).max(1);
        let cat_id = match channel {
            "youshengshu" => "3",
            "xiangsheng" => "12",
            _ => filters
                .get("categoryId")
                .map(String::as_str)
                .unwrap_or("3"),
        };
        let url = format!(
            "{XM_WWW}/revision/category/v2/albums?pageNum={page}&pageSize=30&sort=1&categoryId={cat_id}"
        );
        let v = self.get_json(&url).await?;
        let items = parse_xm_album_list(&v["data"]["albums"]);
        Ok(FeedPage {
            has_more: !items.is_empty(),
            next_cursor: (page + 1).to_string(),
            items,
            ..Default::default()
        })
    }

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        let info_url = format!("{XM_WWW}/revision/album/v1/simple?albumId={id}");
        let tracks_url = format!(
            "{XM_WWW}/revision/album/v1/getTracksList?albumId={id}&pageNum=1&pageSize=50&sort=0"
        );
        let (info_res, tracks_res) =
            tokio::join!(self.get_json(&info_url), self.get_json(&tracks_url));
        let info_v = info_res?;
        let main = &info_v["data"]["albumPageMainInfo"];
        let title = main["albumTitle"]
            .as_str()
            .or_else(|| info_v["data"]["albumInfo"]["title"].as_str())
            .unwrap_or(&format!("喜马拉雅专辑 {id}"))
            .to_string();
        let cover = normalize_xm_cover(
            main["cover"]
                .as_str()
                .or_else(|| info_v["data"]["albumInfo"]["cover"].as_str())
                .unwrap_or(""),
        );
        let author = info_v["data"]["anchorInfo"]["anchorName"]
            .as_str()
            .unwrap_or("")
            .to_string();
        let desc = main["detailRichIntro"]
            .as_str()
            .or_else(|| main["shortIntro"].as_str())
            .unwrap_or("")
            .to_string();

        let episodes = tracks_res
            .ok()
            .map(|tv| parse_xm_tracks(&tv["data"]["tracks"]))
            .unwrap_or_default();

        let resume = self
            .storage
            .list_history(Some(&Mode::Ximalaya), None)
            .into_iter()
            .find(|h| h.id == id);

        Ok(DetailResponse {
            card: MediaCard {
                source: Mode::Ximalaya,
                id: id.to_string(),
                title,
                author,
                cover,
                aspect: "1:1".into(),
                total_episodes: episodes.len() as i32,
                ..Default::default()
            },
            description: strip_html_tags(&desc),
            routes: vec![Route {
                id: "tracks".into(),
                name: "全部声音".into(),
                episodes,
            }],
            resume_route_id: "tracks".into(),
            resume_episode_index: resume.as_ref().map(|r| r.episode).unwrap_or(1),
            resume_position_sec: resume.as_ref().map(|r| r.position_sec).unwrap_or(0),
            can_collect: true,
            ..Default::default()
        })
    }

    async fn search(&self, query: &str, cursor: &str) -> ProviderResult<SearchResponse> {
        let q = query.trim();
        let page: u32 = cursor.parse().unwrap_or(1).max(1);
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!(
            "{XM_WWW}/revision/search?core=album&kw={enc}&page={page}&rows=20&spellchecker=true"
        );
        let v = self.get_json(&url).await?;
        let items = parse_xm_album_list(&v["data"]["album"]["docs"]);
        Ok(SearchResponse {
            query: q.to_string(),
            has_more: !items.is_empty(),
            next_cursor: (page + 1).to_string(),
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
        let url = format!("{XM_WWW}/revision/suggest?kw={enc}&paidFilter=false&scope=all");
        let v = self.get_json(&url).await?;
        let mut words = Vec::new();
        if let Some(arr) = v["data"]["result"]["queryResultList"].as_array() {
            for item in arr {
                if let Some(kw) = item["keyword"].as_str() {
                    if !kw.trim().is_empty() {
                        words.push(kw.trim().to_string());
                    }
                }
            }
        }
        Ok(SuggestResponse {
            query: q.to_string(),
            words,
        })
    }

    async fn play(&self, req: &PlayRequest, media_base_url: &str) -> ProviderResult<PlaySession> {
        let track_id = req
            .extra
            .get("trackId")
            .and_then(|v| v.as_str())
            .filter(|s| !s.is_empty())
            .unwrap_or(&req.id);
        let url = format!("{XM_WWW}/revision/play/v1/audio?id={track_id}&ptype=1");
        let v = self.get_json(&url).await?;
        let mut direct = v["data"]["src"]
            .as_str()
            .filter(|s| s.starts_with("http"))
            .map(String::from);

        if direct.is_none() {
            let ts = Utc::now().timestamp_millis();
            let mob_url = format!(
                "{XM_MOBILE}/mobile-playpage/track/v3/baseInfo/{ts}?device=web&trackId={track_id}"
            );
            if let Ok(mv) = self.get_json(&mob_url).await {
                if let Some(arr) = mv["trackInfo"]["playUrlList"].as_array() {
                    for entry in arr {
                        if let Some(u) = entry["url"].as_str().filter(|s| s.starts_with("http")) {
                            direct = Some(u.to_string());
                            break;
                        }
                    }
                }
            }
        }

        let audio_url = direct.ok_or_else(|| {
            ApiError::not_found(format!("ximalaya audio unavailable for track {track_id}"))
        })?;
        let mut headers = BTreeMap::new();
        headers.insert("Referer".into(), format!("{XM_WWW}/"));
        if let Some(c) = self.cookie_header() {
            headers.insert("Cookie".into(), c);
        }
        let sid = self
            .media
            .register_stream(audio_url.clone(), Vec::new(), headers.clone());
        let format = if audio_url.contains(".m4a") {
            "m4a"
        } else if audio_url.contains(".aac") {
            "aac"
        } else {
            "mp3"
        };
        Ok(PlaySession {
            session_id: sid.clone(),
            source: Mode::Ximalaya,
            id: track_id.to_string(),
            title: req
                .extra
                .get("title")
                .and_then(|v| v.as_str())
                .unwrap_or("喜马拉雅声音")
                .to_string(),
            stream_url: format!("{media_base_url}/media/{sid}"),
            format: format.into(),
            quality: "标准音质".into(),
            qualities: vec![QualityOption {
                id: "audio".into(),
                label: "高清音频".into(),
                width: 0,
                height: 0,
                fps: 0.0,
                codec: format.into(),
            }],
            headers,
            ..Default::default()
        })
    }

    async fn comments(&self, id: &str, cursor: &str) -> ProviderResult<CommentsPage> {
        let page: u32 = cursor.parse().unwrap_or(1).max(1);
        let url = format!(
            "{XM_WWW}/revision/comment/queryComments?trackId={id}&page={page}&pageSize=20"
        );
        let v = self.get_json(&url).await?;
        let mut items = Vec::new();
        if let Some(arr) = v["data"]["comments"].as_array() {
            for c in arr {
                let ts_ms = c["createdAt"].as_i64().unwrap_or(0);
                let created_at =
                    DateTime::<Utc>::from_timestamp_millis(ts_ms).unwrap_or_else(Utc::now);
                items.push(CommentItem {
                    id: c["id"].as_i64().map(|n| n.to_string()).unwrap_or_default(),
                    author: c["nickname"].as_str().unwrap_or("").to_string(),
                    author_id: c["uid"].as_i64().map(|n| n.to_string()).unwrap_or_default(),
                    avatar: normalize_xm_cover(c["smallHeader"].as_str().unwrap_or("")),
                    text: c["content"].as_str().unwrap_or("").to_string(),
                    likes: c["likes"].as_i64().unwrap_or(0),
                    replies: c["replyCount"].as_i64().unwrap_or(0),
                    created_at,
                    ..Default::default()
                });
            }
        }
        let total = v["data"]["totalCount"]
            .as_i64()
            .unwrap_or(items.len() as i64);
        Ok(CommentsPage {
            total,
            has_more: !items.is_empty(),
            next_cursor: (page + 1).to_string(),
            items,
        })
    }

    async fn chapter(&self, _book_id: &str, chapter_id: &str) -> ProviderResult<Value> {
        let url = format!("{XM_WWW}/revision/track/simple?trackId={chapter_id}");
        let v = self.get_json(&url).await?;
        let raw = v["data"]["trackInfo"]["lyric"]
            .as_str()
            .filter(|s| !s.trim().is_empty())
            .or_else(|| v["data"]["trackInfo"]["draft"].as_str())
            .unwrap_or("");
        let text = strip_html_tags(raw);
        Ok(json!({
            "trackId": chapter_id,
            "manuscript": text,
        }))
    }

    async fn interact(&self, req: &InteractRequest) -> ProviderResult<InteractResponse> {
        let action = req.action.trim().to_ascii_lowercase();
        match action.as_str() {
            "collect" => {
                self.storage
                    .upsert_bookmark(HubItem {
                        source: Mode::Ximalaya,
                        id: req.id.clone(),
                        title: req.target_id.clone(),
                        updated_at: Utc::now(),
                        ..Default::default()
                    })
                    .map_err(|e| ApiError::internal(e.to_string()))?;
                Ok(InteractResponse {
                    ok: true,
                    action,
                    message: "已订阅专辑".into(),
                })
            }
            "uncollect" => {
                self.storage
                    .delete_bookmark(&Mode::Ximalaya, &req.id)
                    .map_err(|e| ApiError::internal(e.to_string()))?;
                Ok(InteractResponse {
                    ok: true,
                    action,
                    message: "已取消订阅".into(),
                })
            }
            other => Err(ApiError::bad_request(format!(
                "unsupported ximalaya interact action '{other}'"
            ))),
        }
    }
}

pub fn parse_xm_album_list(val: &Value) -> Vec<MediaCard> {
    let mut items = Vec::new();
    let Some(arr) = val.as_array() else {
        return items;
    };
    for a in arr {
        let id = a["albumId"]
            .as_i64()
            .map(|n| n.to_string())
            .or_else(|| a["albumId"].as_str().map(String::from))
            .or_else(|| a["id"].as_i64().map(|n| n.to_string()))
            .unwrap_or_default();
        if id.is_empty() {
            continue;
        }
        let title = strip_html_tags(
            a["title"]
                .as_str()
                .or_else(|| a["albumTitle"].as_str())
                .unwrap_or(""),
        );
        let author = a["anchorName"]
            .as_str()
            .or_else(|| a["nickname"].as_str())
            .unwrap_or("")
            .to_string();
        let cover = normalize_xm_cover(
            a["coverPath"]
                .as_str()
                .or_else(|| a["albumCoverPath"].as_str())
                .or_else(|| a["cover"].as_str())
                .unwrap_or(""),
        );
        let tracks = a["tracksCount"]
            .as_i64()
            .or_else(|| a["trackCount"].as_i64())
            .unwrap_or(0) as i32;
        items.push(MediaCard {
            source: Mode::Ximalaya,
            id,
            title,
            subtitle: a["categoryTitle"].as_str().unwrap_or("有声").to_string(),
            author,
            cover,
            aspect: "1:1".into(),
            total_episodes: tracks,
            ..Default::default()
        });
    }
    items
}

pub fn parse_xm_tracks(val: &Value) -> Vec<Episode> {
    let mut out = Vec::new();
    let Some(arr) = val.as_array() else {
        return out;
    };
    for (idx, t) in arr.iter().enumerate() {
        let tid = t["trackId"]
            .as_i64()
            .map(|n| n.to_string())
            .or_else(|| t["trackId"].as_str().map(String::from))
            .unwrap_or_default();
        if tid.is_empty() {
            continue;
        }
        let mut extra = BTreeMap::new();
        extra.insert("trackId".into(), Value::from(tid.clone()));
        out.push(Episode {
            index: t["index"].as_i64().unwrap_or((idx + 1) as i64) as i32,
            id: tid,
            title: t["title"].as_str().unwrap_or("未命名声音").to_string(),
            duration_sec: t["duration"].as_i64().unwrap_or(0) as i32,
            extra,
            ..Default::default()
        });
    }
    out
}

fn normalize_xm_cover(raw: &str) -> String {
    let s = raw.trim();
    if s.is_empty() {
        return String::new();
    }
    if s.starts_with("//") {
        format!("https:{s}")
    } else if s.starts_with("http://") {
        format!("https://{}", &s["http://".len()..])
    } else {
        s.to_string()
    }
}

fn strip_html_tags(input: &str) -> String {
    let mut out = String::with_capacity(input.len());
    let mut in_tag = false;
    for ch in input.chars() {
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
    fn ximalaya_album_and_tracks_parser_extracts_metadata() {
        let albums = json!([
            {
                "albumId": 4756811,
                "title": "<em>凡人修仙传</em> 精品有声剧",
                "anchorName": "大斌",
                "coverPath": "//imagev2.xmcdn.com/storages/cover.jpg",
                "tracksCount": 1200,
                "categoryTitle": "有声书"
            }
        ]);
        let cards = parse_xm_album_list(&albums);
        assert_eq!(cards.len(), 1);
        assert_eq!(cards[0].id, "4756811");
        assert_eq!(cards[0].title, "凡人修仙传 精品有声剧");
        assert_eq!(cards[0].cover, "https://imagev2.xmcdn.com/storages/cover.jpg");
        assert_eq!(cards[0].total_episodes, 1200);

        let tracks = json!([
            { "index": 1, "trackId": 998877, "title": "第1集 七玄门", "duration": 920 }
        ]);
        let eps = parse_xm_tracks(&tracks);
        assert_eq!(eps.len(), 1);
        assert_eq!(eps[0].id, "998877");
        assert_eq!(eps[0].duration_sec, 920);
    }
}
