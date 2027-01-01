//! Pure-Rust Bilibili engine with WBI signing, popular feed, search, suggest,
//! video detail, playurl resolution, and XML danmaku parsing.

use std::collections::BTreeMap;
use std::sync::Arc;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use async_trait::async_trait;
use md5::{Digest, Md5};
use parking_lot::RwLock;
use serde_json::Value;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, CommentItem, CommentsPage, DanmakuItem, DetailResponse, Episode,
    FeedPage, MediaCard, Mode, ModeInfo, PlayRequest, PlaySession, QualityOption, Route,
    SearchResponse, SuggestResponse,
};
use xo_storage::XoStorage;

use crate::{tab, ModeProvider, ProviderResult};

const MIXIN_KEY_ENC_TAB: [usize; 64] = [
    46, 47, 18, 2, 53, 8, 23, 32, 15, 50, 10, 31, 58, 3, 45, 35, 27, 43, 5, 49, 33, 9, 42, 19, 29,
    28, 14, 39, 12, 38, 41, 13, 37, 48, 7, 16, 24, 55, 40, 61, 26, 17, 0, 1, 60, 51, 30, 4, 22, 25,
    54, 21, 56, 59, 6, 63, 57, 62, 11, 36, 20, 34, 44, 52,
];

#[derive(Clone)]
struct WbiKeys {
    mixin_key: String,
    fetched_at: Instant,
}

pub struct BiliProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
    wbi: RwLock<Option<WbiKeys>>,
}

impl BiliProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        Self {
            media,
            storage,
            wbi: RwLock::new(None),
        }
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
        _channel: &str,
        cursor: &str,
        _filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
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
            return Ok(SuggestResponse {
                query: String::new(),
                words: Vec::new(),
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
        let cid = if id.chars().all(|c| c.is_ascii_digit()) {
            id.to_string()
        } else {
            let det = self.detail(id).await?;
            det.card.r#ref.to_string()
        };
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
        Ok(parse_bili_danmaku_xml(&xml))
    }

    async fn comments(&self, id: &str, cursor: &str) -> ProviderResult<CommentsPage> {
        let det = self.detail(id).await?;
        let aid = det
            .card
            .extra
            .get("aid")
            .and_then(|v| v.as_i64())
            .unwrap_or(0);
        if aid <= 0 {
            return Ok(CommentsPage::default());
        }
        let pn: u32 = cursor.parse().unwrap_or(1).max(1);
        let url = format!(
            "https://api.bilibili.com/x/v2/reply?type=1&oid={aid}&pn={pn}&ps=20&sort=2"
        );
        let v = self.get_json(&url).await?;
        let mut items = Vec::new();
        if let Some(replies) = v["data"]["replies"].as_array() {
            for r in replies {
                items.push(CommentItem {
                    id: r["rpid_str"].as_str().unwrap_or("").to_string(),
                    author: r["member"]["uname"].as_str().unwrap_or("").to_string(),
                    author_id: r["member"]["mid"].as_str().unwrap_or("").to_string(),
                    avatar: r["member"]["avatar"].as_str().unwrap_or("").to_string(),
                    text: r["content"]["message"].as_str().unwrap_or("").to_string(),
                    likes: r["like"].as_i64().unwrap_or(0),
                    replies: r["rcount"].as_i64().unwrap_or(0),
                    ..Default::default()
                });
            }
        }
        let total = v["data"]["page"]["count"].as_i64().unwrap_or(items.len() as i64);
        Ok(CommentsPage {
            total,
            has_more: !items.is_empty(),
            next_cursor: (pn + 1).to_string(),
            items,
        })
    }
}

fn parse_bili_card(raw: &Value) -> MediaCard {
    let mut extra = BTreeMap::new();
    if let Some(aid) = raw["aid"].as_i64() {
        extra.insert("aid".into(), Value::from(aid));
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
        cover: raw["pic"].as_str().unwrap_or("").to_string(),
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
}
