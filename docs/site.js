/* ==========================================================================
   XoDouyin Official Website — Interactive Engines
   WebGL Paper Shader · OrbUI Agent Core · Hover.dev Spotlight · OriginKit Labs
   EvilCharts Interactive SVG · Bencho Micro-Interactions · Live GitHub Releases
   ========================================================================== */

(() => {
  "use strict";

  const REPO = "Kian0-cell/MyDouyin";
  const DEFAULT_VER = "v0.3.54";
  const MIRROR_PREFIX = "https://gh-proxy.org/";

  /* ---------- 1. Theme Toggle (Solid Obsidian Dark / Pure Editorial Light) ---------- */
  const root = document.documentElement;
  const themeBtn = document.getElementById("theme-toggle");
  let isLight = false;

  function applyTheme(mode) {
    isLight = mode === "light";
    root.setAttribute("data-theme", isLight ? "light" : "dark");
    try { localStorage.setItem("xodouyin_site_theme", isLight ? "light" : "dark"); } catch (_) {}
    if (themeBtn) {
      themeBtn.innerHTML = isLight
        ? `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/></svg><span>曜石暗黑</span>`
        : `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2m-7.07-14.93 1.41 1.41m11.32 11.32 1.41 1.41M2 12h2m16 0h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg><span>纯净白昼</span>`;
    }
  }

  try {
    const saved = localStorage.getItem("xodouyin_site_theme");
    applyTheme(saved === "light" ? "light" : "dark");
  } catch (_) {
    applyTheme("dark");
  }

  if (themeBtn) {
    themeBtn.addEventListener("click", () => applyTheme(isLight ? "dark" : "light"));
  }

  /* ---------- 2. Paper-Design Inspired WebGL Mesh Light-Field Shader ---------- */
  function initPaperShader() {
    const canvas = document.getElementById("paper-shader");
    if (!canvas) return;
    const gl = canvas.getContext("webgl", { alpha: true, antialias: false, powerPreference: "low-power" });
    if (!gl) return;

    const vsSrc = `
      attribute vec2 aPos;
      varying vec2 vUv;
      void main() {
        vUv = aPos * 0.5 + 0.5;
        gl_Position = vec4(aPos, 0.0, 1.0);
      }
    `;
    const fsSrc = `
      precision mediump float;
      varying vec2 vUv;
      uniform float uTime;
      uniform vec2 uRes;
      uniform vec2 uMouse;
      uniform float uLight;

      float hash(vec2 p) {
        return fract(sin(dot(p, vec2(127.1, 311.7))) * 43758.5453123);
      }
      float noise(vec2 p) {
        vec2 i = floor(p);
        vec2 f = fract(p);
        vec2 u = f * f * (3.0 - 2.0 * f);
        return mix(
          mix(hash(i + vec2(0.0, 0.0)), hash(i + vec2(1.0, 0.0)), u.x),
          mix(hash(i + vec2(0.0, 1.0)), hash(i + vec2(1.0, 1.0)), u.x),
          u.y
        );
      }
      float fbm(vec2 p) {
        float v = 0.0;
        float a = 0.5;
        for (int i = 0; i < 4; i++) {
          v += a * noise(p);
          p = mat2(0.8, -0.6, 0.6, 0.8) * p * 2.02;
          a *= 0.5;
        }
        return v;
      }

      void main() {
        vec2 uv = vUv;
        float aspect = uRes.x / max(uRes.y, 1.0);
        vec2 p = vec2((uv.x - 0.5) * aspect, uv.y - 0.5);
        float t = uTime * 0.14;

        vec2 m = vec2((uMouse.x - 0.5) * aspect, (1.0 - uMouse.y) - 0.5);
        float n1 = fbm(p * 1.9 + vec2(t, -t * 0.6));
        float n2 = fbm(p * 2.6 + vec2(-t * 0.5, t * 0.8) + n1 * 0.65);

        float dCrimson = length(p - vec2(-0.42 * aspect, 0.22) - m * 0.12);
        float dCyan = length(p - vec2(0.45 * aspect, -0.18) + m * 0.10);
        float dViolet = length(p - vec2(0.08 * aspect, 0.34));

        float wCrimson = exp(-dCrimson * 1.85) * (0.55 + 0.55 * n2);
        float wCyan = exp(-dCyan * 1.95) * (0.50 + 0.55 * n1);
        float wViolet = exp(-dViolet * 2.15) * (0.35 + 0.50 * n2);

        vec3 baseDark = vec3(0.035, 0.035, 0.043);
        vec3 baseLight = vec3(0.965, 0.965, 0.973);
        vec3 colCrimson = vec3(0.996, 0.173, 0.333);
        vec3 colCyan = vec3(0.024, 0.714, 0.831);
        vec3 colViolet = vec3(0.545, 0.361, 0.965);

        vec3 darkOut = baseDark + colCrimson * wCrimson * 0.24 + colCyan * wCyan * 0.20 + colViolet * wViolet * 0.14;
        vec3 lightOut = baseLight
          - (vec3(1.0) - colCrimson) * wCrimson * 0.10
          - (vec3(1.0) - colCyan) * wCyan * 0.09
          - (vec3(1.0) - colViolet) * wViolet * 0.06;

        // Subtle architectural contour line
        float contour = smoothstep(0.492, 0.50, fract(n2 * 6.0)) * (1.0 - smoothstep(0.50, 0.508, fract(n2 * 6.0)));
        darkOut += vec3(0.06) * contour;
        lightOut -= vec3(0.035) * contour;

        vec3 finalCol = mix(darkOut, lightOut, uLight);
        gl_FragColor = vec4(finalCol, 1.0);
      }
    `;

    function compile(type, src) {
      const sh = gl.createShader(type);
      gl.shaderSource(sh, src);
      gl.compileShader(sh);
      return sh;
    }

    const prog = gl.createProgram();
    gl.attachShader(prog, compile(gl.VERTEX_SHADER, vsSrc));
    gl.attachShader(prog, compile(gl.FRAGMENT_SHADER, fsSrc));
    gl.linkProgram(prog);
    gl.useProgram(prog);

    const buf = gl.createBuffer();
    gl.bindBuffer(gl.ARRAY_BUFFER, buf);
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
    const loc = gl.getAttribLocation(prog, "aPos");
    gl.enableVertexAttribArray(loc);
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);

    const uTime = gl.getUniformLocation(prog, "uTime");
    const uRes = gl.getUniformLocation(prog, "uRes");
    const uMouse = gl.getUniformLocation(prog, "uMouse");
    const uLight = gl.getUniformLocation(prog, "uLight");

    let mx = 0.5, my = 0.45, tx = 0.5, ty = 0.45;
    window.addEventListener("pointermove", (e) => {
      tx = e.clientX / Math.max(window.innerWidth, 1);
      ty = e.clientY / Math.max(window.innerHeight, 1);
    }, { passive: true });

    function resize() {
      const dpr = Math.min(window.devicePixelRatio || 1, 1.5);
      const rect = canvas.getBoundingClientRect();
      canvas.width = Math.max(1, Math.floor(rect.width * dpr));
      canvas.height = Math.max(1, Math.floor(rect.height * dpr));
      gl.viewport(0, 0, canvas.width, canvas.height);
    }
    resize();
    window.addEventListener("resize", resize);

    let start = performance.now();
    function frame(now) {
      mx += (tx - mx) * 0.06;
      my += (ty - my) * 0.06;
      gl.uniform1f(uTime, (now - start) * 0.001);
      gl.uniform2f(uRes, canvas.width, canvas.height);
      gl.uniform2f(uMouse, mx, my);
      gl.uniform1f(uLight, isLight ? 1.0 : 0.0);
      gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
      requestAnimationFrame(frame);
    }
    requestAnimationFrame(frame);
  }

  /* ---------- 3. OrbUI Live Engine Orbital Core & Q&A Explorer ---------- */
  function initOrbConsole() {
    const canvas = document.getElementById("orb-canvas");
    if (!canvas) return;
    const ctx = canvas.getContext("2d");
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = 112 * dpr;
    canvas.height = 112 * dpr;
    ctx.scale(dpr, dpr);

    const states = {
      vsr: {
        badge: "GPU · 4K 60fps",
        title: "RTX VSR + 14-Tap RCAS 超分引擎",
        sub: "硬件升频叠加 2D Hessian 边缘收细与噪声死区重建，清晰度提升 4.75× 且零砂纸颗粒。",
        chips: ["1080P→4K", "<0.8ms", "0ms 温热复用"],
        rgb: [6, 182, 212],
        hex: "#06b6d4",
        speed: 1.25
      },
      adskip: {
        badge: "SHIELD · 4-LAYER",
        title: "四层全场景跳过广告引擎",
        sub: "同时识别进度条章节标记与无标记口播恰饭（弹幕/热评空降坐标 + 字幕扫描），自动跳过且 5 秒可撤销。",
        chips: ["章节+弹幕", "评论+字幕", "社区库联动"],
        rgb: [245, 158, 11],
        hex: "#f59e0b",
        speed: 1.5
      },
      smooth: {
        badge: "SMTC · SMOOTH",
        title: "Windows SMTC & Smooth 原生适配",
        sub: "主动通过 WinRT 推送高清 PNG 品牌 Logo 与视频封面，Smooth 悬浮卡片彻底告别灰色 X 并自动提取主题色。",
        chips: ["PNG 品牌 Logo", "WebP 自动转码", "多媒体键同步"],
        rgb: [254, 44, 85],
        hex: "#fe2c55",
        speed: 1.0
      },
      audio: {
        badge: "AUDIO · 10-BAND",
        title: "10 段顶级 EQ 与原声保调倍速",
        sub: "内置影院/人声/Hi-Fi 等预设一键切换，长按方向键 2.0×/3.0× 加速保持人声原调不尖锐。",
        chips: ["10段均衡器", "WSOLA 保调", "按作者记倍速"],
        rgb: [139, 92, 246],
        hex: "#8b5cf6",
        speed: 1.35
      }
    };

    let activeKey = "vsr";
    let curRGB = [...states.vsr.rgb];

    const badgeEl = document.getElementById("orb-badge");
    const nameEl = document.getElementById("orb-state-name");
    const subEl = document.getElementById("orb-state-sub");
    const chipsEl = document.getElementById("orb-chips");
    const modeBtns = document.querySelectorAll(".orb-mode-btn");

    function selectMode(key) {
      const st = states[key];
      if (!st) return;
      activeKey = key;
      badgeEl.textContent = st.badge;
      badgeEl.style.color = st.hex;
      badgeEl.style.borderColor = st.hex;
      nameEl.textContent = st.title;
      subEl.textContent = st.sub;
      chipsEl.innerHTML = st.chips.map((c) => `<span class="mini-chip">${c}</span>`).join("");
      modeBtns.forEach((b) => {
        const on = b.dataset.orb === key;
        b.classList.toggle("active", on);
        if (on) b.style.setProperty("--active-color", st.hex);
      });
    }

    modeBtns.forEach((b) => b.addEventListener("click", () => selectMode(b.dataset.orb)));
    selectMode("vsr");

    // Interactive Q&A prompt explorer
    const qaAnswers = {
      ad: "<strong>四层去广告原理：</strong>第 1 层本地扫描进度条章节（0 延迟）；第 2 层用弹幕密度尖峰 + 评论「空降 02:35」时间码定位无标记恰饭；第 3 层扫字幕带货话术；第 4 层打通 B站/YouTube 社区空降库，所有策略全由你自由选择。",
      vsr: "<strong>内置超分为什么更清晰？</strong>无需安装 mpv 或 FFmpeg：直接调用显卡 RTX/Intel/D3D11 硬件升频，再经 10-Tap/14-Tap 2D Hessian 边缘收细与全向 RCAS 重建，并支持标准/鲜艳/电影/深夜护眼 4 档色彩预设。",
      smooth: "<strong>为什么能适配 fursonek/smooth？</strong>XoDouyin 在 Windows SMTC 通道主动构造 WinRT PNG 位图流，默认推送品牌 Logo（也可切换当前模式 Logo 或视频封面），让 Smooth 立即显示高清图标并自动取色。",
      speed: "<strong>零 Electron 有多轻快？</strong>全栈纯 Go + 原生硬件解码（Media Foundation / AVFoundation），三区 RAM 缓存预读 moov、首包 64 KiB 即播、同分辨率切视频 0ms 复用 RTX 管线。"
    };
    const chatLog = document.getElementById("orb-chat-log");
    let typingTimer = null;
    document.querySelectorAll(".prompt-pill").forEach((pill) => {
      pill.addEventListener("click", () => {
        const html = qaAnswers[pill.dataset.qa] || "";
        if (!chatLog) return;
        clearInterval(typingTimer);
        // Clean fast reveal without flicker
        chatLog.style.opacity = "0";
        chatLog.innerHTML = html;
        requestAnimationFrame(() => {
          chatLog.style.transition = "opacity 0.25s ease";
          chatLog.style.opacity = "1";
        });
      });
    });

    // 60fps Crisp Architectural Multi-Ring Orb Animation
    let angle = 0;
    function drawOrb() {
      const target = states[activeKey].rgb;
      for (let i = 0; i < 3; i++) curRGB[i] += (target[i] - curRGB[i]) * 0.08;
      const [r, g, b] = curRGB.map(Math.round);
      angle += 0.018 * states[activeKey].speed;

      ctx.clearRect(0, 0, 112, 112);
      const cx = 56, cy = 56;

      // Outer dashed architectural orbit
      ctx.save();
      ctx.translate(cx, cy);
      ctx.rotate(angle * 0.65);
      ctx.strokeStyle = `rgba(${r},${g},${b},0.35)`;
      ctx.lineWidth = 1.25;
      ctx.setLineDash([4, 6]);
      ctx.beginPath();
      ctx.arc(0, 0, 48, 0, Math.PI * 2);
      ctx.stroke();
      ctx.restore();

      // Middle tilted precision ring
      ctx.save();
      ctx.translate(cx, cy);
      ctx.rotate(-angle * 1.05);
      ctx.strokeStyle = `rgba(${r},${g},${b},0.65)`;
      ctx.lineWidth = 1.6;
      ctx.beginPath();
      ctx.arc(0, 0, 36, 0.2, Math.PI * 1.45);
      ctx.stroke();
      // Orbiting satellite node
      const nx = Math.cos(0.2) * 36, ny = Math.sin(0.2) * 36;
      ctx.fillStyle = `rgb(${r},${g},${b})`;
      ctx.beginPath();
      ctx.arc(nx, ny, 3.6, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();

      // Inner solid core disc with crisp gradient (no blur!)
      const grad = ctx.createRadialGradient(cx - 8, cy - 8, 3, cx, cy, 24);
      grad.addColorStop(0, "#ffffff");
      grad.addColorStop(0.32, `rgb(${r},${g},${b})`);
      grad.addColorStop(1, `rgb(${Math.floor(r * 0.25)},${Math.floor(g * 0.25)},${Math.floor(b * 0.32)})`);
      ctx.fillStyle = grad;
      ctx.beginPath();
      ctx.arc(cx, cy, 22 + Math.sin(angle * 2) * 1.3, 0, Math.PI * 2);
      ctx.fill();

      // Crisp inner ring border
      ctx.strokeStyle = `rgba(${r},${g},${b},0.9)`;
      ctx.lineWidth = 1.5;
      ctx.beginPath();
      ctx.arc(cx, cy, 25.5, 0, Math.PI * 2);
      ctx.stroke();

      requestAnimationFrame(drawOrb);
    }
    requestAnimationFrame(drawOrb);
  }

  /* ---------- 4. Hover.dev Spotlight Border & Magnetic CTA ---------- */
  function initHoverInteractions() {
    document.querySelectorAll(".spotlight-card").forEach((card) => {
      card.addEventListener("pointermove", (e) => {
        const rect = card.getBoundingClientRect();
        card.style.setProperty("--mx", `${e.clientX - rect.left}px`);
        card.style.setProperty("--my", `${e.clientY - rect.top}px`);
      }, { passive: true });
    });

    document.querySelectorAll(".magnetic").forEach((btn) => {
      btn.addEventListener("pointermove", (e) => {
        const rect = btn.getBoundingClientRect();
        const dx = (e.clientX - (rect.left + rect.width / 2)) * 0.14;
        const dy = (e.clientY - (rect.top + rect.height / 2)) * 0.18;
        btn.style.transform = `translate(${dx.toFixed(1)}px, ${dy.toFixed(1)}px)`;
      });
      btn.addEventListener("pointerleave", () => {
        btn.style.transform = "";
      });
    });
  }

  /* ---------- 5. OriginKit Lab A: 4K Super-Res + Color/Eye-Care Split Comparator ---------- */
  function initSuperResLab() {
    const stage = document.getElementById("compare-stage");
    const canvas = document.getElementById("compare-canvas");
    const divider = document.getElementById("compare-divider");
    const handle = document.getElementById("compare-handle");
    const rightTag = document.getElementById("compare-right-tag");
    if (!stage || !canvas) return;
    const ctx = canvas.getContext("2d");

    let split = 0.52;
    let colorMode = "standard";
    const presetMeta = {
      standard: { label: "14-Tap 4K 超分 · 标准原色", tint: null },
      vivid: { label: "14-Tap 4K 超分 · 鲜艳通透", tint: "vivid" },
      cinema: { label: "14-Tap 4K 超分 · 电影质感", tint: "cinema" },
      eyecare: { label: "14-Tap 4K 超分 · 深夜护眼", tint: "eyecare" }
    };

    function render() {
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const w = stage.clientWidth;
      const h = stage.clientHeight;
      if (w <= 0 || h <= 0) return;
      canvas.width = w * dpr;
      canvas.height = h * dpr;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);

      const splitX = Math.round(w * split);
      divider.style.left = `${splitX}px`;
      handle.style.left = `${splitX}px`;

      function drawScene(sharp, preset) {
        // Architectural night cyberpunk skyline scene showing fine grid, hairlines & micro-details
        const sky = ctx.createLinearGradient(0, 0, 0, h);
        if (preset === "eyecare") {
          sky.addColorStop(0, "#1d1812");
          sky.addColorStop(1, "#2a2015");
        } else if (preset === "cinema") {
          sky.addColorStop(0, "#0b111c");
          sky.addColorStop(1, "#1e1612");
        } else if (preset === "vivid") {
          sky.addColorStop(0, "#071324");
          sky.addColorStop(1, "#1c0b22");
        } else {
          sky.addColorStop(0, "#0c121e");
          sky.addColorStop(1, "#161224");
        }
        ctx.fillStyle = sky;
        ctx.fillRect(0, 0, w, h);

        // Glowing horizon moon/orb
        const sunColor = preset === "eyecare" ? "#f59e0b" : preset === "vivid" ? "#ff2a6d" : preset === "cinema" ? "#fb923c" : "#fe2c55";
        const rad = ctx.createRadialGradient(w * 0.62, h * 0.44, 6, w * 0.62, h * 0.44, 88);
        rad.addColorStop(0, sunColor);
        rad.addColorStop(0.45, sharp ? "rgba(254,44,85,0.28)" : "rgba(254,44,85,0.16)");
        rad.addColorStop(1, "rgba(0,0,0,0)");
        ctx.fillStyle = rad;
        ctx.fillRect(0, 0, w, h);

        // Buildings & micro-windows
        const buildings = [
          [0.05, 0.36, 0.11, 0.64], [0.17, 0.24, 0.12, 0.76], [0.31, 0.42, 0.10, 0.58],
          [0.43, 0.18, 0.14, 0.82], [0.59, 0.32, 0.11, 0.68], [0.72, 0.22, 0.13, 0.78],
          [0.86, 0.38, 0.10, 0.62]
        ];
        const winCyan = preset === "eyecare" ? "#fbbf24" : preset === "vivid" ? "#22d3ee" : "#38bdf8";
        buildings.forEach(([bx, by, bw, bh], idx) => {
          const x = bx * w, y = by * h, cw = bw * w, ch = bh * h;
          ctx.fillStyle = sharp ? "#11131a" : "#181a22";
          ctx.fillRect(x, y, cw, ch);
          ctx.strokeStyle = sharp ? (idx % 2 === 0 ? "rgba(56,189,248,0.55)" : "rgba(254,44,85,0.45)") : "rgba(255,255,255,0.10)";
          ctx.lineWidth = sharp ? 1.2 : 2.8;
          ctx.strokeRect(x, y, cw, ch);

          // Fine crisp 4K window matrix vs smeared low-res blocks
          const cols = sharp ? 6 : 3;
          const rows = sharp ? 14 : 6;
          for (let r = 0; r < rows; r++) {
            for (let c = 0; c < cols; c++) {
              if ((r * 7 + c * 3 + idx) % 4 === 0) continue;
              const wx = x + 6 + (c * (cw - 12)) / cols;
              const wy = y + 8 + (r * (ch - 16)) / rows;
              const ww = Math.max(2, (cw - 16) / cols - (sharp ? 3 : 1));
              const wh = Math.max(2, (ch - 22) / rows - (sharp ? 3 : 1));
              ctx.fillStyle = (r + c + idx) % 5 === 0 ? sunColor : winCyan;
              ctx.globalAlpha = sharp ? 0.82 : 0.32;
              ctx.fillRect(wx, wy, ww, wh);
            }
          }
          ctx.globalAlpha = 1;
        });

        // Crisp 4K text sign vs blurry native text
        ctx.font = sharp ? "800 18px 'Inter', sans-serif" : "700 18px 'Inter', sans-serif";
        ctx.fillStyle = sharp ? "#ffffff" : "rgba(255,255,255,0.55)";
        ctx.fillText("XODOUYIN 4K ULTRA", w * 0.32, h * 0.82);

        if (!sharp) {
          // Simulate 1080P macroblock haze & compression softness on left half
          ctx.fillStyle = "rgba(18, 20, 28, 0.24)";
          ctx.fillRect(0, 0, w, h);
          for (let y = 0; y < h; y += 6) {
            ctx.fillStyle = "rgba(255,255,255,0.025)";
            ctx.fillRect(0, y, w, 2);
          }
        }
      }

      // Left half: Original compressed video
      ctx.save();
      ctx.beginPath();
      ctx.rect(0, 0, splitX, h);
      ctx.clip();
      ctx.filter = "blur(1.8px) contrast(0.92)";
      drawScene(false, "standard");
      ctx.restore();

      // Right half: XoDouyin 14-Tap 4K Super-Res + selected color preset
      ctx.save();
      ctx.beginPath();
      ctx.rect(splitX, 0, w - splitX, h);
      ctx.clip();
      ctx.filter = "none";
      drawScene(true, colorMode);
      ctx.restore();
    }

    let dragging = false;
    function setSplitFromClientX(clientX) {
      const rect = stage.getBoundingClientRect();
      split = Math.max(0.08, Math.min(0.92, (clientX - rect.left) / rect.width));
      render();
    }
    stage.addEventListener("pointerdown", (e) => {
      dragging = true;
      stage.setPointerCapture(e.pointerId);
      setSplitFromClientX(e.clientX);
    });
    stage.addEventListener("pointermove", (e) => { if (dragging) setSplitFromClientX(e.clientX); });
    stage.addEventListener("pointerup", () => { dragging = false; });

    document.querySelectorAll("[data-color-preset]").forEach((btn) => {
      btn.addEventListener("click", () => {
        colorMode = btn.dataset.colorPreset;
        document.querySelectorAll("[data-color-preset]").forEach((b) => b.classList.toggle("active", b === btn));
        if (rightTag) rightTag.textContent = presetMeta[colorMode].label;
        render();
      });
    });

    render();
    window.addEventListener("resize", render);
  }

  /* ---------- 6. OriginKit Lab B: 4-Layer Ad-Skip Timeline Simulator ---------- */
  function initAdSkipLab() {
    const track = document.getElementById("ad-track");
    const fill = document.getElementById("ad-fill");
    const clockEl = document.getElementById("ad-sim-clock");
    const statusEl = document.getElementById("ad-sim-status");
    const toastEl = document.getElementById("ad-toast-pill");
    const savedEl = document.getElementById("ad-saved-total");
    const playBtn = document.getElementById("ad-sim-play");
    if (!track || !fill) return;

    const totalSec = 600; // 10:00 video
    const segments = [
      { id: "intro", layer: "l4", start: 0, end: 22, color: "#8b5cf6", label: "作者片头记忆 (22s)" },
      { id: "ch", layer: "l1", start: 110, end: 162, color: "#f59e0b", label: "第 1 层 · 进度条章节广告 (52s)" },
      { id: "dm", layer: "l2", start: 280, end: 328, color: "#06b6d4", label: "第 2 层 · 弹幕空降识别 (48s)" },
      { id: "sub", layer: "l3", start: 445, end: 492, color: "#fe2c55", label: "第 3 层 · 字幕口播带货 (47s)" }
    ];
    const enabled = { l1: true, l2: true, l3: true, l4: true };
    let pos = 75;
    let playing = true;
    let savedTotal = 0;
    let skippedThisLoop = new Set();
    let toastTimer = null;

    function fmt(sec) {
      const s = Math.max(0, Math.floor(sec));
      return `${String(Math.floor(s / 60)).padStart(2, "0")}:${String(s % 60).padStart(2, "0")}`;
    }

    function drawSegments() {
      track.querySelectorAll(".ad-seg").forEach((n) => n.remove());
      segments.forEach((seg) => {
        const div = document.createElement("div");
        div.className = "ad-seg";
        div.style.left = `${(seg.start / totalSec) * 100}%`;
        div.style.width = `${((seg.end - seg.start) / totalSec) * 100}%`;
        div.style.background = seg.color;
        div.style.opacity = enabled[seg.layer] ? "0.92" : "0.14";
        div.title = seg.label;
        track.appendChild(div);
      });
    }

    function showToast(txt) {
      toastEl.textContent = txt;
      toastEl.classList.add("show");
      clearTimeout(toastTimer);
      toastTimer = setTimeout(() => toastEl.classList.remove("show"), 2600);
    }

    document.querySelectorAll("[data-ad-layer]").forEach((cb) => {
      cb.addEventListener("change", () => {
        enabled[cb.dataset.adLayer] = cb.checked;
        cb.closest(".layer-toggle")?.classList.toggle("on", cb.checked);
        drawSegments();
      });
    });

    const wrap = track.parentElement;
    wrap.addEventListener("click", (e) => {
      const rect = track.getBoundingClientRect();
      pos = Math.max(0, Math.min(totalSec - 1, ((e.clientX - rect.left) / rect.width) * totalSec));
      skippedThisLoop.clear();
    });

    if (playBtn) {
      playBtn.addEventListener("click", () => {
        playing = !playing;
        playBtn.textContent = playing ? "暂停演示" : "继续演示";
      });
    }

    drawSegments();
    let last = performance.now();
    function tick(now) {
      const dt = Math.min(0.1, (now - last) * 0.001);
      last = now;
      if (playing) {
        pos += dt * 28; // Accelerated demo clock
        if (pos >= totalSec) {
          pos = 0;
          skippedThisLoop.clear();
        }
        for (const seg of segments) {
          if (enabled[seg.layer] && pos >= seg.start && pos < seg.end && !skippedThisLoop.has(seg.id)) {
            skippedThisLoop.add(seg.id);
            const saved = Math.round(seg.end - pos);
            savedTotal += saved;
            pos = seg.end + 1;
            savedEl.textContent = `已省 ${savedTotal} 秒`;
            showToast(`⚡ 已自动跳过「${seg.label}」`);
            statusEl.textContent = `已拦截并跳过：${seg.label}`;
            break;
          }
        }
      }
      fill.style.width = `${(pos / totalSec) * 100}%`;
      clockEl.textContent = `${fmt(pos)} / 10:00`;
      requestAnimationFrame(tick);
    }
    requestAnimationFrame(tick);
  }

  /* ---------- 7. Bencho Mechanical Shortcut Keycap Deck ---------- */
  function initKeycapDeck() {
    const osdBadge = document.getElementById("osd-badge");
    const osdTitle = document.getElementById("osd-title");
    const osdSub = document.getElementById("osd-sub");
    const caps = document.querySelectorAll(".keycap");
    if (!caps.length) return;

    function trigger(cap) {
      cap.classList.add("pressed");
      setTimeout(() => cap.classList.remove("pressed"), 180);
      osdBadge.textContent = `OSD · ${cap.dataset.kbd}`;
      osdTitle.textContent = cap.dataset.title;
      osdSub.textContent = cap.dataset.sub;
    }

    caps.forEach((cap) => cap.addEventListener("click", () => trigger(cap)));
  }

  /* ---------- 8. OriginKit Multi-Platform Showcase ---------- */
  function initPlatformTabs() {
    const data = {
      douyin: {
        name: "抖音 · XoDouyin",
        icon: "douyin-icon.png",
        desc: "单窗口沉浸式刷推荐、关注、热榜、合集、图文实况与直播，彻底告别浏览器高内存与广告弹窗。",
        points: [
          "四层全场景跳过广告：进度条章节 + 弹幕/热评空降雷达 + 字幕口播扫描",
          "RTX / Intel / D3D11 内置 4K 硬件超分 + 智能零裁剪无黑边适配",
          "引力场视觉探索、观看历史 EvilCharts 仪表盘、双击空格无停顿点赞",
          "智能弹幕合并去重、直播间发弹幕、评论动图与作者主页一键直达"
        ],
        specs: [
          ["解码引擎", "原生 Media Foundation / AVF"],
          ["超分管线", "10/14-Tap 4K RCAS"],
          ["网络链路", "国内直连 + 边缘预热"],
          ["桌面集成", "Smooth SMTC Logo 适配"]
        ]
      },
      bili: {
        name: "哔哩哔哩 · MyBili",
        icon: "bilibili-icon.png",
        desc: "原生硬解播放 4K/HDR/杜比画质与番剧，内置 6 分钟分段弹幕、空降助手联动与多窗口独立观影。",
        points: [
          "DASH 原生硬解，无需 Electron 或外部 FFmpeg 依赖",
          "一键打通 B 站空降助手（bsbsb.top 预设）+ 本地章节/弹幕双保险去广告",
          "支持 AI 视频总结、CC/AI 字幕与 ±0.1s 同步微调、一键三连与收藏夹批量管理",
          "支持听视频后台模式、按 UP 主记住专属倍速、多窗口并排看番"
        ],
        specs: [
          ["最高规格", "4K 60fps / 120fps"],
          ["弹幕系统", "Protobuf 分段 + 合并去重"],
          ["空降引擎", "SponsorBlock + 弹幕雷达"],
          ["网络链路", "国内直连 + CDN 优选"]
        ]
      },
      youtube: {
        name: "YouTube · MyYouTube",
        icon: "youtube-icon.png",
        desc: "纯 Go 原生 SABR 硬件解码播放，免 yt-dlp、免 Node.js，内置中英双语字幕翻译与 SponsorBlock。",
        points: [
          "纯 Go 直出 4K60 硬件流，跳过片前贴片广告等待",
          "SponsorBlock 社区库 + 章节/字幕口播广告四层联合跳过",
          "多语种 CC 字幕与评论区实时译中，支持逐帧步进与无损截图",
          "海外平台智能走系统/自定义代理，与国内平台互不干扰"
        ],
        specs: [
          ["流协议", "纯 Go 原生 SABR"],
          ["外部依赖", "0 (免 yt-dlp / FFmpeg)"],
          ["字幕能力", "中英双语 + 时间偏移"],
          ["代理策略", "仅海外平台自动分流"]
        ]
      },
      hongguo: {
        name: "红果短剧 · MyHongguo",
        icon: "hongguo-icon.png",
        desc: "不用装安卓模拟器！电脑原生直看海量免费真人短剧、漫剧与 AI 剧，连播追剧零广告干扰。",
        points: [
          "免登录免费看全集，原生窗口丝滑切集与选季追剧",
          "支持追剧进度自动云端/本地同步与「未看完」智能筛选",
          "支持连播、倍速记忆、睡眠定时与 4K 显卡超分画质增强",
          "Windows 缺失 HEVC 扩展时自动检测并引导一键安装"
        ],
        specs: [
          ["运行方式", "原生桌面 (免模拟器)"],
          ["画质增强", "低清 4× 升频至 2K/4K"],
          ["追剧同步", "JSON 导入/导出跨端同步"],
          ["网络链路", "国内高速直连"]
        ]
      },
      tvbox: {
        name: "TVBox 影视 · MyTV",
        icon: "tvbox-icon.png",
        desc: "内置影视订阅解析、网盘直连与 M3U 直播源，自带 HLS 切片广告过滤与 DLNA 投屏。",
        points: [
          "兼容主流 T4 / CMS 站点订阅与 alist-tvbox 聚合接口",
          "直连 OpenList / WebDAV / 夸克网盘原画播放",
          "内置 HLS 短插播广告自动过滤 + 自定义片头片尾跳过",
          "支持 DLNA 局域网投屏与一键呼出外部播放器（mpv / PotPlayer）"
        ],
        specs: [
          ["订阅兼容", "T4 / CMS / M3U / WebDAV"],
          ["广告拦截", "M3U8 切片过滤 + 片头跳过"],
          ["投屏协议", "原生 SSDP / DLNA"],
          ["画质增强", "GPU 超分 + 电影/护眼预设"]
        ]
      },
      tiktok: {
        name: "TikTok · MyTikTok",
        icon: "tiktok-icon.png",
        desc: "全球短视频原生沉浸体验，自动拉取 WebVTT 原生字幕并实时翻译中文，支持区域切换。",
        points: [
          "多语言 WebVTT 字幕自动翻译为简体/繁体中文",
          "支持账号会话独立持久保存、无水印原画下载",
          "支持按地区切换内容流与海外独立代理配置",
          "全面兼容按作者记倍速、逐帧查看与一键高清截图"
        ],
        specs: [
          ["字幕翻译", "WebVTT 自动译中"],
          ["账号隔离", "独立会话保险箱"],
          ["下载能力", "原画直下 + 进度管理"],
          ["代理策略", "与 YouTube 共用海外代理"]
        ]
      },
      live: {
        name: "聚合直播 · MyLive",
        icon: "live-icon.png",
        desc: "单窗口汇聚抖音、B站、虎牙、斗鱼、Twitch 直播间，全屏右侧呼出极速换台抽屉。",
        points: [
          "跨平台统一关注列表，开播状态实时检测与一键换台",
          "全屏悬停右边缘呼出换台抽屉，切台无需退出全屏",
          "支持多路分屏同屏看多场赛事/直播，单路独立静音",
          "原生硬解低延迟拉流 + 4K 显卡超分清晰度拉满"
        ],
        specs: [
          ["聚合平台", "抖音 / B站 / 虎牙 / 斗鱼 / Twitch"],
          ["观赛模式", "多路分屏 + 独立音量"],
          ["交互体验", "全屏右侧极速换台抽屉"],
          ["数据迁移", "关注列表支持导出同步"]
        ]
      },
      audio: {
        name: "听书与广播 · 喜马拉雅 & 番茄",
        icon: "ximalaya-icon.png",
        desc: "一边看视频或写代码一边后台托盘听有声书、相声与小说 TTS，无缝对接系统媒体控制。",
        points: [
          "最小化至系统托盘继续播放，完美响应键盘多媒体键",
          "支持 Smooth / Windows SMTC 实时显示书名、进度与品牌 Logo",
          "支持 10 段发烧 EQ 人声增强预设与睡眠定时（15/30/45/60 分）",
          "番茄小说与漫画阅读器内置，支持图文/TTS 双模式切换"
        ],
        specs: [
          ["后台播放", "系统托盘低占用常驻"],
          ["媒体联动", "SMTC / Now Playing / MPRIS"],
          ["音频调校", "10段 EQ + 睡眠定时"],
          ["资源占用", "纯音频极低内存开销"]
        ]
      }
    };

    const stage = document.getElementById("platform-stage");
    const tabs = document.querySelectorAll(".tab-btn");
    if (!stage || !tabs.length) return;

    function renderPlatform(key) {
      const p = data[key];
      if (!p) return;
      tabs.forEach((t) => t.classList.toggle("active", t.dataset.plat === key));
      stage.innerHTML = `
        <div>
          <div class="platform-head">
            <img src="${p.icon}" alt="${p.name}" />
            <div>
              <h3>${p.name}</h3>
            </div>
          </div>
          <p style="margin:0;color:var(--text-secondary);font-size:14.5px;line-height:1.65;">${p.desc}</p>
          <ul class="platform-points">
            ${p.points.map((pt) => `<li><span class="check-dot">✓</span><span>${pt}</span></li>`).join("")}
          </ul>
        </div>
        <div class="platform-spec-panel">
          ${p.specs.map(([k, v]) => `<div class="spec-cell"><div class="k">${k}</div><div class="v">${v}</div></div>`).join("")}
        </div>
      `;
    }

    tabs.forEach((t) => t.addEventListener("click", () => renderPlatform(t.dataset.plat)));
    renderPlatform("douyin");
  }

  /* ---------- 9. EvilCharts Interactive SVG Benchmarks ---------- */
  function initEvilCharts() {
    // Chart 1: Super-Resolution Clarity Bar Chart
    const c1 = document.getElementById("chart-sr");
    const tip1 = document.getElementById("tip-sr");
    if (c1) {
      const bars = [
        { label: "原生双线性", val: 16, col: "#52525b", note: "基准 1.0×" },
        { label: "旧版 5-Tap", val: 28, col: "#71717a", note: "1.75× 偏糊" },
        { label: "10-Tap 4K", val: 64, col: "#06b6d4", note: "4.0× · <0.8ms 60fps" },
        { label: "14-Tap 极致", val: 76, col: "#fe2c55", note: "4.75× · 噪点 -35%" }
      ];
      const W = 460, H = 200, padL = 36, padB = 34, padT = 18, padR = 16;
      const plotW = W - padL - padR, plotH = H - padT - padB;
      let svg = `<svg viewBox="0 0 ${W} ${H}" width="100%" style="display:block;overflow:visible">`;
      [0, 20, 40, 60, 80].forEach((v) => {
        const y = padT + plotH - (v / 80) * plotH;
        svg += `<line x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}" stroke="currentColor" stroke-opacity="0.1" stroke-dasharray="3 4"/>`;
        svg += `<text x="${padL - 8}" y="${y + 4}" text-anchor="end" font-size="10" fill="currentColor" fill-opacity="0.45" class="mono">${v}</text>`;
      });
      const step = plotW / bars.length;
      bars.forEach((b, i) => {
        const bw = step * 0.52;
        const x = padL + i * step + (step - bw) / 2;
        const bh = (b.val / 80) * plotH;
        const y = padT + plotH - bh;
        svg += `<g class="ec-bar" data-idx="${i}" style="cursor:pointer">
          <rect x="${x}" y="${y}" width="${bw}" height="${bh}" rx="6" fill="${b.col}"/>
          <text x="${x + bw / 2}" y="${y - 6}" text-anchor="middle" font-size="11" font-weight="800" fill="${b.col}" class="mono">${b.val}</text>
          <text x="${x + bw / 2}" y="${H - 12}" text-anchor="middle" font-size="11" fill="currentColor" fill-opacity="0.72">${b.label}</text>
        </g>`;
      });
      svg += `</svg>`;
      c1.innerHTML = svg;
      c1.querySelectorAll(".ec-bar").forEach((g) => {
        g.addEventListener("pointerenter", (e) => {
          const b = bars[Number(g.dataset.idx)];
          const rect = c1.getBoundingClientRect();
          tip1.textContent = `${b.label}：清晰度 ${b.val}（${b.note}）`;
          tip1.style.left = `${e.clientX - rect.left}px`;
          tip1.style.top = `${e.clientY - rect.top}px`;
          tip1.classList.add("show");
        });
        g.addEventListener("pointerleave", () => tip1.classList.remove("show"));
      });
    }

    // Chart 2: Decode & Switch Latency Curve (v0.3.46 -> v0.3.51)
    const c2 = document.getElementById("chart-lat");
    const tip2 = document.getElementById("tip-lat");
    if (c2) {
      const pts = [
        { ver: "v0.3.46", ms: 185, note: "旧版冷切换" },
        { ver: "v0.3.48", ms: 120, note: "10-Tap GPU 重构" },
        { ver: "v0.3.49", ms: 46, note: "三区 RAM + 共享着色器" },
        { ver: "v0.3.50", ms: 20, note: "0ms VSR 温热复用 + 4× Split" },
        { ver: "v0.3.51", ms: 18, note: "全场景去广告 + 零开销色彩管线" }
      ];
      const W = 460, H = 200, padL = 40, padB = 34, padT = 18, padR = 22;
      const plotW = W - padL - padR, plotH = H - padT - padB;
      const coords = pts.map((p, i) => ({
        ...p,
        x: padL + (i / (pts.length - 1)) * plotW,
        y: padT + plotH - (p.ms / 200) * plotH
      }));
      const lineD = coords.map((p, i) => `${i === 0 ? "M" : "L"}${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(" ");
      const areaD = `${lineD} L${coords[coords.length - 1].x},${padT + plotH} L${coords[0].x},${padT + plotH} Z`;

      let svg = `<svg viewBox="0 0 ${W} ${H}" width="100%" style="display:block;overflow:visible">
        <defs>
          <linearGradient id="ecArea" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="#06b6d4" stop-opacity="0.32"/>
            <stop offset="100%" stop-color="#06b6d4" stop-opacity="0.01"/>
          </linearGradient>
        </defs>`;
      [0, 50, 100, 150, 200].forEach((v) => {
        const y = padT + plotH - (v / 200) * plotH;
        svg += `<line x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}" stroke="currentColor" stroke-opacity="0.1" stroke-dasharray="3 4"/>`;
        svg += `<text x="${padL - 8}" y="${y + 4}" text-anchor="end" font-size="10" fill="currentColor" fill-opacity="0.45" class="mono">${v}ms</text>`;
      });
      svg += `<path d="${areaD}" fill="url(#ecArea)"/>`;
      svg += `<path d="${lineD}" fill="none" stroke="#06b6d4" stroke-width="2.6" stroke-linejoin="round"/>`;
      coords.forEach((p, i) => {
        svg += `<g class="ec-pt" data-idx="${i}" style="cursor:pointer">
          <circle cx="${p.x}" cy="${p.y}" r="11" fill="transparent"/>
          <circle cx="${p.x}" cy="${p.y}" r="4.5" fill="#09090b" stroke="#06b6d4" stroke-width="2.4"/>
          <text x="${p.x}" y="${H - 12}" text-anchor="middle" font-size="10.5" fill="currentColor" fill-opacity="0.72" class="mono">${p.ver}</text>
        </g>`;
      });
      svg += `</svg>`;
      c2.innerHTML = svg;
      c2.querySelectorAll(".ec-pt").forEach((g) => {
        g.addEventListener("pointerenter", (e) => {
          const p = coords[Number(g.dataset.idx)];
          const rect = c2.getBoundingClientRect();
          tip2.textContent = `${p.ver}：首帧切换 ${p.ms}ms · ${p.note}`;
          tip2.style.left = `${e.clientX - rect.left}px`;
          tip2.style.top = `${e.clientY - rect.top}px`;
          tip2.classList.add("show");
        });
        g.addEventListener("pointerleave", () => tip2.classList.remove("show"));
      });
    }
  }

  /* ---------- 10. Live Cloudflare R2 (xo.976896.xyz) + GitHub Releases Auto-Detect Download Center ---------- */
  function initDownloadCenter() {
    const assetsEl = document.getElementById("dl-assets");
    const verEls = document.querySelectorAll("[data-live-ver]");
    const starEl = document.getElementById("gh-stars");
    const channelBtns = document.querySelectorAll("[data-dl-channel]");
    const osBtns = document.querySelectorAll("[data-dl-os]");

    const R2_PUBLIC_BASE = "https://xo.976896.xyz/mydouyin";
    const isHostedHTTP = window.location.protocol === "http:" || window.location.protocol === "https:";

    let activeOS = "windows";
    let activeChannel = "r2";
    let releaseTag = DEFAULT_VER;
    let releaseAssets = [
      { name: "XoDouyin.exe", size: 0, os: "windows", ext: ".exe", url: `https://github.com/${REPO}/releases/latest/download/XoDouyin.exe`, r2Url: `${R2_PUBLIC_BASE}/XoDouyin.exe` },
      { name: "GitHub Releases 全部安装包列表", size: 0, os: "all", ext: "", url: `https://github.com/${REPO}/releases/latest`, r2Url: `https://github.com/${REPO}/releases/latest` }
    ];

    function getExt(name) {
      const low = name.toLowerCase();
      if (low.endsWith(".tar.gz")) return ".tar.gz";
      const idx = low.lastIndexOf(".");
      return idx >= 0 ? low.slice(idx) : "";
    }

    function classifyAsset(name, serverPlatform) {
      if (serverPlatform && ["windows", "macos", "linux", "mobile"].includes(serverPlatform)) {
        return serverPlatform;
      }
      const low = name.toLowerCase();
      const ext = getExt(name);
      if (ext === ".exe" || ext === ".msi" || low.includes("win")) return "windows";
      if (ext === ".dmg" || ext === ".pkg" || low.includes("mac") || low.includes("darwin")) return "macos";
      if (ext === ".deb" || ext === ".rpm" || ext === ".appimage" || low.includes("linux")) return "linux";
      if (ext === ".ipa" || ext === ".apk" || low.includes("ios") || low.includes("android")) return "mobile";
      if (ext === ".zip" || ext === ".tar.gz") {
        if (low.includes("arm64") || low.includes("amd64") || low.includes("x64")) {
          if (low.includes("darwin") || low.includes("mac")) return "macos";
          if (low.includes("linux")) return "linux";
          return "windows";
        }
      }
      return "other";
    }

    function assetTagLabel(name) {
      const low = name.toLowerCase();
      const ext = getExt(name).toUpperCase();
      if (low.includes("setup") || ext === ".MSI") return `安装版 ${ext}`;
      if (low.includes("arm64") && ext === ".DMG") return `Apple Silicon ${ext}`;
      if ((low.includes("amd64") || low.includes("intel")) && ext === ".DMG") return `Intel Mac ${ext}`;
      if (ext === ".IPA") return "iOS 未签名 .IPA";
      if (ext === ".EXE") return "便携直跑 .EXE";
      if (ext === ".APPIMAGE") return "Linux .AppImage";
      return ext ? `安装包 ${ext}` : "完整发布页";
    }

    function resolveDownload(a) {
      if (activeChannel === "r2" && a.os !== "all") {
        return { href: a.r2Url || `${R2_PUBLIC_BASE}/${encodeURIComponent(a.name)}`, badge: "R2 极速直连" };
      }
      if (activeChannel === "mirror" && a.url.includes("/releases/download/")) {
        return { href: MIRROR_PREFIX + a.url, badge: "国内镜像加速" };
      }
      return { href: a.url, badge: "GitHub 直链" };
    }

    function renderAssets() {
      if (!assetsEl) return;
      channelBtns.forEach((b) => b.classList.toggle("active", b.dataset.dlChannel === activeChannel));
      const filtered = releaseAssets.filter((a) => a.os === activeOS || a.os === "all");
      const list = filtered.length ? filtered : releaseAssets.slice(0, 4);
      assetsEl.innerHTML = list.map((a) => {
        const mb = a.size > 0 ? `${(a.size / 1048576).toFixed(1)} MB` : assetTagLabel(a.name);
        const kindTag = a.size > 0 ? `${assetTagLabel(a.name)} · ${mb}` : mb;
        const { href, badge } = resolveDownload(a);
        return `<a class="asset-card" href="${href}" target="_blank" rel="noopener">
          <div class="asset-name">${a.name}</div>
          <div class="asset-meta"><span>${kindTag}</span><span style="color:var(--crimson)">${badge} ↗</span></div>
        </a>`;
      }).join("");
    }

    osBtns.forEach((b) => {
      b.addEventListener("click", () => {
        activeOS = b.dataset.dlOs;
        osBtns.forEach((x) => x.classList.toggle("active", x === b));
        renderAssets();
      });
    });

    channelBtns.forEach((b) => {
      b.addEventListener("click", () => {
        activeChannel = b.dataset.dlChannel;
        renderAssets();
      });
    });

    renderAssets();

    function applyReleasePayload(j) {
      if (!j || !j.tag_name) return false;
      releaseTag = j.tag_name;
      verEls.forEach((el) => { el.textContent = releaseTag; });
      if (typeof j.stars === "number" && starEl) {
        starEl.textContent = `★ ${j.stars}`;
      }
      // Dynamically prepend newer release into changelog list when a brand-new tag ships
      const clList = document.querySelector(".changelog-list");
      if (clList) {
        const firstVer = clList.querySelector(".cl-ver");
        if (firstVer && firstVer.textContent.trim() !== releaseTag && !clList.querySelector(`[data-live-cl="${releaseTag}"]`)) {
          const item = document.createElement("div");
          item.className = "cl-item";
          item.setAttribute("data-live-cl", releaseTag);
          const dateStr = j.published_at ? String(j.published_at).slice(0, 10) : new Date().toISOString().slice(0, 10);
          const summary = (j.body || "已同步最新版本安装包至 Cloudflare R2 全球边缘节点，支持全平台极速直连与客户端内增量热更新。")
            .replace(/^#+\s.*$/gm, "")
            .replace(/[*_`>#-]/g, " ")
            .replace(/\s+/g, " ")
            .trim()
            .slice(0, 140);
          item.innerHTML = `<div class="cl-head"><span class="cl-ver">${releaseTag}</span><span class="cl-date">${dateStr}</span></div><p>${summary}</p>`;
          clList.prepend(item);
        }
      }
      if (Array.isArray(j.assets) && j.assets.length > 0) {
        const namesLower = new Set(j.assets.map((x) => (x.name || "").toLowerCase()));
        const hasXoExe = namesLower.has("xodouyin.exe");
        const hasXoSetup = [...namesLower].some((n) => n.startsWith("xodouyin-setup-"));
        const parsed = j.assets
          .filter((a) => {
            const n = (a.name || "").toLowerCase();
            if (!n || n.endsWith(".sig") || n.includes("delta") || n.endsWith(".json") || n === "sha256sums") return false;
            // Hide legacy bridge duplicates when XoDouyin equivalents are present
            if (hasXoExe && n === "mydouyin.exe") return false;
            if (hasXoSetup && n.startsWith("mydouyin-setup-")) return false;
            return true;
          })
          .map((a) => {
            const r2Base = (j.r2_base || R2_PUBLIC_BASE).replace(/\/$/, "");
            return {
              name: a.name,
              size: a.size || 0,
              os: classifyAsset(a.name, a.platform),
              ext: a.ext || getExt(a.name),
              url: a.browser_download_url || `https://github.com/${REPO}/releases/download/${encodeURIComponent(releaseTag)}/${encodeURIComponent(a.name)}`,
              r2Url: a.r2_versioned_url || a.r2_url || `${r2Base}/releases/${encodeURIComponent(releaseTag)}/${encodeURIComponent(a.name)}`
            };
          });
        if (parsed.length > 0) {
          releaseAssets = parsed;
          renderAssets();
        }
      }
      return true;
    }

    // Auto-detect real assets in priority order:
    // 1. Same-origin Cloudflare Pages Edge API (/api/latest -> reads R2 bucket server-side, zero CORS)
    // 2. Public Cloudflare Pages Edge API (works from GitHub Pages / custom domains / local preview, CORS=*)
    // 3. Direct Cloudflare R2 manifest (https://xo.976896.xyz/mydouyin/release-latest.json)
    // 4. GitHub Releases API (Kian0-cell/MyDouyin)
    async function loadLiveRelease() {
      const bust = Math.floor(Date.now() / 30000);
      const candidates = [
        ...(isHostedHTTP ? [`/api/latest?t=${bust}`] : []),
        `https://xodouyin.pages.dev/api/latest?t=${bust}`,
        `${R2_PUBLIC_BASE}/release-latest.json`,
        `https://api.github.com/repos/${REPO}/releases/latest`
      ];
      for (const ep of candidates) {
        try {
          const r = await fetch(ep, { cache: "no-store" });
          if (!r.ok) continue;
          const j = await r.json();
          if (applyReleasePayload(j)) break;
        } catch (_) {}
      }
      fetch(`https://api.github.com/repos/${REPO}`)
        .then((r) => (r.ok ? r.json() : null))
        .then((j) => {
          if (j && typeof j.stargazers_count === "number" && starEl) {
            starEl.textContent = `★ ${j.stargazers_count}`;
          }
        })
        .catch(() => {});
    }
    loadLiveRelease();
  }

  /* ---------- 11. Transitions.dev Scroll Choreography & Counter Micro-Interactions ---------- */
  function initScrollReveal() {
    const els = document.querySelectorAll(".reveal");
    if (!("IntersectionObserver" in window)) {
      els.forEach((el) => el.classList.add("in"));
      return;
    }
    const io = new IntersectionObserver((entries) => {
      entries.forEach((en) => {
        if (en.isIntersecting) {
          en.target.classList.add("in");
          io.unobserve(en.target);
        }
      });
    }, { threshold: 0.02, rootMargin: "0px 0px -16px 0px" });
    els.forEach((el) => io.observe(el));
    window.addEventListener("hashchange", () => {
      els.forEach((el) => el.classList.add("in"));
    });
  }

  /* ---------- Boot All Engines ---------- */
  document.addEventListener("DOMContentLoaded", () => {
    initPaperShader();
    initOrbConsole();
    initHoverInteractions();
    initSuperResLab();
    initAdSkipLab();
    initKeycapDeck();
    initPlatformTabs();
    initEvilCharts();
    initDownloadCenter();
    initScrollReveal();
  });
})();
