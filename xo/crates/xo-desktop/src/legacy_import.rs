//! Seamless zero-relogin migration from existing Go desktop data directory (`%APPDATA%\Douyin`).
//!
//! Reads `cookies.json` (Douyin cookies) and persists updated cookies back to both
//! `xo-storage`'s encrypted vault and `cookies.json` so switching between Go and Rust
//! shells preserves active sessions transparently.

use std::collections::BTreeMap;
use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};
use xo_protocol::Mode;
use xo_storage::{ModeSession, XoStorage};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LegacyCookieEntry {
    pub name: String,
    pub value: String,
    #[serde(default)]
    pub domain: String,
    #[serde(default)]
    pub path: String,
    #[serde(default)]
    pub expires: f64,
}

/// Resolves the shared `Douyin` profile directory (`%APPDATA%\Douyin` on Windows).
pub fn legacy_douyin_dir() -> PathBuf {
    if let Ok(appdata) = std::env::var("APPDATA") {
        let p = PathBuf::from(appdata).join("Douyin");
        if p.exists() {
            return p;
        }
        let _ = std::fs::create_dir_all(&p);
        return p;
    }
    PathBuf::from(".").join("data")
}

/// Auto-imports Douyin cookies from `%APPDATA%\Douyin\cookies.json` into `xo-storage`
/// when the vault does not yet have a session (or has an empty cookie header).
pub fn import_legacy_douyin_cookies(storage: &XoStorage, douyin_dir: &Path) -> usize {
    let cookie_file = douyin_dir.join("cookies.json");
    let Ok(raw) = std::fs::read_to_string(&cookie_file) else {
        return 0;
    };
    let Ok(entries) = serde_json::from_str::<Vec<LegacyCookieEntry>>(&raw) else {
        return 0;
    };
    let now_sec = chrono::Utc::now().timestamp() as f64;
    let mut map: BTreeMap<String, String> = BTreeMap::new();
    for c in entries {
        let name = c.name.trim();
        let val = c.value.trim();
        if name.is_empty() || val.is_empty() {
            continue;
        }
        if c.expires > 0.0 && c.expires < now_sec {
            continue;
        }
        map.insert(name.to_string(), val.to_string());
    }
    if map.is_empty() {
        return 0;
    }
    let count = map.len();
    let header = map
        .iter()
        .map(|(k, v)| format!("{k}={v}"))
        .collect::<Vec<_>>()
        .join("; ");

    let mut tokens = BTreeMap::new();
    for key in ["msToken", "s_v_web_id", "ttwid", "sessionid", "sid_guard"] {
        if let Some(v) = map.get(key) {
            tokens.insert(key.to_string(), v.clone());
        }
    }

    let existing = storage.vault.get(&Mode::Douyin);
    let should_overwrite = match existing {
        None => true,
        Some(ref s) => s.cookie_header.trim().is_empty() || count > 5,
    };
    if should_overwrite {
        let sess = ModeSession {
            cookie_header: header,
            tokens,
            account: existing
                .as_ref()
                .map(|s| s.account.clone())
                .filter(|s| !s.is_empty())
                .unwrap_or_else(|| "抖音用户".into()),
            updated_at_unix: chrono::Utc::now().timestamp(),
        };
        let _ = storage.vault.set(&Mode::Douyin, sess);
    }
    count
}

/// Persists freshly captured WebView2 cookies to both `xo-storage` vault and `cookies.json`.
pub fn save_douyin_cookies(
    storage: &XoStorage,
    douyin_dir: &Path,
    cookies: &[LegacyCookieEntry],
) -> Result<usize, String> {
    let mut map: BTreeMap<String, String> = BTreeMap::new();
    for c in cookies {
        if !c.name.trim().is_empty() && !c.value.trim().is_empty() {
            map.insert(c.name.trim().to_string(), c.value.trim().to_string());
        }
    }
    if map.is_empty() {
        return Ok(0);
    }
    let header = map
        .iter()
        .map(|(k, v)| format!("{k}={v}"))
        .collect::<Vec<_>>()
        .join("; ");
    let mut tokens = BTreeMap::new();
    for key in ["msToken", "s_v_web_id", "ttwid", "sessionid", "sid_guard"] {
        if let Some(v) = map.get(key) {
            tokens.insert(key.to_string(), v.clone());
        }
    }
    let sess = ModeSession {
        cookie_header: header,
        tokens,
        account: "抖音已登录".into(),
        updated_at_unix: chrono::Utc::now().timestamp(),
    };
    storage
        .vault
        .set(&Mode::Douyin, sess)
        .map_err(|e| format!("vault save failed: {e}"))?;

    let _ = std::fs::create_dir_all(douyin_dir);
    if let Ok(json) = serde_json::to_string_pretty(cookies) {
        let _ = std::fs::write(douyin_dir.join("cookies.json"), json);
    }
    Ok(map.len())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn imports_and_saves_legacy_douyin_cookies_without_expired() {
        let tmp = std::env::temp_dir().join(format!("xo_desktop_cookie_test_{}", uuid::Uuid::new_v4()));
        let _ = std::fs::create_dir_all(&tmp);
        let data_dir = tmp.join("data");
        let cache_dir = tmp.join("cache");
        let storage = XoStorage::open(&data_dir, &cache_dir).expect("open storage");

        let sample = serde_json::json!([
            {"name":"sessionid","value":"abc123","domain":".douyin.com","path":"/","expires": 0},
            {"name":"msToken","value":"tok999","domain":".douyin.com","path":"/","expires": 4102444800.0},
            {"name":"stale","value":"old","domain":".douyin.com","path":"/","expires": 100.0}
        ]);
        std::fs::write(tmp.join("cookies.json"), sample.to_string()).unwrap();

        let count = import_legacy_douyin_cookies(&storage, &tmp);
        assert_eq!(count, 2);
        let sess = storage.vault.get(&Mode::Douyin).expect("douyin session imported");
        assert!(sess.cookie_header.contains("sessionid=abc123"));
        assert!(sess.cookie_header.contains("msToken=tok999"));
        assert!(!sess.cookie_header.contains("stale=old"));
        let _ = std::fs::remove_dir_all(&tmp);
    }
}
