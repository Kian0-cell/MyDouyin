//! Pure-Rust 4-Platform Real-Time Live WebSocket Danmaku Engine (`live_ws`):
//! - **Bilibili Live** (`bili`): `getDanmuInfo` token/host discovery, 16-byte BE framing,
//!   op=7 auth, 30s op=2 heartbeat, zlib (v=2) + brotli (v=3) nested packet inflation,
//!   `DANMU_MSG` / `SEND_GIFT` / `SUPER_CHAT_MESSAGE` / `ONLINE_RANK_COUNT` decoding.
//! - **Douyu Live** (`douyu`): `wss://danmuproxy.douyu.com:8506/` failover pool, 12-byte LE STT
//!   framing (689 client / 690 server), `loginreq` + `joingroup` (`gid=-9999`) + 45s `mrkl`
//!   heartbeat, STT unescaping (`@S` -> `/`, `@A` -> `@`), `chatmsg` / `dgb` decoding.
//! - **Huya Live** (`huya`): `wss://cdnws.api.huya.com/`, pure-Rust Tars encoder/decoder,
//!   `WSRegisterGroup` subscribe + 60s `WSPingReq` heartbeat, `cmdType=7|22` -> `uri=1400`
//!   (`MessageNotice`, including `protoType=1` zlib inflate) decoding.
//! - **Douyin Live** (`douyin`): Protobuf `PushFrame` + gzip decompression + `Response` container +
//!   `WebcastChatMessage` / `WebcastGiftMessage` / `WebcastRoomUserSeqMessage` decoding +
//!   `PushFrame` ACK/heartbeat encoding and Webcast WSS pump.
//! - **LiveRoomHub**: deduplicates upstream connections by `(platform, room_id)` with shared
//!   `broadcast::Sender<LiveDanmakuEvent>` and automatic teardown when the last subscriber leaves.

use std::collections::BTreeMap;
use std::io::Read;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::Duration;

use flate2::read::{GzDecoder, ZlibDecoder};
use futures_util::{SinkExt, StreamExt};
use parking_lot::Mutex;
use serde_json::{json, Value};
use tokio::sync::{broadcast, oneshot};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::Message as WsMessage;
use xo_media::MediaProxy;
use xo_protocol::{LiveDanmakuEvent, Mode};
use xo_storage::XoStorage;

use crate::douyin::decode_douyin_live_chat_payload;
use crate::live::{decode_bili_live_packets, encode_bili_live_packet, parse_bili_danmu_json, split_live_id};

const MAX_INFLATE_BYTES: usize = 2 * 1024 * 1024;
const DOUYU_WS_HOSTS: &[&str] = &[
    "wss://danmuproxy.douyu.com:8506/",
    "wss://danmuproxy.douyu.com:8505/",
    "wss://danmuproxy.douyu.com:8504/",
    "wss://danmuproxy.douyu.com:8503/",
    "wss://danmuproxy.douyu.com:8502/",
    "wss://danmuproxy.douyu.com:8501/",
];
const HUYA_WS_URL: &str = "wss://cdnws.api.huya.com/";

struct ActiveRoom {
    tx: broadcast::Sender<LiveDanmakuEvent>,
    stop_tx: Option<oneshot::Sender<()>>,
}

/// Shared manager for live WebSocket danmaku room pumps across all 4 platforms.
pub struct LiveRoomHub {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
    rooms: Mutex<BTreeMap<String, ActiveRoom>>,
    relayed: Arc<AtomicU64>,
}

impl LiveRoomHub {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Arc<Self> {
        Arc::new(Self {
            media,
            storage,
            rooms: Mutex::new(BTreeMap::new()),
            relayed: Arc::new(AtomicU64::new(0)),
        })
    }

    pub fn active_count(&self) -> usize {
        self.rooms.lock().len()
    }

    pub fn messages_relayed(&self) -> u64 {
        self.relayed.load(Ordering::Relaxed)
    }

    /// Subscribes to a live room's real-time danmaku broadcast, spawning one shared upstream
    /// WebSocket pump if not already connected.
    pub fn subscribe(
        self: &Arc<Self>,
        mode_hint: &str,
        room_raw: &str,
    ) -> (String, String, broadcast::Receiver<LiveDanmakuEvent>) {
        let (platform, room_id) = normalize_live_target(mode_hint, room_raw);
        let key = format!("{platform}:{room_id}");

        let mut guard = self.rooms.lock();
        if let Some(existing) = guard.get(&key) {
            return (platform, room_id, existing.tx.subscribe());
        }

        let (tx, rx) = broadcast::channel(256);
        let (stop_tx, stop_rx) = oneshot::channel();
        guard.insert(
            key.clone(),
            ActiveRoom {
                tx: tx.clone(),
                stop_tx: Some(stop_tx),
            },
        );
        drop(guard);

        let hub = self.clone();
        let plat_clone = platform.clone();
        let rid_clone = room_id.clone();
        tokio::spawn(async move {
            run_room_pump(hub.clone(), plat_clone, rid_clone, tx, stop_rx).await;
            hub.rooms.lock().remove(&key);
        });

        (platform, room_id, rx)
    }

    /// Releases a room pump once all local subscribers have disconnected.
    pub fn maybe_cleanup(&self, platform: &str, room_id: &str) {
        let key = format!("{platform}:{room_id}");
        let mut guard = self.rooms.lock();
        if let Some(room) = guard.get(&key) {
            if room.tx.receiver_count() == 0 {
                if let Some(mut removed) = guard.remove(&key) {
                    if let Some(stop) = removed.stop_tx.take() {
                        let _ = stop.send(());
                    }
                }
            }
        }
    }

    fn emit(&self, tx: &broadcast::Sender<LiveDanmakuEvent>, ev: LiveDanmakuEvent) {
        self.relayed.fetch_add(1, Ordering::Relaxed);
        let _ = tx.send(ev);
    }
}

pub fn normalize_live_target(mode_hint: &str, room_raw: &str) -> (String, String) {
    if room_raw.contains(':') {
        let (p, r) = split_live_id(room_raw);
        return (p.to_string(), r.to_string());
    }
    let p = match mode_hint.trim().to_ascii_lowercase().as_str() {
        "douyin" | "dy" => "douyin",
        "douyu" => "douyu",
        "huya" => "huya",
        _ => "bili",
    };
    (p.to_string(), room_raw.trim().to_string())
}

async fn run_room_pump(
    hub: Arc<LiveRoomHub>,
    platform: String,
    room_id: String,
    tx: broadcast::Sender<LiveDanmakuEvent>,
    mut stop_rx: oneshot::Receiver<()>,
) {
    if room_id.is_empty() {
        return;
    }
    let mut backoff = Duration::from_secs(1);
    loop {
        if tx.receiver_count() == 0 {
            break;
        }
        let step = async {
            match platform.as_str() {
                "bili" => pump_bili_live(&hub, &room_id, &tx).await,
                "douyu" => pump_douyu_live(&hub, &room_id, &tx).await,
                "huya" => pump_huya_live(&hub, &room_id, &tx).await,
                "douyin" => pump_douyin_live(&hub, &room_id, &tx).await,
                _ => Ok(()),
            }
        };
        tokio::select! {
            _ = &mut stop_rx => break,
            res = step => {
                if let Err(err) = res {
                    let _ = tx.send(LiveDanmakuEvent {
                        platform: platform.clone(),
                        room_id: room_id.clone(),
                        kind: "status".into(),
                        text: format!("reconnecting: {err}"),
                        ..Default::default()
                    });
                }
            }
        }
        if tx.receiver_count() == 0 {
            break;
        }
        tokio::select! {
            _ = &mut stop_rx => break,
            _ = tokio::time::sleep(backoff) => {}
        }
        backoff = (backoff * 2).min(Duration::from_secs(20));
    }
}

// ---------------------------------------------------------------------------
// 1. Bilibili Live WebSocket (16B BE + zlib v=2 / brotli v=3 + 30s heartbeat)
// ---------------------------------------------------------------------------

async fn pump_bili_live(
    hub: &LiveRoomHub,
    room_id: &str,
    tx: &broadcast::Sender<LiveDanmakuEvent>,
) -> Result<(), String> {
    let rid: u64 = room_id
        .parse()
        .map_err(|_| format!("invalid bili room id '{room_id}'"))?;
    let cookie = hub
        .storage
        .vault
        .get(&Mode::Bili)
        .map(|s| s.cookie_header)
        .unwrap_or_default();

    let mut req = hub
        .media
        .client()
        .get(format!(
            "https://api.live.bilibili.com/xlive/web-room/v1/index/getDanmuInfo?id={rid}&type=0"
        ))
        .header("Referer", "https://live.bilibili.com/");
    if !cookie.is_empty() {
        req = req.header("Cookie", &cookie);
    }
    let info: Value = req
        .send()
        .await
        .map_err(|e| format!("bili getDanmuInfo failed: {e}"))?
        .json()
        .await
        .map_err(|e| format!("bili getDanmuInfo json failed: {e}"))?;

    let token = info["data"]["token"].as_str().unwrap_or("").to_string();
    let ws_url = info["data"]["host_list"][0]
        .as_object()
        .and_then(|h| {
            let host = h.get("host")?.as_str()?;
            let port = h.get("wss_port").and_then(|p| p.as_u64()).unwrap_or(443);
            Some(format!("wss://{host}:{port}/sub"))
        })
        .unwrap_or_else(|| "wss://broadcastlv.chat.bilibili.com:443/sub".into());

    let mut ws_req = ws_url
        .into_client_request()
        .map_err(|e| format!("bili ws request: {e}"))?;
    ws_req.headers_mut().insert(
        "User-Agent",
        xo_media::DEFAULT_UA.parse().unwrap(),
    );
    ws_req.headers_mut().insert(
        "Origin",
        "https://live.bilibili.com".parse().unwrap(),
    );

    let (ws, _) = tokio_tungstenite::connect_async(ws_req)
        .await
        .map_err(|e| format!("bili ws connect: {e}"))?;
    let (mut sink, mut stream) = ws.split();

    let uid = extract_cookie_u64(&cookie, "DedeUserID").unwrap_or(0);
    let buvid = extract_cookie_str(&cookie, "buvid3").unwrap_or_default();
    let auth_body = json!({
        "uid": uid,
        "roomid": rid,
        "protover": 3,
        "buvid": buvid,
        "platform": "web",
        "type": 2,
        "key": token,
    });
    let auth_frame = encode_bili_live_packet(7, 1, auth_body.to_string().as_bytes());
    sink.send(WsMessage::Binary(auth_frame.into()))
        .await
        .map_err(|e| format!("bili auth send: {e}"))?;

    let mut hb = tokio::time::interval(Duration::from_secs(30));
    hb.tick().await;
    let mut seq = 2u32;

    loop {
        tokio::select! {
            _ = hb.tick() => {
                if tx.receiver_count() == 0 {
                    break;
                }
                let ping = encode_bili_live_packet(2, seq, b"[object Object]");
                seq = seq.wrapping_add(1);
                if sink.send(WsMessage::Binary(ping.into())).await.is_err() {
                    break;
                }
            }
            msg = stream.next() => {
                let Some(Ok(frame)) = msg else { break };
                if let WsMessage::Binary(bytes) = frame {
                    for ev in decode_bili_ws_frame(&bytes, room_id) {
                        hub.emit(tx, ev);
                    }
                }
            }
        }
    }
    Ok(())
}

/// Decodes a raw Bilibili WebSocket binary message, recursively inflating zlib (v=2) and brotli (v=3) payloads.
pub fn decode_bili_ws_frame(data: &[u8], room_id: &str) -> Vec<LiveDanmakuEvent> {
    let mut out = Vec::new();
    for pkt in decode_bili_live_packets(data) {
        match pkt.op {
            3 if pkt.body.len() >= 4 => {
                let pop = u32::from_be_bytes([pkt.body[0], pkt.body[1], pkt.body[2], pkt.body[3]]) as i64;
                out.push(LiveDanmakuEvent {
                    platform: "bili".into(),
                    room_id: room_id.into(),
                    kind: "popularity".into(),
                    count: pop,
                    ..Default::default()
                });
            }
            5 => match pkt.version {
                2 => {
                    if let Some(raw) = inflate_zlib(&pkt.body) {
                        out.extend(decode_bili_ws_frame(&raw, room_id));
                    }
                }
                3 => {
                    if let Some(raw) = inflate_brotli(&pkt.body) {
                        out.extend(decode_bili_ws_frame(&raw, room_id));
                    }
                }
                _ => {
                    if let Some(ev) = parse_bili_live_event_json(&pkt.body, room_id) {
                        out.push(ev);
                    }
                }
            },
            _ => {}
        }
    }
    out
}

fn parse_bili_live_event_json(raw: &[u8], room_id: &str) -> Option<LiveDanmakuEvent> {
    if let Some(dm) = parse_bili_danmu_json(raw) {
        return Some(LiveDanmakuEvent {
            platform: "bili".into(),
            room_id: room_id.into(),
            kind: "danmaku".into(),
            user: dm.user,
            text: dm.text,
            color: dm.color,
            count: 1,
            price: 0.0,
        });
    }
    let v: Value = serde_json::from_slice(raw).ok()?;
    let cmd = v["cmd"].as_str()?;
    match cmd {
        "SEND_GIFT" => {
            let d = &v["data"];
            Some(LiveDanmakuEvent {
                platform: "bili".into(),
                room_id: room_id.into(),
                kind: "gift".into(),
                user: d["uname"].as_str().unwrap_or("").into(),
                text: d["giftName"].as_str().unwrap_or("礼物").into(),
                color: 0xFFB800,
                count: d["num"].as_i64().unwrap_or(1),
                price: d["price"].as_f64().unwrap_or(0.0) / 1000.0,
            })
        }
        "SUPER_CHAT_MESSAGE" => {
            let d = &v["data"];
            Some(LiveDanmakuEvent {
                platform: "bili".into(),
                room_id: room_id.into(),
                kind: "superchat".into(),
                user: d["user_info"]["uname"].as_str().unwrap_or("").into(),
                text: d["message"].as_str().unwrap_or("").into(),
                color: 0xFF4D6D,
                count: 1,
                price: d["price"].as_f64().unwrap_or(0.0),
            })
        }
        "ONLINE_RANK_COUNT" => Some(LiveDanmakuEvent {
            platform: "bili".into(),
            room_id: room_id.into(),
            kind: "popularity".into(),
            count: v["data"]["count"].as_i64().unwrap_or(0),
            ..Default::default()
        }),
        _ => None,
    }
}

// ---------------------------------------------------------------------------
// 2. Douyu Live WebSocket (12B LE STT framing + 45s mrkl heartbeat)
// ---------------------------------------------------------------------------

async fn pump_douyu_live(
    hub: &LiveRoomHub,
    room_id: &str,
    tx: &broadcast::Sender<LiveDanmakuEvent>,
) -> Result<(), String> {
    let mut connected = None;
    for host in DOUYU_WS_HOSTS {
        if let Ok((ws, _)) = tokio_tungstenite::connect_async(*host).await {
            connected = Some(ws);
            break;
        }
    }
    let ws = connected.ok_or_else(|| "douyu danmuproxy unreachable".to_string())?;
    let (mut sink, mut stream) = ws.split();

    let login = encode_douyu_stt_frame(&format!("type@=loginreq/roomid@={room_id}/"));
    let join = encode_douyu_stt_frame(&format!("type@=joingroup/rid@={room_id}/gid@=-9999/"));
    sink.send(WsMessage::Binary(login.into()))
        .await
        .map_err(|e| format!("douyu loginreq: {e}"))?;
    sink.send(WsMessage::Binary(join.into()))
        .await
        .map_err(|e| format!("douyu joingroup: {e}"))?;

    let mut hb = tokio::time::interval(Duration::from_secs(45));
    hb.tick().await;
    loop {
        tokio::select! {
            _ = hb.tick() => {
                if tx.receiver_count() == 0 {
                    break;
                }
                let ping = encode_douyu_stt_frame("type@=mrkl/");
                if sink.send(WsMessage::Binary(ping.into())).await.is_err() {
                    break;
                }
            }
            msg = stream.next() => {
                let Some(Ok(frame)) = msg else { break };
                if let WsMessage::Binary(bytes) = frame {
                    for ev in decode_douyu_stt_frames(&bytes, room_id) {
                        hub.emit(tx, ev);
                    }
                }
            }
        }
    }
    Ok(())
}

/// Encodes one Douyu STT binary packet (4B len + 4B len + 2B type=689 + 2B reserved + payload + NUL).
pub fn encode_douyu_stt_frame(body: &str) -> Vec<u8> {
    let payload_len = body.len() + 1; // trailing '\0'
    let frame_len = (4 + 2 + 2 + payload_len) as u32;
    let mut out = Vec::with_capacity(4 + frame_len as usize);
    out.extend_from_slice(&frame_len.to_le_bytes());
    out.extend_from_slice(&frame_len.to_le_bytes());
    out.extend_from_slice(&689u16.to_le_bytes()); // client -> server
    out.extend_from_slice(&0u16.to_le_bytes());
    out.extend_from_slice(body.as_bytes());
    out.push(0);
    out
}

/// Decodes one or more concatenated Douyu STT frames into normalized `LiveDanmakuEvent`s.
pub fn decode_douyu_stt_frames(mut data: &[u8], room_id: &str) -> Vec<LiveDanmakuEvent> {
    let mut out = Vec::new();
    while data.len() >= 12 {
        let len = u32::from_le_bytes([data[0], data[1], data[2], data[3]]) as usize;
        if len < 8 || 4 + len > data.len() {
            break;
        }
        let body = &data[12..4 + len];
        let text = String::from_utf8_lossy(body.strip_suffix(&[0]).unwrap_or(body));
        let fields = parse_douyu_stt(&text);
        match fields.get("type").map(String::as_str) {
            Some("chatmsg") => {
                let txt = fields.get("txt").cloned().unwrap_or_default();
                if !txt.trim().is_empty() {
                    let col_id = fields
                        .get("col")
                        .and_then(|s| s.parse::<u8>().ok())
                        .unwrap_or(0);
                    out.push(LiveDanmakuEvent {
                        platform: "douyu".into(),
                        room_id: room_id.into(),
                        kind: "danmaku".into(),
                        user: fields.get("nn").cloned().unwrap_or_default(),
                        text: txt,
                        color: douyu_color(col_id),
                        count: 1,
                        price: 0.0,
                    });
                }
            }
            Some("dgb") => {
                out.push(LiveDanmakuEvent {
                    platform: "douyu".into(),
                    room_id: room_id.into(),
                    kind: "gift".into(),
                    user: fields.get("nn").cloned().unwrap_or_default(),
                    text: format!("礼物 #{}", fields.get("gfid").map(String::as_str).unwrap_or("0")),
                    color: 0xFFB800,
                    count: fields
                        .get("gfcnt")
                        .and_then(|s| s.parse::<i64>().ok())
                        .unwrap_or(1),
                    price: 0.0,
                });
            }
            _ => {}
        }
        data = &data[4 + len..];
    }
    out
}

pub fn parse_douyu_stt(raw: &str) -> BTreeMap<String, String> {
    let mut map = BTreeMap::new();
    for part in raw.split('/') {
        if let Some((k, v)) = part.split_once("@=") {
            map.insert(unescape_stt(k), unescape_stt(v));
        }
    }
    map
}

fn unescape_stt(s: &str) -> String {
    s.replace("@S", "/").replace("@A", "@")
}

fn douyu_color(col: u8) -> u32 {
    match col {
        1 => 0xFF0000,
        2 => 0x1E87F0,
        3 => 0x7AC84B,
        4 => 0xFF7F00,
        5 => 0x9B39F4,
        6 => 0xFF69B4,
        _ => 0xFFFFFF,
    }
}

// ---------------------------------------------------------------------------
// 3. Huya Live WebSocket (Tars framing + WSRegisterGroup + uri=1400 decoder)
// ---------------------------------------------------------------------------

async fn pump_huya_live(
    hub: &LiveRoomHub,
    room_id: &str,
    tx: &broadcast::Sender<LiveDanmakuEvent>,
) -> Result<(), String> {
    let (l_presenter_uid, l_sub_channel) = resolve_huya_channel_ids(hub, room_id).await?;
    let (ws, _) = tokio_tungstenite::connect_async(HUYA_WS_URL)
        .await
        .map_err(|e| format!("huya ws connect: {e}"))?;
    let (mut sink, mut stream) = ws.split();

    let reg = encode_huya_register_group(l_presenter_uid, l_sub_channel);
    sink.send(WsMessage::Binary(reg.into()))
        .await
        .map_err(|e| format!("huya register send: {e}"))?;

    let mut hb = tokio::time::interval(Duration::from_secs(60));
    hb.tick().await;
    loop {
        tokio::select! {
            _ = hb.tick() => {
                if tx.receiver_count() == 0 {
                    break;
                }
                let ping = encode_huya_heartbeat();
                if sink.send(WsMessage::Binary(ping.into())).await.is_err() {
                    break;
                }
            }
            msg = stream.next() => {
                let Some(Ok(frame)) = msg else { break };
                if let WsMessage::Binary(bytes) = frame {
                    for ev in decode_huya_tars_frame(&bytes, room_id) {
                        hub.emit(tx, ev);
                    }
                }
            }
        }
    }
    Ok(())
}

async fn resolve_huya_channel_ids(hub: &LiveRoomHub, room_id: &str) -> Result<(i64, i64), String> {
    if let Ok(n) = room_id.parse::<i64>() {
        if n > 0 {
            return Ok((n, n));
        }
    }
    let url = format!("https://m.huya.com/{room_id}");
    let html = hub
        .media
        .client()
        .get(&url)
        .header("Referer", "https://www.huya.com/")
        .send()
        .await
        .map_err(|e| format!("huya room lookup: {e}"))?
        .text()
        .await
        .map_err(|e| format!("huya room html: {e}"))?;
    let lp = extract_json_i64(&html, "\"lPresenterUid\":").unwrap_or(0);
    let sub = extract_json_i64(&html, "\"lSubChannelId\":").unwrap_or(lp);
    if lp <= 0 {
        return Err(format!("huya room {room_id} channel id not found"));
    }
    Ok((lp, sub))
}

fn extract_json_i64(haystack: &str, needle: &str) -> Option<i64> {
    let idx = haystack.find(needle)? + needle.len();
    let rest = haystack[idx..].trim_start();
    let digits: String = rest
        .chars()
        .take_while(|c| c.is_ascii_digit() || *c == '-')
        .collect();
    digits.parse::<i64>().ok()
}

/// Encodes Huya WSRegisterGroup command (cmdType=16) subscribing to live chat + notice groups.
pub fn encode_huya_register_group(top_sid: i64, sub_sid: i64) -> Vec<u8> {
    let g1 = format!("live:{top_sid}");
    let g2 = format!("chat:{sub_sid}");
    let mut list = Vec::new();
    tars_write_head(&mut list, 9, 0);
    tars_write_int(&mut list, 0, 2);
    tars_write_string(&mut list, 0, &g1);
    tars_write_string(&mut list, 0, &g2);
    let mut req = Vec::new();
    req.extend_from_slice(&list);
    let mut cmd = Vec::new();
    tars_write_int(&mut cmd, 0, 16); // EWSCmdC2S_RegisterGroupReq
    tars_write_bytes(&mut cmd, 1, &req);
    cmd
}

pub fn encode_huya_heartbeat() -> Vec<u8> {
    let mut cmd = Vec::new();
    tars_write_int(&mut cmd, 0, 20); // Heartbeat ping
    tars_write_bytes(&mut cmd, 1, &[]);
    cmd
}

/// Decodes one Huya Tars WebSocket frame (`cmdType=7|22` -> `WSPushMessage` uri=1400 `MessageNotice`).
pub fn decode_huya_tars_frame(buf: &[u8], room_id: &str) -> Vec<LiveDanmakuEvent> {
    let cf = tars_read_fields(buf);
    let cmd_type = cf.get_int(0).unwrap_or(-1);
    if cmd_type != 7 && cmd_type != 22 {
        return Vec::new();
    }
    let Some(vdata) = cf.get_bytes(1) else {
        return Vec::new();
    };
    let pf = tars_read_fields(vdata);
    let uri = pf.get_int(1).unwrap_or(0);
    if uri != 1400 {
        return Vec::new();
    }
    let Some(raw_payload) = pf.get_bytes(2) else {
        return Vec::new();
    };
    let proto_type = pf.get_int(4).unwrap_or(0);
    let inflated_holder;
    let payload: &[u8] = if proto_type == 1 {
        let Some(dec) = inflate_zlib(raw_payload) else {
            return Vec::new();
        };
        inflated_holder = dec;
        &inflated_holder
    } else {
        raw_payload
    };

    let notice = tars_read_fields(payload);
    let Some(content) = notice.get_str(3) else {
        return Vec::new();
    };
    let text = content.trim().to_string();
    if text.is_empty() {
        return Vec::new();
    }
    let user = notice
        .get_bytes(0)
        .map(tars_read_fields)
        .and_then(|u| u.get_str(2).map(|s| s.trim().to_string()))
        .unwrap_or_default();
    if user == "系统消息" {
        return Vec::new();
    }
    let color = notice
        .get_bytes(6)
        .map(tars_read_fields)
        .and_then(|f| f.get_int(0))
        .filter(|&c| c > 0 && c != 0xFFFFFF)
        .map(|c| (c as u32) & 0x00FF_FFFF)
        .unwrap_or(0xFFFFFF);

    vec![LiveDanmakuEvent {
        platform: "huya".into(),
        room_id: room_id.into(),
        kind: "danmaku".into(),
        user,
        text,
        color,
        count: 1,
        price: 0.0,
    }]
}

// Minimal pure-Rust Tars wire reader/writer covering scalars, strings, simple-list bytes, and structs.
#[derive(Default)]
struct TarsFields {
    ints: BTreeMap<u8, i64>,
    strings: BTreeMap<u8, String>,
    bytes: BTreeMap<u8, Vec<u8>>,
}

impl TarsFields {
    fn get_int(&self, tag: u8) -> Option<i64> {
        self.ints.get(&tag).copied()
    }
    fn get_str(&self, tag: u8) -> Option<&str> {
        self.strings.get(&tag).map(String::as_str)
    }
    fn get_bytes(&self, tag: u8) -> Option<&[u8]> {
        self.bytes.get(&tag).map(Vec::as_slice)
    }
}

pub fn tars_write_head(dst: &mut Vec<u8>, ty: u8, tag: u8) {
    if tag < 15 {
        dst.push((tag << 4) | (ty & 0x0F));
    } else {
        dst.push(0xF0 | (ty & 0x0F));
        dst.push(tag);
    }
}

pub fn tars_write_int(dst: &mut Vec<u8>, tag: u8, val: i64) {
    if val == 0 {
        tars_write_head(dst, 12, tag);
    } else if i8::try_from(val).is_ok() {
        tars_write_head(dst, 0, tag);
        dst.push(val as i8 as u8);
    } else if i16::try_from(val).is_ok() {
        tars_write_head(dst, 1, tag);
        dst.extend_from_slice(&(val as i16).to_be_bytes());
    } else if i32::try_from(val).is_ok() {
        tars_write_head(dst, 2, tag);
        dst.extend_from_slice(&(val as i32).to_be_bytes());
    } else {
        tars_write_head(dst, 3, tag);
        dst.extend_from_slice(&val.to_be_bytes());
    }
}

pub fn tars_write_string(dst: &mut Vec<u8>, tag: u8, s: &str) {
    let b = s.as_bytes();
    if b.len() < 256 {
        tars_write_head(dst, 6, tag);
        dst.push(b.len() as u8);
    } else {
        tars_write_head(dst, 7, tag);
        dst.extend_from_slice(&(b.len() as u32).to_be_bytes());
    }
    dst.extend_from_slice(b);
}

pub fn tars_write_bytes(dst: &mut Vec<u8>, tag: u8, b: &[u8]) {
    tars_write_head(dst, 13, tag);
    tars_write_head(dst, 0, 0);
    tars_write_int(dst, 0, b.len() as i64);
    dst.extend_from_slice(b);
}

fn tars_read_head(buf: &[u8], pos: &mut usize) -> Option<(u8, u8)> {
    let b = *buf.get(*pos)?;
    *pos += 1;
    let ty = b & 0x0F;
    let mut tag = b >> 4;
    if tag == 15 {
        tag = *buf.get(*pos)?;
        *pos += 1;
    }
    Some((ty, tag))
}

fn tars_read_int_val(buf: &[u8], pos: &mut usize, ty: u8) -> Option<i64> {
    match ty {
        12 => Some(0),
        0 => {
            let v = *buf.get(*pos)? as i8 as i64;
            *pos += 1;
            Some(v)
        }
        1 => {
            let s = buf.get(*pos..*pos + 2)?;
            *pos += 2;
            Some(i16::from_be_bytes([s[0], s[1]]) as i64)
        }
        2 => {
            let s = buf.get(*pos..*pos + 4)?;
            *pos += 4;
            Some(i32::from_be_bytes([s[0], s[1], s[2], s[3]]) as i64)
        }
        3 => {
            let s = buf.get(*pos..*pos + 8)?;
            *pos += 8;
            Some(i64::from_be_bytes([
                s[0], s[1], s[2], s[3], s[4], s[5], s[6], s[7],
            ]))
        }
        _ => None,
    }
}

fn tars_read_fields(buf: &[u8]) -> TarsFields {
    let mut fields = TarsFields::default();
    let mut pos = 0usize;
    while pos < buf.len() {
        let Some((ty, tag)) = tars_read_head(buf, &mut pos) else {
            break;
        };
        match ty {
            0 | 1 | 2 | 3 | 12 => {
                let Some(v) = tars_read_int_val(buf, &mut pos, ty) else {
                    break;
                };
                fields.ints.insert(tag, v);
            }
            4 => {
                if pos + 4 > buf.len() {
                    break;
                }
                pos += 4;
            }
            5 => {
                if pos + 8 > buf.len() {
                    break;
                }
                pos += 8;
            }
            6 => {
                let Some(&n) = buf.get(pos) else { break };
                pos += 1;
                let Some(slice) = buf.get(pos..pos + n as usize) else {
                    break;
                };
                pos += n as usize;
                if let Ok(s) = std::str::from_utf8(slice) {
                    fields.strings.insert(tag, s.to_string());
                }
            }
            7 => {
                let Some(len_b) = buf.get(pos..pos + 4) else {
                    break;
                };
                pos += 4;
                let n = u32::from_be_bytes([len_b[0], len_b[1], len_b[2], len_b[3]]) as usize;
                let Some(slice) = buf.get(pos..pos + n) else {
                    break;
                };
                pos += n;
                if let Ok(s) = std::str::from_utf8(slice) {
                    fields.strings.insert(tag, s.to_string());
                }
            }
            10 => {
                // Struct begin -> scan until matching struct end (type 11)
                let start = pos;
                let mut depth = 1usize;
                while pos < buf.len() && depth > 0 {
                    let Some((ity, _)) = tars_read_head(buf, &mut pos) else {
                        break;
                    };
                    match ity {
                        10 => depth += 1,
                        11 => depth -= 1,
                        _ => {
                            if !tars_skip_value(buf, &mut pos, ity) {
                                break;
                            }
                        }
                    }
                }
                let end = pos.saturating_sub(1);
                if end >= start && end <= buf.len() {
                    fields.bytes.insert(tag, buf[start..end].to_vec());
                }
            }
            11 => break,
            13 => {
                // SimpleList (bytes): type byte (0) + length int + raw bytes
                let Some((_elem_ty, _)) = tars_read_head(buf, &mut pos) else {
                    break;
                };
                let Some((len_ty, _)) = tars_read_head(buf, &mut pos) else {
                    break;
                };
                let Some(n) = tars_read_int_val(buf, &mut pos, len_ty) else {
                    break;
                };
                let n = n.max(0) as usize;
                let Some(slice) = buf.get(pos..pos + n) else {
                    break;
                };
                pos += n;
                fields.bytes.insert(tag, slice.to_vec());
            }
            _ => {
                if !tars_skip_value(buf, &mut pos, ty) {
                    break;
                }
            }
        }
    }
    fields
}

fn tars_skip_value(buf: &[u8], pos: &mut usize, ty: u8) -> bool {
    match ty {
        12 => true,
        0 => {
            *pos += 1;
            *pos <= buf.len()
        }
        1 => {
            *pos += 2;
            *pos <= buf.len()
        }
        2 | 4 => {
            *pos += 4;
            *pos <= buf.len()
        }
        3 | 5 => {
            *pos += 8;
            *pos <= buf.len()
        }
        6 => {
            let Some(&n) = buf.get(*pos) else {
                return false;
            };
            *pos += 1 + n as usize;
            *pos <= buf.len()
        }
        7 => {
            let Some(lb) = buf.get(*pos..*pos + 4) else {
                return false;
            };
            let n = u32::from_be_bytes([lb[0], lb[1], lb[2], lb[3]]) as usize;
            *pos += 4 + n;
            *pos <= buf.len()
        }
        13 => {
            if tars_read_head(buf, pos).is_none() {
                return false;
            }
            let Some((lt, _)) = tars_read_head(buf, pos) else {
                return false;
            };
            let Some(n) = tars_read_int_val(buf, pos, lt) else {
                return false;
            };
            *pos += n.max(0) as usize;
            *pos <= buf.len()
        }
        8 | 9 => {
            let Some((lt, _)) = tars_read_head(buf, pos) else {
                return false;
            };
            let Some(cnt) = tars_read_int_val(buf, pos, lt) else {
                return false;
            };
            let total = if ty == 8 { cnt * 2 } else { cnt };
            for _ in 0..total.max(0) {
                let Some((ity, _)) = tars_read_head(buf, pos) else {
                    return false;
                };
                if !tars_skip_value(buf, pos, ity) {
                    return false;
                }
            }
            true
        }
        10 => {
            let mut depth = 1usize;
            while *pos < buf.len() && depth > 0 {
                let Some((ity, _)) = tars_read_head(buf, pos) else {
                    return false;
                };
                match ity {
                    10 => depth += 1,
                    11 => depth -= 1,
                    _ => {
                        if !tars_skip_value(buf, pos, ity) {
                            return false;
                        }
                    }
                }
            }
            depth == 0
        }
        11 => true,
        _ => false,
    }
}

// ---------------------------------------------------------------------------
// 4. Douyin Live WebSocket (PushFrame + gzip + Response + WebcastChatMessage)
// ---------------------------------------------------------------------------

async fn pump_douyin_live(
    hub: &LiveRoomHub,
    room_id: &str,
    tx: &broadcast::Sender<LiveDanmakuEvent>,
) -> Result<(), String> {
    let cookie = hub
        .storage
        .vault
        .get(&Mode::Douyin)
        .map(|s| s.cookie_header)
        .unwrap_or_default();
    let ws_url = format!(
        "wss://webcast5-ws-web-lf.douyin.com/webcast/im/push/v2/?app_name=douyin_web&version_code=180800&webcast_sdk_version=1.0.14-beta.0&update_version_code=1.0.14-beta.0&compress=gzip&room_id={room_id}&live_id=1&aid=6383"
    );
    let mut req = ws_url
        .into_client_request()
        .map_err(|e| format!("douyin ws req: {e}"))?;
    req.headers_mut()
        .insert("User-Agent", xo_media::DEFAULT_UA.parse().unwrap());
    req.headers_mut()
        .insert("Origin", "https://live.douyin.com".parse().unwrap());
    if !cookie.is_empty() {
        if let Ok(hv) = cookie.parse() {
            req.headers_mut().insert("Cookie", hv);
        }
    }

    let (ws, _) = tokio_tungstenite::connect_async(req)
        .await
        .map_err(|e| format!("douyin ws connect: {e}"))?;
    let (mut sink, mut stream) = ws.split();

    let mut hb = tokio::time::interval(Duration::from_secs(10));
    hb.tick().await;
    loop {
        tokio::select! {
            _ = hb.tick() => {
                if tx.receiver_count() == 0 {
                    break;
                }
                let hb_frame = encode_douyin_push_frame(0, "hb", &[]);
                if sink.send(WsMessage::Binary(hb_frame.into())).await.is_err() {
                    break;
                }
            }
            msg = stream.next() => {
                let Some(Ok(frame)) = msg else { break };
                if let WsMessage::Binary(bytes) = frame {
                    let (log_id, ack_ext, events) = decode_douyin_push_frame(&bytes, room_id);
                    if let Some(ext) = ack_ext {
                        let ack = encode_douyin_push_frame(log_id, "ack", ext.as_bytes());
                        let _ = sink.send(WsMessage::Binary(ack.into())).await;
                    }
                    for ev in events {
                        hub.emit(tx, ev);
                    }
                }
            }
        }
    }
    Ok(())
}

/// Encodes a minimal Douyin Live Protobuf `PushFrame` (field 2 = logId, field 7 = payloadType, field 8 = payload).
pub fn encode_douyin_push_frame(log_id: u64, payload_type: &str, payload: &[u8]) -> Vec<u8> {
    let mut out = Vec::new();
    if log_id > 0 {
        out.push(2 << 3); // field 2, varint
        write_varint(&mut out, log_id);
    }
    if !payload_type.is_empty() {
        out.push((7 << 3) | 2);
        write_varint(&mut out, payload_type.len() as u64);
        out.extend_from_slice(payload_type.as_bytes());
    }
    if !payload.is_empty() {
        out.push((8 << 3) | 2);
        write_varint(&mut out, payload.len() as u64);
        out.extend_from_slice(payload);
    }
    out
}

/// Decodes a Douyin Live `PushFrame` (including gzip-compressed `Response` container) into normalized events.
pub fn decode_douyin_push_frame(
    buf: &[u8],
    room_id: &str,
) -> (u64, Option<String>, Vec<LiveDanmakuEvent>) {
    let mut log_id = 0u64;
    let mut payload: Option<&[u8]> = None;
    let mut i = 0usize;
    while i < buf.len() {
        let Some((tag, next)) = read_varint(buf, i) else {
            break;
        };
        i = next;
        let field = tag >> 3;
        let wire = tag & 0x07;
        match wire {
            0 => {
                let Some((v, n)) = read_varint(buf, i) else {
                    break;
                };
                i = n;
                if field == 2 {
                    log_id = v;
                }
            }
            2 => {
                let Some((len, n)) = read_varint(buf, i) else {
                    break;
                };
                let len = len as usize;
                if n + len > buf.len() {
                    break;
                }
                if field == 8 {
                    payload = Some(&buf[n..n + len]);
                }
                i = n + len;
            }
            5 => i = i.saturating_add(4),
            1 => i = i.saturating_add(8),
            _ => break,
        }
    }

    let Some(raw_payload) = payload else {
        return (log_id, None, Vec::new());
    };
    let decompressed;
    let resp_bytes: &[u8] = if raw_payload.starts_with(&[0x1F, 0x8B]) {
        let Some(dec) = inflate_gzip(raw_payload) else {
            return (log_id, None, Vec::new());
        };
        decompressed = dec;
        &decompressed
    } else {
        raw_payload
    };

    // Parse Webcast Response: repeated field 1 = Message { field 1 = method, field 2 = payload }, field 5 = internalExt, field 9 = needAck.
    let mut events = Vec::new();
    let mut internal_ext: Option<String> = None;
    let mut need_ack = false;
    let mut p = 0usize;
    while p < resp_bytes.len() {
        let Some((tag, next)) = read_varint(resp_bytes, p) else {
            break;
        };
        p = next;
        let field = tag >> 3;
        let wire = tag & 0x07;
        match wire {
            0 => {
                let Some((v, n)) = read_varint(resp_bytes, p) else {
                    break;
                };
                p = n;
                if field == 9 && v != 0 {
                    need_ack = true;
                }
            }
            2 => {
                let Some((len, n)) = read_varint(resp_bytes, p) else {
                    break;
                };
                let len = len as usize;
                if n + len > resp_bytes.len() {
                    break;
                }
                let slice = &resp_bytes[n..n + len];
                p = n + len;
                match field {
                    1 => {
                        if let Some(ev) = decode_douyin_webcast_message(slice, room_id) {
                            events.push(ev);
                        }
                    }
                    5 => {
                        if let Ok(s) = std::str::from_utf8(slice) {
                            internal_ext = Some(s.to_string());
                        }
                    }
                    _ => {}
                }
            }
            5 => p = p.saturating_add(4),
            1 => p = p.saturating_add(8),
            _ => break,
        }
    }

    let ack = if need_ack { internal_ext } else { None };
    (log_id, ack, events)
}

fn decode_douyin_webcast_message(msg_buf: &[u8], room_id: &str) -> Option<LiveDanmakuEvent> {
    let mut method = String::new();
    let mut payload: Option<&[u8]> = None;
    let mut i = 0usize;
    while i < msg_buf.len() {
        let (tag, next) = read_varint(msg_buf, i)?;
        i = next;
        let field = tag >> 3;
        let wire = tag & 0x07;
        match wire {
            0 => {
                let (_, n) = read_varint(msg_buf, i)?;
                i = n;
            }
            2 => {
                let (len, n) = read_varint(msg_buf, i)?;
                let len = len as usize;
                if n + len > msg_buf.len() {
                    return None;
                }
                let slice = &msg_buf[n..n + len];
                i = n + len;
                if field == 1 {
                    method = std::str::from_utf8(slice).ok()?.to_string();
                } else if field == 2 {
                    payload = Some(slice);
                }
            }
            5 => i = i.checked_add(4)?,
            1 => i = i.checked_add(8)?,
            _ => return None,
        }
    }
    let body = payload?;
    match method.as_str() {
        "WebcastChatMessage" => {
            let dm = decode_douyin_live_chat_payload(body)?;
            Some(LiveDanmakuEvent {
                platform: "douyin".into(),
                room_id: room_id.into(),
                kind: "danmaku".into(),
                user: dm.user,
                text: dm.text,
                color: 0xFFFFFF,
                count: 1,
                price: 0.0,
            })
        }
        "WebcastRoomUserSeqMessage" => {
            let total = extract_proto_varint(body, 3).unwrap_or(0) as i64;
            Some(LiveDanmakuEvent {
                platform: "douyin".into(),
                room_id: room_id.into(),
                kind: "popularity".into(),
                count: total,
                ..Default::default()
            })
        }
        _ => None,
    }
}

fn extract_proto_varint(buf: &[u8], target: u64) -> Option<u64> {
    let mut i = 0;
    while i < buf.len() {
        let (tag, next) = read_varint(buf, i)?;
        i = next;
        let field = tag >> 3;
        let wire = tag & 0x07;
        match wire {
            0 => {
                let (v, n) = read_varint(buf, i)?;
                i = n;
                if field == target {
                    return Some(v);
                }
            }
            2 => {
                let (len, n) = read_varint(buf, i)?;
                i = n.checked_add(len as usize)?;
            }
            5 => i = i.checked_add(4)?,
            1 => i = i.checked_add(8)?,
            _ => return None,
        }
    }
    None
}

fn write_varint(dst: &mut Vec<u8>, mut val: u64) {
    loop {
        let mut byte = (val & 0x7F) as u8;
        val >>= 7;
        if val != 0 {
            byte |= 0x80;
        }
        dst.push(byte);
        if val == 0 {
            break;
        }
    }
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

fn inflate_zlib(raw: &[u8]) -> Option<Vec<u8>> {
    let mut dec = ZlibDecoder::new(raw);
    let mut out = Vec::new();
    dec.by_ref()
        .take(MAX_INFLATE_BYTES as u64 + 1)
        .read_to_end(&mut out)
        .ok()?;
    (out.len() <= MAX_INFLATE_BYTES).then_some(out)
}

fn inflate_gzip(raw: &[u8]) -> Option<Vec<u8>> {
    let mut dec = GzDecoder::new(raw);
    let mut out = Vec::new();
    dec.by_ref()
        .take(MAX_INFLATE_BYTES as u64 + 1)
        .read_to_end(&mut out)
        .ok()?;
    (out.len() <= MAX_INFLATE_BYTES).then_some(out)
}

fn inflate_brotli(raw: &[u8]) -> Option<Vec<u8>> {
    let mut dec = brotli::Decompressor::new(raw, 4096);
    let mut out = Vec::new();
    dec.by_ref()
        .take(MAX_INFLATE_BYTES as u64 + 1)
        .read_to_end(&mut out)
        .ok()?;
    (out.len() <= MAX_INFLATE_BYTES).then_some(out)
}

fn extract_cookie_str(cookie: &str, name: &str) -> Option<String> {
    for part in cookie.split(';') {
        if let Some((k, v)) = part.trim().split_once('=') {
            if k.trim() == name && !v.trim().is_empty() {
                return Some(v.trim().to_string());
            }
        }
    }
    None
}

fn extract_cookie_u64(cookie: &str, name: &str) -> Option<u64> {
    extract_cookie_str(cookie, name)?.parse().ok()
}

#[cfg(test)]
mod tests {
    use super::*;
    use flate2::write::{GzEncoder, ZlibEncoder};
    use flate2::Compression;
    use std::io::Write;

    #[test]
    fn douyu_stt_frame_roundtrip_and_unescape() {
        let raw = "type@=chatmsg/nn@=斗鱼观众/txt@=666@S厉害@A主播/col@=4/";
        let frame = encode_douyu_stt_frame(raw);
        let evs = decode_douyu_stt_frames(&frame, "9999");
        assert_eq!(evs.len(), 1);
        assert_eq!(evs[0].platform, "douyu");
        assert_eq!(evs[0].user, "斗鱼观众");
        assert_eq!(evs[0].text, "666/厉害@主播");
        assert_eq!(evs[0].color, 0xFF7F00);
    }

    #[test]
    fn bili_ws_zlib_nested_frame_decodes_danmaku_and_superchat() {
        let dm_json = r#"{"cmd":"DANMU_MSG","info":[[0,1,25,16777215],"Rust弹幕起飞",[1,"小西"]]}"#.as_bytes();
        let sc_json = r#"{"cmd":"SUPER_CHAT_MESSAGE","data":{"user_info":{"uname":"老板"},"message":"加油","price":30}}"#.as_bytes();
        let mut inner = encode_bili_live_packet(5, 1, dm_json);
        inner.extend(encode_bili_live_packet(5, 2, sc_json));

        let mut enc = ZlibEncoder::new(Vec::new(), Compression::default());
        enc.write_all(&inner).unwrap();
        let compressed = enc.finish().unwrap();

        // Outer packet with version=2 (zlib)
        let total_len = (16 + compressed.len()) as u32;
        let mut outer = Vec::new();
        outer.extend_from_slice(&total_len.to_be_bytes());
        outer.extend_from_slice(&16u16.to_be_bytes());
        outer.extend_from_slice(&2u16.to_be_bytes()); // zlib
        outer.extend_from_slice(&5u32.to_be_bytes());
        outer.extend_from_slice(&1u32.to_be_bytes());
        outer.extend_from_slice(&compressed);

        let evs = decode_bili_ws_frame(&outer, "21452505");
        assert_eq!(evs.len(), 2);
        assert_eq!(evs[0].kind, "danmaku");
        assert_eq!(evs[0].text, "Rust弹幕起飞");
        assert_eq!(evs[1].kind, "superchat");
        assert_eq!(evs[1].price, 30.0);
    }

    #[test]
    fn huya_tars_uri1400_frame_decodes_with_zlib() {
        let mut user = Vec::new();
        tars_write_string(&mut user, 2, "虎牙水友");
        let mut fmt = Vec::new();
        tars_write_int(&mut fmt, 0, 0x00FFAA);
        let mut notice = Vec::new();
        tars_write_head(&mut notice, 10, 0);
        notice.extend_from_slice(&user);
        tars_write_head(&mut notice, 11, 0);
        tars_write_string(&mut notice, 3, "这波操作拉满");
        tars_write_head(&mut notice, 10, 6);
        notice.extend_from_slice(&fmt);
        tars_write_head(&mut notice, 11, 0);

        let mut z = ZlibEncoder::new(Vec::new(), Compression::default());
        z.write_all(&notice).unwrap();
        let znotice = z.finish().unwrap();

        let mut push = Vec::new();
        tars_write_int(&mut push, 1, 1400);
        tars_write_bytes(&mut push, 2, &znotice);
        tars_write_int(&mut push, 4, 1); // zlib

        let mut cmd = Vec::new();
        tars_write_int(&mut cmd, 0, 7);
        tars_write_bytes(&mut cmd, 1, &push);

        let evs = decode_huya_tars_frame(&cmd, "lpl");
        assert_eq!(evs.len(), 1);
        assert_eq!(evs[0].platform, "huya");
        assert_eq!(evs[0].user, "虎牙水友");
        assert_eq!(evs[0].text, "这波操作拉满");
        assert_eq!(evs[0].color, 0x00FFAA);
    }

    #[test]
    fn douyin_push_frame_gzip_decodes_chat_and_ack() {
        fn pb_bytes(field: u8, b: &[u8]) -> Vec<u8> {
            let mut out = vec![(field << 3) | 2];
            write_varint(&mut out, b.len() as u64);
            out.extend_from_slice(b);
            out
        }
        let user_pb = pb_bytes(3, "抖友".as_bytes());
        let mut chat_pb = Vec::new();
        chat_pb.extend(pb_bytes(2, &user_pb));
        chat_pb.extend(pb_bytes(3, "抖音Rust直连".as_bytes()));

        let mut msg_pb = Vec::new();
        msg_pb.extend(pb_bytes(1, b"WebcastChatMessage"));
        msg_pb.extend(pb_bytes(2, &chat_pb));

        let mut resp_pb = Vec::new();
        resp_pb.extend(pb_bytes(1, &msg_pb));
        resp_pb.extend(pb_bytes(5, b"ext-ack-token"));
        resp_pb.push(9 << 3);
        resp_pb.push(1); // needAck = true

        let mut gz = GzEncoder::new(Vec::new(), Compression::default());
        gz.write_all(&resp_pb).unwrap();
        let gz_resp = gz.finish().unwrap();

        let frame = encode_douyin_push_frame(42, "msg", &gz_resp);
        let (log_id, ack, evs) = decode_douyin_push_frame(&frame, "7001");
        assert_eq!(log_id, 42);
        assert_eq!(ack.as_deref(), Some("ext-ack-token"));
        assert_eq!(evs.len(), 1);
        assert_eq!(evs[0].platform, "douyin");
        assert_eq!(evs[0].user, "抖友");
        assert_eq!(evs[0].text, "抖音Rust直连");
    }
}
