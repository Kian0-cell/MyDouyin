//! Native Rust Douyin provider (`douyin`):
//! - Hot search board, search suggestions, and web search (`/aweme/v1/web/general/search/single/`)
//! - Feed (recommend / featured), video detail, comments & comment replies, author posts
//! - Live room resolver (`/webcast/room/web/enter/`) + pure-Rust Protobuf PushFrame/ChatMessage decoder
//! - Encrypted session/cookie vault integration + loopback Range proxy registration

use std::collections::BTreeMap;
use std::sync::Arc;

use async_trait::async_trait;
use chrono::{DateTime, Utc};
use serde_json::Value;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, CommentItem, CommentsPage, DanmakuItem, DetailResponse, FeedPage,
    InteractRequest, InteractResponse, MediaCard, Mode, ModeInfo, PlayRequest, PlaySession,
    PostCommentRequest, PostCommentResponse, QualityOption, SearchResponse, SuggestResponse,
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

    fn cached_ms_token(&self) -> Option<String> {
        let sess = self.storage.vault.get(&Mode::Douyin)?;
        if let Some(tok) = sess.tokens.get("msToken").filter(|s| !s.trim().is_empty()) {
            return Some(tok.clone());
        }
        for part in sess.cookie_header.split(';') {
            if let Some((k, v)) = part.trim().split_once('=') {
                if k.trim() == "msToken" && !v.trim().is_empty() {
                    return Some(v.trim().to_string());
                }
            }
        }
        None
    }

    fn absorb_set_cookies(&self, headers: &reqwest::header::HeaderMap) {
        let renewable = [
            "msToken",
            "s_v_web_id",
            "ttwid",
            "UIFID",
            "UIFID_TEMP",
            "odin_tt",
            "sid_guard",
            "session_tlb_tag",
            "d_ticket",
            "passport_csrf_token",
            "_bd_ticket_crypt_cookie",
            "bd_ticket_guard_client_data",
        ];
        let mut updates: Vec<(String, String)> = Vec::new();
        for val in headers.get_all(reqwest::header::SET_COOKIE) {
            let Ok(raw) = val.to_str() else {
                continue;
            };
            let Some(kv) = raw.split(';').next() else {
                continue;
            };
            let Some((k, v)) = kv.split_once('=') else {
                continue;
            };
            let (k, v) = (k.trim(), v.trim());
            if !v.is_empty() && renewable.contains(&k) {
                updates.push((k.to_string(), v.to_string()));
            }
        }
        if updates.is_empty() {
            return;
        }
        let Some(mut sess) = self.storage.vault.get(&Mode::Douyin) else {
            return;
        };
        let mut map: BTreeMap<String, String> = BTreeMap::new();
        for part in sess.cookie_header.split(';') {
            if let Some((k, v)) = part.trim().split_once('=') {
                if !k.trim().is_empty() {
                    map.insert(k.trim().to_string(), v.trim().to_string());
                }
            }
        }
        let mut changed = false;
        for (k, v) in updates {
            if map.get(&k).map(String::as_str) != Some(v.as_str()) {
                map.insert(k.clone(), v.clone());
                changed = true;
            }
            if k == "msToken" || k == "s_v_web_id" {
                sess.tokens.insert(k, v);
            }
        }
        if changed {
            sess.cookie_header = map
                .into_iter()
                .map(|(k, v)| format!("{k}={v}"))
                .collect::<Vec<_>>()
                .join("; ");
            let _ = self.storage.vault.set(&Mode::Douyin, sess);
        }
    }

    async fn get_json(&self, url: &str, referer: &str) -> ProviderResult<Value> {
        let signed_url = crate::douyin_sign::sign_douyin_url(
            url,
            xo_media::DEFAULT_UA,
            self.cached_ms_token().as_deref(),
        );
        let mut req = self.media.client().get(&signed_url).header("Referer", referer);
        if let Some(cookie) = self.cookie_header() {
            req = req.header("Cookie", cookie);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("douyin request failed: {e}")))?;
        self.absorb_set_cookies(resp.headers());
        resp.json::<Value>()
            .await
            .map_err(|e| ApiError::upstream(format!("douyin json decode failed: {e}")))
    }

    /// Fetches Douyin real-time trending hot search words.
    pub async fn hot_search_words(&self) -> ProviderResult<Vec<String>> {
        let url = "https://www.douyin.com/aweme/v1/web/hot/search/list/?device_platform=webapp&aid=6383&channel=channel_pc_web";
        let v = self.get_json(url, "https://www.douyin.com/").await?;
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

    /// Resolves a Douyin live room by `web_rid` and returns FLV/HLS pull URLs + room metadata.
    pub async fn resolve_live_room(&self, web_rid: &str) -> ProviderResult<DouyinLiveRoom> {
        let enc: String = url::form_urlencoded::byte_serialize(web_rid.as_bytes()).collect();
        let url = format!(
            "https://live.douyin.com/webcast/room/web/enter/?aid=6383&app_name=douyin_web&live_id=1&device_platform=web&enter_from=web_live&web_rid={enc}"
        );
        let v = self.get_json(&url, "https://live.douyin.com/").await?;
        let room = &v["data"]["data"][0];
        if room.is_null() {
            return Err(ApiError::not_found(format!(
                "douyin live room {web_rid} not found"
            )));
        }
        let room_id = room["id_str"]
            .as_str()
            .unwrap_or_default()
            .to_string();
        let title = room["title"].as_str().unwrap_or("").to_string();
        let author = v["data"]["user"]["nickname"]
            .as_str()
            .unwrap_or("")
            .to_string();
        let status = room["status"].as_i64().unwrap_or(0);
        let mut streams = Vec::new();
        if let Some(flv_map) = room["stream_url"]["flv_pull_url"].as_object() {
            for key in ["FULL_HD1", "HD1", "SD1", "SD2"] {
                if let Some(u) = flv_map.get(key).and_then(|x| x.as_str()) {
                    streams.push((key.to_string(), u.to_string()));
                }
            }
        }
        if streams.is_empty() {
            if let Some(hls_map) = room["stream_url"]["hls_pull_url_map"].as_object() {
                for key in ["FULL_HD1", "HD1", "SD1"] {
                    if let Some(u) = hls_map.get(key).and_then(|x| x.as_str()) {
                        streams.push((key.to_string(), u.to_string()));
                    }
                }
            }
        }
        Ok(DouyinLiveRoom {
            web_rid: web_rid.to_string(),
            room_id,
            title,
            author,
            is_live: status == 2,
            streams,
        })
    }

    /// Fetches comment replies for a Douyin root comment.
    pub async fn comment_replies(
        &self,
        aweme_id: &str,
        comment_id: &str,
        cursor: &str,
    ) -> ProviderResult<CommentsPage> {
        let cur: u64 = cursor.parse().unwrap_or(0);
        let url = format!(
            "https://www.douyin.com/aweme/v1/web/comment/list/reply/?device_platform=webapp&aid=6383&item_id={aweme_id}&comment_id={comment_id}&cursor={cur}&count=20"
        );
        let v = self.get_json(&url, "https://www.douyin.com/").await?;
        Ok(parse_douyin_comments_page(&v))
    }
}

#[derive(Debug, Clone)]
pub struct DouyinLiveRoom {
    pub web_rid: String,
    pub room_id: String,
    pub title: String,
    pub author: String,
    pub is_live: bool,
    pub streams: Vec<(String, String)>,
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
                "detail".into(),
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
        let v = self.get_json(&url, "https://www.douyin.com/").await?;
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

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        if let Some(web_rid) = id.strip_prefix("live:") {
            let live = self.resolve_live_room(web_rid).await?;
            let mut extra = BTreeMap::new();
            if let Some((_, u)) = live.streams.first() {
                extra.insert("playUrl".into(), Value::from(u.clone()));
            }
            extra.insert("roomId".into(), Value::from(live.room_id));
            return Ok(DetailResponse {
                card: MediaCard {
                    source: Mode::Douyin,
                    id: id.to_string(),
                    title: live.title,
                    author: live.author,
                    is_live: live.is_live,
                    aspect: "16:9".into(),
                    extra,
                    ..Default::default()
                },
                ..Default::default()
            });
        }
        let url = format!(
            "https://www.douyin.com/aweme/v1/web/aweme/detail/?device_platform=webapp&aid=6383&aweme_id={id}"
        );
        let v = self.get_json(&url, "https://www.douyin.com/").await?;
        let raw = &v["aweme_detail"];
        let card = parse_douyin_aweme(raw)
            .ok_or_else(|| ApiError::not_found(format!("douyin video {id} not found")))?;
        Ok(DetailResponse {
            description: card.title.clone(),
            like_count: raw["statistics"]["digg_count"].as_i64().unwrap_or(0),
            comment_count: raw["statistics"]["comment_count"].as_i64().unwrap_or(0),
            can_collect: true,
            can_follow: true,
            card,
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
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!(
            "https://www.douyin.com/aweme/v1/web/search/sug/?device_platform=webapp&aid=6383&keyword={enc}"
        );
        let v = self.get_json(&url, "https://www.douyin.com/").await?;
        let mut words = Vec::new();
        if let Some(arr) = v["sug_list"].as_array() {
            for item in arr {
                if let Some(w) = item["content"].as_str() {
                    words.push(w.to_string());
                }
            }
        }
        Ok(SuggestResponse {
            query: q.to_string(),
            words,
        })
    }

    async fn search(&self, query: &str, cursor: &str) -> ProviderResult<SearchResponse> {
        let q = query.trim();
        let offset: u64 = cursor.parse().unwrap_or(0);
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!(
            "https://www.douyin.com/aweme/v1/web/general/search/single/?device_platform=webapp&aid=6383&keyword={enc}&offset={offset}&count=15&search_channel=aweme_general"
        );
        let v = self.get_json(&url, "https://www.douyin.com/").await?;
        let mut items = Vec::new();
        if let Some(data) = v["data"].as_array() {
            for entry in data {
                if let Some(card) = parse_douyin_aweme(&entry["aweme_info"]) {
                    items.push(card);
                }
            }
        }
        let has_more = v["has_more"].as_i64().unwrap_or(0) == 1 && !items.is_empty();
        let next_cursor = v["cursor"]
            .as_i64()
            .map(|c| c.to_string())
            .unwrap_or_else(|| (offset + items.len() as u64).to_string());
        Ok(SearchResponse {
            query: q.to_string(),
            items,
            next_cursor,
            has_more,
            ..Default::default()
        })
    }

    async fn comments(&self, id: &str, cursor: &str) -> ProviderResult<CommentsPage> {
        let cur: u64 = cursor.parse().unwrap_or(0);
        let url = format!(
            "https://www.douyin.com/aweme/v1/web/comment/list/?device_platform=webapp&aid=6383&aweme_id={id}&cursor={cur}&count=20"
        );
        let v = self.get_json(&url, "https://www.douyin.com/").await?;
        Ok(parse_douyin_comments_page(&v))
    }

    async fn play(&self, req: &PlayRequest, media_base_url: &str) -> ProviderResult<PlaySession> {
        let mut is_live = false;
        let mut title = req
            .extra
            .get("title")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .to_string();
        let mut fallbacks = Vec::new();
        let direct = if let Some(web_rid) = req.id.strip_prefix("live:") {
            let room = self.resolve_live_room(web_rid).await?;
            is_live = room.is_live;
            if title.is_empty() {
                title = room.title;
            }
            let mut iter = room.streams.into_iter().map(|(_, u)| u);
            let first = iter
                .next()
                .ok_or_else(|| ApiError::not_found("douyin live room has no active pull stream"))?;
            fallbacks.extend(iter);
            first
        } else if let Some(u) = req.extra.get("playUrl").and_then(|v| v.as_str()) {
            u.to_string()
        } else {
            let det = self.detail(&req.id).await?;
            if title.is_empty() {
                title = det.card.title;
            }
            det.card
                .extra
                .get("playUrl")
                .and_then(|v| v.as_str())
                .ok_or_else(|| ApiError::not_found("douyin video has no playable URL"))?
                .to_string()
        };

        let mut headers = BTreeMap::new();
        headers.insert(
            "Referer".into(),
            if is_live {
                "https://live.douyin.com/".into()
            } else {
                "https://www.douyin.com/".into()
            },
        );
        if let Some(cookie) = self.cookie_header() {
            headers.insert("Cookie".into(), cookie);
        }
        let sid = self
            .media
            .register_stream(direct.clone(), fallbacks, headers.clone());
        let format = if direct.contains(".m3u8") {
            "hls"
        } else if direct.contains(".flv") {
            "flv"
        } else {
            "mp4"
        };
        Ok(PlaySession {
            session_id: sid.clone(),
            source: Mode::Douyin,
            id: req.id.clone(),
            title,
            stream_url: format!("{media_base_url}/media/{sid}"),
            format: format.into(),
            is_live,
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

    async fn comment_replies(
        &self,
        id: &str,
        comment_id: &str,
        cursor: &str,
    ) -> ProviderResult<CommentsPage> {
        DouyinProvider::comment_replies(self, id, comment_id, cursor).await
    }

    async fn interact(&self, req: &InteractRequest) -> ProviderResult<InteractResponse> {
        let cookie = self
            .cookie_header()
            .ok_or_else(|| ApiError::need_login("请先登录抖音账号后再执行互动操作"))?;
        let action = req.action.trim().to_ascii_lowercase();
        let (base_url, body): (String, String) = match action.as_str() {
            "like" | "unlike" => {
                let typ = if action == "like" { "1" } else { "0" };
                (
                    "https://www.douyin.com/aweme/v1/web/commit/item/digg/?device_platform=webapp&aid=6383&channel=channel_pc_web".into(),
                    format!("aweme_id={}&item_type=0&type={typ}", req.id.trim()),
                )
            }
            "collect" | "uncollect" => {
                let act = if action == "collect" { "1" } else { "0" };
                (
                    "https://www.douyin.com/aweme/v1/web/aweme/collect/?device_platform=webapp&aid=6383&channel=channel_pc_web".into(),
                    format!("aweme_id={}&action={act}", req.id.trim()),
                )
            }
            "follow" | "unfollow" => {
                let target = if !req.target_id.trim().is_empty() {
                    req.target_id.trim()
                } else {
                    req.id.trim()
                };
                if target.is_empty() {
                    return Err(ApiError::bad_request("missing target user_id / sec_user_id"));
                }
                let typ = if action == "follow" { "1" } else { "0" };
                (
                    "https://www.douyin.com/aweme/v1/web/commit/follow/user/?device_platform=webapp&aid=6383&channel=channel_pc_web".into(),
                    format!("sec_user_id={target}&type={typ}&from=19"),
                )
            }
            other => {
                return Err(ApiError::bad_request(format!(
                    "unsupported douyin interact action '{other}'"
                )));
            }
        };

        let signed = crate::douyin_sign::sign_douyin_url(
            &base_url,
            xo_media::DEFAULT_UA,
            self.cached_ms_token().as_deref(),
        );
        let resp = self
            .media
            .client()
            .post(&signed)
            .header("Referer", "https://www.douyin.com/")
            .header("Origin", "https://www.douyin.com")
            .header("Content-Type", "application/x-www-form-urlencoded")
            .header("Cookie", cookie)
            .body(body)
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("douyin interact failed: {e}")))?;
        self.absorb_set_cookies(resp.headers());
        let v: Value = resp
            .json()
            .await
            .map_err(|e| ApiError::upstream(format!("douyin interact decode failed: {e}")))?;
        let code = v["status_code"].as_i64().unwrap_or(-1);
        let msg = v["status_msg"].as_str().unwrap_or("").to_string();
        if code != 0 {
            if code == 8 {
                return Err(ApiError::need_login(format!("抖音登录态已失效: {msg}")));
            }
            return Err(ApiError::upstream(format!("抖音互动失败 ({code}): {msg}")));
        }
        Ok(InteractResponse {
            ok: true,
            action,
            message: msg,
        })
    }

    async fn post_comment(&self, req: &PostCommentRequest) -> ProviderResult<PostCommentResponse> {
        let cookie = self
            .cookie_header()
            .ok_or_else(|| ApiError::need_login("请先登录抖音账号后再发评论"))?;
        let text = req.text.trim();
        if text.is_empty() {
            return Err(ApiError::bad_request("comment text is empty"));
        }
        let enc_text: String = url::form_urlencoded::byte_serialize(text.as_bytes()).collect();
        let mut body = format!(
            "aweme_id={}&text={enc_text}&text_extra=[]&is_self_see=0&channel_id=0",
            req.id.trim()
        );
        if !req.parent_id.trim().is_empty() {
            body.push_str(&format!("&reply_id={}", req.parent_id.trim()));
        }
        let base_url = "https://www.douyin.com/aweme/v1/web/comment/publish?device_platform=webapp&aid=6383&channel=channel_pc_web";
        let signed = crate::douyin_sign::sign_douyin_url(
            base_url,
            xo_media::DEFAULT_UA,
            self.cached_ms_token().as_deref(),
        );
        let resp = self
            .media
            .client()
            .post(&signed)
            .header("Referer", "https://www.douyin.com/")
            .header("Origin", "https://www.douyin.com")
            .header("Content-Type", "application/x-www-form-urlencoded")
            .header("Cookie", cookie)
            .body(body)
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("douyin post comment failed: {e}")))?;
        self.absorb_set_cookies(resp.headers());
        let v: Value = resp
            .json()
            .await
            .map_err(|e| ApiError::upstream(format!("douyin post comment decode failed: {e}")))?;
        let code = v["status_code"].as_i64().unwrap_or(-1);
        let msg = v["status_msg"].as_str().unwrap_or("").to_string();
        if code != 0 {
            if code == 8 {
                return Err(ApiError::need_login(format!("抖音登录态已失效: {msg}")));
            }
            return Err(ApiError::upstream(format!("抖音发评失败 ({code}): {msg}")));
        }
        let cid = v["comment"]["cid"]
            .as_str()
            .unwrap_or("")
            .to_string();
        Ok(PostCommentResponse {
            ok: true,
            comment_id: cid,
            message: msg,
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

fn parse_douyin_comments_page(v: &Value) -> CommentsPage {
    let mut items = Vec::new();
    if let Some(arr) = v["comments"].as_array() {
        for c in arr {
            let ts = c["create_time"].as_i64().unwrap_or(0);
            let created_at = DateTime::<Utc>::from_timestamp(ts, 0).unwrap_or_else(Utc::now);
            items.push(CommentItem {
                id: c["cid"].as_str().unwrap_or("").to_string(),
                author: c["user"]["nickname"].as_str().unwrap_or("").to_string(),
                author_id: c["user"]["sec_uid"].as_str().unwrap_or("").to_string(),
                avatar: c["user"]["avatar_thumb"]["url_list"][0]
                    .as_str()
                    .unwrap_or("")
                    .to_string(),
                text: c["text"].as_str().unwrap_or("").to_string(),
                place: c["ip_label"].as_str().unwrap_or("").to_string(),
                likes: c["digg_count"].as_i64().unwrap_or(0),
                replies: c["reply_comment_total"].as_i64().unwrap_or(0),
                liked: c["user_digged"].as_i64().unwrap_or(0) == 1,
                created_at,
                reply_to: c["reply_to_username"].as_str().unwrap_or("").to_string(),
            });
        }
    }
    CommentsPage {
        total: v["total"].as_i64().unwrap_or(items.len() as i64),
        has_more: v["has_more"].as_i64().unwrap_or(0) == 1,
        next_cursor: v["cursor"].as_i64().unwrap_or(0).to_string(),
        items,
    }
}

/// Pure-Rust zero-dependency Protobuf wire-format decoder for Douyin Live WebSocket
/// `PushFrame` (field 8 = gzip payload) & `WebcastChatMessage` (field 2 = user, field 3 = content).
pub fn decode_douyin_live_chat_payload(buf: &[u8]) -> Option<DanmakuItem> {
    let mut i = 0;
    let mut user = String::new();
    let mut content = String::new();
    while i < buf.len() {
        let (tag, next) = read_varint(buf, i)?;
        i = next;
        let field_num = tag >> 3;
        let wire_type = tag & 0x07;
        match wire_type {
            0 => {
                let (_, n) = read_varint(buf, i)?;
                i = n;
            }
            2 => {
                let (len, n) = read_varint(buf, i)?;
                let len = len as usize;
                if n + len > buf.len() {
                    return None;
                }
                let slice = &buf[n..n + len];
                i = n + len;
                match field_num {
                    2 => {
                        // Embedded User message: field 3 is nickname
                        if let Some(nick) = extract_proto_string(slice, 3) {
                            user = nick;
                        }
                    }
                    3 => {
                        if let Ok(s) = std::str::from_utf8(slice) {
                            content = s.to_string();
                        }
                    }
                    _ => {}
                }
            }
            5 => {
                if i + 4 > buf.len() {
                    return None;
                }
                i += 4;
            }
            1 => {
                if i + 8 > buf.len() {
                    return None;
                }
                i += 8;
            }
            _ => return None,
        }
    }
    if content.trim().is_empty() {
        return None;
    }
    Some(DanmakuItem {
        time_sec: 0.0,
        text: content,
        color: 0xFFFFFF,
        mode: 1,
        user,
    })
}

fn extract_proto_string(buf: &[u8], target_field: u64) -> Option<String> {
    let mut i = 0;
    while i < buf.len() {
        let (tag, next) = read_varint(buf, i)?;
        i = next;
        let field_num = tag >> 3;
        let wire_type = tag & 0x07;
        match wire_type {
            0 => {
                let (_, n) = read_varint(buf, i)?;
                i = n;
            }
            2 => {
                let (len, n) = read_varint(buf, i)?;
                let len = len as usize;
                if n + len > buf.len() {
                    return None;
                }
                let slice = &buf[n..n + len];
                i = n + len;
                if field_num == target_field {
                    return std::str::from_utf8(slice).ok().map(String::from);
                }
            }
            5 => i = i.checked_add(4)?,
            1 => i = i.checked_add(8)?,
            _ => return None,
        }
    }
    None
}

fn read_varint(buf: &[u8], mut i: usize) -> Option<(u64, usize)> {
    let mut val = 0u64;
    let mut shift = 0u32;
    while i < buf.len() && shift < 64 {
        let b = buf[i];
        i += 1;
        val |= u64::from(b & 0x7F) << shift;
        if (b & 0x80) == 0 {
            return Some((val, i));
        }
        shift += 7;
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    fn encode_len_field(field: u8, bytes: &[u8]) -> Vec<u8> {
        let mut out = vec![(field << 3) | 2, bytes.len() as u8];
        out.extend_from_slice(bytes);
        out
    }

    #[test]
    fn douyin_live_protobuf_chat_decoder_extracts_user_and_text() {
        let user_msg = encode_len_field(3, "主播粉丝".as_bytes());
        let mut chat = Vec::new();
        chat.extend(encode_len_field(2, &user_msg));
        chat.extend(encode_len_field(3, "666太强了".as_bytes()));
        let dm = decode_douyin_live_chat_payload(&chat).expect("chat decoded");
        assert_eq!(dm.user, "主播粉丝");
        assert_eq!(dm.text, "666太强了");
    }
}
