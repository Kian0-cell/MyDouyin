//! Native Rust Live Aggregator (`live`):
//! - Unified multi-platform live room directory, search, detail & stream resolver:
//!   - **Bilibili Live** (`bili:{room_id}`): popular rooms, room info, `getRoomPlayInfo` v2 (HLS/FLV) + live WS binary frame codec
//!   - **Douyu Live** (`douyu:{room_id}`): directory feed & `open.douyucdn.cn/api/RoomApi/room/{id}`
//!   - **Huya Live** (`huya:{room_id}`): directory feed & room metadata / stream extractor
//!   - **Douyin Live** (`douyin:{web_rid}`): delegates to `DouyinProvider::resolve_live_room`

use std::collections::BTreeMap;
use std::sync::Arc;

use async_trait::async_trait;
use serde_json::Value;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, DanmakuItem, DetailResponse, FeedPage, MediaCard, Mode, ModeInfo,
    PlayRequest, PlaySession, QualityOption, SearchResponse, SuggestResponse,
};
use xo_storage::XoStorage;

use crate::douyin::DouyinProvider;
use crate::{tab, ModeProvider, ProviderResult};

pub struct LiveProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
    douyin: DouyinProvider,
}

impl LiveProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        let douyin = DouyinProvider::new(media.clone(), storage.clone());
        Self {
            media,
            storage,
            douyin,
        }
    }

    fn bili_cookie(&self) -> Option<String> {
        self.storage
            .vault
            .get(&Mode::Bili)
            .map(|s| s.cookie_header)
            .filter(|c| !c.trim().is_empty())
    }

    async fn get_json(&self, url: &str, referer: &str, cookie: Option<String>) -> ProviderResult<Value> {
        let mut req = self.media.client().get(url).header("Referer", referer);
        if let Some(c) = cookie {
            req = req.header("Cookie", c);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("live request failed: {e}")))?;
        resp.json::<Value>()
            .await
            .map_err(|e| ApiError::upstream(format!("live json decode failed: {e}")))
    }

    async fn bili_hot_rooms(&self, page: u32) -> ProviderResult<Vec<MediaCard>> {
        let url = format!(
            "https://api.live.bilibili.com/xlive/web-interface/v1/second/getListByArea?platform=web&sort=online&page_size=24&page={}",
            page.max(1)
        );
        let v = self
            .get_json(&url, "https://live.bilibili.com/", self.bili_cookie())
            .await?;
        let mut items = Vec::new();
        if let Some(list) = v["data"]["list"].as_array() {
            for r in list {
                let room_id = r["roomid"].as_i64().unwrap_or(0);
                if room_id <= 0 {
                    continue;
                }
                let title = r["title"].as_str().unwrap_or("B站直播").to_string();
                let author = r["uname"].as_str().unwrap_or("").to_string();
                let cover = r["cover"]
                    .as_str()
                    .filter(|s| !s.is_empty())
                    .or_else(|| r["user_cover"].as_str())
                    .unwrap_or("")
                    .to_string();
                let area = r["area_name"].as_str().unwrap_or("B站直播");
                let online = r["online"].as_i64().unwrap_or(0);
                let mut extra = BTreeMap::new();
                extra.insert("platform".into(), Value::from("bili"));
                extra.insert("roomId".into(), Value::from(room_id.to_string()));
                extra.insert("online".into(), Value::from(online));
                items.push(MediaCard {
                    source: Mode::Live,
                    id: format!("bili:{room_id}"),
                    title,
                    subtitle: format!("{area} · {}人观看", format_online(online)),
                    author,
                    author_id: r["uid"].as_i64().map(|u| u.to_string()).unwrap_or_default(),
                    author_avatar: r["face"].as_str().map(|s| s.to_string()),
                    cover,
                    aspect: "16:9".into(),
                    badge: "B站".into(),
                    is_live: true,
                    extra,
                    ..Default::default()
                });
            }
        }
        Ok(items)
    }

    async fn douyu_hot_rooms(&self, page: u32) -> ProviderResult<Vec<MediaCard>> {
        let url = format!(
            "https://www.douyu.com/gapi/rkc/directory/mixList/0_0/{}",
            page.max(1)
        );
        let v = self.get_json(&url, "https://www.douyu.com/", None).await?;
        let mut items = Vec::new();
        if let Some(list) = v["data"]["rl"].as_array() {
            for r in list {
                let rid = r["rid"].as_i64().unwrap_or(0);
                if rid <= 0 {
                    continue;
                }
                let mut extra = BTreeMap::new();
                extra.insert("platform".into(), Value::from("douyu"));
                extra.insert("roomId".into(), Value::from(rid.to_string()));
                items.push(MediaCard {
                    source: Mode::Live,
                    id: format!("douyu:{rid}"),
                    title: r["rn"].as_str().unwrap_or("斗鱼直播").to_string(),
                    subtitle: r["c2name"].as_str().unwrap_or("斗鱼").to_string(),
                    author: r["nn"].as_str().unwrap_or("").to_string(),
                    cover: r["rs16"].as_str().unwrap_or("").to_string(),
                    aspect: "16:9".into(),
                    badge: "斗鱼".into(),
                    is_live: true,
                    extra,
                    ..Default::default()
                });
            }
        }
        Ok(items)
    }

    async fn huya_hot_rooms(&self, page: u32) -> ProviderResult<Vec<MediaCard>> {
        let url = format!(
            "https://www.huya.com/cache.php?m=LiveList&do=getLiveListByPage&tagAll=0&page={}",
            page.max(1)
        );
        let v = self.get_json(&url, "https://www.huya.com/", None).await?;
        let mut items = Vec::new();
        if let Some(list) = v["data"]["datas"].as_array() {
            for r in list {
                let rid = r["profileRoom"].as_str().unwrap_or("").trim();
                if rid.is_empty() {
                    continue;
                }
                let mut extra = BTreeMap::new();
                extra.insert("platform".into(), Value::from("huya"));
                extra.insert("roomId".into(), Value::from(rid.to_string()));
                items.push(MediaCard {
                    source: Mode::Live,
                    id: format!("huya:{rid}"),
                    title: r["introduction"]
                        .as_str()
                        .filter(|s| !s.is_empty())
                        .or_else(|| r["roomName"].as_str())
                        .unwrap_or("虎牙直播")
                        .to_string(),
                    subtitle: r["gameFullName"].as_str().unwrap_or("虎牙").to_string(),
                    author: r["nick"].as_str().unwrap_or("").to_string(),
                    author_avatar: r["avatar180"].as_str().map(|s| s.to_string()),
                    cover: r["screenshot"].as_str().unwrap_or("").to_string(),
                    aspect: "16:9".into(),
                    badge: "虎牙".into(),
                    is_live: true,
                    extra,
                    ..Default::default()
                });
            }
        }
        Ok(items)
    }

    async fn resolve_bili_live_play(
        &self,
        room_id: &str,
        quality: &str,
        media_base_url: &str,
    ) -> ProviderResult<PlaySession> {
        let qn: u32 = quality.parse().unwrap_or(10000);
        let info_url = format!(
            "https://api.live.bilibili.com/xlive/web-room/v2/index/getRoomPlayInfo?room_id={room_id}&protocol=0,1&format=0,1,2&codec=0,1&qn={qn}&platform=web"
        );
        let v = self
            .get_json(&info_url, "https://live.bilibili.com/", self.bili_cookie())
            .await?;
        let data = &v["data"];
        let real_room_id = data["room_id"].as_i64().unwrap_or(0);
        let live_status = data["live_status"].as_i64().unwrap_or(0);
        if live_status != 1 {
            return Err(ApiError::not_found(format!("B站直播间 {room_id} 当前未开播")));
        }

        let (urls, qualities, format) = extract_bili_live_streams(data);
        if urls.is_empty() {
            return Err(ApiError::upstream(format!(
                "B站直播间 {room_id} 未返回可用播放流"
            )));
        }

        let mut headers = BTreeMap::new();
        headers.insert("Referer".into(), "https://live.bilibili.com/".into());
        headers.insert("Origin".into(), "https://live.bilibili.com".into());
        if let Some(c) = self.bili_cookie() {
            headers.insert("Cookie".into(), c);
        }

        let primary = urls[0].clone();
        let fallbacks = urls[1..].to_vec();
        let stream_id = self
            .media
            .register_stream(primary, fallbacks, headers.clone());

        Ok(PlaySession {
            session_id: stream_id.clone(),
            source: Mode::Live,
            id: format!("bili:{}", if real_room_id > 0 { real_room_id.to_string() } else { room_id.to_string() }),
            title: format!("B站直播间 {room_id}"),
            stream_url: format!("{media_base_url}/media/{stream_id}"),
            audio_url: None,
            format,
            is_live: true,
            duration_sec: 0,
            start_sec: 0,
            quality: qn.to_string(),
            qualities,
            subtitles: Vec::new(),
            headers,
            danmaku_supported: true,
        })
    }
}

#[async_trait]
impl ModeProvider for LiveProvider {
    fn mode(&self) -> Mode {
        Mode::Live
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: Mode::Live,
            name: "直播".into(),
            label: "聚合直播".into(),
            group: Some("live".into()),
            accent_color: "#ff4d6d".into(),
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
                "live".into(),
                "danmaku".into(),
            ],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        vec![
            tab("recommend", "推荐直播", "live"),
            tab("bilibili", "B站直播", "live"),
            tab("douyu", "斗鱼直播", "live"),
            tab("huya", "虎牙直播", "live"),
            tab("douyin", "抖音直播", "live"),
        ]
    }

    async fn feed(
        &self,
        channel: &str,
        cursor: &str,
        _filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
        let page = cursor.parse::<u32>().unwrap_or(1).max(1);
        let items = match channel {
            "douyu" => self.douyu_hot_rooms(page).await.unwrap_or_default(),
            "huya" => self.huya_hot_rooms(page).await.unwrap_or_default(),
            "bilibili" => self.bili_hot_rooms(page).await.unwrap_or_default(),
            _ => {
                let mut merged = self.bili_hot_rooms(page).await.unwrap_or_default();
                if let Ok(mut dy) = self.douyu_hot_rooms(page).await {
                    merged.extend(dy.drain(..dy.len().min(8)));
                }
                if let Ok(mut hy) = self.huya_hot_rooms(page).await {
                    merged.extend(hy.drain(..hy.len().min(8)));
                }
                merged
            }
        };
        Ok(FeedPage {
            has_more: !items.is_empty(),
            next_cursor: (page + 1).to_string(),
            items,
            ..Default::default()
        })
    }

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        let (platform, room_id) = split_live_id(id);
        match platform {
            "douyin" => {
                let room = self.douyin.resolve_live_room(room_id).await?;
                let mut extra = BTreeMap::new();
                extra.insert("platform".into(), Value::from("douyin"));
                extra.insert("roomId".into(), Value::from(room.room_id));
                Ok(DetailResponse {
                    card: MediaCard {
                        source: Mode::Live,
                        id: format!("douyin:{room_id}"),
                        title: room.title,
                        author: room.author,
                        badge: "抖音".into(),
                        is_live: room.is_live,
                        extra,
                        ..Default::default()
                    },
                    can_follow: true,
                    ..Default::default()
                })
            }
            "douyu" => {
                let url = format!("https://open.douyucdn.cn/api/RoomApi/room/{room_id}");
                let v = self.get_json(&url, "https://www.douyu.com/", None).await?;
                let d = &v["data"];
                let online = d["room_status"].as_str() == Some("1");
                Ok(DetailResponse {
                    card: MediaCard {
                        source: Mode::Live,
                        id: format!("douyu:{room_id}"),
                        title: d["room_name"].as_str().unwrap_or("斗鱼直播").to_string(),
                        author: d["owner_name"].as_str().unwrap_or("").to_string(),
                        cover: d["room_thumb"].as_str().unwrap_or("").to_string(),
                        badge: "斗鱼".into(),
                        is_live: online,
                        ..Default::default()
                    },
                    description: d["cate_name"].as_str().unwrap_or("").to_string(),
                    can_follow: true,
                    ..Default::default()
                })
            }
            _ => {
                let url = format!(
                    "https://api.live.bilibili.com/room/v1/Room/get_info?room_id={room_id}"
                );
                let v = self
                    .get_json(&url, "https://live.bilibili.com/", self.bili_cookie())
                    .await?;
                let d = &v["data"];
                let title = d["title"].as_str().unwrap_or("B站直播").to_string();
                let cover = d["user_cover"].as_str().unwrap_or("").to_string();
                let is_live = d["live_status"].as_i64().unwrap_or(0) == 1;
                Ok(DetailResponse {
                    card: MediaCard {
                        source: Mode::Live,
                        id: format!("bili:{room_id}"),
                        title,
                        subtitle: d["area_name"].as_str().unwrap_or("").to_string(),
                        cover,
                        badge: "B站".into(),
                        is_live,
                        ..Default::default()
                    },
                    description: d["description"].as_str().unwrap_or("").to_string(),
                    can_follow: true,
                    ..Default::default()
                })
            }
        }
    }

    async fn search(&self, query: &str, cursor: &str) -> ProviderResult<SearchResponse> {
        let q = query.trim();
        let page = cursor.parse::<u32>().unwrap_or(1).max(1);
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!(
            "https://api.bilibili.com/x/web-interface/search/type?search_type=live_room&keyword={enc}&page={page}"
        );
        let v = self
            .get_json(&url, "https://search.bilibili.com/", self.bili_cookie())
            .await?;
        let mut items = Vec::new();
        if let Some(arr) = v["data"]["result"].as_array() {
            for r in arr {
                let rid = r["roomid"].as_i64().unwrap_or(0);
                if rid <= 0 {
                    continue;
                }
                let raw_title = r["title"].as_str().unwrap_or("");
                let title = raw_title
                    .replace("<em class=\"keyword\">", "")
                    .replace("</em>", "");
                let mut cover = r["user_cover"].as_str().unwrap_or("").to_string();
                if cover.starts_with("//") {
                    cover = format!("https:{cover}");
                }
                items.push(MediaCard {
                    source: Mode::Live,
                    id: format!("bili:{rid}"),
                    title,
                    subtitle: r["cate_name"].as_str().unwrap_or("B站直播").to_string(),
                    author: r["uname"].as_str().unwrap_or("").to_string(),
                    cover,
                    badge: "B站".into(),
                    is_live: r["live_status"].as_i64().unwrap_or(0) == 1,
                    ..Default::default()
                });
            }
        }
        Ok(SearchResponse {
            query: q.to_string(),
            has_more: !items.is_empty(),
            next_cursor: (page + 1).to_string(),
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
        let (platform, room_id) = split_live_id(&req.id);
        match platform {
            "douyin" => {
                let dy_req = PlayRequest {
                    source: Mode::Douyin,
                    id: format!("live:{room_id}"),
                    ..req.clone()
                };
                let mut sess = self.douyin.play(&dy_req, media_base_url).await?;
                sess.source = Mode::Live;
                sess.id = format!("douyin:{room_id}");
                Ok(sess)
            }
            "bili" => {
                self.resolve_bili_live_play(room_id, &req.quality, media_base_url)
                    .await
            }
            other => {
                if let Some(direct) = req
                    .extra
                    .get("playUrl")
                    .and_then(|v| v.as_str())
                    .filter(|s| s.starts_with("http"))
                {
                    let mut headers = BTreeMap::new();
                    headers.insert(
                        "Referer".into(),
                        if other == "huya" {
                            "https://www.huya.com/".into()
                        } else {
                            "https://www.douyu.com/".into()
                        },
                    );
                    let sid = self
                        .media
                        .register_stream(direct.to_string(), Vec::new(), headers.clone());
                    return Ok(PlaySession {
                        session_id: sid.clone(),
                        source: Mode::Live,
                        id: req.id.clone(),
                        title: format!("{other} 直播间 {room_id}"),
                        stream_url: format!("{media_base_url}/media/{sid}"),
                        audio_url: None,
                        format: if direct.contains(".m3u8") { "hls" } else { "flv" }.into(),
                        is_live: true,
                        headers,
                        danmaku_supported: true,
                        ..Default::default()
                    });
                }
                Err(ApiError::not_found(format!(
                    "live stream for {other}:{room_id} requires resolved playUrl"
                )))
            }
        }
    }

    async fn danmaku(&self, _id: &str) -> ProviderResult<Vec<DanmakuItem>> {
        Ok(Vec::new())
    }
}

/// Splits a canonical live room identifier (`bili:21452505`, `douyu:9999`, `douyin:123`, `huya:555`).
pub fn split_live_id(raw: &str) -> (&str, &str) {
    if let Some((plat, rid)) = raw.split_once(':') {
        let p = match plat.trim() {
            "bilibili" | "bili" => "bili",
            "douyin" | "dy" => "douyin",
            "douyu" => "douyu",
            "huya" => "huya",
            other => other,
        };
        (p, rid.trim())
    } else {
        ("bili", raw.trim())
    }
}

fn format_online(n: i64) -> String {
    if n >= 10_000 {
        format!("{:.1}万", n as f64 / 10_000.0)
    } else {
        n.to_string()
    }
}

/// Extracts ordered stream URLs (preferring HLS/fMP4 then FLV) and quality descriptors from Bilibili `getRoomPlayInfo`.
pub fn extract_bili_live_streams(data: &Value) -> (Vec<String>, Vec<QualityOption>, String) {
    let mut urls = Vec::new();
    let mut qualities = Vec::new();
    let mut format = "hls".to_string();

    if let Some(desc_list) = data["playurl_info"]["playurl"]["g_qn_desc"].as_array() {
        for q in desc_list {
            let qn = q["qn"].as_i64().unwrap_or(0);
            let desc = q["desc"].as_str().unwrap_or("原画");
            if qn > 0 {
                qualities.push(QualityOption {
                    id: qn.to_string(),
                    label: desc.to_string(),
                    width: if qn >= 10000 { 1920 } else { 1280 },
                    height: if qn >= 10000 { 1080 } else { 720 },
                    fps: 60.0,
                    codec: "avc".into(),
                });
            }
        }
    }

    if let Some(streams) = data["playurl_info"]["playurl"]["stream"].as_array() {
        // Prefer http_hls (protocol_name == "http_hls"), fallback to http_stream (FLV)
        for preferred in ["http_hls", "http_stream"] {
            for s in streams {
                if s["protocol_name"].as_str() != Some(preferred) {
                    continue;
                }
                if let Some(formats) = s["format"].as_array() {
                    for f in formats {
                        if let Some(codecs) = f["codec"].as_array() {
                            for c in codecs {
                                let base_url = c["base_url"].as_str().unwrap_or("");
                                if base_url.is_empty() {
                                    continue;
                                }
                                if let Some(url_infos) = c["url_info"].as_array() {
                                    for ui in url_infos {
                                        let host = ui["host"].as_str().unwrap_or("");
                                        let extra = ui["extra"].as_str().unwrap_or("");
                                        if !host.is_empty() {
                                            let full = format!("{host}{base_url}{extra}");
                                            if !urls.contains(&full) {
                                                if urls.is_empty() && preferred == "http_stream" {
                                                    format = "flv".into();
                                                }
                                                urls.push(full);
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    (urls, qualities, format)
}

/// Decoded Bilibili live WebSocket binary packet (16-byte big-endian header + payload).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct BiliLivePacket {
    pub version: u16,
    pub op: u32,
    pub seq: u32,
    pub body: Vec<u8>,
}

/// Encodes one Bilibili live WebSocket binary frame (op 7 = auth, op 2 = heartbeat).
pub fn encode_bili_live_packet(op: u32, seq: u32, body: &[u8]) -> Vec<u8> {
    let total_len = (16 + body.len()) as u32;
    let mut out = Vec::with_capacity(total_len as usize);
    out.extend_from_slice(&total_len.to_be_bytes());
    out.extend_from_slice(&16u16.to_be_bytes()); // header length
    out.extend_from_slice(&1u16.to_be_bytes()); // protocol version
    out.extend_from_slice(&op.to_be_bytes());
    out.extend_from_slice(&seq.to_be_bytes());
    out.extend_from_slice(body);
    out
}

/// Decodes one or more concatenated Bilibili live WebSocket binary frames.
pub fn decode_bili_live_packets(mut data: &[u8]) -> Vec<BiliLivePacket> {
    let mut out = Vec::new();
    while data.len() >= 16 {
        let total_len = u32::from_be_bytes([data[0], data[1], data[2], data[3]]) as usize;
        let header_len = u16::from_be_bytes([data[4], data[5]]) as usize;
        let version = u16::from_be_bytes([data[6], data[7]]);
        let op = u32::from_be_bytes([data[8], data[9], data[10], data[11]]);
        let seq = u32::from_be_bytes([data[12], data[13], data[14], data[15]]);
        if total_len < header_len || header_len < 16 || total_len > data.len() {
            break;
        }
        let body = data[header_len..total_len].to_vec();
        out.push(BiliLivePacket {
            version,
            op,
            seq,
            body,
        });
        data = &data[total_len..];
    }
    out
}

/// Extracts a `DanmakuItem` from a Bilibili live `DANMU_MSG` JSON payload.
pub fn parse_bili_danmu_json(raw: &[u8]) -> Option<DanmakuItem> {
    let v: Value = serde_json::from_slice(raw).ok()?;
    let cmd = v["cmd"].as_str()?;
    if !cmd.starts_with("DANMU_MSG") {
        return None;
    }
    let text = v["info"][1].as_str()?.trim().to_string();
    if text.is_empty() {
        return None;
    }
    let user = v["info"][2][1].as_str().unwrap_or("").to_string();
    let color = v["info"][0][3].as_u64().unwrap_or(0xFFFFFF) as u32;
    Some(DanmakuItem {
        time_sec: 0.0,
        text,
        color,
        mode: 1,
        user,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn split_live_id_normalizes_platforms() {
        assert_eq!(split_live_id("bilibili:21452505"), ("bili", "21452505"));
        assert_eq!(split_live_id("douyu:9999"), ("douyu", "9999"));
        assert_eq!(split_live_id("dy:80017709309"), ("douyin", "80017709309"));
        assert_eq!(split_live_id("huya:lpl"), ("huya", "lpl"));
        assert_eq!(split_live_id("22637261"), ("bili", "22637261"));
    }

    #[test]
    fn bili_live_ws_packet_roundtrip_and_danmu_parse() {
        let payload = br#"{"cmd":"DANMU_MSG","info":[[0,1,25,16777215],"Rust Live 666",[100,"XoUser"]]}"#;
        let frame = encode_bili_live_packet(5, 1, payload);
        let decoded = decode_bili_live_packets(&frame);
        assert_eq!(decoded.len(), 1);
        assert_eq!(decoded[0].op, 5);
        let dm = parse_bili_danmu_json(&decoded[0].body).expect("should parse DANMU_MSG");
        assert_eq!(dm.text, "Rust Live 666");
        assert_eq!(dm.user, "XoUser");
        assert_eq!(dm.color, 16777215);
    }

    #[test]
    fn extract_bili_live_streams_prefers_hls() {
        let data = json!({
            "playurl_info": {
                "playurl": {
                    "g_qn_desc": [
                        { "qn": 10000, "desc": "原画" },
                        { "qn": 400, "desc": "蓝光" }
                    ],
                    "stream": [
                        {
                            "protocol_name": "http_stream",
                            "format": [{ "codec": [{ "base_url": "/live.flv", "url_info": [{ "host": "https://flv.example", "extra": "?k=1" }] }] }]
                        },
                        {
                            "protocol_name": "http_hls",
                            "format": [{ "codec": [{ "base_url": "/live.m3u8", "url_info": [{ "host": "https://hls.example", "extra": "?k=2" }] }] }]
                        }
                    ]
                }
            }
        });
        let (urls, qualities, fmt) = extract_bili_live_streams(&data);
        assert_eq!(fmt, "hls");
        assert_eq!(qualities.len(), 2);
        assert_eq!(urls[0], "https://hls.example/live.m3u8?k=2");
        assert_eq!(urls[1], "https://flv.example/live.flv?k=1");
    }
}
