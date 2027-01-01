//! `xo-providers` implements the native Rust platform engines behind the unified
//! `ModeProvider` trait:
//! - `bili`: Pure-Rust Bilibili client with WBI signing, popular feed, search, suggest, detail, playurl, and XML danmaku parser
//! - `douyin`: Native Rust Douyin client with hot search, suggest, web search, feed/live/detail/comments/replies and pure-Rust Protobuf live WS decoder
//! - `youtube`: Native Rust YouTube InnerTube (`WEB`/`ANDROID`) search, 4K/2K adaptive play & official caption tracks
//! - `live`: Multi-platform live aggregator (Bilibili Live, Douyu, Huya, Douyin Live) + Bilibili live WS binary frame codec
//! - `hongguo`: Native Rust Hongguo short-drama catalog, search, episodes, and `video_model` stream resolver
//! - `fanqie`: Native Rust Fanqie novel store, search, chapter directory, and clean paragraph reader
//! - `tvbox`: Native Rust TVBox MacCMS JSON VOD client with atomic source storage and multi-route episode parser

pub mod bili;
pub mod douyin;
pub mod douyin_sign;
pub mod fanqie;
pub mod hongguo;
pub mod live;
pub mod live_ws;
pub mod tvbox;
pub mod ximalaya;
pub mod youtube;

use std::collections::BTreeMap;
use std::sync::Arc;

use async_trait::async_trait;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, AuthModeStatus, ChannelTab, CommentsPage, DanmakuItem, DetailResponse, FeedPage,
    InteractRequest, InteractResponse, Mode, ModeInfo, PlayRequest, PlaySession,
    PostCommentRequest, PostCommentResponse, SearchResponse, SuggestResponse,
};
use xo_storage::XoStorage;

pub type ProviderResult<T> = Result<T, ApiError>;

/// Unified async provider contract implemented by every platform mode in Xo.
#[async_trait]
pub trait ModeProvider: Send + Sync {
    fn mode(&self) -> Mode;
    fn info(&self, signed_in: bool) -> ModeInfo;
    fn channels(&self) -> Vec<ChannelTab>;

    async fn feed(
        &self,
        _channel: &str,
        _cursor: &str,
        _filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
        Ok(FeedPage::default())
    }

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        Err(ApiError::not_found(format!(
            "{} detail not found for {id}",
            self.mode().as_str()
        )))
    }

    async fn search(&self, query: &str, _cursor: &str) -> ProviderResult<SearchResponse> {
        Ok(SearchResponse {
            query: query.to_string(),
            ..Default::default()
        })
    }

    async fn suggest(&self, query: &str) -> ProviderResult<SuggestResponse> {
        Ok(SuggestResponse {
            query: query.to_string(),
            words: Vec::new(),
        })
    }

    async fn play(&self, req: &PlayRequest, _media_base_url: &str) -> ProviderResult<PlaySession> {
        Err(ApiError::not_found(format!(
            "{} playback unavailable for {}",
            self.mode().as_str(),
            req.id
        )))
    }

    async fn comments(&self, _id: &str, _cursor: &str) -> ProviderResult<CommentsPage> {
        Ok(CommentsPage::default())
    }

    async fn comment_replies(
        &self,
        _id: &str,
        _comment_id: &str,
        _cursor: &str,
    ) -> ProviderResult<CommentsPage> {
        Ok(CommentsPage::default())
    }

    async fn chapter(
        &self,
        _book_id: &str,
        _chapter_id: &str,
    ) -> ProviderResult<serde_json::Value> {
        Err(ApiError::not_found(format!(
            "{} does not support chapter reader",
            self.mode().as_str()
        )))
    }

    async fn danmaku(&self, _id: &str) -> ProviderResult<Vec<DanmakuItem>> {
        Ok(Vec::new())
    }

    async fn interact(&self, req: &InteractRequest) -> ProviderResult<InteractResponse> {
        Err(ApiError::bad_request(format!(
            "{} does not support interact action '{}'",
            self.mode().as_str(),
            req.action
        )))
    }

    async fn post_comment(&self, _req: &PostCommentRequest) -> ProviderResult<PostCommentResponse> {
        Err(ApiError::bad_request(format!(
            "{} does not support posting comments",
            self.mode().as_str()
        )))
    }

    fn auth_status(&self, storage: &XoStorage) -> AuthModeStatus {
        let sess = storage.vault.get(&self.mode());
        AuthModeStatus {
            signed_in: sess.is_some(),
            account: sess.map(|s| s.account).unwrap_or_default(),
            can_qr: matches!(self.mode(), Mode::Douyin | Mode::Bili),
            can_import: true,
            multi_account: matches!(self.mode(), Mode::Bili | Mode::YouTube),
        }
    }
}

/// Lightweight built-in descriptor provider for modes whose full upstream protocol
/// plugs in incrementally while exposing full mode discovery, history, bookmarks, and auth.
pub struct GenericModeProvider {
    mode: Mode,
    name: &'static str,
    label: &'static str,
    group: &'static str,
    accent: &'static str,
    is_vertical: bool,
    needs_login: bool,
    needs_proxy: bool,
    tabs: Vec<ChannelTab>,
}

#[async_trait]
impl ModeProvider for GenericModeProvider {
    fn mode(&self) -> Mode {
        self.mode.clone()
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: self.mode.clone(),
            name: self.name.into(),
            label: self.label.into(),
            group: Some(self.group.into()),
            accent_color: self.accent.into(),
            is_vertical: self.is_vertical,
            ready: true,
            signed_in,
            needs_login: self.needs_login,
            needs_proxy: self.needs_proxy,
            capabilities: vec!["feed".into(), "search".into(), "play".into()],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        self.tabs.clone()
    }
}

/// Central registry holding all compiled Rust mode providers.
pub struct ProviderRegistry {
    order: Vec<Mode>,
    providers: BTreeMap<Mode, Arc<dyn ModeProvider>>,
    bili: Arc<bili::BiliProvider>,
    tvbox: Arc<tvbox::TvBoxProvider>,
}

impl ProviderRegistry {
    pub fn build_default(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Arc<Self> {
        let mut providers: BTreeMap<Mode, Arc<dyn ModeProvider>> = BTreeMap::new();
        let order = Mode::builtins();

        providers.insert(
            Mode::Douyin,
            Arc::new(douyin::DouyinProvider::new(media.clone(), storage.clone())),
        );
        let bili = Arc::new(bili::BiliProvider::new(media.clone(), storage.clone()));
        providers.insert(Mode::Bili, bili.clone());
        providers.insert(
            Mode::YouTube,
            Arc::new(youtube::YouTubeProvider::new(media.clone(), storage.clone())),
        );
        providers.insert(
            Mode::Live,
            Arc::new(live::LiveProvider::new(media.clone(), storage.clone())),
        );
        providers.insert(
            Mode::Hongguo,
            Arc::new(hongguo::HongguoProvider::new(media.clone(), storage.clone())),
        );
        providers.insert(
            Mode::Fanqie,
            Arc::new(fanqie::FanqieProvider::new(media.clone(), storage.clone())),
        );
        let tvbox = Arc::new(tvbox::TvBoxProvider::new(media.clone(), storage.clone()));
        providers.insert(Mode::TVBox, tvbox.clone());
        providers.insert(
            Mode::Ximalaya,
            Arc::new(ximalaya::XimalayaProvider::new(media.clone(), storage.clone())),
        );

        let generics = [
            GenericModeProvider {
                mode: Mode::TikTok,
                name: "TikTok",
                label: "TikTok",
                group: "short",
                accent: "#fe2c55",
                is_vertical: true,
                needs_login: false,
                needs_proxy: true,
                tabs: vec![tab("recommend", "For You", "short_feed")],
            },
            GenericModeProvider {
                mode: Mode::Renren,
                name: "人人",
                label: "人人视频",
                group: "vod",
                accent: "#2563eb",
                is_vertical: false,
                needs_login: false,
                needs_proxy: false,
                tabs: vec![tab("home", "精选剧集", "grid")],
            },
        ];

        for g in generics {
            providers.insert(g.mode.clone(), Arc::new(g));
        }

        Arc::new(Self {
            order,
            providers,
            bili,
            tvbox,
        })
    }

    pub fn bili(&self) -> &Arc<bili::BiliProvider> {
        &self.bili
    }

    pub fn tvbox(&self) -> &Arc<tvbox::TvBoxProvider> {
        &self.tvbox
    }

    pub fn get(&self, mode: &Mode) -> Option<Arc<dyn ModeProvider>> {
        self.providers.get(mode).cloned()
    }

    pub fn list_modes(&self, storage: &XoStorage) -> Vec<ModeInfo> {
        self.order
            .iter()
            .filter_map(|m| self.providers.get(m))
            .map(|p| {
                let signed_in = storage.vault.get(&p.mode()).is_some();
                p.info(signed_in)
            })
            .collect()
    }

    pub fn len(&self) -> usize {
        self.providers.len()
    }

    pub fn is_empty(&self) -> bool {
        self.providers.is_empty()
    }
}

pub fn tab(id: &str, title: &str, kind: &str) -> ChannelTab {
    ChannelTab {
        id: id.into(),
        title: title.into(),
        kind: kind.into(),
    }
}
