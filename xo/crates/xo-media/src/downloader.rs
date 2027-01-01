//! Pure-Rust multi-thread concurrent Range + checkpoint-resumable HTTP/2 downloader.
//!
//! Features:
//! - Probes upstream via `HEAD` (falling back to `GET Range: bytes=0-0`) to discover
//!   `Content-Length`, `Accept-Ranges: bytes`, and `ETag`.
//! - When `total_bytes >= min_split_bytes` and server supports byte ranges, splits the file
//!   into concurrent worker segments (default 4 threads) writing disjoint byte ranges directly
//!   into `<dst>.part` with zero lock contention.
//! - Persists chunk completion checkpoints to `<dst>.part.xo.json` so interrupted downloads
//!   resume cleanly without re-downloading completed chunks.
//! - Falls back to single-stream HTTP/2 (with `Range: bytes=<offset>-` resume if `.part` exists)
//!   when upstream does not advertise byte range support or file is small.
//! - Atomically renames `<dst>.part` -> `<dst>` and deletes checkpoint metadata on completion.

use std::collections::BTreeMap;
use std::fs::OpenOptions;
use std::io::{Seek, SeekFrom, Write};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;

use futures_util::StreamExt;
use parking_lot::Mutex;
use reqwest::header::{ACCEPT_RANGES, CONTENT_LENGTH, CONTENT_RANGE, ETAG, RANGE};
use reqwest::{Client, StatusCode};
use serde::{Deserialize, Serialize};
use tokio::io::AsyncWriteExt;
use tokio::sync::oneshot;

pub const DEFAULT_WORKERS: usize = 4;
pub const DEFAULT_MIN_SPLIT_BYTES: u64 = 2 * 1024 * 1024; // 2 MiB
const PROGRESS_STEP_BYTES: u64 = 256 * 1024;

#[derive(Debug, Clone)]
pub struct DownloadOptions {
    pub workers: usize,
    pub min_split_bytes: u64,
    pub headers: BTreeMap<String, String>,
}

impl Default for DownloadOptions {
    fn default() -> Self {
        Self {
            workers: DEFAULT_WORKERS,
            min_split_bytes: DEFAULT_MIN_SPLIT_BYTES,
            headers: BTreeMap::new(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct ChunkState {
    index: usize,
    start: u64,
    end: u64, // inclusive
    done: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct DownloadCheckpoint {
    url: String,
    total_bytes: u64,
    etag: String,
    chunks: Vec<ChunkState>,
}

#[derive(Debug, Clone)]
struct ProbeInfo {
    total_bytes: u64,
    accepts_ranges: bool,
    etag: String,
}

pub fn part_path_for(dst: &Path) -> PathBuf {
    let ext = dst.extension().and_then(|e| e.to_str()).unwrap_or("bin");
    dst.with_extension(format!("{ext}.part"))
}

pub fn meta_path_for(part: &Path) -> PathBuf {
    let mut os = part.as_os_str().to_os_string();
    os.push(".xo.json");
    PathBuf::from(os)
}

/// Runs a multi-thread resumable HTTP/2 download into `dst`, returning `(bytes_done, total_bytes)`.
pub async fn download_file_resumable<F>(
    client: &Client,
    url: &str,
    dst: &Path,
    opts: DownloadOptions,
    mut cancel_rx: oneshot::Receiver<()>,
    on_progress: F,
) -> Result<(u64, u64), String>
where
    F: Fn(u64, u64) + Send + Sync + 'static,
{
    if let Some(parent) = dst.parent() {
        tokio::fs::create_dir_all(parent)
            .await
            .map_err(|e| format!("mkdir failed: {e}"))?;
    }

    let part = part_path_for(dst);
    let meta = meta_path_for(&part);
    let progress_cb: Arc<dyn Fn(u64, u64) + Send + Sync> = Arc::new(on_progress);

    let probe = tokio::select! {
        _ = &mut cancel_rx => return Err("cancelled".into()),
        p = probe_upstream(client, url, &opts.headers) => p,
    };

    let workers = opts.workers.clamp(1, 8);
    let use_parallel = probe
        .as_ref()
        .is_some_and(|p| p.accepts_ranges && p.total_bytes >= opts.min_split_bytes && workers > 1);

    let result = if use_parallel {
        let info = probe.unwrap();
        download_parallel_chunks(
            client,
            url,
            &part,
            &meta,
            &info,
            workers,
            &opts.headers,
            cancel_rx,
            progress_cb.clone(),
        )
        .await
    } else {
        let info = probe.unwrap_or(ProbeInfo {
            total_bytes: 0,
            accepts_ranges: false,
            etag: String::new(),
        });
        download_single_stream(
            client,
            url,
            &part,
            &info,
            &opts.headers,
            cancel_rx,
            progress_cb.clone(),
        )
        .await
    };

    match result {
        Ok((done, total)) => {
            if dst.exists() {
                let _ = tokio::fs::remove_file(dst).await;
            }
            tokio::fs::rename(&part, dst)
                .await
                .map_err(|e| format!("rename failed: {e}"))?;
            let _ = tokio::fs::remove_file(&meta).await;
            progress_cb(done, total);
            Ok((done, total))
        }
        Err(err) => {
            // Keep `.part` and `.xo.json` on non-cancel failures if resumable chunks exist,
            // or clean up on explicit user cancellation.
            if err == "cancelled" {
                let _ = tokio::fs::remove_file(&part).await;
                let _ = tokio::fs::remove_file(&meta).await;
            }
            Err(err)
        }
    }
}

async fn probe_upstream(
    client: &Client,
    url: &str,
    headers: &BTreeMap<String, String>,
) -> Option<ProbeInfo> {
    let mut head = client.head(url);
    for (k, v) in headers {
        head = head.header(k.as_str(), v.as_str());
    }
    if let Ok(resp) = head.send().await {
        if resp.status().is_success() {
            let total = resp
                .headers()
                .get(CONTENT_LENGTH)
                .and_then(|v| v.to_str().ok())
                .and_then(|s| s.parse::<u64>().ok())
                .unwrap_or(0);
            let accepts_ranges = resp
                .headers()
                .get(ACCEPT_RANGES)
                .and_then(|v| v.to_str().ok())
                .is_some_and(|v| v.eq_ignore_ascii_case("bytes"));
            let etag = resp
                .headers()
                .get(ETAG)
                .and_then(|v| v.to_str().ok())
                .unwrap_or("")
                .to_string();
            if total > 0 {
                return Some(ProbeInfo {
                    total_bytes: total,
                    accepts_ranges,
                    etag,
                });
            }
        }
    }

    // Fallback probe: `GET Range: bytes=0-0` (many CDNs reject HEAD or omit Accept-Ranges on HEAD).
    let mut req = client.get(url).header(RANGE, "bytes=0-0");
    for (k, v) in headers {
        req = req.header(k.as_str(), v.as_str());
    }
    let resp = req.send().await.ok()?;
    let etag = resp
        .headers()
        .get(ETAG)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .to_string();
    if resp.status() == StatusCode::PARTIAL_CONTENT {
        if let Some(cr) = resp
            .headers()
            .get(CONTENT_RANGE)
            .and_then(|v| v.to_str().ok())
        {
            if let Some(total) = cr.rsplit('/').next().and_then(|s| s.parse::<u64>().ok()) {
                return Some(ProbeInfo {
                    total_bytes: total,
                    accepts_ranges: true,
                    etag,
                });
            }
        }
    } else if resp.status().is_success() {
        let total = resp.content_length().unwrap_or(0);
        return Some(ProbeInfo {
            total_bytes: total,
            accepts_ranges: false,
            etag,
        });
    }
    None
}

#[allow(clippy::too_many_arguments)]
async fn download_parallel_chunks(
    client: &Client,
    url: &str,
    part: &Path,
    meta: &Path,
    info: &ProbeInfo,
    workers: usize,
    headers: &BTreeMap<String, String>,
    cancel_rx: oneshot::Receiver<()>,
    progress_cb: Arc<dyn Fn(u64, u64) + Send + Sync>,
) -> Result<(u64, u64), String> {
    let total = info.total_bytes;

    // Load compatible resume checkpoint if `.part` already exists with matching size & etag.
    let checkpoint = load_compatible_checkpoint(meta, part, url, total, &info.etag)
        .unwrap_or_else(|| build_checkpoint(url, total, &info.etag, workers));

    // Pre-allocate or preserve `.part` file to exact target size.
    {
        let part_buf = part.to_path_buf();
        let reuse = checkpoint.chunks.iter().any(|c| c.done);
        tokio::task::spawn_blocking(move || -> Result<(), String> {
            let file = OpenOptions::new()
                .create(true)
                .write(true)
                .truncate(!reuse)
                .open(&part_buf)
                .map_err(|e| format!("open part failed: {e}"))?;
            file.set_len(total)
                .map_err(|e| format!("preallocate part failed: {e}"))?;
            Ok(())
        })
        .await
        .map_err(|e| format!("preallocate join: {e}"))??;
    }

    save_checkpoint(meta, &checkpoint)?;

    let already_done: u64 = checkpoint
        .chunks
        .iter()
        .filter(|c| c.done)
        .map(|c| c.end - c.start + 1)
        .sum();
    let done_bytes = Arc::new(AtomicU64::new(already_done));
    let last_reported = Arc::new(AtomicU64::new(already_done));
    progress_cb(already_done, total);

    let pending: Vec<ChunkState> = checkpoint
        .chunks
        .iter()
        .filter(|c| !c.done)
        .cloned()
        .collect();
    if pending.is_empty() {
        return Ok((total, total));
    }

    let cancelled = Arc::new(AtomicBool::new(false));
    let cancel_flag = cancelled.clone();
    let cancel_watcher = tokio::spawn(async move {
        let _ = cancel_rx.await;
        cancel_flag.store(true, Ordering::SeqCst);
    });

    let cp_shared = Arc::new(Mutex::new(checkpoint));
    let meta_buf = Arc::new(meta.to_path_buf());
    let part_buf = Arc::new(part.to_path_buf());
    let url_arc = Arc::new(url.to_string());
    let headers_arc = Arc::new(headers.clone());

    let results: Vec<Result<(), String>> = futures_util::stream::iter(pending)
        .map(|chunk| {
            let client = client.clone();
            let url = url_arc.clone();
            let headers = headers_arc.clone();
            let part_path = part_buf.clone();
            let meta_path = meta_buf.clone();
            let cp = cp_shared.clone();
            let done_bytes = done_bytes.clone();
            let last_reported = last_reported.clone();
            let cancelled = cancelled.clone();
            let progress_cb = progress_cb.clone();
            async move {
                fetch_chunk_to_part(
                    &client,
                    &url,
                    &headers,
                    &part_path,
                    &chunk,
                    total,
                    &done_bytes,
                    &last_reported,
                    &cancelled,
                    &progress_cb,
                )
                .await?;
                let snapshot = {
                    let mut guard = cp.lock();
                    if let Some(slot) = guard.chunks.iter_mut().find(|c| c.index == chunk.index) {
                        slot.done = true;
                    }
                    guard.clone()
                };
                let _ = save_checkpoint(&meta_path, &snapshot);
                Ok(())
            }
        })
        .buffer_unordered(workers)
        .collect()
        .await;

    cancel_watcher.abort();

    for res in results {
        res?;
    }
    if cancelled.load(Ordering::SeqCst) {
        return Err("cancelled".into());
    }
    Ok((done_bytes.load(Ordering::Relaxed).max(total), total))
}

#[allow(clippy::too_many_arguments)]
async fn fetch_chunk_to_part(
    client: &Client,
    url: &str,
    headers: &BTreeMap<String, String>,
    part_path: &Path,
    chunk: &ChunkState,
    total: u64,
    done_bytes: &AtomicU64,
    last_reported: &AtomicU64,
    cancelled: &AtomicBool,
    progress_cb: &Arc<dyn Fn(u64, u64) + Send + Sync>,
) -> Result<(), String> {
    if cancelled.load(Ordering::SeqCst) {
        return Err("cancelled".into());
    }
    let expected = chunk.end - chunk.start + 1;
    let range_val = format!("bytes={}-{}", chunk.start, chunk.end);
    let mut req = client.get(url).header(RANGE, range_val);
    for (k, v) in headers {
        req = req.header(k.as_str(), v.as_str());
    }
    let resp = req
        .send()
        .await
        .map_err(|e| format!("chunk {} http failed: {e}", chunk.index))?;
    if resp.status() != StatusCode::PARTIAL_CONTENT && !resp.status().is_success() {
        return Err(format!(
            "chunk {} HTTP {}",
            chunk.index,
            resp.status().as_u16()
        ));
    }

    let mut file = OpenOptions::new()
        .write(true)
        .open(part_path)
        .map_err(|e| format!("chunk {} open part failed: {e}", chunk.index))?;
    file.seek(SeekFrom::Start(chunk.start))
        .map_err(|e| format!("chunk {} seek failed: {e}", chunk.index))?;

    let mut stream = resp.bytes_stream();
    let mut written: u64 = 0;
    while let Some(item) = stream.next().await {
        if cancelled.load(Ordering::SeqCst) {
            return Err("cancelled".into());
        }
        let bytes = item.map_err(|e| format!("chunk {} stream read failed: {e}", chunk.index))?;
        let remaining = expected.saturating_sub(written) as usize;
        if remaining == 0 {
            break;
        }
        let slice = &bytes[..bytes.len().min(remaining)];
        file.write_all(slice)
            .map_err(|e| format!("chunk {} disk write failed: {e}", chunk.index))?;
        written += slice.len() as u64;
        let cur = done_bytes.fetch_add(slice.len() as u64, Ordering::Relaxed) + slice.len() as u64;
        let prev = last_reported.load(Ordering::Relaxed);
        if cur.saturating_sub(prev) >= PROGRESS_STEP_BYTES
            && last_reported
                .compare_exchange(prev, cur, Ordering::Relaxed, Ordering::Relaxed)
                .is_ok()
        {
            progress_cb(cur, total);
        }
    }
    file.flush()
        .map_err(|e| format!("chunk {} flush failed: {e}", chunk.index))?;
    if written != expected {
        return Err(format!(
            "chunk {} short read: got {} want {}",
            chunk.index, written, expected
        ));
    }
    Ok(())
}

async fn download_single_stream(
    client: &Client,
    url: &str,
    part: &Path,
    info: &ProbeInfo,
    headers: &BTreeMap<String, String>,
    mut cancel_rx: oneshot::Receiver<()>,
    progress_cb: Arc<dyn Fn(u64, u64) + Send + Sync>,
) -> Result<(u64, u64), String> {
    let existing = if info.accepts_ranges {
        tokio::fs::metadata(part).await.map(|m| m.len()).unwrap_or(0)
    } else {
        0
    };

    let mut req = client.get(url);
    for (k, v) in headers {
        req = req.header(k.as_str(), v.as_str());
    }
    if existing > 0 && (info.total_bytes == 0 || existing < info.total_bytes) {
        req = req.header(RANGE, format!("bytes={existing}-"));
    }

    let resp = tokio::select! {
        _ = &mut cancel_rx => return Err("cancelled".into()),
        r = req.send() => r.map_err(|e| format!("http failed: {e}"))?,
    };
    if !resp.status().is_success() {
        return Err(format!("HTTP {}", resp.status().as_u16()));
    }

    let resumed = resp.status() == StatusCode::PARTIAL_CONTENT && existing > 0;
    let total = if resumed {
        info.total_bytes
            .max(existing + resp.content_length().unwrap_or(0))
    } else {
        resp.content_length().unwrap_or(info.total_bytes)
    };

    let mut file = if resumed {
        tokio::fs::OpenOptions::new()
            .append(true)
            .open(part)
            .await
            .map_err(|e| format!("open part for resume failed: {e}"))?
    } else {
        tokio::fs::File::create(part)
            .await
            .map_err(|e| format!("create part failed: {e}"))?
    };

    let mut done: u64 = if resumed { existing } else { 0 };
    let mut last_report: u64 = done;
    progress_cb(done, total);

    let mut stream = resp.bytes_stream();
    loop {
        let chunk_opt = tokio::select! {
            _ = &mut cancel_rx => return Err("cancelled".into()),
            next = stream.next() => next,
        };
        let Some(chunk_res) = chunk_opt else {
            break;
        };
        let chunk = chunk_res.map_err(|e| format!("stream read failed: {e}"))?;
        file.write_all(&chunk)
            .await
            .map_err(|e| format!("disk write failed: {e}"))?;
        done += chunk.len() as u64;
        if done.saturating_sub(last_report) >= PROGRESS_STEP_BYTES {
            last_report = done;
            progress_cb(done, total);
        }
    }
    file.flush()
        .await
        .map_err(|e| format!("disk flush failed: {e}"))?;
    Ok((done, total.max(done)))
}

fn build_checkpoint(url: &str, total: u64, etag: &str, workers: usize) -> DownloadCheckpoint {
    // Split into up to `workers * 2` chunks (at least 512 KiB per chunk when large) so resume granularity is fine.
    let target_chunks = (workers * 2).clamp(2, 16) as u64;
    let chunk_size = total.div_ceil(target_chunks).max(1);
    let mut chunks = Vec::new();
    let mut start = 0u64;
    let mut idx = 0usize;
    while start < total {
        let end = (start + chunk_size - 1).min(total - 1);
        chunks.push(ChunkState {
            index: idx,
            start,
            end,
            done: false,
        });
        start = end + 1;
        idx += 1;
    }
    DownloadCheckpoint {
        url: url.to_string(),
        total_bytes: total,
        etag: etag.to_string(),
        chunks,
    }
}

fn load_compatible_checkpoint(
    meta: &Path,
    part: &Path,
    url: &str,
    total: u64,
    etag: &str,
) -> Option<DownloadCheckpoint> {
    let part_len = std::fs::metadata(part).ok()?.len();
    if part_len != total {
        return None;
    }
    let bytes = std::fs::read(meta).ok()?;
    let cp: DownloadCheckpoint = serde_json::from_slice(&bytes).ok()?;
    if cp.url != url || cp.total_bytes != total {
        return None;
    }
    if !etag.is_empty() && !cp.etag.is_empty() && cp.etag != etag {
        return None;
    }
    if cp.chunks.is_empty() {
        return None;
    }
    Some(cp)
}

fn save_checkpoint(meta: &Path, cp: &DownloadCheckpoint) -> Result<(), String> {
    let bytes = serde_json::to_vec(cp).map_err(|e| format!("encode checkpoint: {e}"))?;
    let tmp = meta.with_extension("tmp");
    std::fs::write(&tmp, &bytes).map_err(|e| format!("write checkpoint: {e}"))?;
    if meta.exists() {
        let _ = std::fs::remove_file(meta);
    }
    std::fs::rename(&tmp, meta).map_err(|e| format!("rename checkpoint: {e}"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::extract::State;
    use axum::http::{HeaderMap, HeaderValue};
    use axum::response::IntoResponse;
    use axum::routing::get;
    use axum::Router;
    use sha2::{Digest, Sha256};
    use tokio::net::TcpListener;

    #[derive(Clone)]
    struct TestRangeState {
        payload: Arc<Vec<u8>>,
        range_hits: Arc<AtomicU64>,
    }

    async fn range_handler(
        State(st): State<TestRangeState>,
        headers: HeaderMap,
    ) -> impl IntoResponse {
        let total = st.payload.len();
        let mut resp_headers = HeaderMap::new();
        resp_headers.insert(ACCEPT_RANGES, HeaderValue::from_static("bytes"));
        resp_headers.insert(ETAG, HeaderValue::from_static("\"xo-v5-test\""));

        if let Some(raw) = headers.get(RANGE).and_then(|v| v.to_str().ok()) {
            if let Some(spec) = raw.strip_prefix("bytes=") {
                let (s_str, e_str) = spec.split_once('-').unwrap_or(("0", ""));
                let start: usize = s_str.parse().unwrap_or(0);
                let end: usize = if e_str.is_empty() {
                    total.saturating_sub(1)
                } else {
                    e_str.parse().unwrap_or(total.saturating_sub(1)).min(total - 1)
                };
                if start <= end && end < total {
                    st.range_hits.fetch_add(1, Ordering::Relaxed);
                    let slice = st.payload[start..=end].to_vec();
                    resp_headers.insert(
                        CONTENT_RANGE,
                        HeaderValue::from_str(&format!("bytes {start}-{end}/{total}")).unwrap(),
                    );
                    resp_headers.insert(
                        CONTENT_LENGTH,
                        HeaderValue::from_str(&slice.len().to_string()).unwrap(),
                    );
                    return (StatusCode::PARTIAL_CONTENT, resp_headers, slice);
                }
            }
        }
        resp_headers.insert(
            CONTENT_LENGTH,
            HeaderValue::from_str(&total.to_string()).unwrap(),
        );
        (StatusCode::OK, resp_headers, (*st.payload).clone())
    }

    #[tokio::test]
    async fn parallel_range_download_and_checkpoint_resume_match_sha256() {
        let mut payload = vec![0u8; 512 * 1024]; // 512 KiB deterministic data
        for (i, b) in payload.iter_mut().enumerate() {
            *b = ((i.wrapping_mul(31) ^ (i >> 7)) & 0xFF) as u8;
        }
        let expected_hash = Sha256::digest(&payload);

        let range_hits = Arc::new(AtomicU64::new(0));
        let st = TestRangeState {
            payload: Arc::new(payload.clone()),
            range_hits: range_hits.clone(),
        };
        let app = Router::new()
            .route("/file.bin", get(range_handler).head(range_handler))
            .with_state(st);
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        tokio::spawn(async move {
            let _ = axum::serve(listener, app).await;
        });

        let url = format!("http://{addr}/file.bin");
        let client = Client::new();
        let dir = std::env::temp_dir().join(format!("xo_dl_test_{}", uuid::Uuid::new_v4().simple()));
        let dst1 = dir.join("parallel.mp4");

        // 1. Fresh 4-worker parallel download.
        let (_tx1, rx1) = oneshot::channel();
        let (done, total) = download_file_resumable(
            &client,
            &url,
            &dst1,
            DownloadOptions {
                workers: 4,
                min_split_bytes: 64 * 1024,
                headers: BTreeMap::new(),
            },
            rx1,
            |_, _| {},
        )
        .await
        .expect("parallel download should succeed");
        assert_eq!(done, payload.len() as u64);
        assert_eq!(total, payload.len() as u64);
        assert!(range_hits.load(Ordering::Relaxed) >= 4, "expected parallel ranged requests");
        let got1 = std::fs::read(&dst1).unwrap();
        assert_eq!(Sha256::digest(&got1), expected_hash);

        // 2. Simulate interrupted download where first 4 chunks are already completed in `.part` + `.xo.json`.
        let dst2 = dir.join("resumed.mp4");
        let part2 = part_path_for(&dst2);
        let meta2 = meta_path_for(&part2);
        let mut cp = build_checkpoint(&url, payload.len() as u64, "\"xo-v5-test\"", 4);
        let mut partial = vec![0u8; payload.len()];
        for c in cp.chunks.iter_mut().take(4) {
            partial[c.start as usize..=c.end as usize]
                .copy_from_slice(&payload[c.start as usize..=c.end as usize]);
            c.done = true;
        }
        std::fs::write(&part2, &partial).unwrap();
        save_checkpoint(&meta2, &cp).unwrap();

        let hits_before_resume = range_hits.load(Ordering::Relaxed);
        let (_tx2, rx2) = oneshot::channel();
        let (done2, _) = download_file_resumable(
            &client,
            &url,
            &dst2,
            DownloadOptions {
                workers: 4,
                min_split_bytes: 64 * 1024,
                headers: BTreeMap::new(),
            },
            rx2,
            |_, _| {},
        )
        .await
        .expect("resumed download should succeed");
        assert_eq!(done2, payload.len() as u64);
        let hits_during_resume = range_hits.load(Ordering::Relaxed) - hits_before_resume;
        assert_eq!(
            hits_during_resume as usize,
            cp.chunks.len() - 4,
            "resume should skip already-completed chunks"
        );
        let got2 = std::fs::read(&dst2).unwrap();
        assert_eq!(Sha256::digest(&got2), expected_hash);
        assert!(!meta2.exists(), "checkpoint metadata should be cleaned after rename");

        let _ = std::fs::remove_dir_all(&dir);
    }
}
