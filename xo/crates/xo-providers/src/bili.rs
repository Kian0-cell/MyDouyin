//! Pure-Rust Bilibili engine with WBI signing, popular feed, search, suggest,
//! video detail, playurl resolution, and XML danmaku parsing.

use std::collections::BTreeMap;
use std::sync::Arc;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use async_trait::async_trait;
use futures_util::stream::{self, StreamExt};
use md5::{Digest, Md5};
use parking_lot::RwLock;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::Sha256;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, CommentItem, CommentsPage, DanmakuItem, DetailResponse, Episode,
    FeedPage, InteractRequest, InteractResponse, MediaCard, Mode, ModeInfo, PlayRequest,
    PlaySession, PostCommentRequest, PostCommentResponse, QualityOption, Route, SearchResponse,
    SuggestResponse,
};
use xo_storage::XoStorage;

use crate::{tab, ModeProvider, ProviderResult};

const MIXIN_KEY_ENC_TAB: [usize; 64] = [
    46, 47, 18, 2, 53, 8, 23, 32, 15, 50, 10, 31, 58, 3, 45, 35, 27, 43, 5, 49, 33, 9, 42, 19, 29,
    28, 14, 39, 12, 38, 41, 13, 37, 48, 7, 16, 24, 55, 40, 61, 26, 17, 0, 1, 60, 51, 30, 4, 22, 25,
    54, 21, 56, 59, 6, 63, 57, 62, 11, 36, 20, 34, 44, 52,
];

const SPONSOR_TTL: Duration = Duration::from_secs(10 * 60);
const SPONSOR_MAX_BUCKETS: usize = 64;
const SPONSOR_CATEGORIES_JSON: &str = r#"["sponsor","selfpromo","interaction","intro","outro","preview","padding","music_offtopic","poi_highlight","filler","exclusive_access","jumpscare"]"#;
const SPONSOR_ACTIONS_JSON: &str = r#"["skip","mute","poi","full"]"#;

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SponsorSegment {
    pub uuid: String,
    pub cid: i64,
    pub category: String,
    pub action: String,
    pub start_sec: f64,
    pub end_sec: f64,
}

#[derive(Clone)]
struct SponsorBucket {
    fetched_at: Instant,
    videos: BTreeMap<String, Vec<SponsorSegment>>,
}

#[derive(Clone)]
struct WbiKeys {
    mixin_key: String,
    fetched_at: Instant,
}

pub struct BiliProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
    wbi: RwLock<Option<WbiKeys>>,
    sponsor_cache: RwLock<BTreeMap<String, SponsorBucket>>,
}

impl BiliProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        Self {
            media,
            storage,
            wbi: RwLock::new(None),
            sponsor_cache: RwLock::new(BTreeMap::new()),
        }
    }

    /// Queries a SponsorBlock-compatible server using the privacy-preserving
    /// 4-hex SHA-256 prefix protocol, backed by a 10-minute in-memory Rust cache.
    pub async fn sponsor_segments(
        &self,
        server: &str,
        bvid: &str,
    ) -> ProviderResult<Vec<SponsorSegment>> {
        let base = normalize_sponsor_base(server)
            .ok_or_else(|| ApiError::bad_request("invalid sponsorblock server URL"))?;
        let bvid = bvid.trim();
        if bvid.is_empty() {
            return Ok(Vec::new());
        }
        let prefix = sponsor_prefix(bvid);
        let cache_key = format!("{base}\n{prefix}");
        if let Some(bucket) = self.sponsor_cache.read().get(&cache_key).cloned() {
            if bucket.fetched_at.elapsed() < SPONSOR_TTL {
                return Ok(bucket.videos.get(bvid).cloned().unwrap_or_default());
            }
        }

        let url = format!(
            "{base}/api/skipSegments/{prefix}?categories={}&actionTypes={}",
            url_encode_rfc3986(SPONSOR_CATEGORIES_JSON),
            url_encode_rfc3986(SPONSOR_ACTIONS_JSON)
        );
        let resp = self
            .media
            .client()
            .get(&url)
            .header("Accept", "application/json")
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("sponsorblock request failed: {e}")))?;
        let status = resp.status().as_u16();
        let ctype = resp
            .headers()
            .get(reqwest::header::CONTENT_TYPE)
            .and_then(|v| v.to_str().ok())
            .unwrap_or("")
            .to_ascii_lowercase();
        if status == 404 {
            if ctype.starts_with("text/html") {
                return Err(ApiError::upstream("sponsorblock endpoint returned HTML 404"));
            }
            let empty = BTreeMap::new();
            self.put_sponsor_bucket(cache_key, empty);
            return Ok(Vec::new());
        }
        if status != 200 {
            return Err(ApiError::upstream(format!("sponsorblock HTTP {status}")));
        }
        let body = resp
            .text()
            .await
            .map_err(|e| ApiError::upstream(format!("sponsorblock body failed: {e}")))?;
        let parsed = parse_sponsor_prefix_json(&body)
            .ok_or_else(|| ApiError::upstream("sponsorblock invalid JSON"))?;
        let result = parsed.get(bvid).cloned().unwrap_or_default();
        self.put_sponsor_bucket(cache_key, parsed);
        Ok(result)
    }

    fn put_sponsor_bucket(&self, key: String, videos: BTreeMap<String, Vec<SponsorSegment>>) {
        let mut cache = self.sponsor_cache.write();
        if cache.len() >= SPONSOR_MAX_BUCKETS {
            cache.clear();
        }
        cache.insert(
            key,
            SponsorBucket {
                fetched_at: Instant::now(),
                videos,
            },
        );
    }

    fn cookie_header(&self) -> Option<String> {
        self.storage
            .vault
            .get(&Mode::Bili)
            .map(|s| s.cookie_header)
            .filter(|c| !c.trim().is_empty())
    }

    async fn get_json(&self, url: &str) -> ProviderResult<Value> {
        let mut req = self
            .media
            .client()
            .get(url)
            .header("Referer", "https://www.bilibili.com/");
        if let Some(cookie) = self.cookie_header() {
            req = req.header("Cookie", cookie);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("bili request failed: {e}")))?;
        resp.json::<Value>()
            .await
            .map_err(|e| ApiError::upstream(format!("bili json decode failed: {e}")))
    }

    /// Fetches multi-segment 6-minute protobuf danmaku (`seg.so`, 4-way concurrent)
    /// deduplicated and sorted by timestamp, falling back cleanly to XML `list.so`.
    pub async fn danmaku_with_duration(
        &self,
        id: &str,
        duration_sec: u32,
    ) -> ProviderResult<Vec<DanmakuItem>> {
        let cid = if id.chars().all(|c| c.is_ascii_digit()) {
            id.to_string()
        } else {
            let det = self.detail(id).await?;
            det.card.r#ref.to_string()
        };
        if cid.is_empty() || cid == "0" {
            return Ok(Vec::new());
        }
        let segs = bili_danmaku_segment_count(duration_sec);
        let cookie = self.cookie_header();
        let media = self.media.clone();

        let seg_lists: Vec<Vec<DanmakuItem>> = stream::iter(1..=segs)
            .map(|idx| {
                let media = media.clone();
                let cid = cid.clone();
                let cookie = cookie.clone();
                async move {
                    let seg_url = format!(
                        "https://api.bilibili.com/x/v2/dm/web/seg.so?type=1&oid={cid}&segment_index={idx}"
                    );
                    let mut req = media
                        .client()
                        .get(&seg_url)
                        .header("Referer", "https://www.bilibili.com/");
                    if let Some(ref ck) = cookie {
                        req = req.header("Cookie", ck);
                    }
                    if let Ok(resp) = req.send().await {
                        if resp.status().is_success() {
                            if let Ok(bytes) = resp.bytes().await {
                                if !bytes.is_empty() && bytes[0] != b'{' && bytes[0] != b'<' {
                                    return parse_bili_danmaku_seg_proto(&bytes, 2500);
                                }
                            }
                        }
                    }
                    Vec::new()
                }
            })
            .buffer_unordered(4)
            .collect()
            .await;

        let mut merged: Vec<DanmakuItem> = seg_lists.into_iter().flatten().collect();
        if !merged.is_empty() {
            dedupe_and_sort_danmaku(&mut merged);
            return Ok(merged);
        }

        let url = format!("https://comment.bilibili.com/{cid}.xml");
        let resp = self
            .media
            .client()
            .get(&url)
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("bili danmaku failed: {e}")))?;
        let xml = resp
            .text()
            .await
            .map_err(|e| ApiError::upstream(format!("bili danmaku decode failed: {e}")))?;
        let mut xml_items = parse_bili_danmaku_xml(&xml);
        dedupe_and_sort_danmaku(&mut xml_items);
        Ok(xml_items)
    }

    async fn ensure_mixin_key(&self) -> ProviderResult<String> {
        if let Some(cached) = self.wbi.read().clone() {
            if cached.fetched_at.elapsed() < Duration::from_secs(30 * 60) {
                return Ok(cached.mixin_key);
            }
        }
        let v = self
            .get_json("https://api.bilibili.com/x/web-interface/nav")
            .await?;
        let img_url = v["data"]["wbi_img"]["img_url"].as_str().unwrap_or("");
        let sub_url = v["data"]["wbi_img"]["sub_url"].as_str().unwrap_or("");
        let img_key = extract_wbi_stem(img_url);
        let sub_key = extract_wbi_stem(sub_url);
        if img_key.is_empty() || sub_key.is_empty() {
            return Err(ApiError::upstream("failed to obtain Bilibili WBI keys"));
        }
        let mixin_key = compute_wbi_mixin_key(&img_key, &sub_key);
        *self.wbi.write() = Some(WbiKeys {
            mixin_key: mixin_key.clone(),
            fetched_at: Instant::now(),
        });
        Ok(mixin_key)
    }
}

/// Computes the 32-char Bilibili WBI mixin key from `img_key` + `sub_key`.
pub fn compute_wbi_mixin_key(img_key: &str, sub_key: &str) -> String {
    let raw: Vec<char> = format!("{img_key}{sub_key}").chars().collect();
    MIXIN_KEY_ENC_TAB
        .iter()
        .filter_map(|&idx| raw.get(idx).copied())
        .take(32)
        .collect()
}

/// Computes only the 32-char lowercase hex `w_rid` signature for Bilibili WBI.
pub fn sign_wbi_rid(params: &BTreeMap<String, String>, mixin_key: &str, wts: u64) -> String {
    let mut all = params.clone();
    all.insert("wts".into(), wts.to_string());
    let encoded: String = all
        .iter()
        .map(|(k, v)| {
            let filtered: String = v
                .chars()
                .filter(|c| !matches!(c, '!' | '\'' | '(' | ')' | '*'))
                .collect();
            format!(
                "{}={}",
                url_encode_rfc3986(k),
                url_encode_rfc3986(&filtered)
            )
        })
        .collect::<Vec<_>>()
        .join("&");

    let mut hasher = Md5::new();
    hasher.update(encoded.as_bytes());
    hasher.update(mixin_key.as_bytes());
    hex::encode(hasher.finalize())
}

/// Signs query parameters with Bilibili WBI (`wts` + `w_rid`).
pub fn sign_wbi_params(params: &BTreeMap<String, String>, mixin_key: &str, wts: u64) -> String {
    let mut all = params.clone();
    all.insert("wts".into(), wts.to_string());
    let encoded: String = all
        .iter()
        .map(|(k, v)| {
            let filtered: String = v
                .chars()
                .filter(|c| !matches!(c, '!' | '\'' | '(' | ')' | '*'))
                .collect();
            format!(
                "{}={}",
                url_encode_rfc3986(k),
                url_encode_rfc3986(&filtered)
            )
        })
        .collect::<Vec<_>>()
        .join("&");

    let mut hasher = Md5::new();
    hasher.update(encoded.as_bytes());
    hasher.update(mixin_key.as_bytes());
    let w_rid = hex::encode(hasher.finalize());
    format!("{encoded}&w_rid={w_rid}")
}

/// First 4 lowercase hex chars of SHA-256(bvid) for privacy-preserving SponsorBlock queries.
pub fn sponsor_prefix(bvid: &str) -> String {
    let mut hasher = Sha256::new();
    hasher.update(bvid.as_bytes());
    let digest = hex::encode(hasher.finalize());
    digest.chars().take(4).collect()
}

fn normalize_sponsor_base(server: &str) -> Option<String> {
    let mut s = server.trim().trim_end_matches('/').to_string();
    if let Some(stripped) = s.strip_suffix("/api") {
        s = stripped.trim_end_matches('/').to_string();
    }
    let parsed = url::Url::parse(&s).ok()?;
    if !matches!(parsed.scheme(), "http" | "https") || parsed.host_str().is_none() {
        return None;
    }
    Some(s)
}

pub fn parse_sponsor_prefix_json(raw: &str) -> Option<BTreeMap<String, Vec<SponsorSegment>>> {
    let arr: Vec<Value> = serde_json::from_str(raw).ok()?;
    let mut out: BTreeMap<String, Vec<SponsorSegment>> = BTreeMap::new();
    for v in arr {
        let vid = v["videoID"].as_str().unwrap_or("").to_string();
        if vid.is_empty() {
            continue;
        }
        let mut segs = Vec::new();
        if let Some(list) = v["segments"].as_array() {
            for s in list {
                let Some(pair) = s["segment"].as_array() else {
                    continue;
                };
                if pair.len() != 2 {
                    continue;
                }
                let start = pair[0].as_f64().unwrap_or(-1.0);
                let end = pair[1].as_f64().unwrap_or(-1.0);
                if start < 0.0 || end < start {
                    continue;
                }
                let cid = s["cid"]
                    .as_i64()
                    .or_else(|| s["cid"].as_str().and_then(|x| x.parse::<i64>().ok()))
                    .unwrap_or(0);
                let action = s["actionType"]
                    .as_str()
                    .filter(|a| !a.is_empty())
                    .unwrap_or("skip")
                    .to_string();
                segs.push(SponsorSegment {
                    uuid: s["UUID"].as_str().unwrap_or("").to_string(),
                    cid,
                    category: s["category"].as_str().unwrap_or("").to_string(),
                    action,
                    start_sec: start,
                    end_sec: end,
                });
            }
        }
        segs.sort_by(|a, b| a.start_sec.total_cmp(&b.start_sec));
        out.insert(vid, segs);
    }
    Some(out)
}

/// Zero-dependency pure-Rust protobuf decoder for Bilibili `DmSegMobileReply` (`/x/v2/dm/web/seg.so`).
pub fn parse_bili_danmaku_seg_proto(data: &[u8], limit: usize) -> Vec<DanmakuItem> {
    let mut items = Vec::new();
    let mut pos = 0usize;
    while pos < data.len() {
        let Some(tag) = read_proto_varint(data, &mut pos) else {
            break;
        };
        let field = tag >> 3;
        let wire = (tag & 0x7) as u8;
        if field == 0 || (field == 1 && wire != 2) {
            break;
        }
        if field == 1 {
            if limit > 0 && items.len() >= limit {
                break;
            }
            let Some(raw) = read_proto_bytes(data, &mut pos) else {
                break;
            };
            if let Some(dm) = parse_danmaku_elem_proto(raw) {
                items.push(dm);
            }
        } else if !skip_proto_field(data, &mut pos, wire) {
            break;
        }
    }
    items.sort_by(|a, b| a.time_sec.total_cmp(&b.time_sec));
    items
}

fn parse_danmaku_elem_proto(raw: &[u8]) -> Option<DanmakuItem> {
    let mut pos = 0usize;
    let mut progress_ms: i64 = 0;
    let mut mode: u8 = 1;
    let mut color: u32 = 0xFFFFFF;
    let mut text = String::new();
    while pos < raw.len() {
        let tag = read_proto_varint(raw, &mut pos)?;
        let field = tag >> 3;
        let wire = (tag & 0x7) as u8;
        match (field, wire) {
            (2, 0) => {
                let v = read_proto_varint(raw, &mut pos)? as i32;
                progress_ms = v.max(0) as i64;
            }
            (3, 0) => {
                mode = (read_proto_varint(raw, &mut pos)? & 0xFF) as u8;
            }
            (5, 0) => {
                color = (read_proto_varint(raw, &mut pos)? & 0xFFFFFF) as u32;
            }
            (7, 2) => {
                let b = read_proto_bytes(raw, &mut pos)?;
                text = String::from_utf8_lossy(b).trim().to_string();
            }
            _ => {
                if !skip_proto_field(raw, &mut pos, wire) {
                    break;
                }
            }
        }
    }
    if text.is_empty() {
        return None;
    }
    Some(DanmakuItem {
        time_sec: (progress_ms as f64) / 1000.0,
        text,
        color,
        mode,
        user: String::new(),
    })
}

fn read_proto_varint(buf: &[u8], pos: &mut usize) -> Option<u64> {
    let mut out = 0u64;
    let mut shift = 0u32;
    while *pos < buf.len() && shift < 64 {
        let b = buf[*pos];
        *pos += 1;
        out |= ((b & 0x7F) as u64) << shift;
        if (b & 0x80) == 0 {
            return Some(out);
        }
        shift += 7;
    }
    None
}

fn read_proto_bytes<'a>(buf: &'a [u8], pos: &mut usize) -> Option<&'a [u8]> {
    let len = read_proto_varint(buf, pos)? as usize;
    if len > buf.len().saturating_sub(*pos) {
        return None;
    }
    let slice = &buf[*pos..*pos + len];
    *pos += len;
    Some(slice)
}

fn skip_proto_field(buf: &[u8], pos: &mut usize, wire: u8) -> bool {
    match wire {
        0 => read_proto_varint(buf, pos).is_some(),
        1 => {
            if buf.len().saturating_sub(*pos) < 8 {
                return false;
            }
            *pos += 8;
            true
        }
        2 => read_proto_bytes(buf, pos).is_some(),
        5 => {
            if buf.len().saturating_sub(*pos) < 4 {
                return false;
            }
            *pos += 4;
            true
        }
        _ => false,
    }
}

fn extract_wbi_stem(raw_url: &str) -> String {
    raw_url
        .rsplit('/')
        .next()
        .unwrap_or("")
        .split('.')
        .next()
        .unwrap_or("")
        .to_string()
}

fn url_encode_rfc3986(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for b in s.bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_' | b'.' | b'~') {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{:02X}", b));
        }
    }
    out
}

/// Parses Bilibili XML danmaku (`<d p="time,mode,size,color,...">text</d>`).
pub fn parse_bili_danmaku_xml(xml: &str) -> Vec<DanmakuItem> {
    let mut items = Vec::new();
    let mut rest = xml;
    while let Some(start) = rest.find("<d p=\"") {
        let after_p = &rest[start + 6..];
        let Some(p_end) = after_p.find('"') else {
            break;
        };
        let attrs = &after_p[..p_end];
        let after_attr = &after_p[p_end..];
        let Some(tag_end) = after_attr.find('>') else {
            break;
        };
        let body_start = &after_attr[tag_end + 1..];
        let Some(close_idx) = body_start.find("</d>") else {
            break;
        };
        let text = unescape_xml(&body_start[..close_idx]);
        let parts: Vec<&str> = attrs.split(',').collect();
        if parts.len() >= 4 && !text.trim().is_empty() {
            let time_sec = parts[0].parse::<f64>().unwrap_or(0.0);
            let mode = parts[1].parse::<u8>().unwrap_or(1);
            let color = parts[3].parse::<u32>().unwrap_or(0xFFFFFF);
            items.push(DanmakuItem {
                time_sec,
                text,
                color,
                mode,
                user: String::new(),
            });
        }
        rest = &body_start[close_idx + 4..];
    }
    items.sort_by(|a, b| a.time_sec.total_cmp(&b.time_sec));
    items
}

fn unescape_xml(s: &str) -> String {
    s.replace("&amp;", "&")
        .replace("&lt;", "<")
        .replace("&gt;", ">")
        .replace("&quot;", "\"")
        .replace("&apos;", "'")
}

#[async_trait]
impl ModeProvider for BiliProvider {
    fn mode(&self) -> Mode {
        Mode::Bili
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: Mode::Bili,
            name: "B站".into(),
            label: "哔哩哔哩".into(),
            group: Some("video".into()),
            accent_color: "#fb7299".into(),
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
                "danmaku".into(),
                "comments".into(),
            ],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        vec![
            tab("popular", "热门", "grid"),
            tab("recommend", "推荐", "grid"),
            tab("ranking", "排行榜", "grid"),
        ]
    }

    async fn feed(
        &self,
        channel: &str,
        cursor: &str,
        _filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
        if channel == "ranking" {
            let rid: i64 = cursor.parse().unwrap_or(0).max(0);
            let url = if let Ok(mixin_key) = self.ensure_mixin_key().await {
                let wts = SystemTime::now()
                    .duration_since(UNIX_EPOCH)
                    .unwrap_or_default()
                    .as_secs();
                let mut params = BTreeMap::new();
                params.insert("rid".into(), rid.to_string());
                params.insert("type".into(), "all".into());
                let signed = sign_wbi_params(&params, &mixin_key, wts);
                format!("https://api.bilibili.com/x/web-interface/ranking/v2?{signed}")
            } else {
                format!("https://api.bilibili.com/x/web-interface/ranking/v2?rid={rid}&type=all")
            };
            let v = self.get_json(&url).await?;
            let list = v["data"]["list"].as_array().cloned().unwrap_or_default();
            let items: Vec<MediaCard> = list.iter().map(parse_bili_card).collect();
            return Ok(FeedPage {
                items,
                next_cursor: String::new(),
                has_more: false,
                ..Default::default()
            });
        }
        let pn: u32 = cursor.parse().unwrap_or(1).max(1);
        let url = format!(
            "https://api.bilibili.com/x/web-interface/popular?ps=20&pn={pn}"
        );
        let v = self.get_json(&url).await?;
        let list = v["data"]["list"].as_array().cloned().unwrap_or_default();
        let items: Vec<MediaCard> = list.iter().map(parse_bili_card).collect();
        let has_more = !v["data"]["no_more"].as_bool().unwrap_or(false) && !items.is_empty();
        Ok(FeedPage {
            items,
            next_cursor: (pn + 1).to_string(),
            has_more,
            ..Default::default()
        })
    }

    async fn suggest(&self, query: &str) -> ProviderResult<SuggestResponse> {
        let q = query.trim();
        if q.is_empty() {
            // Empty query returns Bilibili trending hot-search keywords.
            let mut words = Vec::new();
            if let Ok(mixin_key) = self.ensure_mixin_key().await {
                let wts = SystemTime::now()
                    .duration_since(UNIX_EPOCH)
                    .unwrap_or_default()
                    .as_secs();
                let mut params = BTreeMap::new();
                params.insert("limit".into(), "10".into());
                let signed = sign_wbi_params(&params, &mixin_key, wts);
                let url = format!("https://api.bilibili.com/x/web-interface/wbi/search/square?{signed}");
                if let Ok(v) = self.get_json(&url).await {
                    if let Some(arr) = v["data"]["trending"]["list"].as_array() {
                        for item in arr {
                            let kw = item["keyword"]
                                .as_str()
                                .or_else(|| item["show_name"].as_str())
                                .unwrap_or("")
                                .trim();
                            if !kw.is_empty() {
                                words.push(kw.to_string());
                            }
                        }
                    }
                }
            }
            if words.is_empty() {
                if let Ok(v) = self
                    .get_json("https://s.search.bilibili.com/main/hotword")
                    .await
                {
                    if let Some(arr) = v["list"].as_array() {
                        for item in arr {
                            let kw = item["keyword"]
                                .as_str()
                                .or_else(|| item["show_name"].as_str())
                                .unwrap_or("")
                                .trim();
                            if !kw.is_empty() {
                                words.push(kw.to_string());
                            }
                        }
                    }
                }
            }
            return Ok(SuggestResponse {
                query: String::new(),
                words,
            });
        }
        let url = format!(
            "https://s.search.bilibili.com/main/suggest?term={}&main_ver=v1",
            url_encode_rfc3986(q)
        );
        let v = self.get_json(&url).await?;
        let mut words = Vec::new();
        if let Some(arr) = v["result"]["tag"].as_array() {
            for item in arr {
                if let Some(w) = item["value"].as_str() {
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
        let page: u32 = cursor.parse().unwrap_or(1).max(1);
        let mixin_key = self.ensure_mixin_key().await?;
        let wts = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs();
        let mut params = BTreeMap::new();
        params.insert("keyword".into(), q.to_string());
        params.insert("page".into(), page.to_string());
        params.insert("search_type".into(), "video".into());
        let signed = sign_wbi_params(&params, &mixin_key, wts);
        let url = format!("https://api.bilibili.com/x/web-interface/wbi/search/type?{signed}");
        let v = self.get_json(&url).await?;
        let mut items = Vec::new();
        if let Some(arr) = v["data"]["result"].as_array() {
            for raw in arr {
                let bvid = raw["bvid"].as_str().unwrap_or("").to_string();
                if bvid.is_empty() {
                    continue;
                }
                let title = strip_em_tags(raw["title"].as_str().unwrap_or(""));
                let mut cover = raw["pic"].as_str().unwrap_or("").to_string();
                if cover.starts_with("//") {
                    cover = format!("https:{cover}");
                }
                items.push(MediaCard {
                    source: Mode::Bili,
                    id: bvid,
                    title,
                    author: raw["author"].as_str().unwrap_or("").to_string(),
                    author_id: raw["mid"].as_i64().map(|m| m.to_string()).unwrap_or_default(),
                    cover,
                    aspect: "16:9".into(),
                    ..Default::default()
                });
            }
        }
        Ok(SearchResponse {
            query: q.to_string(),
            has_more: !items.is_empty(),
            next_cursor: (page + 1).to_string(),
            items,
            ..Default::default()
        })
    }

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        let url = format!("https://api.bilibili.com/x/web-interface/view?bvid={}", url_encode_rfc3986(id));
        let v = self.get_json(&url).await?;
        let d = &v["data"];
        if d.is_null() {
            return Err(ApiError::not_found(format!("Bilibili video {id} not found")));
        }
        let card = parse_bili_card(d);
        let pages = d["pages"].as_array().cloned().unwrap_or_default();
        let episodes: Vec<Episode> = pages
            .iter()
            .enumerate()
            .map(|(i, p)| Episode {
                index: i as i32,
                id: p["cid"].as_i64().map(|c| c.to_string()).unwrap_or_default(),
                title: p["part"].as_str().unwrap_or("P1").to_string(),
                r#ref: p["cid"].as_i64().unwrap_or(0),
                duration_sec: p["duration"].as_i64().unwrap_or(0) as i32,
                ..Default::default()
            })
            .collect();
        Ok(DetailResponse {
            card,
            description: d["desc"].as_str().unwrap_or("").to_string(),
            routes: vec![Route {
                id: "default".into(),
                name: "默认线路".into(),
                episodes,
            }],
            like_count: d["stat"]["like"].as_i64().unwrap_or(0),
            comment_count: d["stat"]["reply"].as_i64().unwrap_or(0),
            can_collect: true,
            can_follow: true,
            ..Default::default()
        })
    }

    async fn play(&self, req: &PlayRequest, media_base_url: &str) -> ProviderResult<PlaySession> {
        let det = self.detail(&req.id).await?;
        let cid = det
            .routes
            .first()
            .and_then(|r| r.episodes.get(req.episode_index.max(0) as usize))
            .map(|e| e.r#ref)
            .unwrap_or(det.card.r#ref);
        if cid <= 0 {
            return Err(ApiError::not_found("missing Bilibili cid"));
        }
        let mixin_key = self.ensure_mixin_key().await?;
        let wts = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs();
        let mut params = BTreeMap::new();
        params.insert("bvid".into(), req.id.clone());
        params.insert("cid".into(), cid.to_string());
        params.insert("qn".into(), "80".into());
        params.insert("fnval".into(), "1".into());
        params.insert("platform".into(), "html5".into());
        let signed = sign_wbi_params(&params, &mixin_key, wts);
        let url = format!("https://api.bilibili.com/x/player/wbi/playurl?{signed}");
        let v = self.get_json(&url).await?;
        let stream_direct = v["data"]["durl"][0]["url"]
            .as_str()
            .ok_or_else(|| ApiError::upstream("no playable Bilibili stream URL returned"))?
            .to_string();
        let mut headers = BTreeMap::new();
        headers.insert("Referer".into(), "https://www.bilibili.com/".into());
        if let Some(cookie) = self.cookie_header() {
            headers.insert("Cookie".into(), cookie);
        }
        let stream_id = self
            .media
            .register_stream(stream_direct, Vec::new(), headers.clone());
        Ok(PlaySession {
            session_id: stream_id.clone(),
            source: Mode::Bili,
            id: req.id.clone(),
            title: det.card.title,
            stream_url: format!("{media_base_url}/media/{stream_id}"),
            format: "mp4".into(),
            duration_sec: det.card.duration_sec,
            quality: "1080P".into(),
            qualities: vec![QualityOption {
                id: "80".into(),
                label: "1080P".into(),
                width: 1920,
                height: 1080,
                fps: 30.0,
                codec: "avc1".into(),
            }],
            headers,
            danmaku_supported: true,
            ..Default::default()
        })
    }

    async fn danmaku(&self, id: &str) -> ProviderResult<Vec<DanmakuItem>> {
        self.danmaku_with_duration(id, 0).await
    }

    async fn comments(&self, id: &str, cursor: &str) -> ProviderResult<CommentsPage> {
        let aid = self.resolve_aid(id).await?;
        if aid <= 0 {
            return Ok(CommentsPage::default());
        }
        let pn: u32 = cursor.parse().unwrap_or(1).max(1);
        let url = format!(
            "https://api.bilibili.com/x/v2/reply?type=1&oid={aid}&pn={pn}&ps=20&sort=2"
        );
        let v = self.get_json(&url).await?;
        let items = parse_bili_comment_list(&v["data"]["replies"]);
        let total = v["data"]["page"]["count"]
            .as_i64()
            .unwrap_or(items.len() as i64);
        Ok(CommentsPage {
            total,
            has_more: !items.is_empty(),
            next_cursor: (pn + 1).to_string(),
            items,
        })
    }

    async fn comment_replies(
        &self,
        id: &str,
        comment_id: &str,
        cursor: &str,
    ) -> ProviderResult<CommentsPage> {
        let aid = self.resolve_aid(id).await?;
        if aid <= 0 || comment_id.trim().is_empty() {
            return Ok(CommentsPage::default());
        }
        let pn: u32 = cursor.parse().unwrap_or(1).max(1);
        let url = format!(
            "https://api.bilibili.com/x/v2/reply/reply?type=1&oid={aid}&root={}&pn={pn}&ps=20",
            url_encode_rfc3986(comment_id.trim())
        );
        let v = self.get_json(&url).await?;
        let items = parse_bili_comment_list(&v["data"]["replies"]);
        let total = v["data"]["page"]["count"]
            .as_i64()
            .unwrap_or(items.len() as i64);
        Ok(CommentsPage {
            total,
            has_more: !items.is_empty(),
            next_cursor: (pn + 1).to_string(),
            items,
        })
    }

    async fn interact(&self, req: &InteractRequest) -> ProviderResult<InteractResponse> {
        let (cookie, csrf) = self.require_write_auth()?;
        let action = req.action.trim().to_ascii_lowercase();
        let (url, form): (&str, Vec<(&str, String)>) = match action.as_str() {
            "like" | "unlike" => {
                let aid = self.resolve_aid(&req.id).await?;
                (
                    "https://api.bilibili.com/x/web-interface/archive/like",
                    vec![
                        ("aid", aid.to_string()),
                        ("like", if action == "like" { "1" } else { "2" }.into()),
                        ("csrf", csrf),
                    ],
                )
            }
            "coin" => {
                let aid = self.resolve_aid(&req.id).await?;
                let mult = req.value.clamp(1, 2);
                (
                    "https://api.bilibili.com/x/web-interface/coin/add",
                    vec![
                        ("aid", aid.to_string()),
                        ("multiply", mult.to_string()),
                        ("select_like", "1".into()),
                        ("csrf", csrf),
                    ],
                )
            }
            "collect" | "uncollect" => {
                let aid = self.resolve_aid(&req.id).await?;
                let fid = if !req.target_id.trim().is_empty() {
                    req.target_id.trim().to_string()
                } else {
                    return Err(ApiError::bad_request("missing targetId (favorite folder media_id)"));
                };
                let mut f = vec![
                    ("rid", aid.to_string()),
                    ("type", "2".into()),
                    ("csrf", csrf),
                ];
                if action == "collect" {
                    f.push(("add_media_ids", fid));
                } else {
                    f.push(("del_media_ids", fid));
                }
                ("https://api.bilibili.com/x/v3/fav/resource/deal", f)
            }
            "follow" | "unfollow" => {
                let mid = if !req.target_id.trim().is_empty() {
                    req.target_id.trim().to_string()
                } else {
                    req.id.trim().to_string()
                };
                if mid.is_empty() {
                    return Err(ApiError::bad_request("missing uploader mid"));
                }
                (
                    "https://api.bilibili.com/x/relation/modify",
                    vec![
                        ("fid", mid),
                        ("act", if action == "follow" { "1" } else { "2" }.into()),
                        ("re_src", "11".into()),
                        ("csrf", csrf),
                    ],
                )
            }
            other => {
                return Err(ApiError::bad_request(format!(
                    "unsupported bili interact action '{other}'"
                )));
            }
        };

        let resp = self
            .media
            .client()
            .post(url)
            .header("Referer", "https://www.bilibili.com/")
            .header("Origin", "https://www.bilibili.com")
            .header("Cookie", cookie)
            .form(&form)
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("bili interact failed: {e}")))?;
        let v: Value = resp
            .json()
            .await
            .map_err(|e| ApiError::upstream(format!("bili interact decode failed: {e}")))?;
        let code = v["code"].as_i64().unwrap_or(-1);
        let msg = v["message"].as_str().unwrap_or("").to_string();
        if code != 0 {
            if code == -101 || code == -111 {
                return Err(ApiError::need_login(format!("B站登录态或 CSRF 失效 ({code}): {msg}")));
            }
            return Err(ApiError::upstream(format!("B站交互失败 ({code}): {msg}")));
        }
        Ok(InteractResponse {
            ok: true,
            action,
            message: msg,
        })
    }

    async fn post_comment(&self, req: &PostCommentRequest) -> ProviderResult<PostCommentResponse> {
        let (cookie, csrf) = self.require_write_auth()?;
        let text = req.text.trim();
        if text.is_empty() {
            return Err(ApiError::bad_request("comment text is empty"));
        }
        let aid = self.resolve_aid(&req.id).await?;
        let mut form = vec![
            ("oid", aid.to_string()),
            ("type", "1".into()),
            ("message", text.to_string()),
            ("plat", "1".into()),
            ("csrf", csrf),
        ];
        if !req.parent_id.trim().is_empty() {
            let pid = req.parent_id.trim().to_string();
            form.push(("root", pid.clone()));
            form.push(("parent", pid));
        }
        let resp = self
            .media
            .client()
            .post("https://api.bilibili.com/x/v2/reply/add")
            .header("Referer", "https://www.bilibili.com/")
            .header("Origin", "https://www.bilibili.com")
            .header("Cookie", cookie)
            .form(&form)
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("bili post comment failed: {e}")))?;
        let v: Value = resp
            .json()
            .await
            .map_err(|e| ApiError::upstream(format!("bili post comment decode failed: {e}")))?;
        let code = v["code"].as_i64().unwrap_or(-1);
        let msg = v["message"].as_str().unwrap_or("").to_string();
        if code != 0 {
            if code == -101 || code == -111 {
                return Err(ApiError::need_login(format!("B站评论需要登录 ({code}): {msg}")));
            }
            return Err(ApiError::upstream(format!("B站发评失败 ({code}): {msg}")));
        }
        let rpid = v["data"]["rpid_str"]
            .as_str()
            .map(String::from)
            .or_else(|| v["data"]["rpid"].as_i64().map(|n| n.to_string()))
            .unwrap_or_default();
        Ok(PostCommentResponse {
            ok: true,
            comment_id: rpid,
            message: msg,
        })
    }
}

impl BiliProvider {
    async fn resolve_aid(&self, id: &str) -> ProviderResult<i64> {
        let trimmed = id.trim();
        if let Ok(n) = trimmed.parse::<i64>() {
            if n > 0 {
                return Ok(n);
            }
        }
        let det = self.detail(trimmed).await?;
        let aid = det
            .card
            .extra
            .get("aid")
            .and_then(|v| v.as_i64())
            .unwrap_or(0);
        if aid <= 0 {
            return Err(ApiError::not_found(format!("unable to resolve Bilibili aid for {id}")));
        }
        Ok(aid)
    }

    fn require_write_auth(&self) -> ProviderResult<(String, String)> {
        let cookie = self
            .cookie_header()
            .ok_or_else(|| ApiError::need_login("请先登录 B站 账号后再执行互动操作"))?;
        let csrf = extract_cookie_value(&cookie, "bili_jct")
            .ok_or_else(|| ApiError::need_login("B站 Cookie 缺少 bili_jct (CSRF)，请重新登录"))?;
        Ok((cookie, csrf))
    }
}

fn extract_cookie_value(cookie_header: &str, name: &str) -> Option<String> {
    for part in cookie_header.split(';') {
        if let Some((k, v)) = part.trim().split_once('=') {
            if k.trim() == name && !v.trim().is_empty() {
                return Some(v.trim().to_string());
            }
        }
    }
    None
}

fn parse_bili_comment_list(arr_val: &Value) -> Vec<CommentItem> {
    let mut items = Vec::new();
    let Some(replies) = arr_val.as_array() else {
        return items;
    };
    for r in replies {
        let ctime = r["ctime"].as_i64().unwrap_or(0);
        let created_at = chrono::DateTime::<chrono::Utc>::from_timestamp(ctime, 0)
            .unwrap_or_else(chrono::Utc::now);
        let place = r["reply_control"]["location"]
            .as_str()
            .unwrap_or("")
            .trim_start_matches("IP属地：")
            .to_string();
        let mut avatar = r["member"]["avatar"].as_str().unwrap_or("").to_string();
        if avatar.starts_with("http://") {
            avatar = format!("https://{}", &avatar["http://".len()..]);
        }
        items.push(CommentItem {
            id: r["rpid_str"].as_str().unwrap_or("").to_string(),
            author: r["member"]["uname"].as_str().unwrap_or("").to_string(),
            author_id: r["member"]["mid"].as_str().unwrap_or("").to_string(),
            avatar,
            text: r["content"]["message"].as_str().unwrap_or("").to_string(),
            place,
            likes: r["like"].as_i64().unwrap_or(0),
            replies: r["rcount"].as_i64().unwrap_or(0),
            liked: r["action"].as_i64().unwrap_or(0) == 1,
            created_at,
            reply_to: r["reply_control"]["sub_reply_entry_text"]
                .as_str()
                .unwrap_or("")
                .to_string(),
        });
    }
    items
}

fn bili_danmaku_segment_count(duration_sec: u32) -> u32 {
    if duration_sec == 0 {
        return 1;
    }
    duration_sec.div_ceil(360).clamp(1, 12)
}

fn dedupe_and_sort_danmaku(items: &mut Vec<DanmakuItem>) {
    items.sort_by(|a, b| a.time_sec.total_cmp(&b.time_sec));
    let mut seen = std::collections::HashSet::with_capacity(items.len());
    items.retain(|it| {
        let key = ((it.time_sec * 100.0) as i64, it.mode, it.text.clone());
        seen.insert(key)
    });
}

fn parse_bili_card(raw: &Value) -> MediaCard {
    let mut extra = BTreeMap::new();
    if let Some(aid) = raw["aid"].as_i64() {
        extra.insert("aid".into(), Value::from(aid));
    }
    if let Some(v) = raw["stat"]["view"].as_i64() {
        extra.insert("views".into(), Value::from(v));
    }
    if let Some(v) = raw["stat"]["like"].as_i64() {
        extra.insert("likes".into(), Value::from(v));
    }
    if let Some(v) = raw["stat"]["danmaku"].as_i64() {
        extra.insert("danmaku".into(), Value::from(v));
    }
    if let Some(v) = raw["pubdate"].as_i64() {
        extra.insert("pubdate".into(), Value::from(v));
    }
    if let Some(v) = raw["tid"].as_i64() {
        extra.insert("tid".into(), Value::from(v));
    }
    if let Some(s) = raw["desc"].as_str().filter(|s| !s.is_empty()) {
        extra.insert("desc".into(), Value::from(s));
    }
    if let Some(s) = raw["rcmd_reason"]["content"].as_str().filter(|s| !s.is_empty()) {
        extra.insert("rcmdReason".into(), Value::from(s));
    }
    let mut cover = raw["pic"].as_str().unwrap_or("").to_string();
    if cover.starts_with("//") {
        cover = format!("https:{cover}");
    }
    MediaCard {
        source: Mode::Bili,
        id: raw["bvid"].as_str().unwrap_or("").to_string(),
        title: raw["title"].as_str().unwrap_or("").to_string(),
        subtitle: raw["tname"].as_str().unwrap_or("").to_string(),
        author: raw["owner"]["name"].as_str().unwrap_or("").to_string(),
        author_id: raw["owner"]["mid"]
            .as_i64()
            .map(|m| m.to_string())
            .unwrap_or_default(),
        author_avatar: raw["owner"]["face"].as_str().map(String::from),
        cover,
        aspect: "16:9".into(),
        duration_sec: raw["duration"].as_i64().unwrap_or(0) as i32,
        r#ref: raw["cid"].as_i64().unwrap_or(0),
        extra,
        ..Default::default()
    }
}

fn strip_em_tags(s: &str) -> String {
    s.replace("<em class=\"keyword\">", "").replace("</em>", "")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn wbi_mixin_and_signature_deterministic() {
        let img = "7cd084941338484aae1ad9425b84077c";
        let sub = "4932caff0ff746eab6f01bf08b70ac45";
        let mixin = compute_wbi_mixin_key(img, sub);
        assert_eq!(mixin, "ea1db124af3c7062474693fa704f4ff8");

        let mut params = BTreeMap::new();
        params.insert("foo".into(), "114".into());
        params.insert("bar".into(), "514".into());
        params.insert("baz".into(), "1919810".into());
        let signed = sign_wbi_params(&params, &mixin, 1702204169);
        assert!(signed.contains("bar=514&baz=1919810&foo=114&wts=1702204169&w_rid="));
        assert_eq!(signed.split("w_rid=").nth(1).unwrap().len(), 32);
    }

    #[test]
    fn parse_danmaku_xml_sorts_by_timestamp() {
        let xml = r#"<i><d p="12.5,1,25,16777215,1700000000,0,abc,1">第二句 &amp; 666</d><d p="3.2,1,25,16711680,1700000000,0,def,2">第一句</d></i>"#;
        let list = parse_bili_danmaku_xml(xml);
        assert_eq!(list.len(), 2);
        assert_eq!(list[0].text, "第一句");
        assert_eq!(list[0].color, 16711680);
        assert_eq!(list[1].text, "第二句 & 666");
    }

    #[test]
    fn wbi_rid_matches_params_signature() {
        let mixin = "ea1db124af3c7062474693fa704f4ff8";
        let mut params = BTreeMap::new();
        params.insert("keyword".into(), "黑神话 悟空!()*'".into());
        params.insert("page".into(), "1".into());
        let full = sign_wbi_params(&params, mixin, 1702204169);
        let rid = sign_wbi_rid(&params, mixin, 1702204169);
        assert_eq!(full.split("w_rid=").nth(1).unwrap(), rid);
    }

    #[test]
    fn parse_danmaku_proto_decodes_and_sorts() {
        // Elem 1: progress=5000ms (field 2), mode=1 (field 3), color=0xFF0000 (field 5), content="second" (field 7)
        let mut elem1 = Vec::new();
        elem1.extend_from_slice(&[0x10, 0x88, 0x27]); // field 2 = 5000
        elem1.extend_from_slice(&[0x18, 0x01]);       // field 3 = 1
        elem1.extend_from_slice(&[0x28, 0x80, 0x80, 0xFC, 0x07]); // field 5 = 0xFF0000
        elem1.extend_from_slice(&[0x3A, 0x06]);
        elem1.extend_from_slice(b"second");

        // Elem 2: progress=1200ms (field 2), content="first" (field 7)
        let mut elem2 = Vec::new();
        elem2.extend_from_slice(&[0x10, 0xB0, 0x09]); // field 2 = 1200
        elem2.extend_from_slice(&[0x3A, 0x05]);
        elem2.extend_from_slice(b"first");

        let mut reply = Vec::new();
        reply.push(0x0A);
        reply.push(elem1.len() as u8);
        reply.extend_from_slice(&elem1);
        reply.push(0x0A);
        reply.push(elem2.len() as u8);
        reply.extend_from_slice(&elem2);

        let items = parse_bili_danmaku_seg_proto(&reply, 10);
        assert_eq!(items.len(), 2);
        assert_eq!(items[0].text, "first");
        assert!((items[0].time_sec - 1.2).abs() < 0.001);
        assert_eq!(items[1].text, "second");
        assert_eq!(items[1].color, 0xFF0000);
    }

    #[test]
    fn sponsor_prefix_and_json_parse_work() {
        assert_eq!(sponsor_prefix("BV1xx411c7mD").len(), 4);
        let raw = r#"[{"videoID":"BV1demo","segments":[{"UUID":"u1","cid":"123","category":"sponsor","actionType":"skip","segment":[30.5,75.0]}]}]"#;
        let parsed = parse_sponsor_prefix_json(raw).unwrap();
        let segs = parsed.get("BV1demo").unwrap();
        assert_eq!(segs.len(), 1);
        assert_eq!(segs[0].cid, 123);
        assert_eq!(segs[0].category, "sponsor");
        assert_eq!(segs[0].start_sec, 30.5);
    }

    #[test]
    fn bili_segment_count_and_dedupe_work() {
        assert_eq!(bili_danmaku_segment_count(0), 1);
        assert_eq!(bili_danmaku_segment_count(360), 1);
        assert_eq!(bili_danmaku_segment_count(361), 2);
        assert_eq!(bili_danmaku_segment_count(99999), 12);

        let mut list = vec![
            DanmakuItem { time_sec: 5.0, text: "666".into(), color: 0xFFFFFF, mode: 1, user: String::new() },
            DanmakuItem { time_sec: 2.0, text: "hi".into(), color: 0xFFFFFF, mode: 1, user: String::new() },
            DanmakuItem { time_sec: 5.0, text: "666".into(), color: 0xFFFFFF, mode: 1, user: String::new() },
        ];
        dedupe_and_sort_danmaku(&mut list);
        assert_eq!(list.len(), 2);
        assert_eq!(list[0].text, "hi");
        assert_eq!(list[1].text, "666");
    }
}
