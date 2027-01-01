(() => {
  const BOOT = window.__XO_BOOT__ || { token: "", apiBase: "" };
  const $ = (id) => document.getElementById(id);

  const state = {
    mode: "douyin",
    channel: "recommend",
    feed: [],
    index: -1,
    cursor: "1",
    loadingFeed: false,
    gridOpen: false,
    drawerMode: null, // null | 'comments' | 'live'
    danmakuOn: true,
    vodDanmaku: [],
    vodDanmakuIdx: 0,
    liveWs: null,
    liveFilter: "all",
    currentPlay: null,
    player: {
      active: false,
      playing: false,
      durationSec: 0,
      positionSec: 0,
      volume: 1.0,
      rate: 1.0,
      muted: false,
      loopOn: false,
      frameSeq: 0,
      width: 0,
      height: 0,
      fps: 0,
      resTag: "",
      config: null,
    },
    viewportCfg: { fitCover: false, rotation: 0, mirror: false },
    likedIds: new Set(),
    collectedIds: new Set(),
    followedAuthors: new Set(),
    pinned: false,
    theme: localStorage.getItem("xo_theme") || "light",
  };

  document.documentElement.setAttribute("data-theme", state.theme);

  // ===== Authenticated HTTP Helpers =====
  async function api(path, opts = {}) {
    const headers = Object.assign(
      { Authorization: `Bearer ${BOOT.token}` },
      opts.body && typeof opts.body === "string" ? { "Content-Type": "application/json" } : {},
      opts.headers || {}
    );
    const res = await fetch(`${BOOT.apiBase}${path}`, { ...opts, headers });
    if (!res.ok) {
      let msg = `HTTP ${res.status}`;
      try {
        const j = await res.json();
        msg = j.message || j.error || msg;
      } catch {}
      throw new Error(msg);
    }
    return res.json();
  }

  async function desktopPost(path, body = {}) {
    const res = await fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    return res.json();
  }

  function proxyImg(url) {
    if (!url) return "";
    if (url.startsWith("data:") || url.startsWith("/")) return url;
    return `/api/v1/image?url=${encodeURIComponent(url)}&token=${encodeURIComponent(BOOT.token)}`;
  }

  let toastTimer = null;
  function toast(msg, ms = 2200) {
    const el = $("toast");
    el.textContent = msg;
    el.classList.remove("hidden");
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add("hidden"), ms);
  }

  function fmtTime(sec) {
    sec = Math.max(0, Math.floor(sec || 0));
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
  }

  function fmtCount(n) {
    n = Number(n || 0);
    if (n >= 10000) return `${(n / 10000).toFixed(1)}万`;
    return String(n);
  }

  // ===== DirectComposition Zero-Copy Video Viewport Sync =====
  function syncViewport() {
    const hole = $("video-hole");
    const r = hole.getBoundingClientRect();
    const dpr = window.devicePixelRatio || 1;
    const modalVisible = !$("modal-overlay").classList.contains("hidden");
    const visible = !state.gridOpen && !modalVisible && r.width > 10 && r.height > 10;
    desktopPost("/desktop/player/viewport", {
      x: Math.round(r.left * dpr),
      y: Math.round(r.top * dpr),
      width: Math.round(r.width * dpr),
      height: Math.round(r.height * dpr),
      fitCover: state.viewportCfg.fitCover,
      rotation: state.viewportCfg.rotation,
      mirror: state.viewportCfg.mirror,
      visible,
    }).catch(() => {});
  }

  new ResizeObserver(() => syncViewport()).observe($("video-hole"));
  window.addEventListener("resize", syncViewport);

  // ===== Scrolling Danmaku Engine =====
  let dmLane = 0;
  function spawnDanmaku(text, mine = false) {
    if (!state.danmakuOn || !text) return;
    const layer = $("danmaku-layer");
    const el = document.createElement("div");
    el.className = mine ? "dm-item mine" : "dm-item";
    el.textContent = text;
    const maxLanes = Math.max(3, Math.floor(layer.clientHeight / 32));
    const lane = dmLane % maxLanes;
    dmLane++;
    el.style.top = `${lane * 30 + 4}px`;
    el.style.animationDuration = `${7.5 + (lane % 3) * 1.2}s`;
    layer.appendChild(el);
    el.addEventListener("animationend", () => el.remove());
  }

  function clearDanmaku() {
    $("danmaku-layer").innerHTML = "";
    state.vodDanmaku = [];
    state.vodDanmakuIdx = 0;
  }

  // ===== Feed & Playback Core =====
  async function loadFeed(channel = state.channel, reset = true) {
    if (state.loadingFeed) return;
    state.loadingFeed = true;
    state.channel = channel;
    if (reset) {
      state.cursor = channel === "live" || channel === "follow" || channel === "mine" ? "0" : "1";
      state.feed = [];
      state.index = -1;
      showCenterStatus("正在加载内容…", "", true, false);
    }
    try {
      const page = await api(
        `/api/v1/modes/${encodeURIComponent(state.mode)}/feed?channel=${encodeURIComponent(channel)}&cursor=${encodeURIComponent(state.cursor)}`
      );
      const items = page.items || [];
      state.cursor = page.nextCursor || String(Number(state.cursor || 1) + 1);
      state.feed.push(...items);

      if (channel === "featured" || channel === "live" || channel === "mine" || state.mode !== "douyin") {
        openGrid(channelLabel(channel), state.feed);
        hideCenterStatus();
      } else if (reset) {
        closeGrid();
        if (state.feed.length > 0) {
          await playFeedIndex(0);
        } else {
          showCenterStatus(
            "未获取到抖音推荐流",
            "请点击右上角「登录」同步抖音账号，或点击 📂 直接打开本地 4K 视频测试",
            false,
            true
          );
        }
      }
    } catch (err) {
      showCenterStatus("加载失败", String(err.message || err), false, true);
    } finally {
      state.loadingFeed = false;
    }
  }

  function channelLabel(ch) {
    const map = {
      recommend: "抖音 · 推荐",
      featured: "抖音 · 精选瀑布流",
      follow: "抖音 · 关注",
      live: "抖音 · 热门直播间",
      mine: "抖音 · 我的喜欢",
    };
    if (state.mode === "live") return "聚合直播（B站 / 斗鱼 / 虎牙）";
    if (state.mode === "bili") return "Bilibili 推荐";
    return map[ch] || "XoDouyin";
  }

  async function playFeedIndex(idx, quality = "") {
    if (idx < 0 || idx >= state.feed.length) return;
    state.index = idx;
    const card = state.feed[idx];
    await playCard(card, quality);

    // Preload next video in background for instant swipe!
    if (idx + 1 < state.feed.length) {
      const nextCard = state.feed[idx + 1];
      if (!nextCard.isLive) {
        preloadCard(nextCard);
      }
    } else if (!state.loadingFeed && state.channel === "recommend") {
      loadFeed(state.channel, false);
    }
  }

  async function preloadCard(card) {
    try {
      const sess = await api("/api/v1/play", {
        method: "POST",
        body: JSON.stringify({
          source: card.source || state.mode,
          id: card.id,
          extra: card.extra || {},
        }),
      });
      if (sess.streamUrl) {
        await desktopPost("/desktop/player/preload", { url: sess.streamUrl });
      }
    } catch {}
  }

  async function playCard(card, quality = "") {
    closeLiveWs();
    clearDanmaku();
    closeGrid();

    const poster = $("cover-poster");
    if (card.cover) {
      poster.src = proxyImg(card.cover);
      poster.classList.remove("hidden");
      poster.style.opacity = "1";
    } else {
      poster.classList.add("hidden");
    }

    updateCardOverlay(card);
    showCenterStatus(card.isLive ? "正在连接直播流…" : "正在加载视频…", "", true, false);

    try {
      const playSess = await api("/api/v1/play", {
        method: "POST",
        body: JSON.stringify({
          source: card.source || state.mode,
          id: card.id,
          quality,
          extra: Object.assign({ title: card.title }, card.extra || {}),
        }),
      });
      state.currentPlay = { card, session: playSess };
      renderQualityMenu(playSess.qualities || [], playSess.quality || "1080P");

      const loopOn = !playSess.isLive && !$("chk-autoplay").checked;
      const openRes = await desktopPost("/desktop/player/open", {
        url: playSess.streamUrl,
        audioUrl: playSess.audioUrl || "",
        autoplay: true,
        loopOn,
        muted: state.player.muted,
        volume: state.player.volume,
        rate: playSess.isLive ? 1.0 : state.player.rate,
      });
      if (!openRes.ok) {
        throw new Error(openRes.error || "打开播放器失败");
      }

      if (playSess.isLive) {
        openDrawer("live");
        connectLiveWs(card);
      } else {
        if (state.drawerMode === "live") closeDrawer();
        if (state.drawerMode === "comments") loadComments(card);
        loadVodDanmaku(card);
      }
      syncViewport();
    } catch (err) {
      showCenterStatus("视频暂时无法播放", String(err.message || err), false, true);
    }
  }

  function updateCardOverlay(card) {
    const ex = card.extra || {};
    const isLive = !!card.isLive;
    $("meta-author").textContent = card.author ? `@${card.author}` : "@XoDouyin";
    $("meta-title").textContent = card.title || "";
    const ts = Number(ex.createTime || 0);
    $("meta-date").textContent = ts > 0 ? `· ${new Date(ts * 1000).toLocaleDateString()}` : isLive ? "· 直播中" : "";
    if (ex.musicTitle && !isLive) {
      $("meta-music").textContent = `♫ ${ex.musicTitle}`;
      $("meta-music").classList.remove("hidden");
    } else {
      $("meta-music").classList.add("hidden");
    }

    $("time-display").classList.toggle("hidden", isLive);
    $("live-pill").classList.toggle("hidden", !isLive);
    $("live-viewers").textContent = ex.viewers ? `· ${ex.viewers} 人在看` : "";
    $("progress-wrap").style.visibility = isLive ? "hidden" : "visible";
    $("action-rail").classList.toggle("hidden", isLive);

    if (!isLive) {
      $("rail-avatar").src = proxyImg(ex.avatar || card.cover || "");
      $("like-count").textContent = fmtCount(ex.likeCount);
      $("comment-count").textContent = fmtCount(ex.commentCount);
      $("collect-count").textContent = fmtCount(ex.collectCount);
      $("share-count").textContent = ex.shareCount ? fmtCount(ex.shareCount) : "分享";
      $("btn-like").classList.toggle("active", state.likedIds.has(card.id));
      $("btn-collect").classList.toggle("active", state.collectedIds.has(card.id));
      $("btn-follow").classList.toggle("followed", state.followedAuthors.has(card.authorId));
      $("btn-follow").textContent = state.followedAuthors.has(card.authorId) ? "✓" : "+";
    }
  }

  async function loadVodDanmaku(card) {
    try {
      const res = await api(
        `/api/v1/danmaku?mode=${encodeURIComponent(card.source || state.mode)}&id=${encodeURIComponent(card.id)}&duration=${card.durationSec || 60}`
      );
      const list = (res.items || []).sort((a, b) => (a.timeSec || 0) - (b.timeSec || 0));
      state.vodDanmaku = list;
      state.vodDanmakuIdx = 0;
    } catch {}
  }

  function renderQualityMenu(qualities, current) {
    $("btn-quality").textContent = current || "1080P";
    const menu = $("quality-menu");
    menu.innerHTML = "";
    for (const q of qualities) {
      const btn = document.createElement("button");
      btn.className = "pop-opt" + (q.label === current ? " active" : "");
      btn.textContent = `${q.label}${q.codec === "hevc" ? " HEVC" : ""}`;
      btn.onclick = () => {
        menu.classList.add("hidden");
        if (state.currentPlay) playCard(state.currentPlay.card, q.id || q.label);
      };
      menu.appendChild(btn);
    }
  }

  // ===== Real-Time Live Room Chat WebSocket =====
  function closeLiveWs() {
    if (state.liveWs) {
      try { state.liveWs.close(); } catch {}
      state.liveWs = null;
    }
  }

  function connectLiveWs(card) {
    closeLiveWs();
    const list = $("drawer-list");
    list.innerHTML = `<div class="chat-line" style="color:var(--text-muted)">已进入直播间，正在连接实时互动弹幕…</div>`;
    const proto = location.protocol === "https:" ? "wss" : "ws";
    const roomId = card.id.replace(/^live:/, "");
    const wsUrl = `${proto}://${location.host}/api/v1/danmaku/ws?mode=${encodeURIComponent(card.source || state.mode)}&id=${encodeURIComponent(roomId)}&token=${encodeURIComponent(BOOT.token)}`;
    try {
      const ws = new WebSocket(wsUrl);
      state.liveWs = ws;
      ws.onmessage = (ev) => {
        try {
          const msg = JSON.parse(ev.data);
          const text = msg.text || "";
          if (!text) return;
          const isGift = text.includes("送出") || text.includes("礼物");
          if (state.liveFilter === "no_gift" && isGift) return;
          if (state.liveFilter === "only_gift" && !isGift) return;
          appendLiveChat(msg.user || "观众", text);
          spawnDanmaku(text, false);
        } catch {}
      };
    } catch {}
  }

  function appendLiveChat(user, text) {
    const list = $("drawer-list");
    const row = document.createElement("div");
    row.className = "chat-line";
    row.innerHTML = `<span class="chat-user"></span><span class="chat-body"></span>`;
    row.querySelector(".chat-user").textContent = `${user}:`;
    row.querySelector(".chat-body").textContent = text;
    list.appendChild(row);
    while (list.children.length > 160) list.firstChild.remove();
    list.scrollTop = list.scrollHeight;
  }

  // ===== Right Drawer (Comments / Live Chat) =====
  function openDrawer(mode) {
    state.drawerMode = mode;
    $("right-drawer").classList.remove("hidden");
    $("drawer-dot").classList.toggle("hidden", mode !== "live");
    $("live-filter-tabs").classList.toggle("hidden", mode !== "live");
    $("drawer-title").textContent = mode === "live" ? "直播互动" : "评论区";
    $("drawer-input").placeholder = mode === "live" ? "说点什么..." : "善语结善缘，恶言伤人心";
    if (mode === "comments" && state.currentPlay) {
      loadComments(state.currentPlay.card);
    }
    requestAnimationFrame(syncViewport);
  }

  function closeDrawer() {
    state.drawerMode = null;
    $("right-drawer").classList.add("hidden");
    requestAnimationFrame(syncViewport);
  }

  async function loadComments(card) {
    const list = $("drawer-list");
    list.innerHTML = `<div style="color:var(--text-muted);padding:12px;">正在加载评论…</div>`;
    try {
      const page = await api(`/api/v1/modes/${encodeURIComponent(card.source || state.mode)}/comments?id=${encodeURIComponent(card.id)}&cursor=0`);
      list.innerHTML = "";
      const items = page.items || [];
      if (items.length === 0) {
        list.innerHTML = `<div style="color:var(--text-muted);padding:12px;">暂无评论</div>`;
        return;
      }
      for (const c of items) {
        const el = document.createElement("div");
        el.className = "comment-item";
        el.innerHTML = `
          <img class="comment-avatar" src="${proxyImg(c.avatar || "")}" alt="" />
          <div>
            <div class="comment-author"></div>
            <div class="comment-text"></div>
            <div class="comment-meta"></div>
          </div>`;
        el.querySelector(".comment-author").textContent = c.author || "抖音用户";
        el.querySelector(".comment-text").textContent = c.text || "";
        el.querySelector(".comment-meta").textContent = `${c.place ? c.place + " · " : ""}❤ ${fmtCount(c.likes)}`;
        list.appendChild(el);
      }
    } catch (e) {
      list.innerHTML = `<div style="color:var(--accent);padding:12px;">评论加载失败：${e.message}</div>`;
    }
  }

  // ===== Grid View (Featured / Live / Search) =====
  function openGrid(title, items) {
    state.gridOpen = true;
    $("grid-title").textContent = title;
    $("grid-view").classList.remove("hidden");
    renderGridCards(items);
    syncViewport();
  }

  function closeGrid() {
    state.gridOpen = false;
    $("grid-view").classList.add("hidden");
    syncViewport();
  }

  function renderGridCards(items) {
    const box = $("grid-cards");
    box.innerHTML = "";
    for (let i = 0; i < items.length; i++) {
      const card = items[i];
      const el = document.createElement("div");
      el.className = "media-card";
      const badge = card.isLive ? `<span class="card-badge">直播中</span>` : "";
      const dur = !card.isLive && card.durationSec > 0 ? `<span class="card-dur">${fmtTime(card.durationSec)}</span>` : "";
      el.innerHTML = `
        <div class="card-thumb-wrap">
          <img class="card-thumb" loading="lazy" src="${proxyImg(card.cover || "")}" alt="" />
          ${badge}${dur}
        </div>
        <div class="card-body">
          <div class="card-title"></div>
          <div class="card-author"></div>
        </div>`;
      el.querySelector(".card-title").textContent = card.title || "未命名视频";
      el.querySelector(".card-author").textContent = card.author ? `@${card.author}` : "";
      el.onclick = () => {
        state.feed = items;
        playFeedIndex(i);
      };
      box.appendChild(el);
    }
  }

  // ===== Center Status Overlay =====
  function showCenterStatus(title, detail, spinning, canRetry) {
    $("center-status").classList.remove("hidden");
    $("center-title").textContent = title;
    $("center-detail").textContent = detail || "";
    $("center-spinner").classList.toggle("hidden", !spinning);
    $("btn-retry").classList.toggle("hidden", !canRetry);
  }
  function hideCenterStatus() {
    $("center-status").classList.add("hidden");
  }

  // ===== Player & Window State Poller =====
  let lastEndedSid = 0;
  async function pollPlayerState() {
    try {
      const st = await fetch("/desktop/player/state").then((r) => r.json());
      state.player = st;

      if (st.active) {
        $("btn-play").textContent = st.playing ? "⏸" : "▶";
        if (st.frameSeq > 0) {
          hideCenterStatus();
          const poster = $("cover-poster");
          if (!poster.classList.contains("hidden")) {
            poster.style.opacity = "0";
            setTimeout(() => poster.classList.add("hidden"), 200);
          }
        }
        if (st.state === 4) {
          showCenterStatus("视频暂时无法播放", st.error || "xo-player playback failed", false, true);
        }
        if (st.state === 3 && st.sessionId && st.sessionId !== lastEndedSid) {
          lastEndedSid = st.sessionId;
          if ($("chk-autoplay").checked && state.index + 1 < state.feed.length) {
            playFeedIndex(state.index + 1);
          }
        }

        if (st.durationSec > 0) {
          $("time-display").textContent = `${fmtTime(st.positionSec)} / ${fmtTime(st.durationSec)}`;
          const pct = Math.min(100, (st.positionSec / st.durationSec) * 100);
          $("progress-fill").style.width = `${pct}%`;

          // Fire timed VOD danmaku
          while (
            state.vodDanmakuIdx < state.vodDanmaku.length &&
            state.vodDanmaku[state.vodDanmakuIdx].timeSec <= st.positionSec
          ) {
            const dm = state.vodDanmaku[state.vodDanmakuIdx++];
            if (Math.abs(dm.timeSec - st.positionSec) < 1.5) {
              spawnDanmaku(dm.text, false);
            }
          }
        }

        // Update Top-right SuperRes telemetry pill
        if (st.width > 0 && st.resTag) {
          const srMode = st.config?.superRes?.mode || "tap10";
          const label = srMode === "off"
            ? `Xo Rust 原画 ${st.resTag} ${st.fps}fps`
            : `Xo Rust 超分 ${st.resTag} ${st.fps}fps`;
          $("sr-badge-text").textContent = label;
          $("sr-badge").classList.remove("hidden");
        }
      }
    } catch {}
  }

  async function pollWindowState() {
    try {
      const ws = await fetch("/desktop/window/state").then((r) => r.json());
      state.pinned = !!ws.pinned;
      $("btn-pin").classList.toggle("active", state.pinned);
      $("btn-max").textContent = ws.maximized ? "❐" : "□";
      $("account-name").textContent = ws.loggedIn ? (ws.accountName || "已登录") : "登录";
      if (ws.authChanged) {
        toast("抖音登录态已自动同步，正在刷新推荐流…");
        loadFeed(state.channel, true);
      }
    } catch {}
  }

  setInterval(pollPlayerState, 120);
  setInterval(pollWindowState, 1000);

  // ===== Event Bindings =====
  // Frameless window drag on topbar empty area
  $("topbar").addEventListener("mousedown", (e) => {
    if (e.button !== 0) return;
    if (e.target.closest("button, input, .popover-menu, .suggest-panel")) return;
    desktopPost("/desktop/window/action", { action: "drag" });
  });
  $("topbar").addEventListener("dblclick", (e) => {
    if (e.target.closest("button, input")) return;
    desktopPost("/desktop/window/action", { action: "maximize" });
  });

  $("btn-min").onclick = () => desktopPost("/desktop/window/action", { action: "minimize" });
  $("btn-max").onclick = () => desktopPost("/desktop/window/action", { action: "maximize" });
  $("btn-close").onclick = () => desktopPost("/desktop/window/action", { action: "close" });
  $("btn-pin").onclick = () => desktopPost("/desktop/window/action", { action: "pin", flag: !state.pinned });
  $("btn-pip").onclick = () => desktopPost("/desktop/window/action", { action: "pip" });
  $("btn-fullscreen").onclick = () => desktopPost("/desktop/window/action", { action: "fullscreen" });
  $("btn-account").onclick = () => {
    toast("正在打开抖音登录窗口，登录成功后将自动同步 Cookie");
    desktopPost("/desktop/window/action", { action: "login_douyin" });
  };

  $("btn-theme").onclick = () => {
    state.theme = state.theme === "light" ? "dark" : "light";
    document.documentElement.setAttribute("data-theme", state.theme);
    localStorage.setItem("xo_theme", state.theme);
  };

  // Mode / Channel Menu
  $("btn-mode").onclick = (e) => {
    e.stopPropagation();
    $("mode-menu").classList.toggle("hidden");
  };
  document.querySelectorAll("#mode-menu .menu-item").forEach((btn) => {
    btn.onclick = () => {
      document.querySelectorAll("#mode-menu .menu-item").forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      $("mode-menu").classList.add("hidden");
      if (btn.dataset.mode) {
        state.mode = btn.dataset.mode;
        $("mode-label").textContent = btn.dataset.mode === "live" ? "聚合直播" : "Bilibili";
        loadFeed("recommend", true);
      } else {
        state.mode = "douyin";
        $("mode-label").textContent = "XoDouyin";
        loadFeed(btn.dataset.channel || "recommend", true);
      }
    };
  });

  $("btn-refresh").onclick = () => loadFeed(state.channel, true);
  $("btn-grid-toggle").onclick = () => {
    if (state.gridOpen) closeGrid();
    else openGrid(channelLabel(state.channel), state.feed);
  };
  $("btn-grid-close").onclick = closeGrid;
  $("btn-grid-more").onclick = () => loadFeed(state.channel, false);
  $("btn-retry").onclick = () => {
    if (state.currentPlay) playCard(state.currentPlay.card);
    else loadFeed(state.channel, true);
  };

  // Open Local 4K / MP4 / MKV File Directly via Native Dialog
  $("btn-open-local").onclick = async () => {
    const res = await desktopPost("/desktop/window/action", { action: "open_local_file" });
    if (res.ok && res.path) {
      closeGrid();
      closeLiveWs();
      clearDanmaku();
      $("cover-poster").classList.add("hidden");
      updateCardOverlay({
        id: "local",
        author: "本地文件",
        title: res.path,
        isLive: false,
        extra: {},
      });
      await desktopPost("/desktop/player/open", {
        url: res.path,
        autoplay: true,
        loopOn: true,
        muted: state.player.muted,
        volume: state.player.volume,
        rate: state.player.rate,
      });
      toast("已由 xo-player 纯 Rust 硬件管线打开本地视频");
      syncViewport();
    }
  };

  // Search & Hot Suggestions
  const searchInput = $("search-input");
  async function runSearch(q) {
    q = (q || searchInput.value || "").trim();
    if (!q) return;
    $("search-suggest").classList.add("hidden");
    try {
      const res = await api(`/api/v1/search?mode=${encodeURIComponent(state.mode)}&q=${encodeURIComponent(q)}&cursor=0`);
      openGrid(`搜索「${q}」`, res.items || []);
    } catch (e) {
      toast(`搜索失败：${e.message}`);
    }
  }
  $("btn-search").onclick = () => runSearch();
  searchInput.addEventListener("keydown", (e) => {
    if (e.key === "Enter") runSearch();
  });
  let sugTimer = null;
  searchInput.addEventListener("focus", () => fetchSuggestions(searchInput.value));
  searchInput.addEventListener("input", () => {
    clearTimeout(sugTimer);
    sugTimer = setTimeout(() => fetchSuggestions(searchInput.value), 220);
  });
  async function fetchSuggestions(q) {
    try {
      const res = await api(`/api/v1/search/suggest?mode=${encodeURIComponent(state.mode)}&q=${encodeURIComponent(q || "")}`);
      const words = res.words || [];
      const box = $("search-suggest");
      if (!words.length) { box.classList.add("hidden"); return; }
      box.innerHTML = "";
      words.slice(0, 10).forEach((w, idx) => {
        const b = document.createElement("button");
        b.className = "suggest-item";
        b.innerHTML = `<span class="suggest-rank">${idx + 1}</span><span></span>`;
        b.querySelector("span:last-child").textContent = w;
        b.onclick = () => { searchInput.value = w; runSearch(w); };
        box.appendChild(b);
      });
      box.classList.remove("hidden");
    } catch {}
  }

  // Player Controls
  $("btn-play").onclick = () => desktopPost("/desktop/player/control", { action: "toggle" });
  $("video-hole").addEventListener("click", (e) => {
    if (e.target.closest("button, input, .action-rail, .center-status")) return;
    desktopPost("/desktop/player/control", { action: "toggle" });
  });
  $("video-hole").addEventListener("dblclick", (e) => {
    if (e.target.closest("button, input, .action-rail")) return;
    desktopPost("/desktop/window/action", { action: "fullscreen" });
  });
  let wheelLock = 0;
  $("video-hole").addEventListener("wheel", (e) => {
    if (state.gridOpen || state.feed.length < 2) return;
    const now = Date.now();
    if (now - wheelLock < 280) return;
    wheelLock = now;
    if (e.deltaY > 0 && state.index + 1 < state.feed.length) playFeedIndex(state.index + 1);
    else if (e.deltaY < 0 && state.index > 0) playFeedIndex(state.index - 1);
  });

  $("progress-wrap").onclick = (e) => {
    if (!state.player.durationSec) return;
    const r = $("progress-wrap").getBoundingClientRect();
    const frac = Math.max(0, Math.min(1, (e.clientX - r.left) / r.width));
    desktopPost("/desktop/player/control", { action: "seek", value: frac * state.player.durationSec });
  };

  $("chk-autoplay").onchange = () => {
    desktopPost("/desktop/player/control", { action: "loop", flag: !$("chk-autoplay").checked });
  };
  $("chk-clean").onchange = () => {
    $("app").classList.toggle("clean-screen", $("chk-clean").checked);
  };

  $("btn-danmaku-toggle").onclick = () => {
    state.danmakuOn = !state.danmakuOn;
    $("btn-danmaku-toggle").classList.toggle("active", state.danmakuOn);
    if (!state.danmakuOn) $("danmaku-layer").innerHTML = "";
    toast(state.danmakuOn ? "弹幕已开启" : "弹幕已关闭");
  };

  function sendFloatingDanmaku() {
    const inp = $("danmaku-input");
    const txt = inp.value.trim();
    if (!txt) return;
    inp.value = "";
    spawnDanmaku(txt, true);
    if (state.drawerMode === "live") appendLiveChat("我", txt);
    toast("弹幕已发送");
  }
  $("btn-danmaku-send").onclick = sendFloatingDanmaku;
  $("danmaku-input").addEventListener("keydown", (e) => {
    if (e.key === "Enter") sendFloatingDanmaku();
  });

  // Quality / Rate / Volume / Toolbox popovers
  function togglePop(id) {
    document.querySelectorAll(".up-popover").forEach((p) => {
      if (p.id !== id) p.classList.add("hidden");
    });
    $(id).classList.toggle("hidden");
  }
  $("btn-quality").onclick = (e) => { e.stopPropagation(); togglePop("quality-menu"); };
  $("btn-rate").onclick = (e) => { e.stopPropagation(); togglePop("rate-menu"); };
  $("btn-vol").onclick = (e) => { e.stopPropagation(); togglePop("vol-popover"); };
  $("btn-toolbox").onclick = (e) => { e.stopPropagation(); togglePop("toolbox-menu"); };

  document.querySelectorAll("#rate-menu .pop-opt").forEach((b) => {
    b.onclick = () => {
      const rate = Number(b.dataset.rate || 1);
      document.querySelectorAll("#rate-menu .pop-opt").forEach((x) => x.classList.remove("active"));
      b.classList.add("active");
      $("btn-rate").textContent = rate === 1 ? "倍速" : `${rate}x`;
      $("rate-menu").classList.add("hidden");
      desktopPost("/desktop/player/control", { action: "rate", value: rate });
    };
  });

  $("vol-slider").oninput = () => {
    const pct = Number($("vol-slider").value);
    $("vol-pct").textContent = `${pct}%`;
    $("btn-vol").textContent = pct === 0 ? "🔇" : pct < 50 ? "🔉" : "🔊";
    desktopPost("/desktop/player/control", { action: "volume", value: pct / 100 });
    desktopPost("/desktop/player/control", { action: "muted", flag: pct === 0 });
  };

  // SuperRes & Color Presets (Direct to Rust xo-player!)
  async function updatePlayerConfig(mutator, label) {
    const cfg = JSON.parse(JSON.stringify(state.player.config || {
      experimentalEnabled: true,
      superRes: { mode: "tap10", sharpness: 0.55, colorPreset: "standard" },
      eq: { enabled: false, preset: "flat", gainsDb: [0,0,0,0,0,0,0,0,0,0] },
      tempo: 1.0,
      volume: 1.0,
      smtcArtworkMode: "logo",
    }));
    mutator(cfg);
    await desktopPost("/desktop/player/config", cfg);
    if (label) toast(label);
  }

  document.querySelectorAll("[data-srmode]").forEach((b) => {
    b.onclick = () => {
      document.querySelectorAll("[data-srmode]").forEach((x) => x.classList.remove("active"));
      b.classList.add("active");
      updatePlayerConfig((c) => { c.superRes.mode = b.dataset.srmode; }, `超分已切换：${b.textContent}`);
    };
  });
  document.querySelectorAll("[data-color]").forEach((b) => {
    b.onclick = () => {
      document.querySelectorAll("[data-color]").forEach((x) => x.classList.remove("active"));
      b.classList.add("active");
      updatePlayerConfig((c) => { c.superRes.colorPreset = b.dataset.color; }, `画面色彩预设：${b.textContent}`);
    };
  });

  $("tb-fit").onclick = () => {
    state.viewportCfg.fitCover = !state.viewportCfg.fitCover;
    $("tb-fit").classList.toggle("active", state.viewportCfg.fitCover);
    syncViewport();
    toast(state.viewportCfg.fitCover ? "画面模式：铺满" : "画面模式：自适应");
  };
  $("tb-rotate").onclick = () => {
    state.viewportCfg.rotation = (state.viewportCfg.rotation + 1) & 3;
    syncViewport();
    toast(`画面旋转：${state.viewportCfg.rotation * 90}°`);
  };
  $("tb-mirror").onclick = () => {
    state.viewportCfg.mirror = !state.viewportCfg.mirror;
    $("tb-mirror").classList.toggle("active", state.viewportCfg.mirror);
    syncViewport();
    toast(state.viewportCfg.mirror ? "水平镜像：开" : "水平镜像：关");
  };
  $("tb-screenshot").onclick = async () => {
    $("toolbox-menu").classList.add("hidden");
    const r = await desktopPost("/desktop/player/screenshot");
    toast(r.ok ? `4K 截图已保存：${r.path}` : (r.error || "截图失败"), 3200);
  };
  $("tb-ocr").onclick = async () => {
    $("toolbox-menu").classList.add("hidden");
    toast("正在调用 WinRT OCR 识别画面文字…");
    const r = await desktopPost("/desktop/player/ocr");
    if (r.ok && r.text) {
      openModal("WinRT OCR 画面识字结果", `<pre style="white-space:pre-wrap;font-family:inherit;line-height:1.6;">${escapeHtml(r.text)}</pre>`);
    } else {
      toast(r.error || "未识别到画面文字");
    }
  };
  $("tb-download").onclick = async () => {
    $("toolbox-menu").classList.add("hidden");
    if (!state.currentPlay) return toast("当前无视频可下载");
    try {
      await api("/api/v1/downloads", {
        method: "POST",
        body: JSON.stringify({
          source: state.currentPlay.card.source || state.mode,
          id: state.currentPlay.card.id,
          title: state.currentPlay.card.title || "video",
          url: state.currentPlay.session.streamUrl,
        }),
      });
      toast("已加入高速下载队列");
    } catch (e) {
      toast(`下载失败：${e.message}`);
    }
  };

  // Action Rail Interactions (Like / Comment / Collect / Follow / Prev / Next)
  $("btn-prev-vid").onclick = () => playFeedIndex(state.index - 1);
  $("btn-next-vid").onclick = () => playFeedIndex(state.index + 1);
  $("btn-comment").onclick = () => {
    if (state.drawerMode === "comments") closeDrawer();
    else openDrawer("comments");
  };
  $("btn-drawer-close").onclick = closeDrawer;

  async function doInteract(action, id, targetId = "") {
    try {
      await api(`/api/v1/modes/${encodeURIComponent(state.mode)}/interact`, {
        method: "POST",
        body: JSON.stringify({ id, action, targetId }),
      });
      return true;
    } catch (e) {
      toast(e.message);
      return false;
    }
  }
  $("btn-like").onclick = async () => {
    if (!state.currentPlay) return;
    const id = state.currentPlay.card.id;
    const next = !state.likedIds.has(id);
    if (await doInteract(next ? "like" : "unlike", id)) {
      if (next) state.likedIds.add(id); else state.likedIds.delete(id);
      $("btn-like").classList.toggle("active", next);
      toast(next ? "已点赞" : "已取消点赞");
    }
  };
  $("btn-collect").onclick = async () => {
    if (!state.currentPlay) return;
    const id = state.currentPlay.card.id;
    const next = !state.collectedIds.has(id);
    if (await doInteract(next ? "collect" : "uncollect", id)) {
      if (next) state.collectedIds.add(id); else state.collectedIds.delete(id);
      $("btn-collect").classList.toggle("active", next);
      toast(next ? "已收藏" : "已取消收藏");
    }
  };
  $("btn-follow").onclick = async () => {
    if (!state.currentPlay) return;
    const aid = state.currentPlay.card.authorId;
    if (!aid) return;
    const next = !state.followedAuthors.has(aid);
    if (await doInteract(next ? "follow" : "unfollow", state.currentPlay.card.id, aid)) {
      if (next) state.followedAuthors.add(aid); else state.followedAuthors.delete(aid);
      $("btn-follow").classList.toggle("followed", next);
      $("btn-follow").textContent = next ? "✓" : "+";
      toast(next ? "关注成功" : "已取消关注");
    }
  };
  $("btn-share").onclick = () => {
    if (!state.currentPlay) return;
    const id = state.currentPlay.card.id;
    const link = id.startsWith("live:")
      ? `https://live.douyin.com/${id.slice(5)}`
      : `https://www.douyin.com/video/${id}`;
    navigator.clipboard?.writeText(link);
    toast("已复制链接到剪贴板");
  };

  // Drawer Send (Post Comment OR Live Chat)
  async function sendDrawerText() {
    const inp = $("drawer-input");
    const text = inp.value.trim();
    if (!text) return;
    inp.value = "";
    if (state.drawerMode === "live") {
      appendLiveChat("我", text);
      spawnDanmaku(text, true);
      toast("直播弹幕已发送");
      return;
    }
    if (state.drawerMode === "comments" && state.currentPlay) {
      try {
        await api(`/api/v1/modes/${encodeURIComponent(state.mode)}/comments`, {
          method: "POST",
          body: JSON.stringify({ id: state.currentPlay.card.id, text }),
        });
        toast("评论发布成功");
        loadComments(state.currentPlay.card);
      } catch (e) {
        toast(`发评失败：${e.message}`);
      }
    }
  }
  $("btn-drawer-send").onclick = sendDrawerText;
  $("drawer-input").addEventListener("keydown", (e) => {
    if (e.key === "Enter") sendDrawerText();
  });

  document.querySelectorAll("#live-filter-tabs .filter-pill").forEach((p) => {
    p.onclick = () => {
      document.querySelectorAll("#live-filter-tabs .filter-pill").forEach((x) => x.classList.remove("active"));
      p.classList.add("active");
      state.liveFilter = p.dataset.filter || "all";
    };
  });

  // EQ Modal & Settings Modal & Downloads Modal
  function openModal(title, html) {
    $("modal-title").textContent = title;
    $("modal-body").innerHTML = html;
    $("modal-overlay").classList.remove("hidden");
    syncViewport();
  }
  function closeModal() {
    $("modal-overlay").classList.add("hidden");
    syncViewport();
  }
  $("btn-modal-close").onclick = closeModal;
  $("modal-overlay").onclick = (e) => { if (e.target === $("modal-overlay")) closeModal(); };

  $("btn-eq").onclick = () => {
    const freqs = ["31Hz","62Hz","125Hz","250Hz","500Hz","1kHz","2kHz","4kHz","8kHz","16kHz"];
    const gains = state.player.config?.eq?.gainsDb || new Array(10).fill(0);
    const enabled = !!state.player.config?.eq?.enabled;
    const sliders = freqs.map((f, i) => `
      <div class="eq-band">
        <span>${f}</span>
        <input type="range" min="-12" max="12" step="0.5" value="${gains[i] || 0}" data-eq-idx="${i}" />
        <span id="eq-val-${i}">${gains[i] || 0}dB</span>
      </div>`).join("");
    openModal("WASAPI 10 段均衡器（实时生效）", `
      <label style="display:flex;align-items:center;gap:8px;font-weight:600;">
        <input id="eq-enable-chk" type="checkbox" ${enabled ? "checked" : ""} /> 启用 10 段 ISO 均衡器
      </label>
      <div class="eq-grid">${sliders}</div>
    `);
    $("eq-enable-chk").onchange = (e) => updatePlayerConfig((c) => { c.eq.enabled = e.target.checked; });
    document.querySelectorAll("[data-eq-idx]").forEach((inp) => {
      inp.oninput = () => {
        const idx = Number(inp.dataset.eqIdx);
        const val = Number(inp.value);
        $(`eq-val-${idx}`).textContent = `${val}dB`;
        updatePlayerConfig((c) => {
          c.eq.enabled = true;
          c.eq.gainsDb[idx] = val;
        });
      };
    });
  };

  $("btn-downloads").onclick = async () => {
    try {
      const res = await api("/api/v1/downloads");
      const jobs = res.items || res.jobs || [];
      const html = jobs.length
        ? jobs.map((j) => `<div style="padding:8px;border-radius:8px;background:var(--bg-surface-2);"><b>${escapeHtml(j.title || j.id)}</b><div style="font-size:11px;color:var(--text-muted);">${escapeHtml(j.status || "")} · ${Math.round((j.progress || 0) * 100)}%</div></div>`).join("")
        : `<div style="color:var(--text-muted);">暂无下载任务，可在视频「···」工具箱点击下载</div>`;
      openModal("高速下载管理器（HTTP/2 断点续传）", html);
    } catch (e) {
      openModal("下载管理器", `读取失败：${escapeHtml(e.message)}`);
    }
  };

  $("btn-settings").onclick = () => {
    openModal("XoDouyin 纯 Rust 桌面外壳 · 架构状态", `
      <div style="line-height:1.75;font-size:12.5px;">
        <div><b>内核版本</b>：XoDouyin ${escapeHtml(BOOT.appVersion || "0.3.70-rust")}（路线 A · 100% Rust 桌面外壳）</div>
        <div><b>视频合成</b>：DirectComposition 硬件零拷贝 SwapChain（独立视频层置底 + 透明 WebView2 UI）</div>
        <div><b>播放内核</b>：<code>xo-player 0.8.0</code>（DXVA 硬解 + D3D11 10/14-Tap 4K 超分 + P010 10-bit HDR + HLS/FLV 直播滑动窗 + WASAPI 10段EQ/WSOLA）</div>
        <div><b>数据兼容</b>：自动继承 <code>%APPDATA%\\Douyin\\cookies.json</code>，免重新登录</div>
        <div><b>快捷热键</b>：<code>↑ / ↓ / 滚轮</code> 切视频 · <code>Space</code> 播放暂停 · <code>← / →</code> 快退快进 · <code>F</code> 全屏 · <code>D</code> 弹幕 · <code>C</code> 评论 · <code>S</code> 清屏 · <code>Alt+Q</code> 全局老板键</div>
      </div>
    `);
  };

  function escapeHtml(s) {
    return String(s || "").replace(/[&<>"']/g, (c) => ({ "&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;" }[c]));
  }

  // Close menus on outside click
  document.addEventListener("click", (e) => {
    if (!e.target.closest(".brand-wrap")) $("mode-menu").classList.add("hidden");
    if (!e.target.closest(".topbar-center")) $("search-suggest").classList.add("hidden");
    if (!e.target.closest(".ctrl-pop-wrap")) {
      document.querySelectorAll(".up-popover").forEach((p) => p.classList.add("hidden"));
    }
  });

  // Global Keyboard Shortcuts (when not typing in inputs)
  document.addEventListener("keydown", (e) => {
    if (e.target.tagName === "INPUT" || e.target.tagName === "TEXTAREA") return;
    if (e.key === " ") { e.preventDefault(); desktopPost("/desktop/player/control", { action: "toggle" }); }
    else if (e.key === "ArrowDown") { e.preventDefault(); playFeedIndex(state.index + 1); }
    else if (e.key === "ArrowUp") { e.preventDefault(); playFeedIndex(state.index - 1); }
    else if (e.key === "ArrowRight") { desktopPost("/desktop/player/control", { action: "seek", value: state.player.positionSec + 5 }); }
    else if (e.key === "ArrowLeft") { desktopPost("/desktop/player/control", { action: "seek", value: Math.max(0, state.player.positionSec - 5) }); }
    else if (e.key.toLowerCase() === "f") { desktopPost("/desktop/window/action", { action: "fullscreen" }); }
    else if (e.key.toLowerCase() === "m") { desktopPost("/desktop/player/control", { action: "muted", flag: !state.player.muted }); }
    else if (e.key.toLowerCase() === "d") { $("btn-danmaku-toggle").click(); }
    else if (e.key.toLowerCase() === "c") { $("btn-comment").click(); }
    else if (e.key.toLowerCase() === "s") { $("chk-clean").checked = !$("chk-clean").checked; $("chk-clean").onchange(); }
    else if (e.key.toLowerCase() === "r") { loadFeed(state.channel, true); }
  });

  // Boot!
  syncViewport();
  pollWindowState();
  loadFeed("recommend", true);
})();
