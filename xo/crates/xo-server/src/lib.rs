//! `xo-server` is the async HTTP/WebSocket runtime of the **Xo** Rust core.
//!
//! It binds an authenticated loopback API + media proxy server on `127.0.0.1`,
//! orchestrates `xo-storage`, `xo-media`, and `xo-providers`, and exposes clean
//! lifecycle hooks (`start`, `trim`, `suspend`, `resume`, `stop`) consumed by
//! both `xo-ffi` (iOS/Android/Desktop C-ABI) and `xo-cli`.

use std::collections::BTreeMap;
use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use std::path::Path;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::Instant;

static GLOBAL_SIGNS_SERVED: AtomicU64 = AtomicU64::new(0);
static GLOBAL_API_CALLS_SERVED: AtomicU64 = AtomicU64::new(0);
static GLOBAL_DANMAKU_SERVED: AtomicU64 = AtomicU64::new(0);
static GLOBAL_DOWNLOADS_COMPLETED: AtomicU64 = AtomicU64::new(0);
static GLOBAL_WRITES_SERVED: AtomicU64 = AtomicU64::new(0);

/// Records one native Rust signature computed by either C-ABI (`XoCoreSignDouyin`/`XoCoreSignBiliWbi`) or HTTP `/api/v1/sign/douyin`.
pub fn record_sign_served() {
    GLOBAL_SIGNS_SERVED.fetch_add(1, Ordering::Relaxed);
}

/// Records one provider/data API call served by Xo Rust Core.
pub fn record_api_call() {
    GLOBAL_API_CALLS_SERVED.fetch_add(1, Ordering::Relaxed);
}

use axum::body::Body;
use axum::extract::ws::{Message, WebSocket, WebSocketUpgrade};
use axum::extract::{Path as AxumPath, Query, Request, State};
use axum::http::header::{AUTHORIZATION, CONTENT_LENGTH, CONTENT_RANGE, CONTENT_TYPE, RANGE};
use axum::http::{HeaderMap, HeaderValue, StatusCode};
use axum::middleware::{self, Next};
use axum::response::{IntoResponse, Response};
use axum::routing::{delete, get, post};
use axum::{Json, Router};
use chrono::Utc;
use futures_util::{SinkExt, StreamExt};
use parking_lot::Mutex;
use rand::RngCore;
use serde::Deserialize;
use serde_json::{json, Value};
use subtle::ConstantTimeEq;
use tokio::net::TcpListener;
use tokio::sync::{broadcast, oneshot};
use uuid::Uuid;
use xo_media::downloader::{download_file_resumable, DownloadOptions};
use xo_media::{rewrite_hls_playlist, silent_wav_bytes, MediaProxy, HEAD_CACHE_BYTES};
use xo_player::{
    win_ocr::OcrRecognizeRequest, win_smtc::SmtcUpdateRequest, PlayerConfig, XoPlayerEngine,
};
use xo_protocol::{
    ApiError, AuthStatusResponse, CoreConfig, CoreEvent, CoreInfo, DanmakuResponse, DownloadJob,
    HealthResponse, HubItem, InteractRequest, InteractResponse, Mode, PlayRequest,
    PostCommentRequest, PostCommentResponse, ProgressRequest, XO_ENGINE_NAME, XO_PROTOCOL_VERSION,
};
use xo_providers::live_ws::LiveRoomHub;
use xo_providers::ProviderRegistry;
use xo_storage::XoStorage;

pub struct AppState {
    pub token: String,
    pub api_base_url: String,
    pub started_at: Instant,
    pub storage: Arc<XoStorage>,
    pub media: Arc<MediaProxy>,
    pub providers: Arc<ProviderRegistry>,
    pub player: Arc<XoPlayerEngine>,
    pub live_hub: Arc<LiveRoomHub>,
    pub events: broadcast::Sender<CoreEvent>,
    pub active_downloads: Mutex<BTreeMap<String, oneshot::Sender<()>>>,
}

/// Running handle for one Xo Rust core instance.
pub struct XoCore {
    state: Arc<AppState>,
    info: Mutex<CoreInfo>,
    shutdown_tx: Mutex<Option<oneshot::Sender<()>>>,
}

impl XoCore {
    /// Starts the Xo core server on `127.0.0.1:<cfg.api_port>` (or an ephemeral port if 0).
    pub async fn start(
        data_dir: impl AsRef<Path>,
        cache_dir: impl AsRef<Path>,
        cfg: CoreConfig,
    ) -> Result<Arc<Self>, String> {
        let storage = Arc::new(
            XoStorage::open(&data_dir, &cache_dir).map_err(|e| format!("storage open: {e}"))?,
        );
        let proxy_opt = if cfg.system_proxy.trim().is_empty() {
            None
        } else {
            Some(cfg.system_proxy.as_str())
        };
        let media = MediaProxy::new(proxy_opt);
        let providers = ProviderRegistry::build_default(media.clone(), storage.clone());
        let player = XoPlayerEngine::new();
        let live_hub = LiveRoomHub::new(media.clone(), storage.clone());
        let (events, _) = broadcast::channel(256);

        let mut raw_token = [0u8; 24];
        rand::thread_rng().fill_bytes(&mut raw_token);
        let token = hex::encode(raw_token);

        let bind_addr = SocketAddr::new(IpAddr::V4(Ipv4Addr::LOCALHOST), cfg.api_port);
        let listener = TcpListener::bind(bind_addr)
            .await
            .map_err(|e| format!("bind {bind_addr}: {e}"))?;
        let local_addr = listener
            .local_addr()
            .map_err(|e| format!("local_addr: {e}"))?;
        let api_base_url = format!("http://127.0.0.1:{}", local_addr.port());

        let state = Arc::new(AppState {
            token: token.clone(),
            api_base_url: api_base_url.clone(),
            started_at: Instant::now(),
            storage,
            media,
            providers,
            player,
            live_hub,
            events,
            active_downloads: Mutex::new(BTreeMap::new()),
        });

        let router = build_router(state.clone());
        let (tx, rx) = oneshot::channel::<()>();

        tokio::spawn(async move {
            let server = axum::serve(listener, router).with_graceful_shutdown(async {
                let _ = rx.await;
            });
            if let Err(err) = server.await {
                tracing::error!("xo-server exited with error: {err}");
            }
        });

        let info = CoreInfo {
            api_base_url: api_base_url.clone(),
            media_base_url: api_base_url,
            remote_web_url: String::new(),
            token,
            error: String::new(),
            engine: Some(XO_ENGINE_NAME.into()),
            version: Some(XO_PROTOCOL_VERSION.into()),
        };

        Ok(Arc::new(Self {
            state,
            info: Mutex::new(info),
            shutdown_tx: Mutex::new(Some(tx)),
        }))
    }

    pub fn info(&self) -> CoreInfo {
        self.info.lock().clone()
    }

    pub fn trim(&self, level: i32) {
        self.state.media.trim(level);
    }

    pub fn suspend(&self) {
        self.state.media.trim(1);
    }

    pub fn resume(&self) -> CoreInfo {
        self.info()
    }

    pub fn stop(&self) {
        if let Some(tx) = self.shutdown_tx.lock().take() {
            let _ = tx.send(());
        }
    }

    pub fn state(&self) -> &Arc<AppState> {
        &self.state
    }
}

pub fn build_router(state: Arc<AppState>) -> Router {
    let protected = Router::new()
        .route("/api/v1/health", get(handle_health))
        .route("/api/v1/modes", get(handle_list_modes))
        .route("/api/v1/modes/{mode}/channels", get(handle_channels))
        .route("/api/v1/modes/{mode}/feed", get(handle_feed))
        .route("/api/v1/modes/{mode}/detail", get(handle_detail))
        .route(
            "/api/v1/modes/{mode}/comments",
            get(handle_comments).post(handle_post_comment),
        )
        .route(
            "/api/v1/modes/{mode}/comments/replies",
            get(handle_comment_replies),
        )
        .route("/api/v1/modes/{mode}/interact", post(handle_interact))
        .route("/api/v1/modes/{mode}/chapter", get(handle_chapter))
        .route(
            "/api/v1/tvbox/sources",
            get(handle_list_tvbox_sources).post(handle_upsert_tvbox_source),
        )
        .route(
            "/api/v1/tvbox/sources/{key}",
            delete(handle_delete_tvbox_source),
        )
        .route("/api/v1/media/register", post(handle_register_media))
        .route("/api/v1/search", get(handle_search))
        .route("/api/v1/search/suggest", get(handle_suggest))
        .route(
            "/api/v1/search/recent",
            post(handle_record_search).delete(handle_forget_search),
        )
        .route("/api/v1/play", post(handle_play))
        .route("/api/v1/play/{id}", delete(handle_close_play))
        .route("/api/v1/play/progress", post(handle_progress))
        .route("/api/v1/danmaku", get(handle_danmaku))
        .route("/api/v1/danmaku/ws", get(handle_danmaku_ws))
        .route("/api/v1/image", get(handle_image))
        .route("/api/v1/silence", get(handle_silence))
        .route(
            "/api/v1/hub/history",
            get(handle_list_history).delete(handle_delete_history),
        )
        .route(
            "/api/v1/hub/bookmarks",
            get(handle_list_bookmarks)
                .put(handle_put_bookmark)
                .delete(handle_delete_bookmark),
        )
        .route(
            "/api/v1/downloads",
            get(handle_list_downloads).post(handle_add_download),
        )
        .route(
            "/api/v1/downloads/{job_id}",
            get(handle_get_download).delete(handle_delete_download),
        )
        .route(
            "/api/v1/settings",
            get(handle_get_settings).put(handle_put_settings),
        )
        .route("/api/v1/auth/status", get(handle_auth_status))
        .route("/api/v1/auth/{mode}/session", get(handle_auth_session))
        .route("/api/v1/auth/{mode}/import", post(handle_auth_import))
        .route("/api/v1/auth/{mode}/logout", post(handle_auth_logout))
        .route(
            "/api/v1/auth/{mode}/verify-state",
            get(handle_get_verify_state).put(handle_put_verify_state),
        )
        .route("/api/v1/sign/douyin", post(handle_sign_douyin))
        .route("/api/v1/bili/sponsorblock", get(handle_bili_sponsorblock))
        .route("/api/v1/player/status", get(handle_player_status))
        .route("/api/v1/player/config", axum::routing::put(handle_player_config))
        .route("/api/v1/player/smtc", post(handle_player_smtc))
        .route("/api/v1/player/ocr", post(handle_player_ocr))
        .route("/api/v1/events", get(handle_events_ws))
        .layer(middleware::from_fn_with_state(
            state.clone(),
            auth_middleware,
        ));

    // Loopback media proxy stream routes (referenced directly by native players like AVPlayer / Media Foundation).
    let media_routes = Router::new()
        .route("/media/{stream_id}", get(handle_media_stream))
        .route("/media/{stream_id}/seg", get(handle_media_segment));

    protected.merge(media_routes).with_state(state)
}

async fn auth_middleware(
    State(state): State<Arc<AppState>>,
    req: Request,
    next: Next,
) -> Response {
    let provided = extract_token(req.headers(), req.uri().query());
    let expected = state.token.as_bytes();
    let authorized = provided
        .as_deref()
        .map(|t| t.as_bytes().len() == expected.len() && bool::from(t.as_bytes().ct_eq(expected)))
        .unwrap_or(false);

    if !authorized {
        return api_err_response(ApiError::unauthorized("token 无效"));
    }
    next.run(req).await
}

fn extract_token(headers: &HeaderMap, query: Option<&str>) -> Option<String> {
    if let Some(v) = headers.get("X-MyDouyin-Token").and_then(|h| h.to_str().ok()) {
        if !v.is_empty() {
            return Some(v.to_string());
        }
    }
    if let Some(v) = headers.get("X-Xo-Token").and_then(|h| h.to_str().ok()) {
        if !v.is_empty() {
            return Some(v.to_string());
        }
    }
    if let Some(auth) = headers.get(AUTHORIZATION).and_then(|h| h.to_str().ok()) {
        if let Some(tok) = auth.strip_prefix("Bearer ") {
            if !tok.is_empty() {
                return Some(tok.to_string());
            }
        }
    }
    if let Some(q) = query {
        for pair in q.split('&') {
            if let Some(val) = pair.strip_prefix("token=") {
                if !val.is_empty() {
                    return Some(val.to_string());
                }
            }
        }
    }
    None
}

fn api_err_response(err: ApiError) -> Response {
    let status = StatusCode::from_u16(err.status).unwrap_or(StatusCode::INTERNAL_SERVER_ERROR);
    (status, Json(err)).into_response()
}

type ApiResult<T> = Result<Json<T>, Response>;

async fn handle_health(State(state): State<Arc<AppState>>) -> Json<HealthResponse> {
    let ms = state.media.stats();
    Json(HealthResponse {
        ok: true,
        engine: XO_ENGINE_NAME.into(),
        version: env!("CARGO_PKG_VERSION").into(),
        protocol: XO_PROTOCOL_VERSION.into(),
        uptime_sec: state.started_at.elapsed().as_secs(),
        modes_count: state.providers.len(),
        active_sessions: state.media.active_stream_count(),
        image_cache_bytes: ms.image_cache_bytes,
        image_cache_entries: ms.image_cache_entries,
        images_served: ms.images_served,
        image_cache_hits: ms.image_cache_hits,
        streams_served: ms.streams_served,
        bytes_proxied: ms.bytes_proxied,
        signs_served: GLOBAL_SIGNS_SERVED.load(Ordering::Relaxed),
        api_calls_served: GLOBAL_API_CALLS_SERVED.load(Ordering::Relaxed),
        vault_sessions: state.storage.vault.list_signed_in().len(),
        danmaku_served: GLOBAL_DANMAKU_SERVED.load(Ordering::Relaxed),
        downloads_completed: GLOBAL_DOWNLOADS_COMPLETED.load(Ordering::Relaxed),
        live_ws_active: state.live_hub.active_count(),
        live_messages_relayed: state.live_hub.messages_relayed(),
        writes_served: GLOBAL_WRITES_SERVED.load(Ordering::Relaxed),
        player_experimental_enabled: state.player.is_enabled(),
        player_backend: state.player.backend_label(),
    })
}

async fn handle_player_status(
    State(state): State<Arc<AppState>>,
) -> Json<xo_player::PlayerStatus> {
    let player = state.player.clone();
    let st = tokio::task::spawn_blocking(move || player.status())
        .await
        .unwrap_or_else(|_| state.player.status());
    Json(st)
}

async fn handle_player_config(
    State(state): State<Arc<AppState>>,
    Json(cfg): Json<PlayerConfig>,
) -> Json<PlayerConfig> {
    let saved = state.player.update_config(cfg);
    record_api_call();
    Json(saved)
}

async fn handle_player_smtc(
    State(state): State<Arc<AppState>>,
    Json(req): Json<SmtcUpdateRequest>,
) -> ApiResult<Value> {
    let player = state.player.clone();
    let res = tokio::task::spawn_blocking(move || player.push_smtc(&req))
        .await
        .map_err(|e| api_err_response(ApiError::internal(format!("smtc task: {e}"))))?;
    res.map_err(|e| api_err_response(ApiError::internal(e)))?;
    Ok(Json(json!({ "ok": true })))
}

async fn handle_player_ocr(
    State(state): State<Arc<AppState>>,
    Json(req): Json<OcrRecognizeRequest>,
) -> ApiResult<xo_player::win_ocr::OcrRecognizeResult> {
    let player = state.player.clone();
    let res = tokio::task::spawn_blocking(move || player.run_ocr(&req))
        .await
        .map_err(|e| api_err_response(ApiError::internal(format!("ocr task: {e}"))))?;
    let out = res.map_err(|e| api_err_response(ApiError::bad_request(e)))?;
    Ok(Json(out))
}

async fn handle_list_modes(State(state): State<Arc<AppState>>) -> Json<Value> {
    let modes = state.providers.list_modes(&state.storage);
    Json(json!({ "modes": modes }))
}

async fn handle_channels(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
) -> ApiResult<Value> {
    let mode = Mode::parse(&mode_raw);
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {mode_raw}"))))?;
    Ok(Json(json!({ "channels": provider.channels() })))
}

async fn handle_feed(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Query(mut params): Query<BTreeMap<String, String>>,
) -> ApiResult<xo_protocol::FeedPage> {
    let mode = Mode::parse(&mode_raw);
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {mode_raw}"))))?;
    let channel = params.remove("channel").unwrap_or_default();
    let cursor = params.remove("cursor").unwrap_or_default();
    record_api_call();
    let page = provider
        .feed(&channel, &cursor, &params)
        .await
        .map_err(api_err_response)?;
    Ok(Json(page))
}

#[derive(Deserialize)]
struct IdQuery {
    id: String,
    #[serde(default)]
    cursor: String,
}

async fn handle_detail(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Query(q): Query<IdQuery>,
) -> ApiResult<xo_protocol::DetailResponse> {
    let mode = Mode::parse(&mode_raw);
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {mode_raw}"))))?;
    let detail = provider.detail(&q.id).await.map_err(api_err_response)?;
    Ok(Json(detail))
}

async fn handle_comments(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Query(q): Query<IdQuery>,
) -> ApiResult<xo_protocol::CommentsPage> {
    let mode = Mode::parse(&mode_raw);
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {mode_raw}"))))?;
    let page = provider
        .comments(&q.id, &q.cursor)
        .await
        .map_err(api_err_response)?;
    Ok(Json(page))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct CommentRepliesQuery {
    id: String,
    comment_id: String,
    #[serde(default)]
    cursor: String,
}

async fn handle_comment_replies(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Query(q): Query<CommentRepliesQuery>,
) -> ApiResult<xo_protocol::CommentsPage> {
    let mode = Mode::parse(&mode_raw);
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {mode_raw}"))))?;
    let page = provider
        .comment_replies(&q.id, &q.comment_id, &q.cursor)
        .await
        .map_err(api_err_response)?;
    record_api_call();
    Ok(Json(page))
}

async fn handle_interact(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Json(req): Json<InteractRequest>,
) -> ApiResult<InteractResponse> {
    let mode = Mode::parse(&mode_raw);
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {mode_raw}"))))?;
    let res = provider.interact(&req).await.map_err(api_err_response)?;
    GLOBAL_WRITES_SERVED.fetch_add(1, Ordering::Relaxed);
    record_api_call();
    Ok(Json(res))
}

async fn handle_post_comment(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Json(req): Json<PostCommentRequest>,
) -> ApiResult<PostCommentResponse> {
    let mode = Mode::parse(&mode_raw);
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {mode_raw}"))))?;
    let res = provider.post_comment(&req).await.map_err(api_err_response)?;
    GLOBAL_WRITES_SERVED.fetch_add(1, Ordering::Relaxed);
    record_api_call();
    Ok(Json(res))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ChapterQuery {
    book_id: String,
    chapter_id: String,
}

async fn handle_chapter(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Query(q): Query<ChapterQuery>,
) -> ApiResult<Value> {
    let mode = Mode::parse(&mode_raw);
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {mode_raw}"))))?;
    let ch = provider
        .chapter(&q.book_id, &q.chapter_id)
        .await
        .map_err(api_err_response)?;
    Ok(Json(ch))
}

async fn handle_list_tvbox_sources(State(state): State<Arc<AppState>>) -> Json<Value> {
    Json(json!({ "sources": state.providers.tvbox().list_sources() }))
}

async fn handle_upsert_tvbox_source(
    State(state): State<Arc<AppState>>,
    Json(src): Json<xo_providers::tvbox::TvBoxSource>,
) -> ApiResult<Value> {
    let list = state
        .providers
        .tvbox()
        .upsert_source(src)
        .map_err(api_err_response)?;
    Ok(Json(json!({ "ok": true, "sources": list })))
}

async fn handle_delete_tvbox_source(
    State(state): State<Arc<AppState>>,
    AxumPath(key): AxumPath<String>,
) -> ApiResult<Value> {
    let list = state
        .providers
        .tvbox()
        .delete_source(&key)
        .map_err(api_err_response)?;
    Ok(Json(json!({ "ok": true, "sources": list })))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct RegisterMediaRequest {
    url: String,
    #[serde(default)]
    fallback_urls: Vec<String>,
    #[serde(default)]
    headers: BTreeMap<String, String>,
}

async fn handle_register_media(
    State(state): State<Arc<AppState>>,
    Json(req): Json<RegisterMediaRequest>,
) -> ApiResult<Value> {
    if !req.url.starts_with("http://") && !req.url.starts_with("https://") {
        return Err(api_err_response(ApiError::bad_request(
            "media url must start with http:// or https://",
        )));
    }
    let stream_id = state
        .media
        .register_stream(req.url, req.fallback_urls, req.headers);
    let stream_url = format!("{}/media/{}", state.api_base_url, stream_id);
    Ok(Json(json!({
        "streamId": stream_id,
        "streamUrl": stream_url
    })))
}

#[derive(Deserialize)]
struct SearchQuery {
    #[serde(default)]
    mode: String,
    #[serde(default)]
    q: String,
    #[serde(default)]
    cursor: String,
}

async fn handle_search(
    State(state): State<Arc<AppState>>,
    Query(q): Query<SearchQuery>,
) -> ApiResult<xo_protocol::SearchResponse> {
    let _ = state.storage.record_search(&q.q);
    let mode = if q.mode.is_empty() {
        Mode::Bili
    } else {
        Mode::parse(&q.mode)
    };
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {}", q.mode))))?;
    let mut res = provider
        .search(&q.q, &q.cursor)
        .await
        .map_err(api_err_response)?;
    res.recent = state.storage.list_recent_searches();
    Ok(Json(res))
}

async fn handle_suggest(
    State(state): State<Arc<AppState>>,
    Query(q): Query<SearchQuery>,
) -> ApiResult<xo_protocol::SuggestResponse> {
    let mode = if q.mode.is_empty() {
        Mode::Douyin
    } else {
        Mode::parse(&q.mode)
    };
    let provider = state
        .providers
        .get(&mode)
        .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {}", q.mode))))?;
    record_api_call();
    let res = provider.suggest(&q.q).await.map_err(api_err_response)?;
    Ok(Json(res))
}

#[derive(Deserialize)]
struct SponsorBlockQuery {
    server: String,
    bvid: String,
}

async fn handle_bili_sponsorblock(
    State(state): State<Arc<AppState>>,
    Query(q): Query<SponsorBlockQuery>,
) -> ApiResult<Value> {
    record_api_call();
    let segs = state
        .providers
        .bili()
        .sponsor_segments(&q.server, &q.bvid)
        .await
        .map_err(api_err_response)?;
    Ok(Json(json!({ "bvid": q.bvid, "segments": segs })))
}

#[derive(Deserialize)]
struct RecordSearchRequest {
    q: String,
}

async fn handle_record_search(
    State(state): State<Arc<AppState>>,
    Json(req): Json<RecordSearchRequest>,
) -> ApiResult<Value> {
    state
        .storage
        .record_search(&req.q)
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

#[derive(Deserialize)]
struct ForgetSearchQuery {
    q: Option<String>,
}

async fn handle_forget_search(
    State(state): State<Arc<AppState>>,
    Query(q): Query<ForgetSearchQuery>,
) -> ApiResult<Value> {
    state
        .storage
        .forget_search(q.q.as_deref())
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

async fn handle_play(
    State(state): State<Arc<AppState>>,
    Json(req): Json<PlayRequest>,
) -> ApiResult<xo_protocol::PlaySession> {
    let provider = state.providers.get(&req.source).ok_or_else(|| {
        api_err_response(ApiError::not_found(format!(
            "unknown mode {}",
            req.source.as_str()
        )))
    })?;
    let session = provider
        .play(&req, &state.api_base_url)
        .await
        .map_err(api_err_response)?;
    let _ = state.events.send(CoreEvent {
        kind: "play.started".into(),
        mode: req.source.as_str().into(),
        payload: json!({ "sessionId": session.session_id, "id": session.id }),
        timestamp: Utc::now(),
    });
    Ok(Json(session))
}

async fn handle_close_play(
    State(state): State<Arc<AppState>>,
    AxumPath(id): AxumPath<String>,
) -> Json<Value> {
    state.media.unregister_stream(&id);
    Json(json!({ "ok": true }))
}

async fn handle_progress(
    State(state): State<Arc<AppState>>,
    Json(req): Json<ProgressRequest>,
) -> ApiResult<Value> {
    state
        .storage
        .upsert_history(HubItem {
            source: req.source,
            id: req.id,
            title: req.title,
            author: req.author,
            cover: req.cover,
            position_sec: req.position_sec,
            duration_sec: req.duration_sec,
            episode: req.episode,
            updated_at: Utc::now(),
        })
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

#[derive(Deserialize)]
struct DanmakuQuery {
    #[serde(default)]
    mode: String,
    id: String,
    #[serde(default)]
    duration: u32,
}

async fn handle_danmaku(
    State(state): State<Arc<AppState>>,
    Query(q): Query<DanmakuQuery>,
) -> ApiResult<DanmakuResponse> {
    let mode = if q.mode.is_empty() {
        Mode::Bili
    } else {
        Mode::parse(&q.mode)
    };
    record_api_call();
    let items = if mode == Mode::Bili {
        state
            .providers
            .bili()
            .danmaku_with_duration(&q.id, q.duration)
            .await
            .map_err(api_err_response)?
    } else {
        let provider = state
            .providers
            .get(&mode)
            .ok_or_else(|| api_err_response(ApiError::not_found(format!("unknown mode {}", q.mode))))?;
        provider.danmaku(&q.id).await.map_err(api_err_response)?
    };
    GLOBAL_DANMAKU_SERVED.fetch_add(1, Ordering::Relaxed);
    Ok(Json(DanmakuResponse { items }))
}

#[derive(Deserialize)]
struct ImageQuery {
    url: String,
    #[serde(default)]
    referer: String,
}

async fn handle_image(
    State(state): State<Arc<AppState>>,
    Query(q): Query<ImageQuery>,
) -> Response {
    match state
        .media
        .fetch_image(&q.url, Some(q.referer.as_str()))
        .await
    {
        Ok(img) => {
            let mut headers = HeaderMap::new();
            if let Ok(ct) = HeaderValue::from_str(&img.content_type) {
                headers.insert(CONTENT_TYPE, ct);
            }
            (StatusCode::OK, headers, img.bytes).into_response()
        }
        Err(xo_media::MediaError::BlockedUrl(msg)) => api_err_response(ApiError::bad_request(msg)),
        Err(err) => api_err_response(ApiError::upstream(err.to_string())),
    }
}

async fn handle_silence() -> Response {
    let wav = silent_wav_bytes();
    (
        StatusCode::OK,
        [(CONTENT_TYPE, HeaderValue::from_static("audio/wav"))],
        wav,
    )
        .into_response()
}

async fn handle_media_stream(
    State(state): State<Arc<AppState>>,
    AxumPath(stream_id): AxumPath<String>,
    req_headers: HeaderMap,
) -> Response {
    let range = req_headers.get(RANGE).and_then(|v| v.to_str().ok());
    if let Some((slice, ctype, start, end, total)) = state.media.try_serve_head_range(&stream_id, range) {
        let mut headers = HeaderMap::new();
        if let Ok(v) = HeaderValue::from_str(&ctype) {
            headers.insert(CONTENT_TYPE, v);
        }
        if let Ok(v) = HeaderValue::from_str(&slice.len().to_string()) {
            headers.insert(CONTENT_LENGTH, v);
        }
        if let Ok(v) = HeaderValue::from_str(&format!("bytes {start}-{end}/{total}")) {
            headers.insert(CONTENT_RANGE, v);
        }
        headers.insert(http::header::ACCEPT_RANGES, HeaderValue::from_static("bytes"));
        return (StatusCode::PARTIAL_CONTENT, headers, slice).into_response();
    }

    match state.media.fetch_stream_upstream(&stream_id, range).await {
        Ok(resp) => {
            let final_url = resp.url().to_string();
            let ctype = resp
                .headers()
                .get(CONTENT_TYPE)
                .and_then(|v| v.to_str().ok())
                .unwrap_or("")
                .to_string();
            let is_hls = final_url.contains(".m3u8")
                || ctype.to_ascii_lowercase().contains("mpegurl");
            if is_hls {
                if let Ok(text) = resp.text().await {
                    let proxy_prefix = format!("{}/media/{}/seg?u=", state.api_base_url, stream_id);
                    let rewritten = rewrite_hls_playlist(&final_url, &text, &proxy_prefix);
                    state.media.add_bytes_proxied(rewritten.len() as u64);
                    return (
                        StatusCode::OK,
                        [(
                            CONTENT_TYPE,
                            HeaderValue::from_static("application/vnd.apple.mpegurl"),
                        )],
                        rewritten,
                    )
                        .into_response();
                }
                return api_err_response(ApiError::upstream("failed reading HLS playlist"));
            }

            let status =
                StatusCode::from_u16(resp.status().as_u16()).unwrap_or(StatusCode::OK);
            let mut headers = HeaderMap::new();
            for name in [
                CONTENT_TYPE,
                CONTENT_LENGTH,
                CONTENT_RANGE,
                http::header::ETAG,
                http::header::LAST_MODIFIED,
            ] {
                if let Some(val) = resp.headers().get(&name) {
                    headers.insert(name, val.clone());
                }
            }
            headers.insert(
                http::header::ACCEPT_RANGES,
                HeaderValue::from_static("bytes"),
            );

            // Small Range starting at byte 0: buffer into 256 KiB startup head-cache for instant replay/probe.
            if status == StatusCode::PARTIAL_CONTENT {
                if let Some(cr) = headers
                    .get(CONTENT_RANGE)
                    .and_then(|v| v.to_str().ok())
                    .map(str::to_string)
                {
                    if let Some((0, end, total)) = parse_content_range(&cr) {
                        if (end + 1) as usize <= HEAD_CACHE_BYTES {
                            if let Ok(bytes) = resp.bytes().await {
                                state.media.add_bytes_proxied(bytes.len() as u64);
                                state
                                    .media
                                    .store_head_cache(&stream_id, bytes.clone(), ctype, total);
                                return (status, headers, bytes).into_response();
                            }
                            return api_err_response(ApiError::upstream("failed reading head range"));
                        }
                    }
                }
            }

            let media_ref = state.media.clone();
            let counted = resp.bytes_stream().map(move |chunk| {
                if let Ok(ref b) = chunk {
                    media_ref.add_bytes_proxied(b.len() as u64);
                }
                chunk
            });
            let body = Body::from_stream(counted);
            (status, headers, body).into_response()
        }
        Err(xo_media::MediaError::NotFound(m)) => api_err_response(ApiError::not_found(m)),
        Err(e) => api_err_response(ApiError::upstream(e.to_string())),
    }
}

#[derive(Deserialize)]
struct SegmentQuery {
    u: String,
}

async fn handle_media_segment(
    State(state): State<Arc<AppState>>,
    AxumPath(stream_id): AxumPath<String>,
    Query(q): Query<SegmentQuery>,
    req_headers: HeaderMap,
) -> Response {
    let range = req_headers.get(RANGE).and_then(|v| v.to_str().ok());
    match state
        .media
        .fetch_stream_segment(&stream_id, &q.u, range)
        .await
    {
        Ok(resp) => {
            let final_url = resp.url().to_string();
            let ctype = resp
                .headers()
                .get(CONTENT_TYPE)
                .and_then(|v| v.to_str().ok())
                .unwrap_or("")
                .to_string();
            if final_url.contains(".m3u8") || ctype.to_ascii_lowercase().contains("mpegurl") {
                if let Ok(text) = resp.text().await {
                    let proxy_prefix = format!("{}/media/{}/seg?u=", state.api_base_url, stream_id);
                    let rewritten = rewrite_hls_playlist(&final_url, &text, &proxy_prefix);
                    state.media.add_bytes_proxied(rewritten.len() as u64);
                    return (
                        StatusCode::OK,
                        [(
                            CONTENT_TYPE,
                            HeaderValue::from_static("application/vnd.apple.mpegurl"),
                        )],
                        rewritten,
                    )
                        .into_response();
                }
                return api_err_response(ApiError::upstream("failed reading nested HLS playlist"));
            }
            let status = StatusCode::from_u16(resp.status().as_u16()).unwrap_or(StatusCode::OK);
            let mut headers = HeaderMap::new();
            for name in [
                CONTENT_TYPE,
                CONTENT_LENGTH,
                CONTENT_RANGE,
                http::header::ETAG,
                http::header::LAST_MODIFIED,
            ] {
                if let Some(val) = resp.headers().get(&name) {
                    headers.insert(name, val.clone());
                }
            }
            headers.insert(http::header::ACCEPT_RANGES, HeaderValue::from_static("bytes"));
            let media_ref = state.media.clone();
            let counted = resp.bytes_stream().map(move |chunk| {
                if let Ok(ref b) = chunk {
                    media_ref.add_bytes_proxied(b.len() as u64);
                }
                chunk
            });
            (status, headers, Body::from_stream(counted)).into_response()
        }
        Err(xo_media::MediaError::BlockedUrl(m)) => api_err_response(ApiError::bad_request(m)),
        Err(xo_media::MediaError::NotFound(m)) => api_err_response(ApiError::not_found(m)),
        Err(e) => api_err_response(ApiError::upstream(e.to_string())),
    }
}

fn parse_content_range(cr: &str) -> Option<(u64, u64, u64)> {
    let rest = cr.trim().strip_prefix("bytes ")?;
    let (span, total_s) = rest.split_once('/')?;
    let (start_s, end_s) = span.split_once('-')?;
    Some((
        start_s.trim().parse().ok()?,
        end_s.trim().parse().ok()?,
        total_s.trim().parse().ok()?,
    ))
}

#[derive(Deserialize)]
struct HubFilterQuery {
    source: Option<String>,
    id: Option<String>,
    q: Option<String>,
}

async fn handle_list_history(
    State(state): State<Arc<AppState>>,
    Query(q): Query<HubFilterQuery>,
) -> Json<Value> {
    let mode = q.source.as_deref().map(Mode::parse);
    let items = state.storage.list_history(mode.as_ref(), q.q.as_deref());
    Json(json!({ "items": items }))
}

async fn handle_delete_history(
    State(state): State<Arc<AppState>>,
    Query(q): Query<HubFilterQuery>,
) -> ApiResult<Value> {
    let mode = q.source.as_deref().map(Mode::parse);
    state
        .storage
        .delete_history(mode.as_ref(), q.id.as_deref())
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

async fn handle_list_bookmarks(
    State(state): State<Arc<AppState>>,
    Query(q): Query<HubFilterQuery>,
) -> Json<Value> {
    let mode = q.source.as_deref().map(Mode::parse);
    let items = state.storage.list_bookmarks(mode.as_ref());
    Json(json!({ "items": items }))
}

async fn handle_put_bookmark(
    State(state): State<Arc<AppState>>,
    Json(item): Json<HubItem>,
) -> ApiResult<Value> {
    state
        .storage
        .upsert_bookmark(item)
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

async fn handle_delete_bookmark(
    State(state): State<Arc<AppState>>,
    Query(q): Query<HubFilterQuery>,
) -> ApiResult<Value> {
    let Some(src) = q.source.as_deref() else {
        return Err(api_err_response(ApiError::bad_request("missing source")));
    };
    let Some(id) = q.id.as_deref() else {
        return Err(api_err_response(ApiError::bad_request("missing id")));
    };
    state
        .storage
        .delete_bookmark(&Mode::parse(src), id)
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

async fn handle_list_downloads(State(state): State<Arc<AppState>>) -> Json<Value> {
    Json(json!({ "jobs": state.storage.list_downloads() }))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct AddDownloadRequest {
    source: Mode,
    media_id: String,
    title: String,
    url: String,
    #[serde(default)]
    file_path: String,
    #[serde(default)]
    headers: BTreeMap<String, String>,
}

fn sanitize_filename(name: &str) -> String {
    let mut out: String = name
        .chars()
        .map(|c| match c {
            '/' | '\\' | ':' | '*' | '?' | '"' | '<' | '>' | '|' | '\n' | '\r' => '_',
            _ => c,
        })
        .take(80)
        .collect();
    out = out.trim().trim_matches('.').to_string();
    if out.is_empty() {
        "video".into()
    } else {
        out
    }
}

async fn handle_add_download(
    State(state): State<Arc<AppState>>,
    Json(req): Json<AddDownloadRequest>,
) -> ApiResult<DownloadJob> {
    let job_id = Uuid::new_v4().simple().to_string();
    let target_path = if !req.file_path.trim().is_empty() {
        std::path::PathBuf::from(req.file_path.trim())
    } else {
        state
            .storage
            .downloads_dir()
            .join(format!("{}-{}.mp4", sanitize_filename(&req.title), &job_id[..8]))
    };

    let job = DownloadJob {
        id: job_id.clone(),
        source: req.source.clone(),
        media_id: req.media_id,
        title: req.title,
        url: req.url.clone(),
        status: "queued".into(),
        bytes_done: 0,
        bytes_total: 0,
        file_path: target_path.to_string_lossy().into_owned(),
        error: String::new(),
        created_at: Utc::now(),
    };
    state
        .storage
        .upsert_download(job.clone())
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;

    // Kick off real async HTTP/2 streaming download when URL is a valid public HTTP(S) target.
    if xo_media::validate_public_http_url(&req.url).is_ok() {
        let (cancel_tx, cancel_rx) = oneshot::channel::<()>();
        state
            .active_downloads
            .lock()
            .insert(job_id.clone(), cancel_tx);
        let st = state.clone();
        let headers = req.headers;
        let job_clone = job.clone();
        tokio::spawn(async move {
            run_download_task(st, job_clone, target_path, headers, cancel_rx).await;
        });
    }

    Ok(Json(job))
}

async fn run_download_task(
    state: Arc<AppState>,
    mut job: DownloadJob,
    dst: std::path::PathBuf,
    headers: BTreeMap<String, String>,
    cancel_rx: oneshot::Receiver<()>,
) {
    let job_id = job.id.clone();
    let storage_for_cb = state.storage.clone();
    let jid_for_cb = job_id.clone();

    let res = download_file_resumable(
        state.media.client(),
        &job.url,
        &dst,
        DownloadOptions {
            headers,
            ..Default::default()
        },
        cancel_rx,
        move |done, total| {
            storage_for_cb.update_download_progress(&jid_for_cb, done, total);
        },
    )
    .await;

    state.active_downloads.lock().remove(&job_id);
    match res {
        Ok((done, total)) => {
            job.status = "done".into();
            job.bytes_done = done;
            job.bytes_total = total;
            job.error.clear();
            let _ = state.storage.upsert_download(job.clone());
            GLOBAL_DOWNLOADS_COMPLETED.fetch_add(1, Ordering::Relaxed);
            let _ = state.events.send(CoreEvent {
                kind: "download.completed".into(),
                mode: job.source.as_str().into(),
                payload: json!({ "jobId": job.id, "filePath": job.file_path, "bytes": done }),
                timestamp: Utc::now(),
            });
        }
        Err(err) => {
            if err != "cancelled" {
                job.status = "failed".into();
                job.error = err.clone();
                let _ = state.storage.upsert_download(job.clone());
                let _ = state.events.send(CoreEvent {
                    kind: "download.failed".into(),
                    mode: job.source.as_str().into(),
                    payload: json!({ "jobId": job.id, "error": err }),
                    timestamp: Utc::now(),
                });
            }
        }
    }
}

async fn handle_get_download(
    State(state): State<Arc<AppState>>,
    AxumPath(job_id): AxumPath<String>,
) -> ApiResult<DownloadJob> {
    state
        .storage
        .get_download(&job_id)
        .map(Json)
        .ok_or_else(|| api_err_response(ApiError::not_found("download job not found")))
}

async fn handle_delete_download(
    State(state): State<Arc<AppState>>,
    AxumPath(job_id): AxumPath<String>,
) -> ApiResult<Value> {
    if let Some(cancel) = state.active_downloads.lock().remove(&job_id) {
        let _ = cancel.send(());
    }
    state
        .storage
        .delete_download(&job_id)
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

async fn handle_get_settings(State(state): State<Arc<AppState>>) -> Json<BTreeMap<String, Value>> {
    Json(state.storage.get_settings())
}

async fn handle_put_settings(
    State(state): State<Arc<AppState>>,
    Json(patch): Json<BTreeMap<String, Value>>,
) -> ApiResult<BTreeMap<String, Value>> {
    let updated = state
        .storage
        .update_settings(patch)
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(updated))
}

async fn handle_auth_status(State(state): State<Arc<AppState>>) -> Json<AuthStatusResponse> {
    let mut modes = BTreeMap::new();
    for m in Mode::builtins() {
        if let Some(p) = state.providers.get(&m) {
            modes.insert(m.as_str().to_string(), p.auth_status(&state.storage));
        }
    }
    Json(AuthStatusResponse { modes })
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct AuthImportRequest {
    #[serde(default)]
    account: String,
    cookie_header: String,
}

async fn handle_auth_session(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
) -> Json<Value> {
    let mode = Mode::parse(&mode_raw);
    if let Some(sess) = state.storage.vault.get(&mode) {
        Json(json!({
            "signedIn": !sess.cookie_header.trim().is_empty(),
            "account": sess.account,
            "cookieHeader": sess.cookie_header,
            "updatedAtUnix": sess.updated_at_unix
        }))
    } else {
        Json(json!({
            "signedIn": false,
            "account": "",
            "cookieHeader": "",
            "updatedAtUnix": 0
        }))
    }
}

async fn handle_auth_import(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Json(req): Json<AuthImportRequest>,
) -> ApiResult<Value> {
    let mode = Mode::parse(&mode_raw);
    if req.cookie_header.trim().is_empty() {
        return Err(api_err_response(ApiError::bad_request(
            "cookieHeader cannot be empty",
        )));
    }
    let mut session = state.storage.vault.get(&mode).unwrap_or_default();
    if !req.account.trim().is_empty() {
        session.account = req.account;
    } else if session.account.trim().is_empty() {
        session.account = format!("{}-user", mode.as_str());
    }
    session.cookie_header = req.cookie_header;
    state
        .storage
        .vault
        .set(&mode, session)
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

async fn handle_auth_logout(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
) -> ApiResult<Value> {
    let mode = Mode::parse(&mode_raw);
    state
        .storage
        .vault
        .remove(&mode)
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct SignDouyinRequest {
    query: String,
    #[serde(default)]
    body: String,
    #[serde(default)]
    user_agent: String,
}

async fn handle_sign_douyin(
    State(state): State<Arc<AppState>>,
    Json(req): Json<SignDouyinRequest>,
) -> Json<Value> {
    let ua = if req.user_agent.trim().is_empty() {
        xo_media::DEFAULT_UA
    } else {
        req.user_agent.as_str()
    };
    let a_bogus = xo_providers::douyin_sign::sign_abogus(&req.query, &req.body, ua);
    record_sign_served();
    let ms_token = state
        .storage
        .vault
        .get(&Mode::Douyin)
        .and_then(|s| s.tokens.get("msToken").cloned())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| xo_providers::douyin_sign::generate_ms_token(128));
    Json(json!({
        "aBogus": a_bogus,
        "msToken": ms_token
    }))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct VerifyStatePayload {
    #[serde(default)]
    session_hash: String,
    #[serde(default)]
    reply_page_until_unix: i64,
    #[serde(default)]
    verify_fp: String,
    #[serde(default)]
    ms_token: String,
}

async fn handle_get_verify_state(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
) -> Json<Value> {
    let mode = Mode::parse(&mode_raw);
    let sess = state.storage.vault.get(&mode).unwrap_or_default();
    let until = sess
        .tokens
        .get("replyPageUntilUnix")
        .and_then(|s| s.parse::<i64>().ok())
        .unwrap_or(0);
    Json(json!({
        "sessionHash": sess.tokens.get("sessionHash").cloned().unwrap_or_default(),
        "replyPageUntilUnix": until,
        "verifyFp": sess.tokens.get("s_v_web_id").cloned().unwrap_or_default(),
        "msToken": sess.tokens.get("msToken").cloned().unwrap_or_default(),
        "updatedAtUnix": sess.updated_at_unix
    }))
}

async fn handle_put_verify_state(
    State(state): State<Arc<AppState>>,
    AxumPath(mode_raw): AxumPath<String>,
    Json(req): Json<VerifyStatePayload>,
) -> ApiResult<Value> {
    let mode = Mode::parse(&mode_raw);
    let mut sess = state.storage.vault.get(&mode).unwrap_or_default();
    if !req.session_hash.is_empty() {
        sess.tokens
            .insert("sessionHash".into(), req.session_hash);
    }
    if req.reply_page_until_unix > 0 {
        sess.tokens.insert(
            "replyPageUntilUnix".into(),
            req.reply_page_until_unix.to_string(),
        );
    }
    if !req.verify_fp.is_empty() {
        sess.tokens.insert("s_v_web_id".into(), req.verify_fp);
    }
    if !req.ms_token.is_empty() {
        sess.tokens.insert("msToken".into(), req.ms_token);
    }
    state
        .storage
        .vault
        .set(&mode, sess)
        .map_err(|e| api_err_response(ApiError::internal(e.to_string())))?;
    Ok(Json(json!({ "ok": true })))
}

async fn handle_events_ws(
    State(state): State<Arc<AppState>>,
    ws: WebSocketUpgrade,
) -> Response {
    let rx = state.events.subscribe();
    ws.on_upgrade(move |socket| serve_events_ws(socket, rx))
}

#[derive(Deserialize)]
struct DanmakuWsQuery {
    #[serde(default)]
    mode: String,
    #[serde(default)]
    room_id: String,
}

async fn handle_danmaku_ws(
    State(state): State<Arc<AppState>>,
    Query(q): Query<DanmakuWsQuery>,
    ws: WebSocketUpgrade,
) -> Response {
    let mode = if q.mode.is_empty() {
        "live".to_string()
    } else {
        q.mode
    };
    let room_id = q.room_id;
    ws.on_upgrade(move |socket| serve_danmaku_ws(socket, state, mode, room_id))
}

async fn serve_danmaku_ws(
    mut socket: WebSocket,
    state: Arc<AppState>,
    mode: String,
    room_id: String,
) {
    let (platform, normalized_rid, mut live_rx) = if !room_id.trim().is_empty() {
        let (p, r, rx) = state.live_hub.subscribe(&mode, &room_id);
        (p, r, Some(rx))
    } else {
        (mode.clone(), String::new(), None)
    };
    let mut ev_rx = state.events.subscribe();

    let ready = json!({
        "type": "ready",
        "engine": XO_ENGINE_NAME,
        "platform": platform,
        "mode": mode,
        "roomId": normalized_rid,
    });
    if socket
        .send(Message::Text(ready.to_string().into()))
        .await
        .is_err()
    {
        drop(live_rx);
        if !normalized_rid.is_empty() {
            state.live_hub.maybe_cleanup(&platform, &normalized_rid);
        }
        return;
    }

    loop {
        tokio::select! {
            ws_in = socket.recv() => {
                match ws_in {
                    Some(Ok(Message::Ping(p))) => {
                        let _ = socket.send(Message::Pong(p)).await;
                    }
                    Some(Ok(Message::Close(_))) | None => break,
                    _ => {}
                }
            }
            live_msg = async {
                match live_rx.as_mut() {
                    Some(rx) => Some(rx.recv().await),
                    None => std::future::pending().await,
                }
            } => {
                if let Some(Ok(dm)) = live_msg {
                    if let Ok(txt) = serde_json::to_string(&dm) {
                        if socket.send(Message::Text(txt.into())).await.is_err() {
                            break;
                        }
                    }
                }
            }
            ev = ev_rx.recv() => {
                if let Ok(ev) = ev {
                    if ev.kind == "danmaku" && (ev.mode == mode || mode == "live") {
                        if let Ok(txt) = serde_json::to_string(&ev.payload) {
                            if socket.send(Message::Text(txt.into())).await.is_err() {
                                break;
                            }
                        }
                    }
                }
            }
        }
    }

    drop(live_rx);
    if !normalized_rid.is_empty() {
        state.live_hub.maybe_cleanup(&platform, &normalized_rid);
    }
    let _ = socket.close().await;
}

async fn serve_events_ws(mut socket: WebSocket, mut rx: broadcast::Receiver<CoreEvent>) {
    while let Ok(ev) = rx.recv().await {
        let Ok(txt) = serde_json::to_string(&ev) else {
            continue;
        };
        if socket.send(Message::Text(txt.into())).await.is_err() {
            break;
        }
    }
    let _ = socket.close().await;
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;

    #[tokio::test]
    async fn full_server_auth_health_modes_vault_history_and_range_proxy() {
        let dir = std::env::temp_dir().join(format!("xo_srv_test_{}", rand::random::<u64>()));
        let core = XoCore::start(dir.join("data"), dir.join("cache"), CoreConfig::default())
            .await
            .unwrap();
        let info = core.info();
        assert!(info.api_base_url.starts_with("http://127.0.0.1:"));
        assert_eq!(info.engine.as_deref(), Some(XO_ENGINE_NAME));

        let client = reqwest::Client::new();

        // 1. Unauthorized request must be rejected with 401.
        let unauth = client
            .get(format!("{}/api/v1/health", info.api_base_url))
            .send()
            .await
            .unwrap();
        assert_eq!(unauth.status(), 401);

        // 2. Authorized health check reports xo-rust engine.
        let health: HealthResponse = client
            .get(format!("{}/api/v1/health", info.api_base_url))
            .header("X-MyDouyin-Token", &info.token)
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert!(health.ok);
        assert_eq!(health.engine, "xo-rust");
        assert!(health.modes_count >= 10);

        // 3. Modes list & auth import persist in encrypted vault.
        let modes_val: Value = client
            .get(format!("{}/api/v1/modes", info.api_base_url))
            .header("X-MyDouyin-Token", &info.token)
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert!(modes_val["modes"].as_array().unwrap().len() >= 10);

        let imp = client
            .post(format!("{}/api/v1/auth/douyin/import", info.api_base_url))
            .header("X-MyDouyin-Token", &info.token)
            .json(&json!({ "account": "Xiaoxi", "cookieHeader": "sessionid=abc123" }))
            .send()
            .await
            .unwrap();
        assert_eq!(imp.status(), 200);

        let auth_st: AuthStatusResponse = client
            .get(format!("{}/api/v1/auth/status", info.api_base_url))
            .header("X-MyDouyin-Token", &info.token)
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert!(auth_st.modes["douyin"].signed_in);
        assert_eq!(auth_st.modes["douyin"].account, "Xiaoxi");

        // 4. Progress & history roundtrip.
        let pr = client
            .post(format!("{}/api/v1/play/progress", info.api_base_url))
            .header("X-MyDouyin-Token", &info.token)
            .json(&json!({
                "source": "bili",
                "id": "BV1xo",
                "title": "Xo Rust Core",
                "author": "Xo",
                "positionSec": 77,
                "durationSec": 200
            }))
            .send()
            .await
            .unwrap();
        assert_eq!(pr.status(), 200);

        let hist: Value = client
            .get(format!("{}/api/v1/hub/history?source=bili", info.api_base_url))
            .header("X-MyDouyin-Token", &info.token)
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert_eq!(hist["items"][0]["positionSec"], 77);

        // 5. Silence WAV endpoint & SSRF guard on /api/v1/image.
        let wav = client
            .get(format!("{}/api/v1/silence?token={}", info.api_base_url, info.token))
            .send()
            .await
            .unwrap()
            .bytes()
            .await
            .unwrap();
        assert_eq!(&wav[0..4], b"RIFF");

        let blocked = client
            .get(format!(
                "{}/api/v1/image?url=http://127.0.0.1/secret",
                info.api_base_url
            ))
            .header("X-MyDouyin-Token", &info.token)
            .send()
            .await
            .unwrap();
        assert_eq!(blocked.status(), 400);

        // 6. Media loopback registration endpoint & TVBox source CRUD.
        let reg: Value = client
            .post(format!("{}/api/v1/media/register", info.api_base_url))
            .header("X-Xo-Token", &info.token)
            .json(&json!({
                "url": "https://cdn.example.com/video.mp4",
                "fallbackUrls": ["https://bak.example.com/video.mp4"],
                "headers": { "Referer": "https://www.bilibili.com/" }
            }))
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert!(reg["streamUrl"]
            .as_str()
            .unwrap()
            .starts_with(&format!("{}/media/", info.api_base_url)));

        let tv_add: Value = client
            .post(format!("{}/api/v1/tvbox/sources", info.api_base_url))
            .header("X-Xo-Token", &info.token)
            .json(&json!({
                "key": "xo-demo",
                "name": "Xo测试源",
                "api": "https://cms.example/api.php/provide/vod/"
            }))
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert_eq!(tv_add["ok"], true);
        assert_eq!(tv_add["sources"][0]["key"], "xo-demo");

        let tv_del: Value = client
            .delete(format!("{}/api/v1/tvbox/sources/xo-demo", info.api_base_url))
            .header("X-Xo-Token", &info.token)
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert_eq!(tv_del["sources"].as_array().unwrap().len(), 0);

        // 7. Pure-Rust Douyin a_bogus signer & persistent encrypted 12h verify-state.
        let signed: Value = client
            .post(format!("{}/api/v1/sign/douyin", info.api_base_url))
            .header("X-Xo-Token", &info.token)
            .json(&json!({
                "query": "device_platform=webapp&aid=6383&count=12",
                "body": "",
                "userAgent": "Mozilla/5.0 Chrome/134.0.0.0"
            }))
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert!(signed["aBogus"].as_str().unwrap().len() > 100);
        assert!(signed["msToken"].as_str().unwrap().len() >= 32);

        let vs_put = client
            .put(format!("{}/api/v1/auth/douyin/verify-state", info.api_base_url))
            .header("X-Xo-Token", &info.token)
            .json(&json!({
                "sessionHash": "hash123",
                "replyPageUntilUnix": 1999999999i64,
                "verifyFp": "verify_test_fp",
                "msToken": "ms_test_tok_999"
            }))
            .send()
            .await
            .unwrap();
        assert_eq!(vs_put.status(), 200);

        let vs_get: Value = client
            .get(format!("{}/api/v1/auth/douyin/verify-state", info.api_base_url))
            .header("X-Xo-Token", &info.token)
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        assert_eq!(vs_get["verifyFp"], "verify_test_fp");
        assert_eq!(vs_get["msToken"], "ms_test_tok_999");
        assert_eq!(vs_get["replyPageUntilUnix"], 1999999999i64);

        core.stop();
        let _ = fs::remove_dir_all(&dir);
    }
}
