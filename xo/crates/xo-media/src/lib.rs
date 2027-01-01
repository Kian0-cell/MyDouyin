//! `xo-media` is Xo's native Rust async media proxy & streaming engine.
//!
//! Capabilities:
//! - Pooled HTTP/1.1 + HTTP/2 loopback Range streaming proxy with multi-CDN failover
//! - 256 KiB startup head cache for instant VOD first-frame launch
//! - HLS (`.m3u8`) segment & key URI rewriter through loopback proxy
//! - Bounded LRU image proxy with strict SSRF / private-network guard
//! - Silent PCM WAV generator for audio keep-alive endpoints
//! - Multi-thread HTTP/2 Range resumable file download engine (`downloader`)

pub mod downloader;

use std::collections::{BTreeMap, HashMap, VecDeque};
use std::net::IpAddr;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};

use bytes::Bytes;
use parking_lot::RwLock;
use reqwest::header::{HeaderMap, HeaderName, HeaderValue, RANGE, USER_AGENT};
use reqwest::Client;
use url::Url;
use uuid::Uuid;

pub const DEFAULT_UA: &str = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36";
pub const HEAD_CACHE_BYTES: usize = 256 * 1024;
pub const IMAGE_CACHE_MAX_BYTES: usize = 56 * 1024 * 1024;
pub const IMAGE_CACHE_MAX_ENTRIES: usize = 512;

#[derive(Debug, thiserror::Error)]
pub enum MediaError {
    #[error("stream not found: {0}")]
    NotFound(String),
    #[error("blocked url: {0}")]
    BlockedUrl(String),
    #[error("upstream http error: {0}")]
    Http(#[from] reqwest::Error),
    #[error("invalid url: {0}")]
    InvalidUrl(#[from] url::ParseError),
    #[error("upstream returned status {0}")]
    UpstreamStatus(u16),
}

pub type Result<T> = std::result::Result<T, MediaError>;

/// Registered upstream stream served via loopback `/media/{id}`.
#[derive(Debug, Clone)]
pub struct StreamEntry {
    pub id: String,
    pub primary_url: String,
    pub fallback_urls: Vec<String>,
    pub headers: BTreeMap<String, String>,
    pub content_type: Option<String>,
    pub total_len: Option<u64>,
    pub head_cache: Option<Bytes>,
    pub created_at: Instant,
}

#[derive(Debug, Clone)]
pub struct CachedImage {
    pub bytes: Bytes,
    pub content_type: String,
}

struct ImageLru {
    map: HashMap<String, CachedImage>,
    order: VecDeque<String>,
    total_bytes: usize,
}

impl ImageLru {
    fn new() -> Self {
        Self {
            map: HashMap::new(),
            order: VecDeque::new(),
            total_bytes: 0,
        }
    }

    fn get(&self, key: &str) -> Option<CachedImage> {
        self.map.get(key).cloned()
    }

    fn insert(&mut self, key: String, val: CachedImage) {
        let size = val.bytes.len();
        if size > 6 * 1024 * 1024 {
            return;
        }
        if let Some(old) = self.map.remove(&key) {
            self.total_bytes = self.total_bytes.saturating_sub(old.bytes.len());
            self.order.retain(|k| k != &key);
        }
        while self.total_bytes + size > IMAGE_CACHE_MAX_BYTES
            || self.map.len() >= IMAGE_CACHE_MAX_ENTRIES
        {
            if let Some(evict) = self.order.pop_front() {
                if let Some(old) = self.map.remove(&evict) {
                    self.total_bytes = self.total_bytes.saturating_sub(old.bytes.len());
                }
            } else {
                break;
            }
        }
        self.total_bytes += size;
        self.order.push_back(key.clone());
        self.map.insert(key, val);
    }

    fn clear(&mut self) {
        self.map.clear();
        self.order.clear();
        self.total_bytes = 0;
    }
}

/// Snapshot of `MediaProxy` live memory & serving metrics.
#[derive(Debug, Clone, Copy, Default)]
pub struct MediaStats {
    pub image_cache_bytes: u64,
    pub image_cache_entries: usize,
    pub images_served: u64,
    pub image_cache_hits: u64,
    pub streams_served: u64,
    pub bytes_proxied: u64,
}

/// Core async media proxy shared across HTTP handlers.
pub struct MediaProxy {
    client: Client,
    streams: RwLock<HashMap<String, StreamEntry>>,
    images: RwLock<ImageLru>,
    images_served: AtomicU64,
    image_cache_hits: AtomicU64,
    streams_served: AtomicU64,
    bytes_proxied: AtomicU64,
}

impl MediaProxy {
    pub fn new(system_proxy: Option<&str>) -> Arc<Self> {
        let mut builder = Client::builder()
            .user_agent(DEFAULT_UA)
            .pool_max_idle_per_host(16)
            .pool_idle_timeout(Duration::from_secs(60))
            .connect_timeout(Duration::from_secs(10))
            .tcp_keepalive(Duration::from_secs(30))
            .http2_adaptive_window(true);

        if let Some(px) = system_proxy.map(str::trim).filter(|s| !s.is_empty()) {
            if let Ok(proxy) = reqwest::Proxy::all(px) {
                builder = builder.proxy(proxy);
            }
        }

        let client = builder.build().unwrap_or_else(|_| Client::new());
        Arc::new(Self {
            client,
            streams: RwLock::new(HashMap::new()),
            images: RwLock::new(ImageLru::new()),
            images_served: AtomicU64::new(0),
            image_cache_hits: AtomicU64::new(0),
            streams_served: AtomicU64::new(0),
            bytes_proxied: AtomicU64::new(0),
        })
    }

    pub fn stats(&self) -> MediaStats {
        let img = self.images.read();
        MediaStats {
            image_cache_bytes: img.total_bytes as u64,
            image_cache_entries: img.map.len(),
            images_served: self.images_served.load(Ordering::Relaxed),
            image_cache_hits: self.image_cache_hits.load(Ordering::Relaxed),
            streams_served: self.streams_served.load(Ordering::Relaxed),
            bytes_proxied: self.bytes_proxied.load(Ordering::Relaxed),
        }
    }

    pub fn add_bytes_proxied(&self, n: u64) {
        self.bytes_proxied.fetch_add(n, Ordering::Relaxed);
    }

    pub fn client(&self) -> &Client {
        &self.client
    }

    /// Registers a media URL + optional fallback CDNs and custom headers.
    pub fn register_stream(
        &self,
        primary_url: String,
        fallback_urls: Vec<String>,
        headers: BTreeMap<String, String>,
    ) -> String {
        let id = Uuid::new_v4().simple().to_string();
        let entry = StreamEntry {
            id: id.clone(),
            primary_url,
            fallback_urls,
            headers,
            content_type: None,
            total_len: None,
            head_cache: None,
            created_at: Instant::now(),
        };
        let mut guard = self.streams.write();
        // Bound active registered streams to prevent unbounded growth.
        if guard.len() > 64 {
            if let Some(oldest_id) = guard
                .values()
                .min_by_key(|e| e.created_at)
                .map(|e| e.id.clone())
            {
                guard.remove(&oldest_id);
            }
        }
        guard.insert(id.clone(), entry);
        id
    }

    pub fn get_stream(&self, id: &str) -> Option<StreamEntry> {
        self.streams.read().get(id).cloned()
    }

    pub fn unregister_stream(&self, id: &str) {
        self.streams.write().remove(id);
    }

    pub fn active_stream_count(&self) -> usize {
        self.streams.read().len()
    }

    /// Trims cached images and stale streams on memory pressure (`XoCoreTrim`).
    pub fn trim(&self, level: i32) {
        if level >= 1 {
            self.images.write().clear();
        }
        if level >= 2 {
            let cutoff = Instant::now() - Duration::from_secs(600);
            self.streams.write().retain(|_, e| e.created_at > cutoff);
        }
    }

    /// Fetches an arbitrary HLS segment or key URI using the registered stream's custom headers.
    pub async fn fetch_stream_segment(
        &self,
        id: &str,
        raw_url: &str,
        range_header: Option<&str>,
    ) -> Result<reqwest::Response> {
        validate_public_http_url(raw_url)?;
        let entry = self
            .get_stream(id)
            .ok_or_else(|| MediaError::NotFound(id.to_string()))?;
        let hmap = build_header_map(&entry.headers, range_header);
        let resp = self.client.get(raw_url).headers(hmap).send().await?;
        if resp.status().is_success() || resp.status().as_u16() == 206 {
            self.streams_served.fetch_add(1, Ordering::Relaxed);
            Ok(resp)
        } else {
            Err(MediaError::UpstreamStatus(resp.status().as_u16()))
        }
    }

    /// Serves a small initial Range request (`bytes=0-end` within `HEAD_CACHE_BYTES`) directly
    /// from in-memory head cache if already warmed, eliminating duplicate VOD startup RTTs.
    pub fn try_serve_head_range(
        &self,
        id: &str,
        range_header: Option<&str>,
    ) -> Option<(Bytes, String, u64, u64, u64)> {
        let (start, end) = parse_simple_byte_range(range_header?)?;
        let guard = self.streams.read();
        let entry = guard.get(id)?;
        let head = entry.head_cache.as_ref()?;
        let total = entry.total_len?;
        let capped_end = end.min(total.saturating_sub(1));
        if capped_end < start || (capped_end as usize) >= head.len() {
            return None;
        }
        let slice = head.slice(start as usize..=capped_end as usize);
        let ctype = entry
            .content_type
            .clone()
            .unwrap_or_else(|| "application/octet-stream".into());
        self.streams_served.fetch_add(1, Ordering::Relaxed);
        self.bytes_proxied
            .fetch_add(slice.len() as u64, Ordering::Relaxed);
        Some((slice, ctype, start, capped_end, total))
    }

    /// Stores the initial head bytes (up to `HEAD_CACHE_BYTES`) for a stream entry.
    pub fn store_head_cache(&self, id: &str, head: Bytes, content_type: String, total_len: u64) {
        if head.is_empty() || head.len() > HEAD_CACHE_BYTES {
            return;
        }
        if let Some(entry) = self.streams.write().get_mut(id) {
            entry.head_cache = Some(head);
            entry.content_type = Some(content_type);
            entry.total_len = Some(total_len);
        }
    }

    /// Fetches a range or full stream response with automatic failover across fallback CDNs.
    pub async fn fetch_stream_upstream(
        &self,
        id: &str,
        range_header: Option<&str>,
    ) -> Result<reqwest::Response> {
        let entry = self
            .get_stream(id)
            .ok_or_else(|| MediaError::NotFound(id.to_string()))?;

        let mut candidates = Vec::with_capacity(1 + entry.fallback_urls.len());
        candidates.push(entry.primary_url.clone());
        candidates.extend(entry.fallback_urls.iter().cloned());

        let mut last_err = None;
        for url in candidates {
            let mut req = self.client.get(&url);
            let hmap = build_header_map(&entry.headers, range_header);
            req = req.headers(hmap);
            match req.send().await {
                Ok(resp) if resp.status().is_success() || resp.status().as_u16() == 206 => {
                    self.streams_served.fetch_add(1, Ordering::Relaxed);
                    return Ok(resp);
                }
                Ok(resp) => {
                    last_err = Some(MediaError::UpstreamStatus(resp.status().as_u16()));
                }
                Err(e) => {
                    last_err = Some(MediaError::Http(e));
                }
            }
        }
        Err(last_err.unwrap_or_else(|| MediaError::NotFound(id.to_string())))
    }

    /// Fetches an external image through the bounded 56 MiB LRU cache with SSRF protection.
    pub async fn fetch_image(&self, raw_url: &str, referer: Option<&str>) -> Result<CachedImage> {
        validate_public_http_url(raw_url)?;
        if let Some(hit) = self.images.read().get(raw_url) {
            self.images_served.fetch_add(1, Ordering::Relaxed);
            self.image_cache_hits.fetch_add(1, Ordering::Relaxed);
            return Ok(hit);
        }
        let mut req = self.client.get(raw_url);
        if let Some(r) = referer.filter(|s| !s.is_empty()) {
            req = req.header("Referer", r);
        }
        let resp = req.send().await?;
        if !resp.status().is_success() {
            return Err(MediaError::UpstreamStatus(resp.status().as_u16()));
        }
        let content_type = resp
            .headers()
            .get(reqwest::header::CONTENT_TYPE)
            .and_then(|v| v.to_str().ok())
            .unwrap_or("image/jpeg")
            .to_string();
        let bytes = resp.bytes().await?;
        let item = CachedImage {
            bytes,
            content_type,
        };
        self.images.write().insert(raw_url.to_string(), item.clone());
        self.images_served.fetch_add(1, Ordering::Relaxed);
        Ok(item)
    }
}

fn parse_simple_byte_range(raw: &str) -> Option<(u64, u64)> {
    let rest = raw.trim().strip_prefix("bytes=")?;
    if rest.contains(',') {
        return None;
    }
    let (s, e) = rest.split_once('-')?;
    let start: u64 = s.trim().parse().ok()?;
    let end: u64 = e.trim().parse().ok()?;
    if end < start {
        return None;
    }
    Some((start, end))
}

fn build_header_map(custom: &BTreeMap<String, String>, range: Option<&str>) -> HeaderMap {
    let mut map = HeaderMap::new();
    map.insert(USER_AGENT, HeaderValue::from_static(DEFAULT_UA));
    for (k, v) in custom {
        if let (Ok(name), Ok(val)) = (
            HeaderName::from_bytes(k.as_bytes()),
            HeaderValue::from_str(v),
        ) {
            map.insert(name, val);
        }
    }
    if let Some(r) = range.filter(|s| !s.trim().is_empty()) {
        if let Ok(val) = HeaderValue::from_str(r) {
            map.insert(RANGE, val);
        }
    }
    map
}

/// Rejects non-HTTP(S) schemes and private/loopback/link-local hosts to prevent SSRF.
pub fn validate_public_http_url(raw: &str) -> Result<Url> {
    let parsed = Url::parse(raw)?;
    match parsed.scheme() {
        "http" | "https" => {}
        other => return Err(MediaError::BlockedUrl(format!("unsupported scheme {other}"))),
    }
    let host = parsed
        .host_str()
        .ok_or_else(|| MediaError::BlockedUrl("missing host".into()))?;
    let host_lower = host.to_ascii_lowercase();
    if host_lower == "localhost" || host_lower.ends_with(".local") {
        return Err(MediaError::BlockedUrl(format!("loopback host {host}")));
    }
    if let Ok(ip) = host.trim_matches(['[', ']']).parse::<IpAddr>() {
        if is_non_public_ip(ip) {
            return Err(MediaError::BlockedUrl(format!("private ip {ip}")));
        }
    }
    Ok(parsed)
}

fn is_non_public_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => {
            v4.is_loopback()
                || v4.is_private()
                || v4.is_link_local()
                || v4.is_broadcast()
                || v4.is_unspecified()
                || v4.is_multicast()
        }
        IpAddr::V6(v6) => {
            v6.is_loopback()
                || v6.is_unspecified()
                || v6.is_multicast()
                || (v6.segments()[0] & 0xfe00) == 0xfc00
                || (v6.segments()[0] & 0xffc0) == 0xfe80
        }
    }
}

/// Rewrites relative/absolute URIs in an HLS `.m3u8` playlist to route through a proxy prefix.
pub fn rewrite_hls_playlist(base_url: &str, playlist: &str, proxy_prefix: &str) -> String {
    let base = Url::parse(base_url).ok();
    let mut out = String::with_capacity(playlist.len() + 256);
    for line in playlist.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() {
            out.push('\n');
            continue;
        }
        if trimmed.starts_with('#') {
            if let Some(rewritten) = rewrite_uri_attribute(trimmed, base.as_ref(), proxy_prefix) {
                out.push_str(&rewritten);
            } else {
                out.push_str(line);
            }
            out.push('\n');
            continue;
        }
        let resolved = resolve_uri(trimmed, base.as_ref());
        out.push_str(proxy_prefix);
        out.push_str(&urlencoding_component(&resolved));
        out.push('\n');
    }
    out
}

fn rewrite_uri_attribute(line: &str, base: Option<&Url>, proxy_prefix: &str) -> Option<String> {
    let marker = "URI=\"";
    let start = line.find(marker)?;
    let val_start = start + marker.len();
    let rest = &line[val_start..];
    let end_rel = rest.find('"')?;
    let raw_uri = &rest[..end_rel];
    let resolved = resolve_uri(raw_uri, base);
    let mut out = String::with_capacity(line.len() + proxy_prefix.len() + 32);
    out.push_str(&line[..val_start]);
    out.push_str(proxy_prefix);
    out.push_str(&urlencoding_component(&resolved));
    out.push_str(&rest[end_rel..]);
    Some(out)
}

fn resolve_uri(raw: &str, base: Option<&Url>) -> String {
    if let Some(b) = base {
        if let Ok(joined) = b.join(raw) {
            return joined.to_string();
        }
    }
    raw.to_string()
}

fn urlencoding_component(s: &str) -> String {
    url::form_urlencoded::byte_serialize(s.as_bytes()).collect()
}

/// Generates a minimal valid 1-second 48 kHz mono silent PCM WAV buffer.
pub fn silent_wav_bytes() -> Bytes {
    let sample_rate: u32 = 48_000;
    let channels: u16 = 1;
    let bits_per_sample: u16 = 16;
    let num_samples: u32 = sample_rate / 4; // 250ms silent WAV (~24 KB)
    let data_size = num_samples * u32::from(channels) * u32::from(bits_per_sample / 8);
    let byte_rate = sample_rate * u32::from(channels) * u32::from(bits_per_sample / 8);
    let block_align = channels * (bits_per_sample / 8);

    let mut buf = Vec::with_capacity(44 + data_size as usize);
    buf.extend_from_slice(b"RIFF");
    buf.extend_from_slice(&(36 + data_size).to_le_bytes());
    buf.extend_from_slice(b"WAVE");
    buf.extend_from_slice(b"fmt ");
    buf.extend_from_slice(&16u32.to_le_bytes());
    buf.extend_from_slice(&1u16.to_le_bytes()); // PCM
    buf.extend_from_slice(&channels.to_le_bytes());
    buf.extend_from_slice(&sample_rate.to_le_bytes());
    buf.extend_from_slice(&byte_rate.to_le_bytes());
    buf.extend_from_slice(&block_align.to_le_bytes());
    buf.extend_from_slice(&bits_per_sample.to_le_bytes());
    buf.extend_from_slice(b"data");
    buf.extend_from_slice(&data_size.to_le_bytes());
    buf.resize(44 + data_size as usize, 0);
    Bytes::from(buf)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn ssrf_guard_blocks_private_and_loopback_hosts() {
        assert!(validate_public_http_url("http://127.0.0.1/secret").is_err());
        assert!(validate_public_http_url("http://localhost:8080/x").is_err());
        assert!(validate_public_http_url("http://192.168.1.1/admin").is_err());
        assert!(validate_public_http_url("http://169.254.169.254/latest/meta-data").is_err());
        assert!(validate_public_http_url("file:///etc/passwd").is_err());
        assert!(validate_public_http_url("https://p3-pc-sign.douyinpic.com/a.jpg").is_ok());
    }

    #[test]
    fn hls_rewriter_rewrites_segments_and_keys() {
        let m3u8 = "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n#EXTINF:4.0,\nseg0.ts\n";
        let out = rewrite_hls_playlist(
            "https://cdn.example.com/live/index.m3u8",
            m3u8,
            "http://127.0.0.1:9000/proxy?u=",
        );
        assert!(out.contains("URI=\"http://127.0.0.1:9000/proxy?u=https%3A%2F%2Fcdn.example.com%2Flive%2Fkey.bin\""));
        assert!(out.contains("http://127.0.0.1:9000/proxy?u=https%3A%2F%2Fcdn.example.com%2Flive%2Fseg0.ts"));
    }

    #[test]
    fn silent_wav_has_valid_riff_header() {
        let wav = silent_wav_bytes();
        assert_eq!(&wav[0..4], b"RIFF");
        assert_eq!(&wav[8..12], b"WAVE");
        assert!(wav.len() > 44);
    }
}
