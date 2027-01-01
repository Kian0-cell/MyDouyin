//! `xo-storage` implements atomic persistence and an AES-256-GCM encrypted session vault
//! for the Xo Rust core:
//! - Encrypted cookie/session vault (`sessions.xo.enc`) with random 96-bit nonces
//! - Watch history (`history.json`) with resume positions
//! - Bookmarks (`bookmarks.json`)
//! - Recent search history (`search_recent.json`)
//! - Core settings (`settings.json`)
//! - Downloads ledger (`downloads.json`)

use std::collections::BTreeMap;
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};

use aes_gcm::aead::{Aead, KeyInit};
use aes_gcm::{Aes256Gcm, Key, Nonce};
use base64::Engine;
use chrono::Utc;
use parking_lot::{Mutex, RwLock};
use rand::RngCore;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::{Digest, Sha256};
use xo_protocol::{DownloadJob, HubItem, Mode};

const MAX_HISTORY_ITEMS: usize = 500;
const MAX_RECENT_SEARCHES: usize = 40;

#[derive(Debug, thiserror::Error)]
pub enum StorageError {
    #[error("io error: {0}")]
    Io(#[from] std::io::Error),
    #[error("json error: {0}")]
    Json(#[from] serde_json::Error),
    #[error("vault encryption/decryption failed")]
    Crypto,
}

pub type Result<T> = std::result::Result<T, StorageError>;

/// Encrypted session bundle for a single platform mode (cookies, tokens, account label).
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ModeSession {
    pub account: String,
    pub cookie_header: String,
    #[serde(default)]
    pub tokens: BTreeMap<String, String>,
    pub updated_at_unix: i64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
struct VaultEnvelope {
    version: u8,
    nonce_b64: String,
    ciphertext_b64: String,
}

/// Atomic file write using temp-file + rename so sudden crashes never corrupt state.
pub fn write_atomic(path: &Path, data: &[u8]) -> Result<()> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)?;
    }
    let tmp = path.with_extension(format!("tmp.{}", rand::random::<u32>()));
    {
        let mut f = fs::File::create(&tmp)?;
        f.write_all(data)?;
        f.sync_all()?;
    }
    if path.exists() {
        let _ = fs::remove_file(path);
    }
    fs::rename(&tmp, path)?;
    Ok(())
}

/// AES-256-GCM encrypted session store for all modes.
pub struct EncryptedVault {
    path: PathBuf,
    key: [u8; 32],
    sessions: RwLock<BTreeMap<String, ModeSession>>,
    flush_mu: Mutex<()>,
}

impl EncryptedVault {
    pub fn open(data_dir: &Path) -> Result<Self> {
        fs::create_dir_all(data_dir)?;
        let key_path = data_dir.join(".xo_vault.key");
        let key = load_or_create_key(&key_path)?;
        let vault_path = data_dir.join("sessions.xo.enc");

        let sessions = if vault_path.exists() {
            let raw = fs::read(&vault_path)?;
            decrypt_sessions(&key, &raw).unwrap_or_default()
        } else {
            BTreeMap::new()
        };

        Ok(Self {
            path: vault_path,
            key,
            sessions: RwLock::new(sessions),
            flush_mu: Mutex::new(()),
        })
    }

    pub fn get(&self, mode: &Mode) -> Option<ModeSession> {
        self.sessions.read().get(mode.as_str()).cloned()
    }

    pub fn set(&self, mode: &Mode, mut session: ModeSession) -> Result<()> {
        session.updated_at_unix = Utc::now().timestamp();
        {
            let mut guard = self.sessions.write();
            guard.insert(mode.as_str().to_string(), session);
        }
        self.flush()
    }

    pub fn remove(&self, mode: &Mode) -> Result<()> {
        {
            let mut guard = self.sessions.write();
            guard.remove(mode.as_str());
        }
        self.flush()
    }

    pub fn list_signed_in(&self) -> BTreeMap<String, ModeSession> {
        self.sessions.read().clone()
    }

    fn flush(&self) -> Result<()> {
        let _guard = self.flush_mu.lock();
        let snapshot = self.sessions.read().clone();
        let plain = serde_json::to_vec(&snapshot)?;
        let encrypted = encrypt_bytes(&self.key, &plain)?;
        write_atomic(&self.path, &encrypted)
    }
}

fn load_or_create_key(path: &Path) -> Result<[u8; 32]> {
    if path.exists() {
        let raw = fs::read_to_string(path)?;
        let decoded = hex::decode(raw.trim()).map_err(|_| StorageError::Crypto)?;
        if decoded.len() == 32 {
            let mut key = [0u8; 32];
            key.copy_from_slice(&decoded);
            return Ok(key);
        }
    }
    let mut seed = [0u8; 32];
    rand::thread_rng().fill_bytes(&mut seed);
    let mut hasher = Sha256::new();
    hasher.update(seed);
    hasher.update(b"xo-core-vault-v1");
    let digest = hasher.finalize();
    let mut key = [0u8; 32];
    key.copy_from_slice(&digest);
    write_atomic(path, hex::encode(key).as_bytes())?;
    Ok(key)
}

fn encrypt_bytes(key_bytes: &[u8; 32], plaintext: &[u8]) -> Result<Vec<u8>> {
    let cipher = Aes256Gcm::new(Key::<Aes256Gcm>::from_slice(key_bytes));
    let mut nonce_bytes = [0u8; 12];
    rand::thread_rng().fill_bytes(&mut nonce_bytes);
    let nonce = Nonce::from_slice(&nonce_bytes);
    let ciphertext = cipher
        .encrypt(nonce, plaintext)
        .map_err(|_| StorageError::Crypto)?;

    let env = VaultEnvelope {
        version: 1,
        nonce_b64: base64::engine::general_purpose::STANDARD.encode(nonce_bytes),
        ciphertext_b64: base64::engine::general_purpose::STANDARD.encode(ciphertext),
    };
    Ok(serde_json::to_vec_pretty(&env)?)
}

fn decrypt_sessions(
    key_bytes: &[u8; 32],
    raw: &[u8],
) -> Result<BTreeMap<String, ModeSession>> {
    let env: VaultEnvelope = serde_json::from_slice(raw)?;
    let nonce_bytes = base64::engine::general_purpose::STANDARD
        .decode(&env.nonce_b64)
        .map_err(|_| StorageError::Crypto)?;
    let ciphertext = base64::engine::general_purpose::STANDARD
        .decode(&env.ciphertext_b64)
        .map_err(|_| StorageError::Crypto)?;
    if nonce_bytes.len() != 12 {
        return Err(StorageError::Crypto);
    }
    let cipher = Aes256Gcm::new(Key::<Aes256Gcm>::from_slice(key_bytes));
    let plaintext = cipher
        .decrypt(Nonce::from_slice(&nonce_bytes), ciphertext.as_ref())
        .map_err(|_| StorageError::Crypto)?;
    Ok(serde_json::from_slice(&plaintext)?)
}

/// Unified local state repository for the Xo core.
pub struct XoStorage {
    data_dir: PathBuf,
    cache_dir: PathBuf,
    pub vault: EncryptedVault,
    settings: RwLock<BTreeMap<String, Value>>,
    history: RwLock<Vec<HubItem>>,
    bookmarks: RwLock<Vec<HubItem>>,
    recent_searches: RwLock<Vec<String>>,
    downloads: RwLock<Vec<DownloadJob>>,
}

impl XoStorage {
    pub fn open(data_dir: impl AsRef<Path>, cache_dir: impl AsRef<Path>) -> Result<Self> {
        let data_dir = data_dir.as_ref().to_path_buf();
        let cache_dir = cache_dir.as_ref().to_path_buf();
        fs::create_dir_all(&data_dir)?;
        fs::create_dir_all(&cache_dir)?;

        let vault = EncryptedVault::open(&data_dir)?;
        let settings = load_json_or_default(&data_dir.join("settings.json"));
        let history = load_json_or_default(&data_dir.join("history.json"));
        let bookmarks = load_json_or_default(&data_dir.join("bookmarks.json"));
        let recent_searches = load_json_or_default(&data_dir.join("search_recent.json"));
        let downloads = load_json_or_default(&data_dir.join("downloads.json"));

        Ok(Self {
            data_dir,
            cache_dir,
            vault,
            settings: RwLock::new(settings),
            history: RwLock::new(history),
            bookmarks: RwLock::new(bookmarks),
            recent_searches: RwLock::new(recent_searches),
            downloads: RwLock::new(downloads),
        })
    }

    pub fn data_dir(&self) -> &Path {
        &self.data_dir
    }

    pub fn cache_dir(&self) -> &Path {
        &self.cache_dir
    }

    // --- Settings ---

    pub fn get_settings(&self) -> BTreeMap<String, Value> {
        self.settings.read().clone()
    }

    pub fn update_settings(&self, patch: BTreeMap<String, Value>) -> Result<BTreeMap<String, Value>> {
        let merged = {
            let mut guard = self.settings.write();
            for (k, v) in patch {
                guard.insert(k, v);
            }
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("settings.json"),
            &serde_json::to_vec_pretty(&merged)?,
        )?;
        Ok(merged)
    }

    // --- Watch History ---

    pub fn list_history(&self, source: Option<&Mode>, query: Option<&str>) -> Vec<HubItem> {
        let q = query.map(|s| s.trim().to_lowercase()).unwrap_or_default();
        self.history
            .read()
            .iter()
            .filter(|it| source.map(|m| &it.source == m).unwrap_or(true))
            .filter(|it| {
                q.is_empty()
                    || it.title.to_lowercase().contains(&q)
                    || it.author.to_lowercase().contains(&q)
            })
            .cloned()
            .collect()
    }

    pub fn upsert_history(&self, mut item: HubItem) -> Result<()> {
        item.updated_at = Utc::now();
        let snapshot = {
            let mut guard = self.history.write();
            guard.retain(|x| !(x.source == item.source && x.id == item.id));
            guard.insert(0, item);
            if guard.len() > MAX_HISTORY_ITEMS {
                guard.truncate(MAX_HISTORY_ITEMS);
            }
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("history.json"),
            &serde_json::to_vec_pretty(&snapshot)?,
        )
    }

    pub fn delete_history(&self, source: Option<&Mode>, id: Option<&str>) -> Result<()> {
        let snapshot = {
            let mut guard = self.history.write();
            match (source, id) {
                (Some(m), Some(id)) => guard.retain(|x| !(&x.source == m && x.id == id)),
                (Some(m), None) => guard.retain(|x| &x.source != m),
                _ => guard.clear(),
            }
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("history.json"),
            &serde_json::to_vec_pretty(&snapshot)?,
        )
    }

    // --- Bookmarks ---

    pub fn list_bookmarks(&self, source: Option<&Mode>) -> Vec<HubItem> {
        self.bookmarks
            .read()
            .iter()
            .filter(|it| source.map(|m| &it.source == m).unwrap_or(true))
            .cloned()
            .collect()
    }

    pub fn upsert_bookmark(&self, mut item: HubItem) -> Result<()> {
        item.updated_at = Utc::now();
        let snapshot = {
            let mut guard = self.bookmarks.write();
            guard.retain(|x| !(x.source == item.source && x.id == item.id));
            guard.insert(0, item);
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("bookmarks.json"),
            &serde_json::to_vec_pretty(&snapshot)?,
        )
    }

    pub fn delete_bookmark(&self, source: &Mode, id: &str) -> Result<()> {
        let snapshot = {
            let mut guard = self.bookmarks.write();
            guard.retain(|x| !(&x.source == source && x.id == id));
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("bookmarks.json"),
            &serde_json::to_vec_pretty(&snapshot)?,
        )
    }

    // --- Recent Searches ---

    pub fn list_recent_searches(&self) -> Vec<String> {
        self.recent_searches.read().clone()
    }

    pub fn record_search(&self, query: &str) -> Result<()> {
        let q = query.trim();
        if q.is_empty() {
            return Ok(());
        }
        let snapshot = {
            let mut guard = self.recent_searches.write();
            guard.retain(|x| x != q);
            guard.insert(0, q.to_string());
            if guard.len() > MAX_RECENT_SEARCHES {
                guard.truncate(MAX_RECENT_SEARCHES);
            }
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("search_recent.json"),
            &serde_json::to_vec_pretty(&snapshot)?,
        )
    }

    pub fn forget_search(&self, query: Option<&str>) -> Result<()> {
        let snapshot = {
            let mut guard = self.recent_searches.write();
            match query {
                Some(q) if !q.trim().is_empty() => guard.retain(|x| x != q.trim()),
                _ => guard.clear(),
            }
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("search_recent.json"),
            &serde_json::to_vec_pretty(&snapshot)?,
        )
    }

    // --- Downloads ---

    pub fn downloads_dir(&self) -> PathBuf {
        self.data_dir.join("downloads")
    }

    pub fn list_downloads(&self) -> Vec<DownloadJob> {
        self.downloads.read().clone()
    }

    pub fn get_download(&self, id: &str) -> Option<DownloadJob> {
        self.downloads.read().iter().find(|j| j.id == id).cloned()
    }

    pub fn update_download_progress(&self, id: &str, bytes_done: u64, bytes_total: u64) {
        let mut guard = self.downloads.write();
        if let Some(existing) = guard.iter_mut().find(|j| j.id == id) {
            existing.bytes_done = bytes_done;
            if bytes_total > 0 {
                existing.bytes_total = bytes_total;
            }
            if existing.status == "queued" {
                existing.status = "downloading".into();
            }
        }
    }

    pub fn upsert_download(&self, job: DownloadJob) -> Result<()> {
        let snapshot = {
            let mut guard = self.downloads.write();
            if let Some(existing) = guard.iter_mut().find(|j| j.id == job.id) {
                *existing = job;
            } else {
                guard.insert(0, job);
            }
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("downloads.json"),
            &serde_json::to_vec_pretty(&snapshot)?,
        )
    }

    pub fn delete_download(&self, id: &str) -> Result<()> {
        let snapshot = {
            let mut guard = self.downloads.write();
            guard.retain(|j| j.id != id);
            guard.clone()
        };
        write_atomic(
            &self.data_dir.join("downloads.json"),
            &serde_json::to_vec_pretty(&snapshot)?,
        )
    }
}

fn load_json_or_default<T: serde::de::DeserializeOwned + Default>(path: &Path) -> T {
    fs::read(path)
        .ok()
        .and_then(|bytes| serde_json::from_slice(&bytes).ok())
        .unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_dir(tag: &str) -> PathBuf {
        let p = std::env::temp_dir().join(format!("xo_storage_test_{tag}_{}", rand::random::<u64>()));
        let _ = fs::remove_dir_all(&p);
        fs::create_dir_all(&p).unwrap();
        p
    }

    #[test]
    fn encrypted_vault_roundtrip_and_ciphertext_not_plaintext() {
        let dir = temp_dir("vault");
        let vault = EncryptedVault::open(&dir).unwrap();
        vault
            .set(
                &Mode::Douyin,
                ModeSession {
                    account: "Xiaoxi".into(),
                    cookie_header: "sessionid=super_secret_token_999".into(),
                    ..Default::default()
                },
            )
            .unwrap();

        let disk_raw = fs::read_to_string(dir.join("sessions.xo.enc")).unwrap();
        assert!(!disk_raw.contains("super_secret_token_999"));

        let reopened = EncryptedVault::open(&dir).unwrap();
        let got = reopened.get(&Mode::Douyin).expect("session should persist");
        assert_eq!(got.account, "Xiaoxi");
        assert_eq!(got.cookie_header, "sessionid=super_secret_token_999");

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn history_bookmarks_and_recent_searches_persist() {
        let dir = temp_dir("hub");
        let st = XoStorage::open(dir.join("data"), dir.join("cache")).unwrap();
        st.upsert_history(HubItem {
            source: Mode::Bili,
            id: "BV1test".into(),
            title: "Rust 内核测试".into(),
            author: "Xo".into(),
            position_sec: 42,
            duration_sec: 300,
            ..Default::default()
        })
        .unwrap();
        st.record_search("Rust").unwrap();
        st.record_search("XoDouyin").unwrap();

        let reopened = XoStorage::open(dir.join("data"), dir.join("cache")).unwrap();
        let hist = reopened.list_history(Some(&Mode::Bili), Some("内核"));
        assert_eq!(hist.len(), 1);
        assert_eq!(hist[0].position_sec, 42);
        assert_eq!(reopened.list_recent_searches(), vec!["XoDouyin", "Rust"]);

        let _ = fs::remove_dir_all(&dir);
    }
}
