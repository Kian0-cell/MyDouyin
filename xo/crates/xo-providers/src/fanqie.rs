//! Native Rust Fanqie Novel provider (`fanqie`):
//! - Book store feed (`recommend`, `rank`, `shelf`), search (`novel.snssdk.com`)
//! - Book detail & full chapter directory (`fanqienovel.com/api/reader/directory/detail`)
//! - Clean HTML-to-text chapter reader (`chapter(book_id, chapter_id)`) + reading progress sync in `XoStorage`

use std::collections::BTreeMap;
use std::sync::Arc;

use async_trait::async_trait;
use chrono::Utc;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use xo_media::MediaProxy;
use xo_protocol::{
    ApiError, ChannelTab, DetailResponse, Episode, FeedPage, HubItem, InteractRequest,
    InteractResponse, MediaCard, Mode, ModeInfo, Route, SearchResponse, SuggestResponse,
};
use xo_storage::XoStorage;

use crate::{tab, ModeProvider, ProviderResult};

const FQ_WEB_BASE: &str = "https://fanqienovel.com";
const FQ_SEARCH_BASE: &str = "https://novel.snssdk.com";

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ChapterContent {
    pub book_id: String,
    pub chapter_id: String,
    pub title: String,
    pub content: String,
    pub paragraphs: Vec<String>,
    pub word_count: usize,
    pub next_chapter_id: Option<String>,
    pub prev_chapter_id: Option<String>,
}

pub struct FanqieProvider {
    media: Arc<MediaProxy>,
    storage: Arc<XoStorage>,
}

impl FanqieProvider {
    pub fn new(media: Arc<MediaProxy>, storage: Arc<XoStorage>) -> Self {
        Self { media, storage }
    }

    fn cookie_header(&self) -> Option<String> {
        self.storage
            .vault
            .get(&Mode::Fanqie)
            .map(|s| s.cookie_header)
            .filter(|c| !c.trim().is_empty())
    }

    async fn get_json(&self, url: &str) -> ProviderResult<Value> {
        let mut req = self
            .media
            .client()
            .get(url)
            .header("Referer", format!("{FQ_WEB_BASE}/"));
        if let Some(c) = self.cookie_header() {
            req = req.header("Cookie", c);
        }
        let resp = req
            .send()
            .await
            .map_err(|e| ApiError::upstream(format!("fanqie request failed: {e}")))?;
        resp.json::<Value>()
            .await
            .map_err(|e| ApiError::upstream(format!("fanqie json decode failed: {e}")))
    }

    /// Reads one chapter's clean paragraph text for the reader UI.
    pub async fn read_chapter(
        &self,
        book_id: &str,
        chapter_id: &str,
    ) -> ProviderResult<ChapterContent> {
        let url = format!("{FQ_WEB_BASE}/api/reader/full?itemId={chapter_id}");
        let v = self.get_json(&url).await?;
        let data = &v["data"]["chapterData"];
        let raw_html = data["content"]
            .as_str()
            .or_else(|| v["data"]["content"].as_str())
            .unwrap_or("");
        let title = data["title"]
            .as_str()
            .or_else(|| v["data"]["title"].as_str())
            .unwrap_or("")
            .to_string();
        let paragraphs = extract_clean_paragraphs(raw_html);
        let content = paragraphs.join("\n\n");
        let word_count = content.chars().filter(|c| !c.is_whitespace()).count();
        Ok(ChapterContent {
            book_id: book_id.to_string(),
            chapter_id: chapter_id.to_string(),
            title,
            content,
            paragraphs,
            word_count,
            next_chapter_id: data["nextItemId"].as_str().filter(|s| !s.is_empty()).map(str::to_string),
            prev_chapter_id: data["preItemId"].as_str().filter(|s| !s.is_empty()).map(str::to_string),
        })
    }
}

#[async_trait]
impl ModeProvider for FanqieProvider {
    fn mode(&self) -> Mode {
        Mode::Fanqie
    }

    fn info(&self, signed_in: bool) -> ModeInfo {
        ModeInfo {
            id: Mode::Fanqie,
            name: "番茄".into(),
            label: "番茄小说".into(),
            group: Some("read".into()),
            accent_color: "#fa6400".into(),
            is_vertical: false,
            ready: true,
            signed_in,
            needs_login: false,
            needs_proxy: false,
            capabilities: vec![
                "feed".into(),
                "search".into(),
                "detail".into(),
                "reader".into(),
            ],
            icon_url: None,
            is_plugin: false,
        }
    }

    fn channels(&self) -> Vec<ChannelTab> {
        vec![
            tab("recommend", "推荐书城", "grid"),
            tab("rank", "巅峰榜", "grid"),
            tab("shelf", "书架", "grid"),
        ]
    }

    async fn feed(
        &self,
        channel: &str,
        cursor: &str,
        _filters: &BTreeMap<String, String>,
    ) -> ProviderResult<FeedPage> {
        if channel == "shelf" {
            let items: Vec<MediaCard> = self
                .storage
                .list_bookmarks(Some(&Mode::Fanqie))
                .into_iter()
                .map(|b| MediaCard {
                    source: Mode::Fanqie,
                    id: b.id,
                    title: b.title,
                    author: b.author,
                    cover: b.cover,
                    aspect: "3:4".into(),
                    episode: b.episode,
                    watched_at: Some(b.updated_at),
                    ..Default::default()
                })
                .collect();
            return Ok(FeedPage {
                items,
                has_more: false,
                ..Default::default()
            });
        }

        let offset: u32 = cursor.parse().unwrap_or(0);
        let url = format!(
            "{FQ_WEB_BASE}/api/author/library/book_list/v0/?page_count=18&page_index={}&gender=-1&category_id=-1&creation_status=-1&word_count=-1&sort={}",
            offset,
            if channel == "rank" { 0 } else { 1 }
        );
        let v = self.get_json(&url).await?;
        let mut items = Vec::new();
        if let Some(arr) = v["data"]["book_list"].as_array() {
            for b in arr {
                if let Some(card) = parse_fanqie_book(b) {
                    items.push(card);
                }
            }
        }
        Ok(FeedPage {
            has_more: !items.is_empty(),
            next_cursor: (offset + 1).to_string(),
            items,
            ..Default::default()
        })
    }

    async fn detail(&self, id: &str) -> ProviderResult<DetailResponse> {
        let url = format!("{FQ_WEB_BASE}/api/reader/directory/detail?bookId={id}");
        let v = self.get_json(&url).await?;
        let data = &v["data"];
        let book_data = &data["bookInfo"];
        let title = book_data["bookName"]
            .as_str()
            .unwrap_or(&format!("番茄小说 {id}"))
            .to_string();
        let author = book_data["author"].as_str().unwrap_or("").to_string();
        let cover = book_data["thumbUri"].as_str().unwrap_or("").to_string();
        let desc = book_data["abstract"].as_str().unwrap_or("").to_string();

        let mut episodes = Vec::new();
        if let Some(chapters) = data["chapterListWithVolume"].as_array() {
            let mut idx = 1i32;
            for vol in chapters {
                if let Some(list) = vol.as_array() {
                    for ch in list {
                        let cid = ch["itemId"].as_str().unwrap_or("").to_string();
                        if cid.is_empty() {
                            continue;
                        }
                        let ch_title = ch["title"]
                            .as_str()
                            .unwrap_or(&format!("第 {idx} 章"))
                            .to_string();
                        episodes.push(Episode {
                            index: idx,
                            id: cid,
                            title: ch_title,
                            ..Default::default()
                        });
                        idx += 1;
                    }
                }
            }
        }

        let resume = self
            .storage
            .list_history(Some(&Mode::Fanqie), None)
            .into_iter()
            .find(|h| h.id == id);

        Ok(DetailResponse {
            card: MediaCard {
                source: Mode::Fanqie,
                id: id.to_string(),
                title,
                author,
                cover,
                aspect: "3:4".into(),
                total_episodes: episodes.len() as i32,
                ..Default::default()
            },
            description: desc,
            routes: vec![Route {
                id: "toc".into(),
                name: "目录".into(),
                episodes,
            }],
            resume_route_id: "toc".into(),
            resume_episode_index: resume.as_ref().map(|r| r.episode).unwrap_or(1),
            resume_position_sec: resume.as_ref().map(|r| r.position_sec).unwrap_or(0),
            can_collect: true,
            ..Default::default()
        })
    }

    async fn search(&self, query: &str, cursor: &str) -> ProviderResult<SearchResponse> {
        let q = query.trim();
        let offset: u32 = cursor.parse().unwrap_or(0);
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!(
            "{FQ_SEARCH_BASE}/api/news/feed/v1/?aid=1967&query={enc}&offset={offset}&count=20&tab_type=3"
        );
        let v = self.get_json(&url).await?;
        let mut items = Vec::new();
        if let Some(tabs) = v["search_tabs"].as_array() {
            for t in tabs {
                if let Some(arr) = t["data"].as_array() {
                    for entry in arr {
                        if let Some(b) = entry["book_data"][0].as_object() {
                            if let Some(card) = parse_fanqie_book(&Value::Object(b.clone())) {
                                items.push(card);
                            }
                        }
                    }
                }
            }
        }
        Ok(SearchResponse {
            query: q.to_string(),
            has_more: !items.is_empty(),
            next_cursor: (offset + items.len() as u32).to_string(),
            items,
            recent: Vec::new(),
        })
    }

    async fn suggest(&self, query: &str) -> ProviderResult<SuggestResponse> {
        let q = query.trim();
        if q.is_empty() {
            return Ok(SuggestResponse::default());
        }
        let enc: String = url::form_urlencoded::byte_serialize(q.as_bytes()).collect();
        let url = format!("{FQ_WEB_BASE}/api/author/search/sug/v0/?query={enc}");
        let mut words = Vec::new();
        if let Ok(v) = self.get_json(&url).await {
            if let Some(arr) = v["data"]["sug_list"]
                .as_array()
                .or_else(|| v["data"]["list"].as_array())
            {
                for item in arr {
                    if let Some(w) = item["word"]
                        .as_str()
                        .or_else(|| item["book_name"].as_str())
                        .or_else(|| item.as_str())
                    {
                        if !w.trim().is_empty() {
                            words.push(w.trim().to_string());
                        }
                    }
                }
            }
        }
        Ok(SuggestResponse {
            query: q.to_string(),
            words,
        })
    }

    async fn interact(&self, req: &InteractRequest) -> ProviderResult<InteractResponse> {
        let action = req.action.trim().to_ascii_lowercase();
        match action.as_str() {
            "collect" => {
                self.storage
                    .upsert_bookmark(HubItem {
                        source: Mode::Fanqie,
                        id: req.id.clone(),
                        title: req.target_id.clone(),
                        updated_at: Utc::now(),
                        ..Default::default()
                    })
                    .map_err(|e| ApiError::internal(e.to_string()))?;
                Ok(InteractResponse {
                    ok: true,
                    action,
                    message: "已加入番茄书架".into(),
                })
            }
            "uncollect" => {
                self.storage
                    .delete_bookmark(&Mode::Fanqie, &req.id)
                    .map_err(|e| ApiError::internal(e.to_string()))?;
                Ok(InteractResponse {
                    ok: true,
                    action,
                    message: "已移出番茄书架".into(),
                })
            }
            other => Err(ApiError::bad_request(format!(
                "unsupported fanqie interact action '{other}'"
            ))),
        }
    }

    async fn chapter(
        &self,
        book_id: &str,
        chapter_id: &str,
    ) -> ProviderResult<serde_json::Value> {
        let ch = self.read_chapter(book_id, chapter_id).await?;
        serde_json::to_value(ch).map_err(|e| ApiError::internal(e.to_string()))
    }
}

fn parse_fanqie_book(b: &Value) -> Option<MediaCard> {
    let id = b["book_id"]
        .as_str()
        .or_else(|| b["bookId"].as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())?
        .to_string();
    let title = b["book_name"]
        .as_str()
        .or_else(|| b["bookName"].as_str())
        .unwrap_or("")
        .trim()
        .to_string();
    if title.is_empty() {
        return None;
    }
    let author = b["author"].as_str().unwrap_or("").to_string();
    let cover = b["thumb_url"]
        .as_str()
        .or_else(|| b["thumbUri"].as_str())
        .unwrap_or("")
        .to_string();
    let subtitle = b["abstract"]
        .as_str()
        .or_else(|| b["category"].as_str())
        .unwrap_or("")
        .to_string();
    Some(MediaCard {
        source: Mode::Fanqie,
        id,
        title,
        subtitle,
        author,
        cover,
        aspect: "3:4".into(),
        badge: b["category"].as_str().unwrap_or("小说").to_string(),
        score: b["score"].as_str().unwrap_or("").to_string(),
        ..Default::default()
    })
}

/// Strips HTML tags from Fanqie chapter markup and yields clean paragraphs.
pub fn extract_clean_paragraphs(raw_html: &str) -> Vec<String> {
    let normalized = raw_html
        .replace("</p>", "\n")
        .replace("<br/>", "\n")
        .replace("<br />", "\n")
        .replace("<br>", "\n")
        .replace("</div>", "\n");
    let mut plain = String::with_capacity(normalized.len());
    let mut in_tag = false;
    for ch in normalized.chars() {
        match ch {
            '<' => in_tag = true,
            '>' => in_tag = false,
            _ if !in_tag => plain.push(ch),
            _ => {}
        }
    }
    let decoded = plain
        .replace("&nbsp;", " ")
        .replace("&amp;", "&")
        .replace("&lt;", "<")
        .replace("&gt;", ">")
        .replace("&quot;", "\"");
    decoded
        .lines()
        .map(str::trim)
        .filter(|l| !l.is_empty())
        .map(str::to_string)
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn extracts_clean_novel_paragraphs_from_html() {
        let html = "<article><p>第一章 破晓</p><p>风起于青萍之末，&nbsp;Rust 内核冷启动仅 5 毫秒。</p><p></p><p>第二段继续前行。</p></article>";
        let paras = extract_clean_paragraphs(html);
        assert_eq!(paras.len(), 3);
        assert_eq!(paras[0], "第一章 破晓");
        assert!(paras[1].contains("Rust 内核冷启动仅 5 毫秒"));
        assert_eq!(paras[2], "第二段继续前行。");
    }
}
