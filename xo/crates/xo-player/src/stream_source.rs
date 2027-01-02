//! Pure-Rust Streaming Sources for `xo-player 0.9.0`:
//! - **MemoryByteSource**: Zero-copy in-memory byte source (`video.OpenData`)
//! - **HttpRangeByteSource**: Loopback/remote HTTP Range seekable reader with 512 KiB
//!   read-ahead, head/tail `moov` RAM caches, and direct loopback bypass (fixes Win11 26H2)
//! - **HlsByteSource**: Pure-Rust HLS (`.m3u8`) master + media playlist parser & live/VOD
//!   segment feeder (supports both fMP4 `#EXT-X-MAP` and MPEG-TS `.ts` streams)
//! - **FlvLiveByteSource** + **FlvToFmp4Muxer**: Pure-Rust HTTP-FLV live stream demuxer &
//!   streaming fragmented MP4 (`ftyp` + `moov` + `moof`/`mdat`) muxer for Douyin/Bili/LiveHub

use std::collections::{HashSet, VecDeque};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, OnceLock};
use std::time::{Duration, Instant};

use futures_util::StreamExt;
use parking_lot::{Condvar, Mutex};
use url::Url;

use crate::remux::{FlvDemuxer, FlvMediaFrame};

/// Shared Tokio runtime dedicated to background media stream fetching (HLS / FLV / Range).
fn io_runtime() -> &'static tokio::runtime::Runtime {
    static RT: OnceLock<tokio::runtime::Runtime> = OnceLock::new();
    RT.get_or_init(|| {
        tokio::runtime::Builder::new_multi_thread()
            .worker_threads(4)
            .thread_name("xo-stream-io")
            .enable_all()
            .build()
            .expect("xo-player tokio IO runtime")
    })
}

/// Returns true if `raw_url` targets a loopback host (`127.0.0.1`, `localhost`, `[::1]`).
pub fn is_loopback_url(raw_url: &str) -> bool {
    let Ok(u) = Url::parse(raw_url) else {
        return false;
    };
    match u.host_str() {
        Some("localhost") | Some("127.0.0.1") | Some("::1") | Some("[::1]") => true,
        Some(h) if h.starts_with("127.") => true,
        _ => false,
    }
}

/// Reuses process-wide connection-pooled HTTP clients (separate loopback no-proxy pool
/// and external HTTP/2 keep-alive pool) so every video swipe and HLS segment skips
/// repeated TCP + TLS handshakes.
fn build_http_client(loopback: bool) -> reqwest::Client {
    static LOOPBACK_CLIENT: OnceLock<reqwest::Client> = OnceLock::new();
    static NET_CLIENT: OnceLock<reqwest::Client> = OnceLock::new();
    let slot = if loopback {
        &LOOPBACK_CLIENT
    } else {
        &NET_CLIENT
    };
    slot.get_or_init(|| {
        let mut b = reqwest::Client::builder()
            .connect_timeout(Duration::from_secs(8))
            .pool_idle_timeout(Duration::from_secs(90))
            .pool_max_idle_per_host(16)
            .tcp_nodelay(true)
            .user_agent("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36");
        if loopback {
            b = b.no_proxy();
        }
        b.build().unwrap_or_else(|_| reqwest::Client::new())
    })
    .clone()
}

/// Unified byte source abstraction consumed by Windows COM `IMFByteStream`.
pub trait XoByteSource: Send + Sync {
    /// Reads up to `dst.len()` bytes starting at `offset` (or sequentially for non-seekable live streams).
    /// Returns `Ok(0)` on clean EOF.
    fn read_at(&self, offset: u64, dst: &mut [u8]) -> Result<usize, String>;

    /// Total byte length when known (seekable VOD/memory); `None` for live streams.
    fn len(&self) -> Option<u64>;

    /// Whether random-access seeking is supported.
    fn is_seekable(&self) -> bool;

    /// MIME content type hint for Media Foundation (`video/mp4`, `video/mp2t`, `audio/mp4`, etc.).
    fn content_type(&self) -> &str;

    /// Current unread buffered bytes in the live pipe (used for low-latency 1.0x↔1.06x WSOLA catchup).
    fn live_buffered_bytes(&self) -> Option<usize> {
        None
    }

    /// Signals background workers to stop and unblocks any waiting readers.
    fn close(&self);
}

// ---------------------------------------------------------------------------
// 1. In-Memory Byte Source (`video.OpenData`)
// ---------------------------------------------------------------------------

pub struct MemoryByteSource {
    data: Vec<u8>,
    mime: String,
    closed: AtomicBool,
}

impl MemoryByteSource {
    pub fn new(data: Vec<u8>) -> Self {
        let mime = detect_mime_from_magic(&data).to_string();
        Self {
            data,
            mime,
            closed: AtomicBool::new(false),
        }
    }
}

pub fn detect_mime_from_magic(head: &[u8]) -> &'static str {
    if head.len() >= 12 && &head[4..8] == b"ftyp" {
        if &head[8..12] == b"qt  " {
            return "video/quicktime";
        }
        return "video/mp4";
    }
    if head.len() >= 4 && &head[0..4] == b"\x1a\x45\xdf\xa3" {
        return "video/webm";
    }
    if head.len() >= 3 && &head[0..3] == b"FLV" {
        return "video/x-flv";
    }
    if head.len() >= 189 && head[0] == 0x47 && head[188] == 0x47 {
        return "video/mp2t";
    }
    if head.len() >= 4 && &head[0..4] == b"OggS" {
        return "audio/ogg";
    }
    if head.len() >= 3 && &head[0..3] == b"ID3" {
        return "audio/mpeg";
    }
    "video/mp4"
}

impl XoByteSource for MemoryByteSource {
    fn read_at(&self, offset: u64, dst: &mut [u8]) -> Result<usize, String> {
        if self.closed.load(Ordering::Relaxed) {
            return Ok(0);
        }
        let off = offset as usize;
        if off >= self.data.len() {
            return Ok(0);
        }
        let n = dst.len().min(self.data.len() - off);
        dst[..n].copy_from_slice(&self.data[off..off + n]);
        Ok(n)
    }

    fn len(&self) -> Option<u64> {
        Some(self.data.len() as u64)
    }

    fn is_seekable(&self) -> bool {
        true
    }

    fn content_type(&self) -> &str {
        &self.mime
    }

    fn close(&self) {
        self.closed.store(true, Ordering::Relaxed);
    }
}

// ---------------------------------------------------------------------------
// 2. Bounded Thread-Safe Live Byte Pipe (for HLS & FLV Live Streams)
// ---------------------------------------------------------------------------

const LIVE_PIPE_CAPACITY: usize = 16 * 1024 * 1024; // 16 MiB live buffer prevents jitter starvation on 蓝光/4K live streams

struct PipeInner {
    buf: VecDeque<u8>,
    eof: bool,
    closed: bool,
    err: Option<String>,
}

pub struct LiveBytePipe {
    inner: Mutex<PipeInner>,
    not_empty: Condvar,
    not_full: Condvar,
}

impl LiveBytePipe {
    pub fn new() -> Arc<Self> {
        Arc::new(Self {
            inner: Mutex::new(PipeInner {
                buf: VecDeque::with_capacity(256 * 1024),
                eof: false,
                closed: false,
                err: None,
            }),
            not_empty: Condvar::new(),
            not_full: Condvar::new(),
        })
    }

    pub fn push(&self, mut data: &[u8]) -> bool {
        let mut g = self.inner.lock();
        while !data.is_empty() {
            if g.closed {
                return false;
            }
            if g.buf.len() >= LIVE_PIPE_CAPACITY {
                self.not_full.wait(&mut g);
                continue;
            }
            let space = LIVE_PIPE_CAPACITY - g.buf.len();
            let take = data.len().min(space);
            g.buf.extend(&data[..take]);
            data = &data[take..];
            self.not_empty.notify_all();
        }
        true
    }

    pub fn finish(&self) {
        let mut g = self.inner.lock();
        g.eof = true;
        self.not_empty.notify_all();
    }

    pub fn fail(&self, msg: String) {
        let mut g = self.inner.lock();
        if g.err.is_none() {
            g.err = Some(msg);
        }
        g.eof = true;
        self.not_empty.notify_all();
    }

    pub fn close(&self) {
        let mut g = self.inner.lock();
        g.closed = true;
        g.eof = true;
        g.buf.clear();
        self.not_empty.notify_all();
        self.not_full.notify_all();
    }

    pub fn is_closed(&self) -> bool {
        self.inner.lock().closed
    }

    pub fn buffered_bytes(&self) -> usize {
        self.inner.lock().buf.len()
    }

    pub fn read_blocking(&self, dst: &mut [u8]) -> Result<usize, String> {
        if dst.is_empty() {
            return Ok(0);
        }
        let mut g = self.inner.lock();
        while g.buf.is_empty() && !g.eof && !g.closed {
            self.not_empty.wait(&mut g);
        }
        if g.closed {
            return Ok(0);
        }
        if g.buf.is_empty() {
            if let Some(ref e) = g.err {
                return Err(e.clone());
            }
            return Ok(0);
        }
        let n = dst.len().min(g.buf.len());
        let (a, b) = g.buf.as_slices();
        let n1 = n.min(a.len());
        dst[..n1].copy_from_slice(&a[..n1]);
        if n > n1 {
            dst[n1..n].copy_from_slice(&b[..n - n1]);
        }
        g.buf.drain(..n);
        self.not_full.notify_all();
        Ok(n)
    }
}

// ---------------------------------------------------------------------------
// 3. Pure-Rust HLS (`.m3u8`) Master + Media Playlist Parser & Live Feeder
// ---------------------------------------------------------------------------

#[derive(Debug, Clone)]
pub struct HlsVariant {
    pub bandwidth: u64,
    pub url: String,
}

#[derive(Debug, Clone)]
pub struct HlsMediaPlaylist {
    pub target_duration_sec: f64,
    pub media_sequence: u64,
    pub end_list: bool,
    pub init_map_url: Option<String>,
    pub segments: Vec<String>,
}

/// Parses an HLS master playlist and returns variants sorted highest-bandwidth first.
pub fn parse_hls_master(base_url: &str, text: &str) -> Vec<HlsVariant> {
    let base = Url::parse(base_url).ok();
    let mut out = Vec::new();
    let mut pending_bw: Option<u64> = None;
    for raw in text.lines() {
        let line = raw.trim();
        if line.is_empty() {
            continue;
        }
        if let Some(rest) = line.strip_prefix("#EXT-X-STREAM-INF:") {
            let mut bw = 0u64;
            for part in rest.split(',') {
                if let Some(v) = part.trim().strip_prefix("BANDWIDTH=") {
                    if let Ok(n) = v.trim().parse::<u64>() {
                        bw = n;
                    }
                }
            }
            pending_bw = Some(bw);
            continue;
        }
        if line.starts_with('#') {
            continue;
        }
        if let Some(bw) = pending_bw.take() {
            let resolved = resolve_relative_url(base.as_ref(), line);
            out.push(HlsVariant {
                bandwidth: bw,
                url: resolved,
            });
        }
    }
    out.sort_by(|a, b| b.bandwidth.cmp(&a.bandwidth));
    out
}

/// Parses an HLS media playlist (`#EXTINF`, `#EXT-X-MAP`, `#EXT-X-MEDIA-SEQUENCE`, `#EXT-X-ENDLIST`).
pub fn parse_hls_media(base_url: &str, text: &str) -> HlsMediaPlaylist {
    let base = Url::parse(base_url).ok();
    let mut target_duration_sec = 2.0f64;
    let mut media_sequence = 0u64;
    let mut end_list = false;
    let mut init_map_url = None;
    let mut segments = Vec::new();
    let mut expect_seg = false;

    for raw in text.lines() {
        let line = raw.trim();
        if line.is_empty() {
            continue;
        }
        if let Some(v) = line.strip_prefix("#EXT-X-TARGETDURATION:") {
            if let Ok(d) = v.trim().parse::<f64>() {
                target_duration_sec = d.clamp(0.5, 15.0);
            }
        } else if let Some(v) = line.strip_prefix("#EXT-X-MEDIA-SEQUENCE:") {
            if let Ok(n) = v.trim().parse::<u64>() {
                media_sequence = n;
            }
        } else if line.starts_with("#EXT-X-ENDLIST") {
            end_list = true;
        } else if let Some(rest) = line.strip_prefix("#EXT-X-MAP:") {
            if let Some(uri) = extract_quoted_attr(rest, "URI") {
                init_map_url = Some(resolve_relative_url(base.as_ref(), &uri));
            }
        } else if line.starts_with("#EXTINF:") {
            expect_seg = true;
        } else if !line.starts_with('#') {
            if expect_seg || !line.is_empty() {
                segments.push(resolve_relative_url(base.as_ref(), line));
                expect_seg = false;
            }
        }
    }

    HlsMediaPlaylist {
        target_duration_sec,
        media_sequence,
        end_list,
        init_map_url,
        segments,
    }
}

fn extract_quoted_attr(attrs: &str, key: &str) -> Option<String> {
    let needle = format!("{key}=\"");
    let start = attrs.find(&needle)? + needle.len();
    let rest = &attrs[start..];
    let end = rest.find('"')?;
    Some(rest[..end].to_string())
}

fn resolve_relative_url(base: Option<&Url>, raw: &str) -> String {
    if raw.starts_with("http://") || raw.starts_with("https://") {
        return raw.to_string();
    }
    if let Some(b) = base {
        if let Ok(joined) = b.join(raw) {
            return joined.to_string();
        }
    }
    raw.to_string()
}

const LIVE_HEAD_CACHE_MAX: usize = 512 * 1024;
const LIVE_RING_WINDOW_MAX: usize = 16 * 1024 * 1024; // 16 MiB sliding window (>30s of 4 Mbps live lookback so A/V tracks never evict!)

struct LiveWindowInner {
    head: Vec<u8>,
    win_start: u64,
    win: VecDeque<u8>,
    total_fed: u64,
}

/// Sliding seekable window over a live `LiveBytePipe`.
/// Preserves the first 512 KiB forever (`ftyp`/`moov`, PAT/PMT, MF startup probes)
/// plus the latest 4 MiB sliding window so Windows Media Foundation's `mfmp4srcsnk`
/// and `mfmpeg2srcsnk` can seek back and forth during probing and live playback
/// without failing with `0xC00D36EE (MF_E_BYTESTREAM_NOT_SEEKABLE)`.
pub struct LiveSeekableWindow {
    inner: Mutex<LiveWindowInner>,
}

impl LiveSeekableWindow {
    pub fn new() -> Self {
        Self {
            inner: Mutex::new(LiveWindowInner {
                head: Vec::with_capacity(64 * 1024),
                win_start: 0,
                win: VecDeque::with_capacity(256 * 1024),
                total_fed: 0,
            }),
        }
    }

    pub fn read_at(&self, pipe: &LiveBytePipe, offset: u64, dst: &mut [u8]) -> Result<usize, String> {
        if dst.is_empty() {
            return Ok(0);
        }
        loop {
            {
                let g = self.inner.lock();
                if (offset as usize) < g.head.len() {
                    let off = offset as usize;
                    let n = dst.len().min(g.head.len() - off);
                    dst[..n].copy_from_slice(&g.head[off..off + n]);
                    return Ok(n);
                }
                if offset >= g.win_start && offset < g.total_fed {
                    let rel = (offset - g.win_start) as usize;
                    let avail = g.win.len().saturating_sub(rel);
                    let n = dst.len().min(avail);
                    if n > 0 {
                        let (a, b) = g.win.as_slices();
                        if rel < a.len() {
                            let n1 = n.min(a.len() - rel);
                            dst[..n1].copy_from_slice(&a[rel..rel + n1]);
                            if n > n1 {
                                dst[n1..n].copy_from_slice(&b[..n - n1]);
                            }
                        } else {
                            let brel = rel - a.len();
                            dst[..n].copy_from_slice(&b[brel..brel + n]);
                        }
                        return Ok(n);
                    }
                }
                if offset < g.win_start {
                    return Err(format!(
                        "live stream offset {offset} predates sliding window start {}",
                        g.win_start
                    ));
                }
            }

            let pull_len = dst.len().clamp(4096, 65536);
            let mut tmp = vec![0u8; pull_len];
            let n = pipe.read_blocking(&mut tmp)?;
            if n == 0 {
                return Ok(0);
            }
            let chunk = &tmp[..n];
            let mut g = self.inner.lock();
            if g.head.len() < LIVE_HEAD_CACHE_MAX && g.total_fed == g.head.len() as u64 {
                let keep = n.min(LIVE_HEAD_CACHE_MAX - g.head.len());
                g.head.extend_from_slice(&chunk[..keep]);
            }
            g.win.extend(chunk);
            g.total_fed += n as u64;
            if g.win.len() > LIVE_RING_WINDOW_MAX {
                let excess = g.win.len() - LIVE_RING_WINDOW_MAX;
                g.win.drain(..excess);
                g.win_start += excess as u64;
            }
        }
    }
}

pub struct HlsByteSource {
    pipe: Arc<LiveBytePipe>,
    mime: String,
    window: LiveSeekableWindow,
}

impl HlsByteSource {
    pub fn open(playlist_url: &str) -> Result<Arc<Self>, String> {
        let client = build_http_client(is_loopback_url(playlist_url));
        let url_owned = playlist_url.to_string();
        let text = io_runtime().block_on(fetch_text(&client, &url_owned))?;
        Self::from_initial_text(client, url_owned, text)
    }

    /// Constructs `HlsByteSource` directly from an already-fetched playlist body
    /// (zero extra HTTP GETs during single-pass URL probing!).
    pub fn from_initial_text(
        client: reqwest::Client,
        playlist_url: String,
        text: String,
    ) -> Result<Arc<Self>, String> {
        let (media_url, first_pl) = io_runtime().block_on(async {
            if !text.contains("#EXTM3U") {
                return Err("not a valid #EXTM3U playlist".to_string());
            }
            if text.contains("#EXT-X-STREAM-INF:") {
                let variants = parse_hls_master(&playlist_url, &text);
                let best = variants
                    .first()
                    .ok_or_else(|| "HLS master playlist has no variants".to_string())?;
                let sub_text = fetch_text(&client, &best.url).await?;
                let pl = parse_hls_media(&best.url, &sub_text);
                Ok((best.url.clone(), pl))
            } else {
                let pl = parse_hls_media(&playlist_url, &text);
                Ok((playlist_url.clone(), pl))
            }
        })?;

        let mime = if first_pl.init_map_url.is_some()
            || first_pl
                .segments
                .first()
                .map(|s| {
                    let l = s.to_lowercase();
                    l.contains(".m4s") || l.contains(".mp4") || l.contains(".cmf")
                })
                .unwrap_or(false)
        {
            "video/mp4".to_string()
        } else {
            "video/mp2t".to_string()
        };

        let pipe = LiveBytePipe::new();
        let src = Arc::new(Self {
            pipe: pipe.clone(),
            mime,
            window: LiveSeekableWindow::new(),
        });

        let pipe_bg = pipe.clone();
        io_runtime().spawn(async move {
            run_hls_feeder(client, media_url, first_pl, pipe_bg).await;
        });

        Ok(src)
    }
}

async fn fetch_text(client: &reqwest::Client, url: &str) -> Result<String, String> {
    let resp = client
        .get(url)
        .send()
        .await
        .map_err(|e| format!("HTTP GET {url}: {e}"))?;
    if !resp.status().is_success() {
        return Err(format!("HTTP {} for {url}", resp.status()));
    }
    resp.text().await.map_err(|e| format!("read body {url}: {e}"))
}

async fn stream_url_into_pipe(
    client: &reqwest::Client,
    url: &str,
    pipe: &Arc<LiveBytePipe>,
) -> Result<(), String> {
    let resp = client
        .get(url)
        .send()
        .await
        .map_err(|e| format!("segment GET {url}: {e}"))?;
    if !resp.status().is_success() {
        return Err(format!("segment HTTP {} for {url}", resp.status()));
    }
    let mut stream = resp.bytes_stream();
    while let Some(chunk) = stream.next().await {
        if pipe.is_closed() {
            return Ok(());
        }
        let bytes = chunk.map_err(|e| format!("segment read {url}: {e}"))?;
        if !bytes.is_empty() && !pipe.push(&bytes) {
            return Ok(());
        }
    }
    Ok(())
}

async fn fetch_bytes(client: &reqwest::Client, url: &str) -> Result<bytes::Bytes, String> {
    let resp = client
        .get(url)
        .send()
        .await
        .map_err(|e| format!("segment GET {url}: {e}"))?;
    if !resp.status().is_success() {
        return Err(format!("segment HTTP {} for {url}", resp.status()));
    }
    resp.bytes().await.map_err(|e| format!("segment read {url}: {e}"))
}

async fn run_hls_feeder(
    client: reqwest::Client,
    media_url: String,
    mut pl: HlsMediaPlaylist,
    pipe: Arc<LiveBytePipe>,
) {
    let mut seen: HashSet<String> = HashSet::new();
    let mut sent_init: Option<String> = None;
    let mut consecutive_errs = 0u32;

    loop {
        if pipe.is_closed() {
            break;
        }
        let cycle_start = Instant::now();
        if let Some(ref init_u) = pl.init_map_url {
            if sent_init.as_deref() != Some(init_u.as_str()) {
                if let Err(e) = stream_url_into_pipe(&client, init_u, &pipe).await {
                    consecutive_errs += 1;
                    if consecutive_errs > 6 {
                        pipe.fail(e);
                        return;
                    }
                } else {
                    sent_init = Some(init_u.clone());
                    consecutive_errs = 0;
                }
            }
        }

        // For fMP4 live playlists (e.g. Go proxy's 400ms flv_fmp4.go fragments where segment 0
        // is already aligned to the newest keyframe!), start from 0 so MF immediately receives
        // a keyframe. For raw .ts live playlists, start from the last 3 segments to minimize latency.
        let start_idx = if seen.is_empty() && !pl.end_list && pl.init_map_url.is_none() && pl.segments.len() > 3 {
            pl.segments.len() - 3
        } else {
            0
        };

        let mut to_fetch: Vec<String> = Vec::new();
        for (idx, seg_url) in pl.segments.iter().enumerate() {
            let key = format!("{}|{}", pl.media_sequence + idx as u64, seg_url);
            if idx < start_idx {
                seen.insert(key);
                continue;
            }
            if seen.insert(key) {
                to_fetch.push(seg_url.clone());
            }
        }

        // Pipelined segment download: while pushing segment i, prefetch segment i+1 concurrently!
        let mut pushed_any = false;
        let mut inflight: Option<tokio::task::JoinHandle<Result<bytes::Bytes, String>>> = None;
        for i in 0..to_fetch.len() {
            if pipe.is_closed() {
                return;
            }
            let cur_handle = match inflight.take() {
                Some(h) => h,
                None => {
                    let c = client.clone();
                    let u = to_fetch[i].clone();
                    tokio::spawn(async move { fetch_bytes(&c, &u).await })
                }
            };
            if i + 1 < to_fetch.len() {
                let c = client.clone();
                let u = to_fetch[i + 1].clone();
                inflight = Some(tokio::spawn(async move { fetch_bytes(&c, &u).await }));
            }
            match cur_handle.await {
                Ok(Ok(bytes)) => {
                    consecutive_errs = 0;
                    if !bytes.is_empty() {
                        if !pipe.push(&bytes) {
                            return;
                        }
                        pushed_any = true;
                    }
                }
                Ok(Err(e)) => {
                    consecutive_errs += 1;
                    if consecutive_errs > 8 {
                        pipe.fail(e);
                        return;
                    }
                }
                Err(_) => {}
            }
        }

        // Cap seen set to prevent unbounded growth on 24h live streams
        if seen.len() > 512 {
            seen.clear();
            for (idx, seg_url) in pl.segments.iter().enumerate() {
                seen.insert(format!("{}|{}", pl.media_sequence + idx as u64, seg_url));
            }
        }

        if pl.end_list {
            pipe.finish();
            return;
        }

        // Adaptive low-latency poll: subtract elapsed download time so 400ms live fragments
        // NEVER fall behind and starve the playback pipe ("播放一会卡一会")!
        let target_ms = (pl.target_duration_sec * 1000.0) as u64;
        let elapsed_ms = cycle_start.elapsed().as_millis() as u64;
        let wait_ms = if pushed_any {
            (target_ms / 4).saturating_sub(elapsed_ms).clamp(40, 250)
        } else {
            (target_ms / 5).clamp(70, 200)
        };
        tokio::time::sleep(Duration::from_millis(wait_ms)).await;

        match fetch_text(&client, &media_url).await {
            Ok(text) => {
                pl = parse_hls_media(&media_url, &text);
                consecutive_errs = 0;
            }
            Err(e) => {
                consecutive_errs += 1;
                if consecutive_errs > 8 {
                    pipe.fail(e);
                    return;
                }
            }
        }
    }
}

impl XoByteSource for HlsByteSource {
    fn read_at(&self, offset: u64, dst: &mut [u8]) -> Result<usize, String> {
        self.window.read_at(&self.pipe, offset, dst)
    }

    fn len(&self) -> Option<u64> {
        None
    }

    fn is_seekable(&self) -> bool {
        false
    }

    fn content_type(&self) -> &str {
        &self.mime
    }

    fn live_buffered_bytes(&self) -> Option<usize> {
        Some(self.pipe.buffered_bytes())
    }

    fn close(&self) {
        self.pipe.close();
    }
}

// ---------------------------------------------------------------------------
// 4. Pure-Rust Live FLV / Enhanced-FLV -> Fragmented MP4 (`fMP4`) Streaming Remuxer
// ---------------------------------------------------------------------------

struct PendingSample {
    dts_ms: u32,
    cts_ms: i32,
    keyframe: bool,
    data: Vec<u8>,
}

/// Converts streaming FLV & Enhanced-FLV (H.264 / HEVC `hvc1` / AV1 `av01` + AAC) into ISO BMFF
/// fragmented MP4 (`ftyp`+`moov`+`moof`/`mdat`) with seamless reconnect DTS continuity so Windows
/// Media Foundation decodes live 4K FLV with 100% hardware DXVA and zero FFmpeg.
pub struct FlvToFmp4Muxer {
    demux: FlvDemuxer,
    video_codec: Option<u8>, // 7 = H.264 (AVC), 12 = HEVC, 13 = AV1
    video_config: Option<Vec<u8>>,
    audio_config: Option<Vec<u8>>,
    audio_sample_rate: u32,
    audio_channels: u16,
    init_emitted: bool,
    seq_no: u32,
    base_dts_ms: Option<u32>,
    dts_offset_ms: u32,
    last_emitted_dts_ms: u32,
    reconnect_reanchor: bool,
    pending_video: Vec<PendingSample>,
    pending_audio: Vec<PendingSample>,
}

impl Default for FlvToFmp4Muxer {
    fn default() -> Self {
        Self {
            demux: FlvDemuxer::default(),
            video_codec: None,
            video_config: None,
            audio_config: None,
            audio_sample_rate: 48_000,
            audio_channels: 2,
            init_emitted: false,
            seq_no: 1,
            base_dts_ms: None,
            dts_offset_ms: 0,
            last_emitted_dts_ms: 0,
            reconnect_reanchor: false,
            pending_video: Vec::new(),
            pending_audio: Vec::new(),
        }
    }
}

impl FlvToFmp4Muxer {
    /// Prepares the muxer for a fresh HTTP-FLV CDN connection after a transient disconnect
    /// so the new stream's `FLV` header parses cleanly and timestamps continue monotonically
    /// without restarting the Media Foundation reader.
    pub fn on_reconnect(&mut self) {
        self.demux.reset_for_reconnect();
        self.pending_video.clear();
        self.pending_audio.clear();
        if self.init_emitted {
            self.reconnect_reanchor = true;
        }
    }

    fn map_dts(&mut self, raw_dts_ms: u32) -> u32 {
        if self.reconnect_reanchor {
            self.reconnect_reanchor = false;
            let next_start = self.last_emitted_dts_ms.saturating_add(33);
            let origin = self.base_dts_ms.unwrap_or(0);
            let mapped_target = next_start.max(origin);
            self.dts_offset_ms = mapped_target.wrapping_sub(raw_dts_ms);
        }
        let mapped = raw_dts_ms.wrapping_add(self.dts_offset_ms);
        if mapped > self.last_emitted_dts_ms {
            self.last_emitted_dts_ms = mapped;
        }
        mapped
    }

    pub fn push(&mut self, bytes: &[u8]) -> Vec<u8> {
        let frames = self.demux.push(bytes);
        let mut out = Vec::new();

        for f in frames {
            match f {
                FlvMediaFrame::VideoConfig { codec_id, data } => {
                    self.video_codec = Some(codec_id);
                    self.video_config = Some(data);
                }
                FlvMediaFrame::AudioConfig { data } => {
                    if data.len() >= 2 {
                        let (sr, ch) = parse_aac_asc(&data);
                        self.audio_sample_rate = sr;
                        self.audio_channels = ch;
                    }
                    self.audio_config = Some(data);
                }
                FlvMediaFrame::VideoFrame {
                    codec_id,
                    keyframe,
                    dts_ms,
                    cts_ms,
                    data,
                } => {
                    let dts_ms = self.map_dts(dts_ms);
                    if self.video_codec.is_none() {
                        self.video_codec = Some(codec_id);
                    }
                    if self.base_dts_ms.is_none() {
                        self.base_dts_ms = Some(dts_ms);
                    }
                    if !self.init_emitted && self.video_config.is_some() {
                        out.extend_from_slice(&self.build_init_segment());
                        self.init_emitted = true;
                    }
                    if keyframe && !self.pending_video.is_empty() && self.init_emitted {
                        out.extend_from_slice(&self.flush_fragment());
                    }
                    self.pending_video.push(PendingSample {
                        dts_ms,
                        cts_ms,
                        keyframe,
                        data,
                    });
                    if self.init_emitted && self.should_flush_fragment() {
                        out.extend_from_slice(&self.flush_fragment());
                    }
                }
                FlvMediaFrame::AudioFrame { dts_ms, data } => {
                    let dts_ms = self.map_dts(dts_ms);
                    if self.base_dts_ms.is_none() {
                        self.base_dts_ms = Some(dts_ms);
                    }
                    self.pending_audio.push(PendingSample {
                        dts_ms,
                        cts_ms: 0,
                        keyframe: true,
                        data,
                    });
                    if self.init_emitted && self.should_flush_fragment() {
                        out.extend_from_slice(&self.flush_fragment());
                    }
                }
            }
        }
        out
    }

    pub fn flush(&mut self) -> Vec<u8> {
        let mut out = Vec::new();
        if !self.init_emitted && (self.video_config.is_some() || self.audio_config.is_some()) {
            out.extend_from_slice(&self.build_init_segment());
            self.init_emitted = true;
        }
        if self.init_emitted && (!self.pending_video.is_empty() || !self.pending_audio.is_empty()) {
            out.extend_from_slice(&self.flush_fragment());
        }
        out
    }

    fn should_flush_fragment(&self) -> bool {
        if self.pending_video.len() >= 12 {
            return true;
        }
        if let (Some(first), Some(last)) = (self.pending_video.first(), self.pending_video.last()) {
            if last.dts_ms.saturating_sub(first.dts_ms) >= 240 {
                return true;
            }
        }
        if self.video_config.is_none() && self.pending_audio.len() >= 10 {
            return true;
        }
        false
    }

    fn build_init_segment(&self) -> Vec<u8> {
        let mut seg = Vec::with_capacity(1024);
        // ftyp
        let mut ftyp_body = Vec::new();
        ftyp_body.extend_from_slice(b"isom");
        ftyp_body.extend_from_slice(&0x0000_0200u32.to_be_bytes());
        ftyp_body.extend_from_slice(b"isomiso5mp41");
        write_box(&mut seg, b"ftyp", &ftyp_body);

        // moov
        let mut moov_body = Vec::new();
        // mvhd (v0, timescale=1000, duration=0 for live)
        let mut mvhd = vec![0u8; 100];
        mvhd[12..16].copy_from_slice(&1000u32.to_be_bytes()); // timescale
        mvhd[20..24].copy_from_slice(&0x0001_0000u32.to_be_bytes()); // rate 1.0
        mvhd[24..26].copy_from_slice(&0x0100u16.to_be_bytes()); // volume 1.0
        // unity matrix
        mvhd[36..40].copy_from_slice(&0x0001_0000u32.to_be_bytes());
        mvhd[52..56].copy_from_slice(&0x0001_0000u32.to_be_bytes());
        mvhd[68..72].copy_from_slice(&0x4000_0000u32.to_be_bytes());
        mvhd[96..100].copy_from_slice(&3u32.to_be_bytes()); // next_track_ID
        write_box(&mut moov_body, b"mvhd", &mvhd);

        let mut mvex_body = Vec::new();

        if let Some(ref vcfg) = self.video_config {
            let codec_id = self.video_codec.unwrap_or(7);
            let trak = build_video_trak(1, codec_id, vcfg, 1920, 1080);
            moov_body.extend_from_slice(&trak);
            mvex_body.extend_from_slice(&build_trex(1));
        }
        if let Some(ref acfg) = self.audio_config {
            let trak = build_audio_trak(2, acfg, self.audio_sample_rate, self.audio_channels);
            moov_body.extend_from_slice(&trak);
            mvex_body.extend_from_slice(&build_trex(2));
        }

        write_box(&mut moov_body, b"mvex", &mvex_body);
        write_box(&mut seg, b"moov", &moov_body);
        seg
    }

    fn flush_fragment(&mut self) -> Vec<u8> {
        let base_origin = self.base_dts_ms.unwrap_or(0) as u64;
        let seq = self.seq_no;
        self.seq_no = self.seq_no.wrapping_add(1);

        let v_samples = std::mem::take(&mut self.pending_video);
        let a_samples = std::mem::take(&mut self.pending_audio);

        let mut mdat_payload = Vec::new();
        let v_offset_in_mdat = 0usize;
        for s in &v_samples {
            mdat_payload.extend_from_slice(&s.data);
        }
        let a_offset_in_mdat = mdat_payload.len();
        for s in &a_samples {
            mdat_payload.extend_from_slice(&s.data);
        }

        // Build moof twice (first to know exact moof size for trun data_offset, then finalized)
        let moof_size_est = self.build_moof(seq, base_origin, &v_samples, &a_samples, 0, 0).len() as i32;
        let v_data_off = moof_size_est + 8 + v_offset_in_mdat as i32;
        let a_data_off = moof_size_est + 8 + a_offset_in_mdat as i32;
        let moof = self.build_moof(seq, base_origin, &v_samples, &a_samples, v_data_off, a_data_off);

        let mut frag = Vec::with_capacity(moof.len() + 8 + mdat_payload.len());
        frag.extend_from_slice(&moof);
        write_box(&mut frag, b"mdat", &mdat_payload);
        frag
    }

    fn build_moof(
        &self,
        seq: u32,
        base_origin: u64,
        v_samples: &[PendingSample],
        a_samples: &[PendingSample],
        v_data_off: i32,
        a_data_off: i32,
    ) -> Vec<u8> {
        let mut moof_body = Vec::new();
        let mut mfhd = Vec::with_capacity(8);
        mfhd.extend_from_slice(&0u32.to_be_bytes());
        mfhd.extend_from_slice(&seq.to_be_bytes());
        write_box(&mut moof_body, b"mfhd", &mfhd);

        if !v_samples.is_empty() && self.video_config.is_some() {
            let base_dts = (v_samples[0].dts_ms as u64).saturating_sub(base_origin);
            // Derive actual frame interval (e.g. 16ms for 60fps gaming streams vs 33ms for 30fps)
            // instead of hardcoding 33ms on every fragment boundary!
            let v_def_dur = if v_samples.len() >= 2 {
                let span = v_samples
                    .last()
                    .unwrap()
                    .dts_ms
                    .saturating_sub(v_samples[0].dts_ms);
                let avg = span / ((v_samples.len() - 1) as u32);
                avg.clamp(8, 100)
            } else {
                17
            };
            moof_body.extend_from_slice(&build_traf(1, base_dts, v_samples, v_data_off, v_def_dur, true));
        }
        if !a_samples.is_empty() && self.audio_config.is_some() {
            let base_dts = (a_samples[0].dts_ms as u64).saturating_sub(base_origin);
            let def_dur = ((1024u64 * 1000) / self.audio_sample_rate.max(8000) as u64).max(1) as u32;
            moof_body.extend_from_slice(&build_traf(2, base_dts, a_samples, a_data_off, def_dur, false));
        }

        let mut out = Vec::with_capacity(moof_body.len() + 8);
        write_box(&mut out, b"moof", &moof_body);
        out
    }
}

fn parse_aac_asc(asc: &[u8]) -> (u32, u16) {
    const SR_TABLE: [u32; 13] = [
        96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350,
    ];
    if asc.len() < 2 {
        return (48_000, 2);
    }
    let sr_idx = (((asc[0] & 0x07) << 1) | (asc[1] >> 7)) as usize;
    let ch = ((asc[1] >> 3) & 0x0F) as u16;
    let sr = SR_TABLE.get(sr_idx).copied().unwrap_or(48_000);
    (sr, ch.clamp(1, 8))
}

fn write_box(out: &mut Vec<u8>, kind: &[u8; 4], body: &[u8]) {
    let size = (body.len() + 8) as u32;
    out.extend_from_slice(&size.to_be_bytes());
    out.extend_from_slice(kind);
    out.extend_from_slice(body);
}

fn build_trex(track_id: u32) -> Vec<u8> {
    let mut body = Vec::with_capacity(24);
    body.extend_from_slice(&0u32.to_be_bytes()); // version + flags
    body.extend_from_slice(&track_id.to_be_bytes());
    body.extend_from_slice(&1u32.to_be_bytes()); // default_sample_description_index
    body.extend_from_slice(&0u32.to_be_bytes()); // default_sample_duration
    body.extend_from_slice(&0u32.to_be_bytes()); // default_sample_size
    body.extend_from_slice(&0u32.to_be_bytes()); // default_sample_flags
    let mut out = Vec::new();
    write_box(&mut out, b"trex", &body);
    out
}

fn build_video_trak(track_id: u32, codec_id: u8, config_box_data: &[u8], w: u16, h: u16) -> Vec<u8> {
    let mut trak_body = Vec::new();
    // tkhd (v0, flags=3 enabled+in_movie)
    let mut tkhd = vec![0u8; 84];
    tkhd[3] = 3;
    tkhd[12..16].copy_from_slice(&track_id.to_be_bytes());
    tkhd[40..44].copy_from_slice(&0x0001_0000u32.to_be_bytes());
    tkhd[56..60].copy_from_slice(&0x0001_0000u32.to_be_bytes());
    tkhd[72..76].copy_from_slice(&0x4000_0000u32.to_be_bytes());
    tkhd[76..80].copy_from_slice(&((w as u32) << 16).to_be_bytes());
    tkhd[80..84].copy_from_slice(&((h as u32) << 16).to_be_bytes());
    write_box(&mut trak_body, b"tkhd", &tkhd);

    // mdia
    let mut mdia = Vec::new();
    let mut mdhd = vec![0u8; 24];
    mdhd[12..16].copy_from_slice(&1000u32.to_be_bytes()); // timescale = 1000 (ms)
    mdhd[20..22].copy_from_slice(&0x55C4u16.to_be_bytes()); // und
    write_box(&mut mdia, b"mdhd", &mdhd);

    let mut hdlr = vec![0u8; 25];
    hdlr[8..12].copy_from_slice(b"vide");
    write_box(&mut mdia, b"hdlr", &hdlr);

    let mut minf = Vec::new();
    write_box(&mut minf, b"vmhd", &[0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0]);
    minf.extend_from_slice(&build_dinf());

    // stbl
    let mut stbl = Vec::new();
    let mut sample_entry = vec![0u8; 78];
    sample_entry[6..8].copy_from_slice(&1u16.to_be_bytes()); // data_reference_index
    sample_entry[24..26].copy_from_slice(&w.to_be_bytes());
    sample_entry[26..28].copy_from_slice(&h.to_be_bytes());
    sample_entry[28..32].copy_from_slice(&0x0048_0000u32.to_be_bytes()); // 72 dpi
    sample_entry[32..36].copy_from_slice(&0x0048_0000u32.to_be_bytes());
    sample_entry[40..42].copy_from_slice(&1u16.to_be_bytes()); // frame_count
    sample_entry[74..76].copy_from_slice(&0x0018u16.to_be_bytes()); // depth=24
    sample_entry[76..78].copy_from_slice(&0xFFFFu16.to_be_bytes());
    match codec_id {
        12 => write_box(&mut sample_entry, b"hvcC", config_box_data),
        13 => write_box(&mut sample_entry, b"av1C", config_box_data),
        _ => write_box(&mut sample_entry, b"avcC", config_box_data),
    }
    let sample_fourcc = match codec_id {
        12 => b"hvc1",
        13 => b"av01",
        _ => b"avc1",
    };
    let mut stsd = vec![0u8; 8];
    stsd[4..8].copy_from_slice(&1u32.to_be_bytes());
    write_box(&mut stsd, sample_fourcc, &sample_entry);
    write_box(&mut stbl, b"stsd", &stsd);
    write_box(&mut stbl, b"stts", &[0u8; 8]);
    write_box(&mut stbl, b"stsc", &[0u8; 8]);
    write_box(&mut stbl, b"stsz", &[0u8; 12]);
    write_box(&mut stbl, b"stco", &[0u8; 8]);

    write_box(&mut minf, b"stbl", &stbl);
    write_box(&mut mdia, b"minf", &minf);
    write_box(&mut trak_body, b"mdia", &mdia);

    let mut out = Vec::new();
    write_box(&mut out, b"trak", &trak_body);
    out
}

fn build_audio_trak(track_id: u32, asc: &[u8], sample_rate: u32, channels: u16) -> Vec<u8> {
    let mut trak_body = Vec::new();
    let mut tkhd = vec![0u8; 84];
    tkhd[3] = 3;
    tkhd[12..16].copy_from_slice(&track_id.to_be_bytes());
    tkhd[36..38].copy_from_slice(&0x0100u16.to_be_bytes()); // volume 1.0
    tkhd[40..44].copy_from_slice(&0x0001_0000u32.to_be_bytes());
    tkhd[56..60].copy_from_slice(&0x0001_0000u32.to_be_bytes());
    tkhd[72..76].copy_from_slice(&0x4000_0000u32.to_be_bytes());
    write_box(&mut trak_body, b"tkhd", &tkhd);

    let mut mdia = Vec::new();
    let mut mdhd = vec![0u8; 24];
    mdhd[12..16].copy_from_slice(&1000u32.to_be_bytes()); // timescale = 1000 (ms)
    mdhd[20..22].copy_from_slice(&0x55C4u16.to_be_bytes());
    write_box(&mut mdia, b"mdhd", &mdhd);

    let mut hdlr = vec![0u8; 25];
    hdlr[8..12].copy_from_slice(b"soun");
    write_box(&mut mdia, b"hdlr", &hdlr);

    let mut minf = Vec::new();
    write_box(&mut minf, b"smhd", &[0u8; 8]);
    minf.extend_from_slice(&build_dinf());

    let mut stbl = Vec::new();
    let mut mp4a = vec![0u8; 28];
    mp4a[6..8].copy_from_slice(&1u16.to_be_bytes());
    mp4a[16..18].copy_from_slice(&channels.to_be_bytes());
    mp4a[18..20].copy_from_slice(&16u16.to_be_bytes()); // sample_size
    mp4a[24..28].copy_from_slice(&(sample_rate << 16).to_be_bytes());
    write_box(&mut mp4a, b"esds", &build_esds(asc));

    let mut stsd = vec![0u8; 8];
    stsd[4..8].copy_from_slice(&1u32.to_be_bytes());
    write_box(&mut stsd, b"mp4a", &mp4a);
    write_box(&mut stbl, b"stsd", &stsd);
    write_box(&mut stbl, b"stts", &[0u8; 8]);
    write_box(&mut stbl, b"stsc", &[0u8; 8]);
    write_box(&mut stbl, b"stsz", &[0u8; 12]);
    write_box(&mut stbl, b"stco", &[0u8; 8]);

    write_box(&mut minf, b"stbl", &stbl);
    write_box(&mut mdia, b"minf", &minf);
    write_box(&mut trak_body, b"mdia", &mdia);

    let mut out = Vec::new();
    write_box(&mut out, b"trak", &trak_body);
    out
}

fn build_esds(asc: &[u8]) -> Vec<u8> {
    let dec_spec_len = asc.len();
    let dec_cfg_len = 13 + 2 + dec_spec_len;
    let es_desc_len = 3 + 2 + dec_cfg_len + 3;
    let mut b = Vec::with_capacity(4 + 2 + es_desc_len);
    b.extend_from_slice(&0u32.to_be_bytes()); // FullBox version+flags
    b.push(0x03); // ES_DescrTag
    b.push(es_desc_len as u8);
    b.extend_from_slice(&2u16.to_be_bytes()); // ES_ID
    b.push(0x00); // flags
    b.push(0x04); // DecoderConfigDescrTag
    b.push(dec_cfg_len as u8);
    b.push(0x40); // MPEG-4 Audio (AAC)
    b.push(0x15); // AudioStream
    b.extend_from_slice(&[0x00, 0x00, 0x00]); // bufferSizeDB
    b.extend_from_slice(&128_000u32.to_be_bytes()); // maxBitrate
    b.extend_from_slice(&128_000u32.to_be_bytes()); // avgBitrate
    b.push(0x05); // DecSpecificInfoTag
    b.push(dec_spec_len as u8);
    b.extend_from_slice(asc);
    b.extend_from_slice(&[0x06, 0x01, 0x02]); // SLConfigDescriptor
    b
}

fn build_dinf() -> Vec<u8> {
    let mut dref = vec![0u8; 8];
    dref[4..8].copy_from_slice(&1u32.to_be_bytes());
    write_box(&mut dref, b"url ", &[0, 0, 0, 1]);
    let mut dinf = Vec::new();
    write_box(&mut dinf, b"dref", &dref);
    let mut out = Vec::new();
    write_box(&mut out, b"dinf", &dinf);
    out
}

fn build_traf(
    track_id: u32,
    base_dts: u64,
    samples: &[PendingSample],
    data_offset: i32,
    default_dur: u32,
    is_video: bool,
) -> Vec<u8> {
    let mut traf = Vec::new();
    // tfhd (flags = 0x020000 default-base-is-moof)
    let mut tfhd = Vec::with_capacity(8);
    tfhd.extend_from_slice(&0x0002_0000u32.to_be_bytes());
    tfhd.extend_from_slice(&track_id.to_be_bytes());
    write_box(&mut traf, b"tfhd", &tfhd);

    // tfdt (v1, 64-bit baseMediaDecodeTime)
    let mut tfdt = Vec::with_capacity(12);
    tfdt.extend_from_slice(&0x0100_0000u32.to_be_bytes());
    tfdt.extend_from_slice(&base_dts.to_be_bytes());
    write_box(&mut traf, b"tfdt", &tfdt);

    // trun (v1 signed cts): flags = data_offset(0x01) | duration(0x100) | size(0x200) | flags(0x400) | cts(0x800)
    let trun_flags: u32 = if is_video {
        0x0100_0F01 // v1 + data_offset + dur + size + sample_flags + cts
    } else {
        0x0000_0301 // v0 + data_offset + dur + size
    };
    let mut trun = Vec::with_capacity(12 + samples.len() * 16);
    trun.extend_from_slice(&trun_flags.to_be_bytes());
    trun.extend_from_slice(&(samples.len() as u32).to_be_bytes());
    trun.extend_from_slice(&data_offset.to_be_bytes());
    for (i, s) in samples.iter().enumerate() {
        let dur = if i + 1 < samples.len() {
            samples[i + 1].dts_ms.saturating_sub(s.dts_ms).clamp(1, 2000)
        } else {
            default_dur.max(1)
        };
        trun.extend_from_slice(&dur.to_be_bytes());
        trun.extend_from_slice(&(s.data.len() as u32).to_be_bytes());
        if is_video {
            // ISO 14496-12 sample_flags: sync sample = 0x02000000, non-sync = 0x01010000
            let sflags: u32 = if s.keyframe { 0x0200_0000 } else { 0x0101_0000 };
            trun.extend_from_slice(&sflags.to_be_bytes());
            trun.extend_from_slice(&s.cts_ms.to_be_bytes());
        }
    }
    write_box(&mut traf, b"trun", &trun);

    let mut out = Vec::new();
    write_box(&mut out, b"traf", &traf);
    out
}

pub struct FlvLiveByteSource {
    pipe: Arc<LiveBytePipe>,
    window: LiveSeekableWindow,
}

impl FlvLiveByteSource {
    pub fn open(url: &str) -> Result<Arc<Self>, String> {
        let client = build_http_client(is_loopback_url(url));
        let url_owned = url.to_string();
        let pipe = LiveBytePipe::new();
        let src = Arc::new(Self {
            pipe: pipe.clone(),
            window: LiveSeekableWindow::new(),
        });

        let pipe_bg = pipe.clone();
        io_runtime().spawn(async move {
            let mut mux = FlvToFmp4Muxer::default();
            let mut retries = 0u32;
            const MAX_RETRIES: u32 = 6;

            loop {
                if pipe_bg.is_closed() {
                    return;
                }
                let resp = match client.get(&url_owned).send().await {
                    Ok(r) if r.status().is_success() => r,
                    Ok(r) => {
                        retries += 1;
                        if retries > MAX_RETRIES || r.status().as_u16() == 404 {
                            pipe_bg.fail(format!("FLV HTTP {} for {url_owned}", r.status()));
                            return;
                        }
                        let backoff_ms = (300u64 << (retries - 1).min(4)).min(4000);
                        tokio::time::sleep(Duration::from_millis(backoff_ms)).await;
                        continue;
                    }
                    Err(e) => {
                        retries += 1;
                        if retries > MAX_RETRIES {
                            pipe_bg.fail(format!("FLV GET {url_owned}: {e}"));
                            return;
                        }
                        let backoff_ms = (300u64 << (retries - 1).min(4)).min(4000);
                        tokio::time::sleep(Duration::from_millis(backoff_ms)).await;
                        continue;
                    }
                };
                let mut stream = resp.bytes_stream();
                let mut got_data = false;
                let mut stream_err = false;
                while let Some(chunk) = stream.next().await {
                    if pipe_bg.is_closed() {
                        return;
                    }
                    match chunk {
                        Ok(bytes) => {
                            if !bytes.is_empty() {
                                got_data = true;
                                retries = 0;
                            }
                            let fmp4 = mux.push(&bytes);
                            if !fmp4.is_empty() && !pipe_bg.push(&fmp4) {
                                return;
                            }
                        }
                        Err(e) => {
                            eprintln!("[xo-player] FLV transient read error (reconnecting): {e}");
                            stream_err = true;
                            break;
                        }
                    }
                }
                if pipe_bg.is_closed() {
                    return;
                }
                if stream_err || got_data {
                    retries += 1;
                    if retries <= MAX_RETRIES {
                        mux.on_reconnect();
                        let backoff_ms = (300u64 << (retries - 1).min(4)).min(4000);
                        tokio::time::sleep(Duration::from_millis(backoff_ms)).await;
                        continue;
                    }
                }
                break;
            }
            let tail = mux.flush();
            if !tail.is_empty() {
                let _ = pipe_bg.push(&tail);
            }
            pipe_bg.finish();
        });

        Ok(src)
    }
}

impl XoByteSource for FlvLiveByteSource {
    fn read_at(&self, offset: u64, dst: &mut [u8]) -> Result<usize, String> {
        self.window.read_at(&self.pipe, offset, dst)
    }

    fn len(&self) -> Option<u64> {
        None
    }

    fn is_seekable(&self) -> bool {
        false
    }

    fn content_type(&self) -> &str {
        "video/mp4"
    }

    fn live_buffered_bytes(&self) -> Option<usize> {
        Some(self.pipe.buffered_bytes())
    }

    fn close(&self) {
        self.pipe.close();
    }
}

// ---------------------------------------------------------------------------
// 5. Seekable HTTP Range Byte Source (2 MiB Double-Buffered Async Prefetch + Head/Tail Moov Cache)
// ---------------------------------------------------------------------------

const RANGE_CHUNK_SIZE: usize = 2 * 1024 * 1024;
const RANGE_HEAD_CACHE_MAX: usize = 512 * 1024;
const RANGE_TAIL_CACHE_MAX: usize = 512 * 1024;

struct RangeCacheState {
    head: Vec<u8>,
    tail_start: u64,
    tail: Vec<u8>,
    win_start: u64,
    win: Vec<u8>,
    next_start: u64,
    next_win: Vec<u8>,
    prefetch_start: Option<u64>,
}

pub struct HttpRangeByteSource {
    url: String,
    client: reqwest::Client,
    total_len: u64,
    mime: String,
    cache: Arc<Mutex<RangeCacheState>>,
    prefetch_cv: Arc<Condvar>,
    closed: Arc<AtomicBool>,
}

impl HttpRangeByteSource {
    /// Probes `url` with a `Range: bytes=0-262143` (256 KiB) request matching Go proxy's RAM head cache;
    /// returns `Ok(Some(src))` when the server supports byte ranges and reports a finite content length.
    pub fn try_open(url: &str) -> Result<Option<Arc<Self>>, String> {
        let loopback = is_loopback_url(url);
        let client = build_http_client(loopback);
        let url_owned = url.to_string();

        io_runtime().block_on(async move {
            let resp = client
                .get(&url_owned)
                .header(reqwest::header::RANGE, "bytes=0-262143")
                .send()
                .await
                .map_err(|e| format!("range probe {url_owned}: {e}"))?;

            let status = resp.status();
            if !status.is_success() && status != reqwest::StatusCode::PARTIAL_CONTENT {
                return Err(format!("HTTP {status} for {url_owned}"));
            }

            let ct_hdr = resp
                .headers()
                .get(reqwest::header::CONTENT_TYPE)
                .and_then(|v| v.to_str().ok())
                .unwrap_or("")
                .to_lowercase();

            let total_len = if status == reqwest::StatusCode::PARTIAL_CONTENT {
                resp.headers()
                    .get(reqwest::header::CONTENT_RANGE)
                    .and_then(|v| v.to_str().ok())
                    .and_then(parse_content_range_total)
            } else {
                resp.content_length()
            };

            let Some(total) = total_len.filter(|&n| n > 0) else {
                return Ok(None);
            };
            if ct_hdr.contains("mpegurl") || ct_hdr.contains("dash+xml") || ct_hdr.contains("flv") {
                return Ok(None);
            }

            let head_bytes = if status == reqwest::StatusCode::PARTIAL_CONTENT || total <= 256 * 1024 {
                resp.bytes().await.map(|b| b.to_vec()).unwrap_or_default()
            } else {
                Vec::new()
            };

            let mime = if ct_hdr.starts_with("video/") || ct_hdr.starts_with("audio/") {
                ct_hdr.split(';').next().unwrap_or("video/mp4").trim().to_string()
            } else if !head_bytes.is_empty() {
                detect_mime_from_magic(&head_bytes).to_string()
            } else {
                "video/mp4".to_string()
            };

            let head_len = head_bytes.len() as u64;
            let src = Arc::new(HttpRangeByteSource {
                url: url_owned,
                client,
                total_len: total,
                mime,
                cache: Arc::new(Mutex::new(RangeCacheState {
                    head: head_bytes,
                    tail_start: total,
                    tail: Vec::new(),
                    win_start: 0,
                    win: Vec::new(),
                    next_start: 0,
                    next_win: Vec::new(),
                    prefetch_start: None,
                })),
                prefetch_cv: Arc::new(Condvar::new()),
                closed: Arc::new(AtomicBool::new(false)),
            });
            // Immediately warm the first 2 MiB right after head in the background so 2K/4K playback
            // never stalls on the first mdat read!
            if head_len < total {
                src.maybe_spawn_prefetch(head_len);
            }
            Ok(Some(src))
        })
    }

    fn maybe_spawn_prefetch(&self, start: u64) {
        if start >= self.total_len || self.closed.load(Ordering::Relaxed) {
            return;
        }
        let mut c = self.cache.lock();
        if c.prefetch_start == Some(start) {
            return;
        }
        if !c.next_win.is_empty() && c.next_start == start {
            return;
        }
        c.prefetch_start = Some(start);
        drop(c);

        let fetch_len = (RANGE_CHUNK_SIZE as u64).min(self.total_len - start);
        let end_inc = start + fetch_len - 1;
        let client = self.client.clone();
        let url = self.url.clone();
        let cache = self.cache.clone();
        let cv = self.prefetch_cv.clone();
        let closed = self.closed.clone();

        io_runtime().spawn(async move {
            let res = fetch_range_async(&client, &url, start, end_inc).await;
            let mut c = cache.lock();
            if c.prefetch_start == Some(start) {
                c.prefetch_start = None;
            }
            if !closed.load(Ordering::Relaxed) {
                if let Ok(data) = res {
                    if !data.is_empty() {
                        c.next_start = start;
                        c.next_win = data;
                    }
                }
            }
            cv.notify_all();
        });
    }

    fn fetch_range(&self, start: u64, end_inclusive: u64) -> Result<Vec<u8>, String> {
        let client = self.client.clone();
        let url = self.url.clone();
        io_runtime().block_on(fetch_range_async(&client, &url, start, end_inclusive))
    }
}

async fn fetch_range_async(
    client: &reqwest::Client,
    url: &str,
    start: u64,
    end_inclusive: u64,
) -> Result<Vec<u8>, String> {
    let hdr = format!("bytes={start}-{end_inclusive}");
    let mut last_err = String::new();
    for _attempt in 0..2 {
        let resp = match client
            .get(url)
            .header(reqwest::header::RANGE, &hdr)
            .send()
            .await
        {
            Ok(r) => r,
            Err(e) => {
                last_err = format!("range GET {url}: {e}");
                continue;
            }
        };
        let status = resp.status();
        if status == reqwest::StatusCode::PARTIAL_CONTENT {
            match resp.bytes().await {
                Ok(b) => return Ok(b.to_vec()),
                Err(e) => {
                    last_err = format!("range read {url}: {e}");
                    continue;
                }
            }
        }
        if status.is_success() {
            match resp.bytes().await {
                Ok(b) => {
                    let s = start as usize;
                    let e = ((end_inclusive as usize) + 1).min(b.len());
                    if s < b.len() && s < e {
                        return Ok(b[s..e].to_vec());
                    }
                    return Ok(Vec::new());
                }
                Err(e) => {
                    last_err = format!("full read {url}: {e}");
                    continue;
                }
            }
        }
        last_err = format!("range HTTP {status} for {url}");
    }
    Err(last_err)
}

fn parse_content_range_total(v: &str) -> Option<u64> {
    let (_, total) = v.split_once('/')?;
    total.trim().parse::<u64>().ok()
}

impl XoByteSource for HttpRangeByteSource {
    fn read_at(&self, offset: u64, dst: &mut [u8]) -> Result<usize, String> {
        if self.closed.load(Ordering::Relaxed) || offset >= self.total_len || dst.is_empty() {
            return Ok(0);
        }
        let max_avail = (self.total_len - offset) as usize;
        let want = dst.len().min(max_avail);

        // 1. Check RAM caches (head, tail, active 2 MiB window, prefetched next 2 MiB window)
        let mut prefetch_trigger: Option<u64> = None;
        {
            let mut c = self.cache.lock();

            // Wait briefly if a background prefetch is already fetching the exact range we need!
            while let Some(pf_start) = c.prefetch_start {
                if self.closed.load(Ordering::Relaxed) {
                    return Ok(0);
                }
                let pf_end = (pf_start + RANGE_CHUNK_SIZE as u64).min(self.total_len);
                let in_head = (offset as usize) < c.head.len();
                let in_win = offset >= c.win_start && (offset - c.win_start) < c.win.len() as u64;
                let in_next =
                    offset >= c.next_start && (offset - c.next_start) < c.next_win.len() as u64;
                if !in_head && !in_win && !in_next && offset >= pf_start && offset < pf_end {
                    self.prefetch_cv.wait(&mut c);
                } else {
                    break;
                }
            }

            if (offset as usize) < c.head.len() {
                let off = offset as usize;
                let n = want.min(c.head.len() - off);
                dst[..n].copy_from_slice(&c.head[off..off + n]);
                return Ok(n);
            }
            if offset >= c.tail_start && (offset - c.tail_start) < c.tail.len() as u64 {
                let off = (offset - c.tail_start) as usize;
                let n = want.min(c.tail.len() - off);
                dst[..n].copy_from_slice(&c.tail[off..off + n]);
                return Ok(n);
            }
            if offset >= c.win_start && (offset - c.win_start) < c.win.len() as u64 {
                let off = (offset - c.win_start) as usize;
                let n = want.min(c.win.len() - off);
                dst[..n].copy_from_slice(&c.win[off..off + n]);
                // Trigger background prefetch of next 2 MiB as soon as we cross 35% of current window!
                if off + n >= (c.win.len() * 35) / 100 {
                    let next_off = c.win_start + c.win.len() as u64;
                    if next_off < self.total_len {
                        prefetch_trigger = Some(next_off);
                    }
                }
                drop(c);
                if let Some(p) = prefetch_trigger {
                    self.maybe_spawn_prefetch(p);
                }
                return Ok(n);
            }
            // Promote prefetched 2 MiB window -> active window with 0ms wait!
            if offset >= c.next_start && (offset - c.next_start) < c.next_win.len() as u64 {
                let promoted_start = c.next_start;
                let promoted = std::mem::take(&mut c.next_win);
                c.win_start = promoted_start;
                c.win = promoted;
                let off = (offset - c.win_start) as usize;
                let n = want.min(c.win.len() - off);
                dst[..n].copy_from_slice(&c.win[off..off + n]);
                let next_off = c.win_start + c.win.len() as u64;
                if next_off < self.total_len {
                    prefetch_trigger = Some(next_off);
                }
                drop(c);
                if let Some(p) = prefetch_trigger {
                    self.maybe_spawn_prefetch(p);
                }
                return Ok(n);
            }
        }

        // 2. Cache miss (e.g. seek): fetch 2 MiB window synchronously and immediately prefetch next 2 MiB!
        let fetch_len = want.max(RANGE_CHUNK_SIZE).min(max_avail);
        let end_inc = offset + fetch_len as u64 - 1;
        let data = self.fetch_range(offset, end_inc)?;
        if data.is_empty() {
            return Ok(0);
        }
        let n = want.min(data.len());
        dst[..n].copy_from_slice(&data[..n]);

        let next_off = offset + data.len() as u64;
        {
            let mut c = self.cache.lock();
            if offset == c.head.len() as u64 && c.head.len() < RANGE_HEAD_CACHE_MAX {
                let take = data.len().min(RANGE_HEAD_CACHE_MAX - c.head.len());
                c.head.extend_from_slice(&data[..take]);
            }
            if next_off >= self.total_len && data.len() <= RANGE_TAIL_CACHE_MAX {
                c.tail_start = offset;
                c.tail = data.clone();
            }
            c.win_start = offset;
            c.win = data;
        }
        if next_off < self.total_len {
            self.maybe_spawn_prefetch(next_off);
        }
        Ok(n)
    }

    fn len(&self) -> Option<u64> {
        Some(self.total_len)
    }

    fn is_seekable(&self) -> bool {
        true
    }

    fn content_type(&self) -> &str {
        &self.mime
    }

    fn close(&self) {
        self.closed.store(true, Ordering::Relaxed);
        self.prefetch_cv.notify_all();
    }
}

// ---------------------------------------------------------------------------
// 5b. Non-Seekable HTTP Streaming Byte Source (for chunked loopback fMP4/TS)
// ---------------------------------------------------------------------------

pub struct HttpStreamingByteSource {
    pipe: Arc<LiveBytePipe>,
    mime: String,
    window: LiveSeekableWindow,
}

impl HttpStreamingByteSource {
    pub fn open(url: &str, initial_mime: &str) -> Result<Arc<Self>, String> {
        let client = build_http_client(is_loopback_url(url));
        let url_owned = url.to_string();
        let pipe = LiveBytePipe::new();
        let mime = if initial_mime.starts_with("video/") || initial_mime.starts_with("audio/") {
            initial_mime.split(';').next().unwrap_or("video/mp4").trim().to_string()
        } else {
            "video/mp4".to_string()
        };
        let src = Arc::new(Self {
            pipe: pipe.clone(),
            mime,
            window: LiveSeekableWindow::new(),
        });
        let pipe_bg = pipe.clone();
        io_runtime().spawn(async move {
            let resp = match client.get(&url_owned).send().await {
                Ok(r) if r.status().is_success() => r,
                Ok(r) => {
                    pipe_bg.fail(format!("stream HTTP {} for {url_owned}", r.status()));
                    return;
                }
                Err(e) => {
                    pipe_bg.fail(format!("stream GET {url_owned}: {e}"));
                    return;
                }
            };
            let mut stream = resp.bytes_stream();
            while let Some(chunk) = stream.next().await {
                if pipe_bg.is_closed() {
                    return;
                }
                match chunk {
                    Ok(bytes) => {
                        if !bytes.is_empty() && !pipe_bg.push(&bytes) {
                            return;
                        }
                    }
                    Err(e) => {
                        pipe_bg.fail(format!("stream read {url_owned}: {e}"));
                        return;
                    }
                }
            }
            pipe_bg.finish();
        });
        Ok(src)
    }
}

impl XoByteSource for HttpStreamingByteSource {
    fn read_at(&self, offset: u64, dst: &mut [u8]) -> Result<usize, String> {
        self.window.read_at(&self.pipe, offset, dst)
    }

    fn len(&self) -> Option<u64> {
        None
    }

    fn is_seekable(&self) -> bool {
        false
    }

    fn content_type(&self) -> &str {
        &self.mime
    }

    fn live_buffered_bytes(&self) -> Option<usize> {
        Some(self.pipe.buffered_bytes())
    }

    fn close(&self) {
        self.pipe.close();
    }
}

// ---------------------------------------------------------------------------
// 6. Auto-Resolver: Picks HLS / FLV / Range HTTP / Streaming HTTP / Native File
// ---------------------------------------------------------------------------

/// Resolves a media URL to a custom Rust `XoByteSource` in ONE single HTTP request:
/// - `.m3u8` / `.m3u` -> `HlsByteSource` (Douyin/Bili/LiveHub/TVBox live & VOD HLS)
/// - `.flv` -> `FlvLiveByteSource` (Douyin/Bili/Huya/Douyu HTTP-FLV -> live fMP4)
/// - `http://` / `https://` -> single-pass `probe_and_open_http_source` (eliminates 3x
///   redundant serial HTTP probes for live proxy URLs and VOD MP4s!)
/// - `file://` / local paths -> `None` (opened directly by MF native file reader)
pub fn resolve_stream_source(raw_url: &str) -> Result<Option<Arc<dyn XoByteSource>>, String> {
    let trimmed = raw_url.trim();
    if trimmed.is_empty() {
        return Err("empty URL".into());
    }
    let lower = trimmed.to_lowercase();
    if lower.starts_with("file://") || !lower.contains("://") {
        return Ok(None);
    }
    let path_only = Url::parse(trimmed)
        .ok()
        .map(|u| u.path().to_lowercase())
        .unwrap_or_else(|| lower.clone());

    if path_only.ends_with(".m3u8") || path_only.ends_with(".m3u") || lower.contains(".m3u8?") {
        let src = HlsByteSource::open(trimmed)?;
        return Ok(Some(src));
    }
    if path_only.ends_with(".flv") || lower.contains(".flv?") {
        let src = FlvLiveByteSource::open(trimmed)?;
        return Ok(Some(src));
    }

    if lower.starts_with("http://") || lower.starts_with("https://") {
        return probe_and_open_http_source(trimmed);
    }

    Ok(None)
}

/// Single-request HTTP stream classifier & opener: sends ONE `Range: bytes=0-262143`
/// request and directly reuses its headers + open body stream for VOD Range, HLS `.m3u8`,
/// HTTP-FLV, or chunked live fMP4/TS with ZERO redundant HTTP round-trips!
fn probe_and_open_http_source(url: &str) -> Result<Option<Arc<dyn XoByteSource>>, String> {
    let loopback = is_loopback_url(url);
    let client = build_http_client(loopback);
    let url_owned = url.to_string();

    enum ProbeOutcome {
        Range(Arc<HttpRangeByteSource>),
        HlsText(String),
        LiveFlv {
            first: Vec<u8>,
            resp: reqwest::Response,
        },
        LiveStream {
            mime: String,
            first: Vec<u8>,
            resp: reqwest::Response,
        },
        FallbackNone,
    }

    let outcome = io_runtime().block_on(async {
        let resp = client
            .get(&url_owned)
            .header(reqwest::header::RANGE, "bytes=0-262143")
            .send()
            .await
            .map_err(|e| format!("probe {url_owned}: {e}"))?;

        let status = resp.status();
        if !status.is_success() && status != reqwest::StatusCode::PARTIAL_CONTENT {
            return Err(format!("HTTP {status} for {url_owned}"));
        }

        let ct_hdr = resp
            .headers()
            .get(reqwest::header::CONTENT_TYPE)
            .and_then(|v| v.to_str().ok())
            .unwrap_or("")
            .to_lowercase();

        // 1. Direct HLS playlist detection from Content-Type (reuses THIS response body!)
        if ct_hdr.contains("mpegurl") {
            let text = resp
                .text()
                .await
                .map_err(|e| format!("read m3u8 {url_owned}: {e}"))?;
            return Ok(ProbeOutcome::HlsText(text));
        }

        // 2. Direct FLV detection from Content-Type (reuses THIS open response stream!)
        if ct_hdr.contains("flv") {
            return Ok(ProbeOutcome::LiveFlv {
                first: Vec::new(),
                resp,
            });
        }

        // 3. Finite-length VOD with Range support -> HttpRangeByteSource (2 MiB double-buffered prefetch!)
        let total_len = if status == reqwest::StatusCode::PARTIAL_CONTENT {
            resp.headers()
                .get(reqwest::header::CONTENT_RANGE)
                .and_then(|v| v.to_str().ok())
                .and_then(parse_content_range_total)
        } else {
            resp.content_length()
        };

        if let Some(total) = total_len.filter(|&n| n > 0 && !ct_hdr.contains("dash+xml")) {
            let head_bytes =
                if status == reqwest::StatusCode::PARTIAL_CONTENT || total <= 256 * 1024 {
                    resp.bytes().await.map(|b| b.to_vec()).unwrap_or_default()
                } else {
                    Vec::new()
                };
            // Edge case: some servers serve small `.m3u8` with `text/plain` + Content-Length
            if head_bytes.starts_with(b"#EXTM3U") {
                return Ok(ProbeOutcome::HlsText(
                    String::from_utf8_lossy(&head_bytes).into_owned(),
                ));
            }
            let mime = if ct_hdr.starts_with("video/") || ct_hdr.starts_with("audio/") {
                ct_hdr.split(';').next().unwrap_or("video/mp4").trim().to_string()
            } else if !head_bytes.is_empty() {
                detect_mime_from_magic(&head_bytes).to_string()
            } else {
                "video/mp4".to_string()
            };
            let head_len = head_bytes.len() as u64;
            let src = Arc::new(HttpRangeByteSource {
                url: url_owned.clone(),
                client: client.clone(),
                total_len: total,
                mime,
                cache: Arc::new(Mutex::new(RangeCacheState {
                    head: head_bytes,
                    tail_start: total,
                    tail: Vec::new(),
                    win_start: 0,
                    win: Vec::new(),
                    next_start: 0,
                    next_win: Vec::new(),
                    prefetch_start: None,
                })),
                prefetch_cv: Arc::new(Condvar::new()),
                closed: Arc::new(AtomicBool::new(false)),
            });
            if head_len < total {
                src.maybe_spawn_prefetch(head_len);
            }
            return Ok(ProbeOutcome::Range(src));
        }

        // 4. Chunked / unknown-length live stream: peek first chunk from THIS response without re-requesting!
        let mut resp = resp;
        let first_vec = match resp.chunk().await {
            Ok(Some(b)) => b.to_vec(),
            _ => Vec::new(),
        };
        if first_vec.starts_with(b"#EXTM3U") {
            let mut full = first_vec;
            while let Ok(Some(more)) = resp.chunk().await {
                full.extend_from_slice(&more);
                if full.len() > 2 * 1024 * 1024 {
                    break;
                }
            }
            return Ok(ProbeOutcome::HlsText(
                String::from_utf8_lossy(&full).into_owned(),
            ));
        }
        if first_vec.starts_with(b"FLV\x01") {
            return Ok(ProbeOutcome::LiveFlv {
                first: first_vec,
                resp,
            });
        }
        if loopback || ct_hdr.starts_with("video/") || ct_hdr.starts_with("audio/") {
            let mime = if ct_hdr.starts_with("video/") || ct_hdr.starts_with("audio/") {
                ct_hdr.split(';').next().unwrap_or("video/mp4").trim().to_string()
            } else if !first_vec.is_empty() {
                detect_mime_from_magic(&first_vec).to_string()
            } else {
                "video/mp4".to_string()
            };
            return Ok(ProbeOutcome::LiveStream {
                mime,
                first: first_vec,
                resp,
            });
        }
        Ok(ProbeOutcome::FallbackNone)
    })?;

    match outcome {
        ProbeOutcome::Range(src) => Ok(Some(src)),
        ProbeOutcome::HlsText(text) => {
            let src = HlsByteSource::from_initial_text(client, url_owned, text)?;
            Ok(Some(src))
        }
        ProbeOutcome::LiveFlv { first, resp } => {
            let pipe = LiveBytePipe::new();
            let src = Arc::new(FlvLiveByteSource {
                pipe: pipe.clone(),
                window: LiveSeekableWindow::new(),
            });
            let pipe_bg = pipe.clone();
            io_runtime().spawn(async move {
                let mut mux = FlvToFmp4Muxer::default();
                if !first.is_empty() {
                    let fmp4 = mux.push(&first);
                    if !fmp4.is_empty() && !pipe_bg.push(&fmp4) {
                        return;
                    }
                }
                let mut stream = resp.bytes_stream();
                while let Some(chunk) = stream.next().await {
                    if pipe_bg.is_closed() {
                        return;
                    }
                    match chunk {
                        Ok(bytes) => {
                            let fmp4 = mux.push(&bytes);
                            if !fmp4.is_empty() && !pipe_bg.push(&fmp4) {
                                return;
                            }
                        }
                        Err(e) => {
                            pipe_bg.fail(format!("FLV stream read error: {e}"));
                            return;
                        }
                    }
                }
                let tail = mux.flush();
                if !tail.is_empty() {
                    let _ = pipe_bg.push(&tail);
                }
                pipe_bg.finish();
            });
            Ok(Some(src))
        }
        ProbeOutcome::LiveStream { mime, first, resp } => {
            let pipe = LiveBytePipe::new();
            let src = Arc::new(HttpStreamingByteSource {
                pipe: pipe.clone(),
                mime,
                window: LiveSeekableWindow::new(),
            });
            let pipe_bg = pipe.clone();
            io_runtime().spawn(async move {
                if !first.is_empty() && !pipe_bg.push(&first) {
                    return;
                }
                let mut stream = resp.bytes_stream();
                while let Some(chunk) = stream.next().await {
                    if pipe_bg.is_closed() {
                        return;
                    }
                    match chunk {
                        Ok(bytes) => {
                            if !bytes.is_empty() && !pipe_bg.push(&bytes) {
                                return;
                            }
                        }
                        Err(e) => {
                            pipe_bg.fail(format!("stream read error: {e}"));
                            return;
                        }
                    }
                }
                pipe_bg.finish();
            });
            Ok(Some(src))
        }
        ProbeOutcome::FallbackNone => Ok(None),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::remux::parse_mp4_boxes;

    #[test]
    fn hls_master_and_media_parsers_resolve_variants_and_segments() {
        let master = "#EXTM3U\n\
            #EXT-X-STREAM-INF:BANDWIDTH=1200000,RESOLUTION=1280x720\n\
            720p/index.m3u8\n\
            #EXT-X-STREAM-INF:BANDWIDTH=4800000,RESOLUTION=1920x1080\n\
            1080p/index.m3u8\n";
        let vars = parse_hls_master("https://cdn.example.com/live/master.m3u8", master);
        assert_eq!(vars.len(), 2);
        assert_eq!(vars[0].bandwidth, 4_800_000);
        assert_eq!(vars[0].url, "https://cdn.example.com/live/1080p/index.m3u8");

        let media = "#EXTM3U\n\
            #EXT-X-TARGETDURATION:4\n\
            #EXT-X-MEDIA-SEQUENCE:42\n\
            #EXT-X-MAP:URI=\"init.mp4\"\n\
            #EXTINF:4.0,\n\
            seg42.m4s\n\
            #EXTINF:4.0,\n\
            seg43.m4s\n\
            #EXT-X-ENDLIST\n";
        let pl = parse_hls_media("https://cdn.example.com/live/1080p/index.m3u8", media);
        assert_eq!(pl.media_sequence, 42);
        assert!(pl.end_list);
        assert_eq!(
            pl.init_map_url.as_deref(),
            Some("https://cdn.example.com/live/1080p/init.mp4")
        );
        assert_eq!(pl.segments.len(), 2);
        assert_eq!(pl.segments[0], "https://cdn.example.com/live/1080p/seg42.m4s");
    }

    #[test]
    fn flv_to_fmp4_muxer_produces_valid_ftyp_moov_moof_mdat() {
        let mut flv = Vec::new();
        flv.extend_from_slice(b"FLV\x01\x05\x00\x00\x00\x09\x00\x00\x00\x00");

        let push_tag = |buf: &mut Vec<u8>, tag_type: u8, ts_ms: u32, payload: &[u8]| {
            let sz = payload.len();
            buf.push(tag_type);
            buf.push(((sz >> 16) & 0xFF) as u8);
            buf.push(((sz >> 8) & 0xFF) as u8);
            buf.push((sz & 0xFF) as u8);
            buf.push(((ts_ms >> 16) & 0xFF) as u8);
            buf.push(((ts_ms >> 8) & 0xFF) as u8);
            buf.push((ts_ms & 0xFF) as u8);
            buf.push(((ts_ms >> 24) & 0xFF) as u8);
            buf.extend_from_slice(&[0, 0, 0]);
            buf.extend_from_slice(payload);
            buf.extend_from_slice(&((11 + sz) as u32).to_be_bytes());
        };

        // Video sequence header (H.264 avcC)
        push_tag(&mut flv, 9, 0, &[0x17, 0x00, 0x00, 0x00, 0x00, 0x01, 0x64, 0x00, 0x1F, 0xFF, 0xE1, 0x00, 0x04, 0x67, 0x64, 0x00, 0x1F, 0x01, 0x00, 0x02, 0x68, 0xEE]);
        // Audio sequence header (AAC-LC 48kHz stereo: 0x11 0x90)
        push_tag(&mut flv, 8, 0, &[0xAF, 0x00, 0x11, 0x90]);
        // Keyframe video + audio frames
        push_tag(&mut flv, 9, 0, &[0x17, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 0x65, 0x88, 0x84, 0x21]);
        push_tag(&mut flv, 8, 0, &[0xAF, 0x01, 0x21, 0x10, 0x05, 0xAA]);
        push_tag(&mut flv, 9, 33, &[0x27, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 0x41, 0x9A, 0x22, 0x11]);

        let mut mux = FlvToFmp4Muxer::default();
        let mut out = mux.push(&flv);
        out.extend_from_slice(&mux.flush());

        let boxes = parse_mp4_boxes(&out);
        let kinds: Vec<[u8; 4]> = boxes.iter().map(|b| b.kind).collect();
        assert!(kinds.contains(b"ftyp"), "missing ftyp in {:?}", kinds);
        assert!(kinds.contains(b"moov"), "missing moov in {:?}", kinds);
        assert!(kinds.contains(b"moof"), "missing moof in {:?}", kinds);
        assert!(kinds.contains(b"mdat"), "missing mdat in {:?}", kinds);
    }

    #[test]
    fn memory_byte_source_reads_and_detects_mp4() {
        let mut data = vec![0u8; 32];
        data[4..8].copy_from_slice(b"ftyp");
        data[8..12].copy_from_slice(b"isom");
        let src = MemoryByteSource::new(data);
        assert_eq!(src.content_type(), "video/mp4");
        assert_eq!(src.len(), Some(32));
        assert!(src.is_seekable());
        let mut buf = [0u8; 8];
        let n = src.read_at(4, &mut buf).unwrap();
        assert_eq!(n, 8);
        assert_eq!(&buf, b"ftypisom");
    }

    #[test]
    fn single_request_probe_opens_extensionless_live_hls_without_redundant_gets() {
        use std::io::{Read, Write};
        use std::net::TcpListener;
        use std::sync::atomic::AtomicUsize;

        let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
        let addr = listener.local_addr().unwrap();
        let playlist_hits = Arc::new(AtomicUsize::new(0));
        let hits_bg = playlist_hits.clone();
        let stop = Arc::new(AtomicBool::new(false));
        let stop_bg = stop.clone();
        let _ = listener.set_nonblocking(true);

        let srv = std::thread::spawn(move || {
            while !stop_bg.load(Ordering::Relaxed) {
                if let Ok((mut stream, _)) = listener.accept() {
                    let hits = hits_bg.clone();
                    std::thread::spawn(move || {
                        let _ = stream.set_read_timeout(Some(Duration::from_secs(2)));
                        let mut buf = [0u8; 2048];
                        let Ok(n) = stream.read(&mut buf) else { return };
                        let req = String::from_utf8_lossy(&buf[..n]);
                        let first = req.lines().next().unwrap_or("");
                        if first.contains("/live-route") {
                            hits.fetch_add(1, Ordering::SeqCst);
                            let body = "#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:2\n#EXTINF:2.0,\nseg0.m4s\n#EXT-X-ENDLIST\n";
                            let hdr = format!(
                                "HTTP/1.1 200 OK\r\nContent-Type: application/vnd.apple.mpegurl\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                                body.len()
                            );
                            let _ = stream.write_all(hdr.as_bytes());
                            let _ = stream.write_all(body.as_bytes());
                        } else if first.contains("/seg0.m4s") {
                            let body = b"\x00\x00\x00\x10ftypisom\x00\x00\x02\x00";
                            let hdr = format!(
                                "HTTP/1.1 200 OK\r\nContent-Type: video/mp4\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                                body.len()
                            );
                            let _ = stream.write_all(hdr.as_bytes());
                            let _ = stream.write_all(body);
                        }
                    });
                } else {
                    std::thread::sleep(Duration::from_millis(5));
                }
            }
        });

        let url = format!("http://127.0.0.1:{}/live-route", addr.port());
        let src = resolve_stream_source(&url)
            .expect("resolve_stream_source failed")
            .expect("expected Some(HlsByteSource)");
        assert_eq!(src.content_type(), "video/mp4");
        assert!(!src.is_seekable());
        let mut head = [0u8; 8];
        let n = src.read_at(0, &mut head).expect("read_at failed");
        assert_eq!(n, 8);
        assert_eq!(&head[4..8], b"ftyp");
        src.close();
        stop.store(true, Ordering::Relaxed);
        let _ = srv.join();
        assert_eq!(
            playlist_hits.load(Ordering::SeqCst),
            1,
            "extensionless live HLS route must open in 1 HTTP request, not 3!"
        );
    }

    #[test]
    fn enhanced_flv_hevc_hvc1_remux_and_reconnect_maintain_monotonic_fmp4() {
        let mut flv = Vec::new();
        flv.extend_from_slice(b"FLV\x01\x05\x00\x00\x00\x09\x00\x00\x00\x00");
        let push_tag = |buf: &mut Vec<u8>, tag_type: u8, ts_ms: u32, payload: &[u8]| {
            let sz = payload.len();
            buf.push(tag_type);
            buf.push(((sz >> 16) & 0xFF) as u8);
            buf.push(((sz >> 8) & 0xFF) as u8);
            buf.push((sz & 0xFF) as u8);
            buf.push(((ts_ms >> 16) & 0xFF) as u8);
            buf.push(((ts_ms >> 8) & 0xFF) as u8);
            buf.push((ts_ms & 0xFF) as u8);
            buf.push(((ts_ms >> 24) & 0xFF) as u8);
            buf.extend_from_slice(&[0, 0, 0]);
            buf.extend_from_slice(payload);
            buf.extend_from_slice(&((11 + sz) as u32).to_be_bytes());
        };
        let mut seq_hdr = vec![0x90];
        seq_hdr.extend_from_slice(b"hvc1");
        seq_hdr.extend_from_slice(&[0x01, 0x01, 0x60, 0x00, 0x00, 0x00, 0x90, 0x00]);
        push_tag(&mut flv, 9, 0, &seq_hdr);
        let mut kf = vec![0x93];
        kf.extend_from_slice(b"hvc1");
        kf.extend_from_slice(&[0x00, 0x00, 0x00, 0x04, 0x26, 0x01, 0xAF, 0x02]);
        push_tag(&mut flv, 9, 100, &kf);

        let mut mux = FlvToFmp4Muxer::default();
        let mut out = mux.push(&flv);
        out.extend_from_slice(&mux.flush());
        let boxes = parse_mp4_boxes(&out);
        let kinds: Vec<[u8; 4]> = boxes.iter().map(|b| b.kind).collect();
        assert!(kinds.contains(b"ftyp"));
        assert!(kinds.contains(b"moov"));
        assert!(kinds.contains(b"moof"));
        assert!(out.windows(4).any(|w| w == b"hvc1"), "expected hvc1 sample entry in moov");
        assert!(out.windows(4).any(|w| w == b"hvcC"), "expected hvcC config box in moov");

        mux.on_reconnect();
        let mut flv2 = Vec::new();
        flv2.extend_from_slice(b"FLV\x01\x05\x00\x00\x00\x09\x00\x00\x00\x00");
        push_tag(&mut flv2, 9, 0, &seq_hdr);
        push_tag(&mut flv2, 9, 0, &kf);
        let mut out2 = mux.push(&flv2);
        out2.extend_from_slice(&mux.flush());
        let boxes2 = parse_mp4_boxes(&out2);
        let kinds2: Vec<[u8; 4]> = boxes2.iter().map(|b| b.kind).collect();
        assert!(!kinds2.contains(b"ftyp"), "reconnect must NOT re-emit ftyp/moov");
        assert!(kinds2.contains(b"moof"), "reconnect must emit continuous moof fragment");
        assert!(mux.last_emitted_dts_ms >= 133, "reconnect DTS must advance monotonically: {}", mux.last_emitted_dts_ms);
    }
}
