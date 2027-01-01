//! `xo-protocol` defines the wire-compatible JSON contract for the **Xo** Rust core.
//!
//! Every struct and JSON field name matches the multi-platform contract shared by
//! Desktop, iOS (`CoreWireModels.swift`), Android TV (`Models.kt`), and Web clients.

use std::collections::BTreeMap;

use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use serde_json::Value;

pub const XO_ENGINE_NAME: &str = "xo-rust";
pub const XO_PROTOCOL_VERSION: &str = "xo-1";

/// Built-in and dynamic content modes supported by the Xo core.
#[derive(Debug, Clone, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Mode {
    Douyin,
    Bili,
    #[serde(rename = "youtube")]
    YouTube,
    Live,
    Hongguo,
    Fanqie,
    TikTok,
    #[serde(rename = "tvbox")]
    TVBox,
    Renren,
    Ximalaya,
    Weread,
    Dongpian,
    #[serde(untagged)]
    Plugin(String),
}

impl Mode {
    pub fn as_str(&self) -> &str {
        match self {
            Mode::Douyin => "douyin",
            Mode::Bili => "bili",
            Mode::YouTube => "youtube",
            Mode::Live => "live",
            Mode::Hongguo => "hongguo",
            Mode::Fanqie => "fanqie",
            Mode::TikTok => "tiktok",
            Mode::TVBox => "tvbox",
            Mode::Renren => "renren",
            Mode::Ximalaya => "ximalaya",
            Mode::Weread => "weread",
            Mode::Dongpian => "dongpian",
            Mode::Plugin(s) => s.as_str(),
        }
    }

    pub fn parse(raw: &str) -> Self {
        match raw.trim().to_ascii_lowercase().as_str() {
            "douyin" => Mode::Douyin,
            "bili" | "bilibili" => Mode::Bili,
            "youtube" | "yt" => Mode::YouTube,
            "live" => Mode::Live,
            "hongguo" | "hg" => Mode::Hongguo,
            "fanqie" | "fq" => Mode::Fanqie,
            "tiktok" | "tt" => Mode::TikTok,
            "tvbox" => Mode::TVBox,
            "renren" | "rr" => Mode::Renren,
            "ximalaya" | "xm" => Mode::Ximalaya,
            "weread" => Mode::Weread,
            "dongpian" => Mode::Dongpian,
            other => Mode::Plugin(other.to_string()),
        }
    }

    pub fn builtins() -> Vec<Mode> {
        vec![
            Mode::Douyin,
            Mode::Bili,
            Mode::YouTube,
            Mode::Live,
            Mode::Hongguo,
            Mode::Fanqie,
            Mode::TikTok,
            Mode::TVBox,
            Mode::Renren,
            Mode::Ximalaya,
        ]
    }
}

/// Core startup configuration passed into `XoCoreStart` / `MyDouyinCoreStart`.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct CoreConfig {
    pub device_id: String,
    pub device_name: String,
    pub app_version: String,
    pub system_proxy: String,
    pub enable_remote_web: bool,
    pub api_port: u16,
    pub remote_port: u16,
    pub no_hevc: bool,
    pub utc_offset_sec: i32,
}

/// Core startup result returned as JSON by `XoCoreStart` / `MyDouyinCoreStart`.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CoreInfo {
    pub api_base_url: String,
    pub media_base_url: String,
    pub remote_web_url: String,
    pub token: String,
    pub error: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub engine: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub version: Option<String>,
}

/// Health payload for `GET /api/v1/health`.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct HealthResponse {
    pub ok: bool,
    pub engine: String,
    pub version: String,
    pub protocol: String,
    pub uptime_sec: u64,
    pub modes_count: usize,
    pub active_sessions: usize,
    #[serde(default)]
    pub image_cache_bytes: u64,
    #[serde(default)]
    pub image_cache_entries: usize,
    #[serde(default)]
    pub images_served: u64,
    #[serde(default)]
    pub image_cache_hits: u64,
    #[serde(default)]
    pub streams_served: u64,
    #[serde(default)]
    pub bytes_proxied: u64,
    #[serde(default)]
    pub signs_served: u64,
    #[serde(default)]
    pub api_calls_served: u64,
    #[serde(default)]
    pub vault_sessions: usize,
    #[serde(default)]
    pub danmaku_served: u64,
    #[serde(default)]
    pub downloads_completed: u64,
    #[serde(default)]
    pub live_ws_active: usize,
    #[serde(default)]
    pub live_messages_relayed: u64,
    #[serde(default)]
    pub writes_served: u64,
    #[serde(default)]
    pub player_experimental_enabled: bool,
    #[serde(default)]
    pub player_backend: String,
}

/// Standard structured API error matching the upstream error envelope.
#[derive(Debug, Clone, Serialize, Deserialize, thiserror::Error)]
#[error("{message}")]
#[serde(rename_all = "camelCase")]
pub struct ApiError {
    #[serde(skip)]
    pub status: u16,
    pub code: String,
    pub message: String,
    #[serde(default)]
    pub action: String,
}

impl ApiError {
    pub fn bad_request(msg: impl Into<String>) -> Self {
        Self {
            status: 400,
            code: "bad_request".into(),
            message: msg.into(),
            action: "none".into(),
        }
    }

    pub fn unauthorized(msg: impl Into<String>) -> Self {
        Self {
            status: 401,
            code: "unauthorized".into(),
            message: msg.into(),
            action: "none".into(),
        }
    }

    pub fn not_found(msg: impl Into<String>) -> Self {
        Self {
            status: 404,
            code: "not_found".into(),
            message: msg.into(),
            action: "none".into(),
        }
    }

    pub fn need_login(msg: impl Into<String>) -> Self {
        Self {
            status: 401,
            code: "need_login".into(),
            message: msg.into(),
            action: "login".into(),
        }
    }

    pub fn upstream(msg: impl Into<String>) -> Self {
        Self {
            status: 502,
            code: "upstream_error".into(),
            message: msg.into(),
            action: "retry".into(),
        }
    }

    pub fn internal(msg: impl Into<String>) -> Self {
        Self {
            status: 500,
            code: "internal_error".into(),
            message: msg.into(),
            action: "retry".into(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ModeInfo {
    pub id: Mode,
    pub name: String,
    pub label: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub group: Option<String>,
    pub accent_color: String,
    pub is_vertical: bool,
    pub ready: bool,
    pub signed_in: bool,
    pub needs_login: bool,
    pub needs_proxy: bool,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub capabilities: Vec<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub icon_url: Option<String>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub is_plugin: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct MediaCard {
    pub source: Mode,
    pub id: String,
    pub title: String,
    #[serde(default)]
    pub subtitle: String,
    #[serde(default)]
    pub author: String,
    #[serde(default)]
    pub author_id: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub author_avatar: Option<String>,
    #[serde(default)]
    pub cover: String,
    #[serde(default = "default_cover_format")]
    pub cover_format: String,
    #[serde(default = "default_aspect")]
    pub aspect: String,
    #[serde(default)]
    pub badge: String,
    #[serde(default)]
    pub score: String,
    #[serde(default)]
    pub duration_sec: i32,
    #[serde(default)]
    pub progress_sec: i32,
    #[serde(default)]
    pub episode: i32,
    #[serde(default)]
    pub total_episodes: i32,
    #[serde(default)]
    pub r#ref: i64,
    #[serde(default)]
    pub is_live: bool,
    #[serde(default)]
    pub is_vertical: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub watched_at: Option<DateTime<Utc>>,
    #[serde(default)]
    pub extra: BTreeMap<String, Value>,
}

fn default_cover_format() -> String {
    "auto".to_string()
}

fn default_aspect() -> String {
    "16:9".to_string()
}

impl Default for Mode {
    fn default() -> Self {
        Mode::Douyin
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ChannelTab {
    pub id: String,
    pub title: String,
    pub kind: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct FilterOption {
    pub value: String,
    pub label: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct FilterGroup {
    pub key: String,
    pub label: String,
    pub options: Vec<FilterOption>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Shelf {
    pub id: String,
    pub title: String,
    pub aspect: String,
    pub items: Vec<MediaCard>,
    pub has_more: bool,
    pub cursor: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct FeedPage {
    pub hero: Option<MediaCard>,
    pub shelves: Vec<Shelf>,
    pub items: Vec<MediaCard>,
    pub filters: Vec<FilterGroup>,
    pub next_cursor: String,
    pub has_more: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub prev_cursor: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub items_error: Option<ApiError>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Episode {
    pub index: i32,
    pub id: String,
    pub title: String,
    pub r#ref: i64,
    pub duration_sec: i32,
    pub url: String,
    #[serde(default)]
    pub extra: BTreeMap<String, Value>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub watched: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Route {
    pub id: String,
    pub name: String,
    pub episodes: Vec<Episode>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DetailResponse {
    pub card: MediaCard,
    pub description: String,
    pub tags: Vec<String>,
    pub year: String,
    pub area: String,
    pub actors: Vec<String>,
    pub routes: Vec<Route>,
    pub resume_route_id: String,
    pub resume_episode_index: i32,
    pub resume_position_sec: i32,
    pub related: Vec<MediaCard>,
    pub can_collect: bool,
    pub collected: bool,
    pub can_follow: bool,
    pub followed: bool,
    pub liked: bool,
    pub like_count: i64,
    pub comment_count: i64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlayRequest {
    pub source: Mode,
    pub id: String,
    #[serde(default)]
    pub route_id: String,
    #[serde(default)]
    pub episode_index: i32,
    #[serde(default)]
    pub quality: String,
    #[serde(default)]
    pub extra: BTreeMap<String, Value>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct QualityOption {
    pub id: String,
    pub label: String,
    pub width: i32,
    pub height: i32,
    pub fps: f32,
    pub codec: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SubtitleTrack {
    pub id: String,
    pub lang: String,
    pub label: String,
    pub url: String,
    pub format: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlaySession {
    pub session_id: String,
    pub source: Mode,
    pub id: String,
    pub title: String,
    pub stream_url: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub audio_url: Option<String>,
    pub format: String,
    pub is_live: bool,
    pub duration_sec: i32,
    pub start_sec: i32,
    pub quality: String,
    pub qualities: Vec<QualityOption>,
    pub subtitles: Vec<SubtitleTrack>,
    #[serde(default)]
    pub headers: BTreeMap<String, String>,
    #[serde(default)]
    pub danmaku_supported: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProgressRequest {
    pub source: Mode,
    pub id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub author: String,
    #[serde(default)]
    pub cover: String,
    #[serde(default)]
    pub position_sec: i32,
    #[serde(default)]
    pub duration_sec: i32,
    #[serde(default)]
    pub episode: i32,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CommentItem {
    pub id: String,
    pub author: String,
    pub author_id: String,
    pub avatar: String,
    pub text: String,
    pub place: String,
    pub likes: i64,
    pub replies: i64,
    pub liked: bool,
    pub created_at: DateTime<Utc>,
    #[serde(default)]
    pub reply_to: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CommentsPage {
    pub total: i64,
    pub items: Vec<CommentItem>,
    pub next_cursor: String,
    pub has_more: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DanmakuItem {
    pub time_sec: f64,
    pub text: String,
    pub color: u32,
    pub mode: u8,
    #[serde(default)]
    pub user: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DanmakuResponse {
    pub items: Vec<DanmakuItem>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SearchResponse {
    pub query: String,
    pub items: Vec<MediaCard>,
    pub next_cursor: String,
    pub has_more: bool,
    #[serde(default)]
    pub recent: Vec<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SuggestResponse {
    pub query: String,
    pub words: Vec<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct AuthModeStatus {
    pub signed_in: bool,
    pub account: String,
    pub can_qr: bool,
    pub can_import: bool,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub multi_account: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct AuthStatusResponse {
    pub modes: BTreeMap<String, AuthModeStatus>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct HubItem {
    pub source: Mode,
    pub id: String,
    pub title: String,
    pub author: String,
    pub cover: String,
    pub position_sec: i32,
    pub duration_sec: i32,
    pub episode: i32,
    pub updated_at: DateTime<Utc>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DownloadJob {
    pub id: String,
    pub source: Mode,
    pub media_id: String,
    pub title: String,
    pub url: String,
    pub status: String, // queued | running | done | failed | canceled
    pub bytes_done: u64,
    pub bytes_total: u64,
    pub file_path: String,
    pub error: String,
    pub created_at: DateTime<Utc>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CoreEvent {
    pub kind: String,
    pub mode: String,
    pub payload: Value,
    pub timestamp: DateTime<Utc>,
}

/// Unified write interaction request (like / unlike / collect / uncollect / follow / unfollow / coin).
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct InteractRequest {
    pub id: String,
    pub action: String,
    #[serde(default)]
    pub target_id: String,
    #[serde(default)]
    pub value: i64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct InteractResponse {
    pub ok: bool,
    pub action: String,
    #[serde(default)]
    pub message: String,
}

/// Unified post/reply comment request.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PostCommentRequest {
    pub id: String,
    pub text: String,
    #[serde(default)]
    pub parent_id: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PostCommentResponse {
    pub ok: bool,
    #[serde(default)]
    pub comment_id: String,
    #[serde(default)]
    pub message: String,
}

/// Real-time live room WebSocket event (danmaku / gift / superchat / popularity / status).
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct LiveDanmakuEvent {
    pub platform: String,
    pub room_id: String,
    pub kind: String, // "danmaku" | "gift" | "superchat" | "popularity" | "status"
    #[serde(default)]
    pub user: String,
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub color: u32,
    #[serde(default)]
    pub count: i64,
    #[serde(default)]
    pub price: f64,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn wire_models_match_camel_case_contract() {
        let info = CoreInfo {
            api_base_url: "http://127.0.0.1:43210".into(),
            media_base_url: "http://127.0.0.1:43210".into(),
            remote_web_url: String::new(),
            token: "tok-123".into(),
            error: String::new(),
            engine: Some(XO_ENGINE_NAME.into()),
            version: Some(XO_PROTOCOL_VERSION.into()),
        };
        let v = serde_json::to_value(&info).unwrap();
        assert_eq!(v["apiBaseUrl"], "http://127.0.0.1:43210");
        assert_eq!(v["mediaBaseUrl"], "http://127.0.0.1:43210");
        assert_eq!(v["token"], "tok-123");
        assert_eq!(v["engine"], "xo-rust");

        let card = MediaCard {
            source: Mode::Bili,
            id: "BV1xx411c7mD".into(),
            title: "测试视频".into(),
            duration_sec: 620,
            progress_sec: 145,
            is_live: false,
            is_vertical: false,
            ..Default::default()
        };
        let cv = serde_json::to_value(&card).unwrap();
        assert_eq!(cv["source"], "bili");
        assert_eq!(cv["durationSec"], 620);
        assert_eq!(cv["progressSec"], 145);
        assert_eq!(cv["isLive"], false);
    }

    #[test]
    fn mode_roundtrip_and_plugin_fallback() {
        assert_eq!(Mode::parse("douyin"), Mode::Douyin);
        assert_eq!(Mode::parse("bilibili"), Mode::Bili);
        assert_eq!(Mode::parse("youtube"), Mode::YouTube);
        assert_eq!(Mode::parse("custom-plugin"), Mode::Plugin("custom-plugin".into()));
    }
}
