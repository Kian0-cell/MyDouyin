/**
 * XoDouyin Edge Turbo v5.2
 * (8MB Video Chunk Edge Cache + 2x Deep Lookahead 64MB + Anti-Signature-Churn Key + Zero-403 GitHub Release Mirror + Anti-Poison Smart DoH)
 *
 * 完整端点（保留全部 v4 能力并全面扩容升级至 v5.2）：
 * - GET  /                           : XoDouyin 暗黑液态玻璃控制台 v5.2（含跨洋检测、ECS 诊断、视频预热测试、防403最新版加速下载）
 * - GET  /health | /ping             : 节点探活、机房、国家/城市、运营商、是否跨洋绕路 (crossOcean)、ECS 子网
 * - GET  /speed?kb=1024              : 零拷贝流式下行带宽测速
 * - GET  /dns?name=...&type=A        : 双层热缓存 + 国内三路纯中文 DoH(阿里+腾讯+360 带真实 IP ECS，彻底杜绝 CF 2ms 截胡毒化) / 海外三路竞速
 * - GET  /dns/batch?hosts=...        : 按 机房+国家+ASN 隔离缓存的冷启动批量预热（SWR 零等待）
 * - GET/POST /dns-query              : 标准 RFC 8484 私人加密 DoH
 * - GET  /platforms/health           : 五大平台真实可用端点并发体检（绿灯 200/204）
 * - GET  /expand?url=...             : 抖音/B站/YouTube/TikTok 官方分享短链展开
 * - GET  /smart/route?url=...        : 智能分流建议（直连 vs 边缘加速 + 跨洋防绕路判定）
 * - GET  /cdn/probe?urls=a,b,c       : 多 CDN 并发 TTFB 测速排序
 * - GET  /img?url=...                : 白名单封面/头像 7 天边缘强缓存
 * - GET  /media?url=...              : 8MB 分片边缘强缓存（完美对齐客户端 4MB 块）+ 防签名失效 Key + 双分片并发深度预读 (64MB 窗口)
 * - GET  /media/prewarm?url=...      : 下一条视频首段 2×4MB 提前预热进 Cloudflare 边缘缓存，滑到即秒播 HIT
 * - GET  /media/race?urls=a,b,c      : 缓存前置命中 + 多线路 CDN 并发竞速 + 8MB 落盘缓存 + 双分片预读
 * - GET  /hls?url=...                : HLS (.m3u8) 直播/点播分片重写与边缘缓存
 * - GET  /app/config                 : XoDouyin 客户端动态加速配置
 * - GET  /gh/latest | /gh/dl/<t>/<f> : 三层防 403 零限流 Release 直读（无视 GitHub API 60次/小时限流）+ 断点续传/边缘 24h 缓存加速下载
 *
 * 免密直连：未绑定 EDGE_TOKEN 密钥时直接免密放行；若未来在 CF 后台重新绑定 EDGE_TOKEN，自动启用 X-Edge-Token 鉴权。
 * 可选环境变量：GITHUB_TOKEN（不填也能 100% 免 403 正常加载全部 Release 与加速下载）。
 */

const VERSION = "5.2.0";
const REPO = "Kian0-cell/MyDouyin";

const PREWARM_HOSTS = [
  "www.douyin.com",
  "live.douyin.com",
  "v26-web.douyinvod.com",
  "p3-pc-sign.douyinpic.com",
  "api.bilibili.com",
  "api.live.bilibili.com",
  "i0.hdslb.com",
  "upos-sz-mirrorcos.bilivideo.com",
  "p3-reading-sign.fqnovelpic.com",
  "www.youtube.com",
  "www.tiktok.com",
  "api.github.com"
];

const CN_DOMAINS = [
  "douyin.com", "douyinpic.com", "douyinvod.com", "douyincdn.com",
  "bytedance.com", "byteimg.com", "bytecdn.cn", "snssdk.com", "amemv.com", "zjcdn.com", "ixigua.com",
  "bilibili.com", "bilivideo.com", "bilivideo.cn", "hdslb.com", "biliapi.net", "biliapi.com",
  "fqnovelpic.com", "fqnovelvod.com", "fqnovel.com", "toutiao.com", "pstatp.com"
];

const IMG_ALLOW_SUFFIXES = [
  "douyinpic.com", "byteimg.com", "pstatp.com",
  "hdslb.com", "biliimg.com",
  "fqnovelpic.com",
  "ytimg.com", "ggpht.com",
  "tiktokcdn.com", "tiktokcdn-us.com"
];

const MEDIA_ALLOW_SUFFIXES = [
  "douyinvod.com", "douyincdn.com", "zjcdn.com", "bytecdn.cn", "snssdk.com", "ixigua.com",
  "bilivideo.com", "bilivideo.cn", "akamaized.net", "hdslb.com",
  "googlevideo.com",
  "tiktokcdn.com", "tiktokcdn-us.com", "tiktokv.com",
  "fqnovelvod.com", "fqnovel.com",
  "rr.tv", "rrsp.com"
];

const SHORT_LINK_HOSTS = [
  "v.douyin.com", "b23.tv", "youtu.be", "vm.tiktok.com", "vt.tiktok.com"
];

// 亚太 / 中国周边近距 Cloudflare 机房 IATA 集合（含企业版国内节点）
const NEAR_CN_COLOS = new Set([
  "HKG", "MFM", "TPE", "KHH", "SIN", "NRT", "HND", "KIX", "OKA", "FUK", "ICN",
  "BKK", "KUL", "MNL", "SGN", "HAN", "CGK",
  "PEK", "PKX", "PVG", "SHA", "CAN", "SZX", "CTU", "CKG", "TSN", "TAO", "FOC",
  "XMN", "WUH", "XIY", "CSX", "NKG", "HGH", "NGB", "CGO", "SHE", "DLC", "TYN",
  "TNA", "HRB", "URC", "KMG", "HFE", "KHN", "HAK", "SYX", "ZUH", "SJW", "LHW"
]);

// 使用各平台轻量真实静态端点，避免 WAF 假 403/404/412
const PLATFORM_PROBES = [
  { id: "douyin", name: "抖音主站", url: "https://www.douyin.com/favicon.ico" },
  { id: "bili", name: "B站主站", url: "https://www.bilibili.com/favicon.ico" },
  { id: "hongguo", name: "红果/番茄", url: "https://fanqienovel.com/favicon.ico" },
  { id: "youtube", name: "YouTube", url: "https://www.youtube.com/generate_204" },
  { id: "github", name: "GitHub 更新源", url: "https://github.com/Kian0-cell/MyDouyin" }
];

const DESKTOP_UA =
  "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36";

// v5.2 视频边缘缓存大扩容：单分片上限从 2MB -> 8MB（100% 覆盖客户端 directRangeBlockSize=4MB 与 4K 高码率块）
const MAX_CACHEABLE_CHUNK = 8 * 1024 * 1024;   // 8 MiB
const DEFAULT_PREWARM_CHUNK = 4 * 1024 * 1024; // 4 MiB（与桌面端 direct_range.go 4MB 对齐块完美咬合）
const MAX_LOOKAHEAD_WINDOW = 64 * 1024 * 1024; // 64 MiB 深度预读窗口（原 v4 仅 12MB）
const LOOKAHEAD_DEPTH = 2;                     // 并发预读后 2 个分片（k+1 与 k+2）
const MEDIA_CACHE_TTL_SEC = 3600;              // 1 小时边缘热缓存

// 易变鉴权参数（剥离后不改变视频内容身份，可让换签重播依然 HIT 边缘缓存）
const VOLATILE_AUTH_PARAMS = new Set([
  "auth_key", "sign", "signature", "x-expires", "x-signature", "expires", "expire",
  "deadline", "trid", "upsig", "uparams", "buvid", "mid", "uipk", "bvc", "nettype",
  "orderid", "os", "build", "logo", "agrr", "wssecret", "wstime", "token", "l", "rc"
]);

const MEM_DNS = new Map();
let MEM_REL = null; // { data, exp }

function memGet(key) {
  const ent = MEM_DNS.get(key);
  if (!ent) return null;
  if (Date.now() > ent.exp) { MEM_DNS.delete(key); return null; }
  return ent.val;
}

function memSet(key, val, ttlSec) {
  if (MEM_DNS.size > 450) {
    const now = Date.now();
    for (const [k, v] of MEM_DNS) if (now > v.exp) MEM_DNS.delete(k);
    if (MEM_DNS.size > 450) MEM_DNS.clear();
  }
  MEM_DNS.set(key, { val, exp: Date.now() + ttlSec * 1000 });
}

function matchSuffix(host, list) {
  const h = (host || "").toLowerCase();
  return list.some(d => h === d || h.endsWith("." + d));
}

function isPrivateOrIPHost(host) {
  const h = (host || "").toLowerCase();
  if (!h || h === "localhost" || h.endsWith(".local") || h.endsWith(".internal")) return true;
  if (/^(\d{1,3}\.){3}\d{1,3}$/.test(h)) return true;
  if (h.includes(":")) return true;
  return false;
}

function checkAuth(request, env, url) {
  const secret = env && env.EDGE_TOKEN ? String(env.EDGE_TOKEN).trim() : "";
  if (!secret) return true; // 免密模式：未绑定 EDGE_TOKEN 直接放行
  const hdr = (request.headers.get("X-Edge-Token") || "").trim();
  const q = (url.searchParams.get("token") || "").trim();
  return hdr === secret || q === secret;
}

// 从请求方真实 IP 提取脱敏子网（IPv4 /24 或 IPv6 /48），用于 EDNS Client Subnet 全球动态就近解析
function getClientECS(request) {
  const ip = (request.headers.get("CF-Connecting-IP") || "").trim();
  const m = ip.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.\d{1,3}$/);
  if (m) return `${m[1]}.${m[2]}.${m[3]}.0/24`;
  if (ip.includes(":")) {
    const parts = ip.split(":").slice(0, 3).map(p => p || "0");
    return `${parts.join(":")}::/48`;
  }
  return "";
}

function isCrossOceanForClient(country, colo) {
  const cc = (country || "").toUpperCase();
  const c = (colo || "").toUpperCase();
  if (!c || c === "EDGE" || c === "UNKNOWN") return false;
  if (cc === "CN" || cc === "HK" || cc === "MO" || cc === "TW") {
    return !NEAR_CN_COLOS.has(c);
  }
  return false;
}

function corsHeaders(extra = {}) {
  return {
    "Access-Control-Allow-Origin": "*",
    "Access-Control-Allow-Methods": "GET, HEAD, POST, OPTIONS",
    "Access-Control-Allow-Headers": "Content-Type, Range, If-Range, X-Edge-Token, X-Orig-Referer, X-Orig-UA",
    "Access-Control-Expose-Headers": "Content-Length, Content-Range, Accept-Ranges, Content-Disposition, X-Edge-Colo, X-Edge-Country, X-Edge-Cross-Ocean, X-Edge-Cache, X-Edge-Lookahead, X-Edge-Race-Winner, X-Edge-Version",
    ...extra
  };
}

function jsonResp(data, status = 200, extra = {}) {
  return new Response(JSON.stringify(data), {
    status,
    headers: corsHeaders({ "Content-Type": "application/json; charset=utf-8", ...extra })
  });
}

async function fetchWithTimeout(url, init = {}, ms = 1800) {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), ms);
  try {
    return await fetch(url, { ...init, signal: ctrl.signal });
  } finally {
    clearTimeout(timer);
  }
}

function inferReferer(hostname) {
  const h = (hostname || "").toLowerCase();
  if (h.includes("hdslb") || h.includes("bili") || h.includes("akamaized")) return "https://www.bilibili.com/";
  if (h.includes("ytimg") || h.includes("ggpht") || h.includes("googlevideo")) return "https://www.youtube.com/";
  if (h.includes("tiktok")) return "https://www.tiktok.com/";
  if (h.includes("fqnovel")) return "https://fanqienovel.com/";
  return "https://www.douyin.com/";
}

function resolveUpstreamHeaders(request, targetURL) {
  const ua = request.headers.get("X-Orig-UA") || DESKTOP_UA;
  const referer = request.headers.get("X-Orig-Referer") || inferReferer(targetURL.hostname);
  return { ua, referer };
}

function parseByteRange(rangeHeader) {
  if (!rangeHeader) return null;
  const m = rangeHeader.match(/^bytes=(\d+)-(\d*)$/i);
  if (!m) return null;
  const start = Number(m[1]);
  const end = m[2] === "" ? null : Number(m[2]);
  if (!Number.isFinite(start) || (end !== null && (!Number.isFinite(end) || end < start))) return null;
  return { start, end };
}

function validateMediaURL(raw) {
  let u;
  try { u = new URL(raw); } catch { return null; }
  if (!["http:", "https:"].includes(u.protocol) || isPrivateOrIPHost(u.hostname)) return null;
  if (!matchSuffix(u.hostname, MEDIA_ALLOW_SUFFIXES)) return null;
  return u;
}

// 防签名失效的规范化视频缓存 Key：保留视频身份参数，剥离易变鉴权噪声，大幅提升二次回看/切线 HIT 率
function canonicalMediaID(targetURL) {
  const host = targetURL.hostname.toLowerCase();
  const path = targetURL.pathname;
  const kept = [];
  const entries = [...targetURL.searchParams.entries()].sort((a, b) => a[0].localeCompare(b[0]));
  for (const [k, v] of entries) {
    const lk = k.toLowerCase();
    if (VOLATILE_AUTH_PARAMS.has(lk)) continue;
    // YouTube/通用短路径强保留视频身份键，其它域名保留非鉴权参数防碰撞
    kept.push(`${lk}=${v}`);
  }
  const q = kept.length ? `?${kept.join("&")}` : "";
  return `${host}${path}${q}`;
}

function makeMediaChunkKey(targetURL, rangeLabel) {
  return new Request(
    `https://edge-cache.local/media-chunk/v52?k=${encodeURIComponent(canonicalMediaID(targetURL))}&r=${encodeURIComponent(rangeLabel)}`
  );
}

// v5 核心防毒化 DNS 竞速：国内域名只用纯中文 DoH（阿里 + 腾讯 + 360 + 客户端真实 ECS），绝不被 CF 2ms 内部回环截胡
async function resolveOne(host, type = "A", ecs = "") {
  const cleanHost = (host || "").trim().toLowerCase();
  if (!cleanHost || !/^[a-z0-9.-]+$/.test(cleanHost) || isPrivateOrIPHost(cleanHost)) {
    return { host: cleanHost, ips: [], ttl: 60, upstream: "invalid", ms: 0, cache: "NONE" };
  }
  const qType = type.toUpperCase() === "AAAA" ? "AAAA" : "A";
  const wantCode = qType === "AAAA" ? 28 : 1;
  const memKey = `${cleanHost}:${qType}:${ecs || "g"}`;
  const hit = memGet(memKey);
  if (hit) return { ...hit, ms: 1, cache: "MEM-HIT" };

  const started = Date.now();
  const ecsParam = ecs ? `&edns_client_subnet=${encodeURIComponent(ecs)}` : "";
  const queryJSON = async (name, reqUrl, headers = {}) => {
    const r = await fetchWithTimeout(reqUrl, { headers }, 1600);
    if (!r.ok) throw new Error(`${name} HTTP ${r.status}`);
    const j = await r.json();
    const answers = Array.isArray(j.Answer) ? j.Answer : [];
    const ips = answers.filter(a => a && a.type === wantCode && typeof a.data === "string").map(a => a.data.trim());
    if (!ips.length) throw new Error(`${name} empty`);
    const minTTL = answers.reduce((m, a) => (a.TTL && a.TTL < m ? a.TTL : m), 300);
    return { host: cleanHost, ips: [...new Set(ips)].slice(0, 8), ttl: Math.max(90, Math.min(600, minTTL)), upstream: name, ms: Date.now() - started, cache: "MISS" };
  };

  const enc = encodeURIComponent(cleanHost);
  if (matchSuffix(cleanHost, CN_DOMAINS)) {
    const cnTasks = [
      queryJSON("alidns", `https://dns.alidns.com/resolve?name=${enc}&type=${qType}${ecsParam}`),
      queryJSON("dnspod", `https://doh.pub/resolve?name=${enc}&type=${qType}${ecsParam}`),
      queryJSON("360doh", `https://doh.360.cn/resolve?name=${enc}&type=${qType}`)
    ];
    try {
      const res = await Promise.any(cnTasks);
      memSet(memKey, res, res.ttl);
      return res;
    } catch {
      try {
        const fallback = await Promise.any([
          queryJSON("google-ecs", `https://dns.google/resolve?name=${enc}&type=${qType}${ecsParam}`),
          queryJSON("cloudflare", `https://cloudflare-dns.com/dns-query?name=${enc}&type=${qType}`, { Accept: "application/dns-json" })
        ]);
        memSet(memKey, fallback, fallback.ttl);
        return fallback;
      } catch {
        return { host: cleanHost, ips: [], ttl: 60, upstream: "none", ms: Date.now() - started, cache: "FAIL" };
      }
    }
  }

  const globalTasks = ecs
    ? [
        queryJSON("google-ecs", `https://dns.google/resolve?name=${enc}&type=${qType}${ecsParam}`),
        queryJSON("cloudflare", `https://cloudflare-dns.com/dns-query?name=${enc}&type=${qType}`, { Accept: "application/dns-json" }),
        queryJSON("quad9", `https://dns.quad9.net:5053/dns-query?name=${enc}&type=${qType}`, { Accept: "application/dns-json" })
      ]
    : [
        queryJSON("cloudflare", `https://cloudflare-dns.com/dns-query?name=${enc}&type=${qType}`, { Accept: "application/dns-json" }),
        queryJSON("google", `https://dns.google/resolve?name=${enc}&type=${qType}`),
        queryJSON("quad9", `https://dns.quad9.net:5053/dns-query?name=${enc}&type=${qType}`, { Accept: "application/dns-json" })
      ];

  try {
    const res = await Promise.any(globalTasks);
    memSet(memKey, res, res.ttl);
    return res;
  } catch {
    return { host: cleanHost, ips: [], ttl: 60, upstream: "none", ms: Date.now() - started, cache: "FAIL" };
  }
}

async function handleDNSBatch(request, url, ctx) {
  const raw = url.searchParams.get("hosts") || PREWARM_HOSTS.join(",");
  const hosts = [...new Set(raw.split(",").map(s => s.trim().toLowerCase()).filter(Boolean))].slice(0, 30);
  if (!hosts.length) return jsonResp({ error: "missing hosts" }, 400);

  const ecs = getClientECS(request);
  const regionTag = request.cf?.colo || "EDGE";
  const country = request.cf?.country || "XX";
  const asn = request.cf?.asn || 0;
  const crossOcean = isCrossOceanForClient(country, regionTag);
  const cache = caches.default;
  const cacheKey = new Request(`https://edge-cache.local/dns-batch/v52?r=${regionTag}&cc=${country}&asn=${asn}&hosts=${hosts.slice().sort().join(",")}`);

  const buildFresh = async () => {
    const started = Date.now();
    const results = await Promise.all(hosts.map(h => resolveOne(h, "A", ecs)));
    const records = {};
    const upstreams = {};
    let minTTL = 300;
    for (const r of results) {
      if (r.ips.length) {
        records[r.host] = r.ips;
        upstreams[r.host] = r.upstream;
        if (r.ttl < minTTL) minTTL = r.ttl;
      }
    }
    const resp = jsonResp(
      {
        ok: true,
        version: VERSION,
        colo: regionTag,
        country,
        asn,
        crossOcean,
        ecs: ecs || "auto",
        ttl: minTTL,
        elapsedMs: Date.now() - started,
        count: Object.keys(records).length,
        records,
        upstreams
      },
      200,
      {
        "Cache-Control": `public, max-age=${minTTL}, stale-while-revalidate=180`,
        "X-Edge-Colo": regionTag,
        "X-Edge-Country": country,
        "X-Edge-Cross-Ocean": crossOcean ? "1" : "0",
        "X-Edge-Version": VERSION,
        "X-Edge-Cache": "MISS"
      }
    );
    await cache.put(cacheKey, resp.clone());
    return resp;
  };

  const cached = await cache.match(cacheKey);
  if (cached) {
    const age = Number(cached.headers.get("Age") || 0);
    if (age > 150) ctx.waitUntil(buildFresh().catch(() => {}));
    const h = new Headers(cached.headers);
    h.set("X-Edge-Cache", "HIT");
    return new Response(cached.body, { status: cached.status, headers: h });
  }
  return await buildFresh();
}

// 后台预取指定视频分片进 Cloudflare 边缘缓存（支持 8MB 大分片）
async function prefetchRangeChunk(targetURL, start, end, ua, referer, cache) {
  const len = end - start + 1;
  if (len <= 0 || len > MAX_CACHEABLE_CHUNK || start >= MAX_LOOKAHEAD_WINDOW) return false;
  const rangeStr = `bytes=${start}-${end}`;
  const key = makeMediaChunkKey(targetURL, rangeStr);
  if (await cache.match(key)) return true;
  try {
    const upstream = await fetchWithTimeout(
      targetURL.toString(),
      {
        headers: {
          "User-Agent": ua,
          "Referer": referer,
          "Range": rangeStr,
          "Accept": "*/*",
          "Accept-Encoding": "identity"
        },
        redirect: "follow"
      },
      7500
    );
    if (upstream.status !== 206 && upstream.status !== 200) return false;
    const cl = Number(upstream.headers.get("Content-Length") || 0);
    if (cl <= 0 || cl > MAX_CACHEABLE_CHUNK) return false;
    const h = new Headers();
    for (const k of ["content-type", "content-length", "content-range", "accept-ranges", "etag", "last-modified"]) {
      const v = upstream.headers.get(k);
      if (v) h.set(k, v);
    }
    h.set("Cache-Control", `public, max-age=${MEDIA_CACHE_TTL_SEC}`);
    h.set("Access-Control-Allow-Origin", "*");
    await cache.put(key, new Response(upstream.body, { status: upstream.status, headers: h }));
    return true;
  } catch {
    return false;
  }
}

// 并发深度预读后续 2 个分片（k+1 与 k+2，最大窗口 64MB）
function scheduleDeepLookahead(ctx, targetURL, parsedRange, totalBytes, ua, referer, cache) {
  if (!parsedRange) return 0;
  let chunkLen = DEFAULT_PREWARM_CHUNK;
  let baseEnd = parsedRange.end;
  if (parsedRange.end !== null) {
    const reqLen = parsedRange.end - parsedRange.start + 1;
    if (reqLen >= 64 * 1024 && reqLen <= MAX_CACHEABLE_CHUNK) {
      chunkLen = reqLen;
    } else if (reqLen > MAX_CACHEABLE_CHUNK) {
      return 0;
    }
  } else {
    // 开放式 Range（如 bytes=0-）：预热前两个 4MB 对齐块，配合客户端 direct_range 秒命中！
    baseEnd = parsedRange.start - 1;
    chunkLen = DEFAULT_PREWARM_CHUNK;
  }

  let scheduled = 0;
  for (let step = 1; step <= LOOKAHEAD_DEPTH; step++) {
    const nStart = baseEnd + 1 + (step - 1) * chunkLen;
    if (nStart >= MAX_LOOKAHEAD_WINDOW) break;
    if (totalBytes > 0 && nStart >= totalBytes) break;
    let nEnd = nStart + chunkLen - 1;
    if (totalBytes > 0 && nEnd >= totalBytes) nEnd = totalBytes - 1;
    if (nEnd < nStart) break;
    scheduled++;
    ctx.waitUntil(prefetchRangeChunk(targetURL, nStart, nEnd, ua, referer, cache));
  }
  return scheduled;
}

function parseTotalFromContentRange(cr) {
  if (!cr) return 0;
  const m = cr.match(/\/(\d+)$/);
  return m ? Number(m[1]) || 0 : 0;
}

// 视频流 Range 边缘加速 v5.2：8MB 分片强缓存 + 防签名失效 Key + 64MB 双分片深度预读
async function handleMediaProxy(request, url, ctx) {
  const targetURL = validateMediaURL(url.searchParams.get("url") || "");
  if (!targetURL) return jsonResp({ error: "media host not allowed" }, 403);

  const colo = request.cf?.colo || "EDGE";
  const country = request.cf?.country || "";
  const crossOcean = isCrossOceanForClient(country, colo);
  const { ua, referer } = resolveUpstreamHeaders(request, targetURL);

  const rangeHdr = request.headers.get("Range") || "";
  const parsedRange = parseByteRange(rangeHdr);
  const cache = caches.default;

  const isBoundedCacheable =
    request.method === "GET" &&
    parsedRange !== null &&
    parsedRange.end !== null &&
    (parsedRange.end - parsedRange.start + 1) <= MAX_CACHEABLE_CHUNK;

  const isWholeOrOpen =
    request.method === "GET" &&
    (parsedRange === null || parsedRange.end === null);

  const chunkKey = isBoundedCacheable
    ? makeMediaChunkKey(targetURL, `bytes=${parsedRange.start}-${parsedRange.end}`)
    : (isWholeOrOpen ? makeMediaChunkKey(targetURL, rangeHdr || "full") : null);

  if (chunkKey) {
    const hit = await cache.match(chunkKey);
    if (hit) {
      const total = parseTotalFromContentRange(hit.headers.get("Content-Range"));
      const ahead = scheduleDeepLookahead(ctx, targetURL, parsedRange, total, ua, referer, cache);
      const h = new Headers(hit.headers);
      h.set("X-Edge-Cache", "HIT");
      h.set("X-Edge-Lookahead", String(ahead));
      h.set("X-Edge-Colo", colo);
      h.set("X-Edge-Country", country);
      h.set("X-Edge-Cross-Ocean", crossOcean ? "1" : "0");
      h.set("X-Edge-Version", VERSION);
      return new Response(hit.body, { status: hit.status, headers: h });
    }
  }

  const reqHeaders = new Headers({
    "User-Agent": ua,
    "Referer": referer,
    "Accept": "*/*",
    "Accept-Encoding": "identity"
  });
  if (rangeHdr) reqHeaders.set("Range", rangeHdr);

  const upstream = await fetch(targetURL.toString(), {
    method: request.method === "HEAD" ? "HEAD" : "GET",
    headers: reqHeaders,
    redirect: "follow"
  });

  const respHeaders = new Headers();
  for (const k of ["content-type", "content-length", "content-range", "accept-ranges", "etag", "last-modified"]) {
    const v = upstream.headers.get(k);
    if (v) respHeaders.set(k, v);
  }
  respHeaders.set("Access-Control-Allow-Origin", "*");
  respHeaders.set("X-Edge-Colo", colo);
  respHeaders.set("X-Edge-Country", country);
  respHeaders.set("X-Edge-Cross-Ocean", crossOcean ? "1" : "0");
  respHeaders.set("X-Edge-Version", VERSION);
  respHeaders.set("X-Edge-Cache", "MISS");

  const total = parseTotalFromContentRange(upstream.headers.get("Content-Range"));
  let ahead = 0;
  if (request.method === "GET" && (upstream.status === 206 || upstream.status === 200)) {
    ahead = scheduleDeepLookahead(ctx, targetURL, parsedRange || { start: 0, end: null }, total, ua, referer, cache);
  }
  respHeaders.set("X-Edge-Lookahead", String(ahead));

  const resp = new Response(request.method === "HEAD" ? null : upstream.body, {
    status: upstream.status,
    headers: respHeaders
  });

  if (chunkKey && (upstream.status === 206 || upstream.status === 200)) {
    const cl = Number(upstream.headers.get("Content-Length") || 0);
    if (cl > 0 && cl <= MAX_CACHEABLE_CHUNK) {
      const toStore = resp.clone();
      const sh = new Headers(toStore.headers);
      sh.set("Cache-Control", `public, max-age=${MEDIA_CACHE_TTL_SEC}`);
      ctx.waitUntil(cache.put(chunkKey, new Response(toStore.body, { status: toStore.status, headers: sh })));
    }
  }
  return resp;
}

// 下一条视频边缘预热端点（默认预热 2×4MB = 8MB，直接进 Cloudflare 边缘缓存，滑到即 HIT 秒开）
async function handleMediaPrewarm(request, url, ctx) {
  const targetURL = validateMediaURL(url.searchParams.get("url") || "");
  if (!targetURL) return jsonResp({ ok: false, error: "media host not allowed" }, 403);

  const chunks = Math.max(1, Math.min(3, Number(url.searchParams.get("chunks") || 2) || 2));
  const size = Math.max(256 * 1024, Math.min(MAX_CACHEABLE_CHUNK, Number(url.searchParams.get("size") || DEFAULT_PREWARM_CHUNK) || DEFAULT_PREWARM_CHUNK));
  const wait = url.searchParams.get("wait") === "1";
  const { ua, referer } = resolveUpstreamHeaders(request, targetURL);
  const cache = caches.default;

  const jobs = [];
  for (let i = 0; i < chunks; i++) {
    const s = i * size;
    const e = s + size - 1;
    jobs.push(prefetchRangeChunk(targetURL, s, e, ua, referer, cache));
  }

  if (wait) {
    const t0 = Date.now();
    const res = await Promise.all(jobs);
    return jsonResp({
      ok: res.some(Boolean),
      colo: request.cf?.colo || "EDGE",
      chunks,
      chunkBytes: size,
      warmed: res.filter(Boolean).length,
      elapsedMs: Date.now() - t0
    });
  }
  ctx.waitUntil(Promise.all(jobs));
  return jsonResp({
    ok: true,
    queued: true,
    colo: request.cf?.colo || "EDGE",
    chunks,
    chunkBytes: size
  });
}

// 多线路视频 CDN 并发竞速 v5.2：缓存前置秒命中 + 竞速回源 + 8MB 缓存落盘 + 双分片预读
async function handleMediaRace(request, url, ctx) {
  const raw = url.searchParams.get("urls") || "";
  const candidates = raw.split(",").map(s => validateMediaURL(s.trim())).filter(Boolean).slice(0, 4);
  if (!candidates.length) return jsonResp({ error: "no valid media urls" }, 400);

  const colo = request.cf?.colo || "EDGE";
  const country = request.cf?.country || "";
  const crossOcean = isCrossOceanForClient(country, colo);
  const rangeHdr = request.headers.get("Range") || "";
  const parsedRange = parseByteRange(rangeHdr);
  const method = request.method === "HEAD" ? "HEAD" : "GET";
  const cache = caches.default;

  const isBoundedCacheable =
    method === "GET" &&
    parsedRange !== null &&
    parsedRange.end !== null &&
    (parsedRange.end - parsedRange.start + 1) <= MAX_CACHEABLE_CHUNK;

  // 1. 先检查边缘缓存是否已有任一线路命中（0ms 直接返回）
  if (isBoundedCacheable) {
    const rLabel = `bytes=${parsedRange.start}-${parsedRange.end}`;
    for (const cand of candidates) {
      const hit = await cache.match(makeMediaChunkKey(cand, rLabel));
      if (hit) {
        const { ua, referer } = resolveUpstreamHeaders(request, cand);
        const total = parseTotalFromContentRange(hit.headers.get("Content-Range"));
        const ahead = scheduleDeepLookahead(ctx, cand, parsedRange, total, ua, referer, cache);
        const h = new Headers(hit.headers);
        h.set("X-Edge-Cache", "HIT");
        h.set("X-Edge-Lookahead", String(ahead));
        h.set("X-Edge-Colo", colo);
        h.set("X-Edge-Country", country);
        h.set("X-Edge-Cross-Ocean", crossOcean ? "1" : "0");
        h.set("X-Edge-Race-Winner", cand.hostname);
        h.set("X-Edge-Version", VERSION);
        return new Response(hit.body, { status: hit.status, headers: h });
      }
    }
  }

  // 2. 未命中则多线路并发竞速，最快返回 2xx/206 胜出并立即取消其余慢线路
  const controllers = candidates.map(() => new AbortController());
  const tasks = candidates.map((u, idx) =>
    (async () => {
      const { ua, referer } = resolveUpstreamHeaders(request, u);
      const h = new Headers({ "User-Agent": ua, "Referer": referer, "Accept": "*/*", "Accept-Encoding": "identity" });
      if (rangeHdr) h.set("Range", rangeHdr);
      const r = await fetch(u.toString(), { method, headers: h, redirect: "follow", signal: controllers[idx].signal });
      if (!r.ok && r.status !== 206) throw new Error(`HTTP ${r.status}`);
      return { r, idx, url: u, ua, referer };
    })()
  );

  try {
    const winner = await Promise.any(tasks);
    controllers.forEach((c, i) => { if (i !== winner.idx) try { c.abort(); } catch {} });
    const respHeaders = new Headers();
    for (const k of ["content-type", "content-length", "content-range", "accept-ranges", "etag", "last-modified"]) {
      const v = winner.r.headers.get(k);
      if (v) respHeaders.set(k, v);
    }
    respHeaders.set("Access-Control-Allow-Origin", "*");
    respHeaders.set("X-Edge-Colo", colo);
    respHeaders.set("X-Edge-Country", country);
    respHeaders.set("X-Edge-Cross-Ocean", crossOcean ? "1" : "0");
    respHeaders.set("X-Edge-Version", VERSION);
    respHeaders.set("X-Edge-Cache", "MISS");
    respHeaders.set("X-Edge-Race-Winner", winner.url.hostname);

    const total = parseTotalFromContentRange(winner.r.headers.get("Content-Range"));
    const ahead = method === "GET"
      ? scheduleDeepLookahead(ctx, winner.url, parsedRange || { start: 0, end: null }, total, winner.ua, winner.referer, cache)
      : 0;
    respHeaders.set("X-Edge-Lookahead", String(ahead));

    const resp = new Response(method === "HEAD" ? null : winner.r.body, { status: winner.r.status, headers: respHeaders });
    if (isBoundedCacheable && (winner.r.status === 206 || winner.r.status === 200)) {
      const cl = Number(winner.r.headers.get("Content-Length") || 0);
      if (cl > 0 && cl <= MAX_CACHEABLE_CHUNK) {
        const key = makeMediaChunkKey(winner.url, `bytes=${parsedRange.start}-${parsedRange.end}`);
        const toStore = resp.clone();
        const sh = new Headers(toStore.headers);
        sh.set("Cache-Control", `public, max-age=${MEDIA_CACHE_TTL_SEC}`);
        ctx.waitUntil(cache.put(key, new Response(toStore.body, { status: toStore.status, headers: sh })));
      }
    }
    return resp;
  } catch {
    return jsonResp({ error: "all media mirrors failed" }, 502);
  }
}

// HLS (.m3u8) 直播/点播边缘加速：重写分片走 /media 8MB 边缘缓存
async function handleHLSProxy(request, url) {
  const targetURL = validateMediaURL(url.searchParams.get("url") || "");
  if (!targetURL) return jsonResp({ error: "hls host not allowed" }, 403);

  const { ua, referer } = resolveUpstreamHeaders(request, targetURL);
  const upstream = await fetchWithTimeout(
    targetURL.toString(),
    { headers: { "User-Agent": ua, "Referer": referer }, redirect: "follow" },
    5000
  );
  if (!upstream.ok) return new Response("upstream hls error", { status: upstream.status, headers: corsHeaders() });

  const text = await upstream.text();
  const base = targetURL;
  const tok = url.searchParams.get("token") ? `&token=${encodeURIComponent(url.searchParams.get("token"))}` : "";
  const rewritten = text
    .split("\n")
    .map(line => {
      const trimmed = line.trim();
      if (!trimmed || trimmed.startsWith("#")) return line;
      try {
        const abs = new URL(trimmed, base).toString();
        const isNested = trimmed.includes(".m3u8");
        const ep = isNested ? "/hls" : "/media";
        return `${url.origin}${ep}?url=${encodeURIComponent(abs)}${tok}`;
      } catch {
        return line;
      }
    })
    .join("\n");

  const colo = request.cf?.colo || "EDGE";
  const country = request.cf?.country || "";
  return new Response(rewritten, {
    status: 200,
    headers: corsHeaders({
      "Content-Type": "application/vnd.apple.mpegurl; charset=utf-8",
      "Cache-Control": "no-store",
      "X-Edge-Colo": colo,
      "X-Edge-Country": country,
      "X-Edge-Cross-Ocean": isCrossOceanForClient(country, colo) ? "1" : "0",
      "X-Edge-Version": VERSION
    })
  });
}

async function handleSmartRoute(request, url) {
  const raw = url.searchParams.get("url") || "";
  let u;
  try { u = new URL(raw); } catch { return jsonResp({ error: "invalid url" }, 400); }
  const colo = request.cf?.colo || "EDGE";
  const country = request.cf?.country || "";
  const crossOcean = isCrossOceanForClient(country, colo);
  const isCN = matchSuffix(u.hostname, CN_DOMAINS);
  const useEdge = (!isCN) || (country !== "CN" && !crossOcean);
  return jsonResp({
    ok: true,
    version: VERSION,
    host: u.hostname,
    colo,
    clientCountry: country,
    crossOcean,
    ecs: getClientECS(request) || "auto",
    strategy: useEdge ? "edge-media" : "direct-fast-dns",
    edgeUrl: `${url.origin}/media?url=${encodeURIComponent(u.toString())}`,
    prewarmUrl: `${url.origin}/media/prewarm?url=${encodeURIComponent(u.toString())}&chunks=2&size=${DEFAULT_PREWARM_CHUNK}`,
    reason: !useEdge
      ? (crossOcean
          ? `当前 CF 落点 ${colo} 属跨洋机房，国内流强制走本机三路极速 DoH 直连，杜绝跨洋绕路卡顿`
          : "国内同区高速流，走本地预热极速直连（仅故障时自动切边缘）")
      : `跨区/海外流（落点 ${colo}），启用 8MB 分片边缘缓存 + 双分片深度预读 (64MB 窗口)`
  });
}

async function handlePlatformsHealth(request) {
  const colo = request.cf?.colo || "EDGE";
  const country = request.cf?.country || "";
  const crossOcean = isCrossOceanForClient(country, colo);
  const results = await Promise.all(
    PLATFORM_PROBES.map(async p => {
      const t0 = Date.now();
      try {
        const r = await fetchWithTimeout(p.url, { method: "HEAD", headers: { "User-Agent": DESKTOP_UA }, redirect: "manual" }, 2400);
        return { id: p.id, name: p.name, ok: r.status >= 200 && r.status < 400, status: r.status, ms: Date.now() - t0 };
      } catch {
        return { id: p.id, name: p.name, ok: false, status: 0, ms: Date.now() - t0 };
      }
    })
  );
  return jsonResp({ ok: true, version: VERSION, colo, country, crossOcean, platforms: results });
}

async function handleExpandShortLink(url) {
  const raw = (url.searchParams.get("url") || "").trim();
  const match = raw.match(/https?:\/\/[^\s]+/i);
  if (!match) return jsonResp({ ok: false, error: "未检测到有效链接" }, 400);
  let target;
  try { target = new URL(match[0]); } catch { return jsonResp({ ok: false, error: "链接格式错误" }, 400); }
  if (!SHORT_LINK_HOSTS.includes(target.hostname.toLowerCase())) {
    return jsonResp({ ok: false, error: "仅支持抖音/B站/YouTube/TikTok官方分享短链" }, 403);
  }
  try {
    const r = await fetchWithTimeout(target.toString(), { method: "GET", headers: { "User-Agent": DESKTOP_UA }, redirect: "manual" }, 3000);
    const loc = r.headers.get("Location") || target.toString();
    const idMatch = loc.match(/video\/(\d+)|BV[0-9A-Za-z]{10}|v=([0-9A-Za-z_-]{11})/);
    return jsonResp({ ok: true, input: target.toString(), expanded: loc, extractedId: idMatch ? (idMatch[1] || idMatch[2] || idMatch[0]) : "" });
  } catch (e) {
    return jsonResp({ ok: false, error: String(e) }, 502);
  }
}

async function handleCDNProbe(request, url) {
  const raw = url.searchParams.get("urls") || "";
  const list = raw.split(",").map(s => s.trim()).filter(Boolean).slice(0, 8);
  if (!list.length) return jsonResp({ error: "missing urls" }, 400);
  const probes = await Promise.all(
    list.map(async u => {
      const t0 = Date.now();
      try {
        const parsed = new URL(u);
        if (!["http:", "https:"].includes(parsed.protocol) || isPrivateOrIPHost(parsed.hostname)) return { url: u, ok: false, status: 403, ms: 9999 };
        if (!matchSuffix(parsed.hostname, MEDIA_ALLOW_SUFFIXES) && !matchSuffix(parsed.hostname, IMG_ALLOW_SUFFIXES)) return { url: u, ok: false, status: 403, ms: 9999 };
        const r = await fetchWithTimeout(parsed.toString(), { method: "HEAD", headers: { "User-Agent": DESKTOP_UA, "Referer": inferReferer(parsed.hostname) } }, 2200);
        return { url: u, host: parsed.hostname, ok: r.ok || r.status === 206, status: r.status, ms: Date.now() - t0 };
      } catch {
        return { url: u, ok: false, status: 0, ms: Date.now() - t0 };
      }
    })
  );
  probes.sort((a, b) => (a.ok === b.ok ? a.ms - b.ms : a.ok ? -1 : 1));
  return jsonResp({ ok: true, version: VERSION, colo: request.cf?.colo || "EDGE", best: probes.find(p => p.ok)?.url || "", results: probes });
}

async function handleImageProxy(request, url, ctx) {
  const target = url.searchParams.get("url") || "";
  let targetURL;
  try { targetURL = new URL(target); } catch { return jsonResp({ error: "invalid url" }, 400); }
  if (!["http:", "https:"].includes(targetURL.protocol) || isPrivateOrIPHost(targetURL.hostname) || !matchSuffix(targetURL.hostname, IMG_ALLOW_SUFFIXES)) {
    return jsonResp({ error: "host not allowed" }, 403);
  }
  const cache = caches.default;
  const cacheKey = new Request(`https://edge-cache.local/img/v52?url=${encodeURIComponent(targetURL.toString())}`);
  const cached = await cache.match(cacheKey);
  if (cached) {
    const h = new Headers(cached.headers);
    h.set("X-Edge-Cache", "HIT");
    return new Response(cached.body, { status: cached.status, headers: h });
  }
  const upstream = await fetchWithTimeout(
    targetURL.toString(),
    { headers: { "User-Agent": DESKTOP_UA, "Referer": inferReferer(targetURL.hostname), "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8" }, cf: { cacheTtl: 604800, cacheEverything: true } },
    8000
  );
  if (!upstream.ok) return new Response("upstream image error", { status: upstream.status, headers: corsHeaders() });
  const resp = new Response(upstream.body, {
    status: 200,
    headers: corsHeaders({
      "Content-Type": upstream.headers.get("Content-Type") || "image/jpeg",
      "Cache-Control": "public, max-age=604800, immutable",
      "X-Edge-Colo": request.cf?.colo || "EDGE",
      "X-Edge-Version": VERSION,
      "X-Edge-Cache": "MISS"
    })
  });
  ctx.waitUntil(cache.put(cacheKey, resp.clone()));
  return resp;
}

// 解析 GitHub expanded_assets 里的文件大小文本（例如 "18.4 MB" -> 字节数）
function parseHumanBytes(label) {
  const m = (label || "").match(/([\d.]+)\s*(B|KB|KiB|MB|MiB|GB|GiB)/i);
  if (!m) return 0;
  const val = parseFloat(m[1]);
  const unit = m[2].toUpperCase();
  if (!Number.isFinite(val)) return 0;
  if (unit.startsWith("G")) return Math.round(val * 1073741824);
  if (unit.startsWith("M")) return Math.round(val * 1048576);
  if (unit.startsWith("K")) return Math.round(val * 1024);
  return Math.round(val);
}

// 免限流直读 GitHub Release（永不触发 api.github.com 60次/小时 403 限流！）
async function fetchLatestReleaseViaWeb() {
  // 1. 通过 /releases/latest 302 跳转直接拿到最新 tag（零限流）
  const redir = await fetchWithTimeout(
    `https://github.com/${REPO}/releases/latest`,
    { method: "GET", headers: { "User-Agent": DESKTOP_UA, "Accept": "text/html" }, redirect: "manual" },
    5000
  );
  const loc = redir.headers.get("Location") || "";
  const tagMatch = loc.match(/\/releases\/tag\/([^/?#]+)/);
  if (!tagMatch) {
    throw new Error("no latest release tag redirect");
  }
  const tag = decodeURIComponent(tagMatch[1]);

  // 2. 拉取官方 expanded_assets HTML 片段解析全部安装包与精确大小（同样零限流）
  const expResp = await fetchWithTimeout(
    `https://github.com/${REPO}/releases/expanded_assets/${encodeURIComponent(tag)}`,
    { headers: { "User-Agent": DESKTOP_UA, "Accept": "text/html", "X-Requested-With": "XMLHttpRequest" } },
    6000
  );
  if (!expResp.ok) throw new Error(`expanded_assets HTTP ${expResp.status}`);
  const html = await expResp.text();

  const assets = [];
  const seen = new Set();
  const linkRe = new RegExp(`href="/${REPO.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}/releases/download/([^/"]+)/([^"]+)"`, "g");
  let m;
  while ((m = linkRe.exec(html)) !== null) {
    const fileTag = decodeURIComponent(m[1]);
    const fileName = decodeURIComponent(m[2]);
    if (seen.has(fileName)) continue;
    seen.add(fileName);
    // 在链接后 600 字符窗口内提取文件大小（如 "24.6 MB"）
    const snippet = html.slice(m.index, m.index + 650);
    const sizeM = snippet.match(/(\d+(?:\.\d+)?\s*(?:GB|GiB|MB|MiB|KB|KiB|Bytes?))/i);
    const sizeLabel = sizeM ? sizeM[1] : "";
    assets.push({
      name: fileName,
      size: parseHumanBytes(sizeLabel),
      size_label: sizeLabel,
      browser_download_url: `https://github.com/${REPO}/releases/download/${encodeURIComponent(fileTag)}/${encodeURIComponent(fileName)}`
    });
  }

  return {
    tag_name: tag,
    name: tag,
    html_url: `https://github.com/${REPO}/releases/tag/${encodeURIComponent(tag)}`,
    source: "github-web-no-ratelimit",
    assets
  };
}

// 兜底 Atom Feed（仅当 GitHub 网页结构大改时启用）
async function fetchLatestReleaseViaAtom() {
  const r = await fetchWithTimeout(`https://github.com/${REPO}/releases.atom`, { headers: { "User-Agent": DESKTOP_UA } }, 5000);
  if (!r.ok) throw new Error(`atom HTTP ${r.status}`);
  const xml = await r.text();
  const m = xml.match(/\/releases\/tag\/([^"<]+)/);
  if (!m) throw new Error("atom no tag");
  const tag = decodeURIComponent(m[1]);
  return {
    tag_name: tag,
    name: tag,
    html_url: `https://github.com/${REPO}/releases/tag/${encodeURIComponent(tag)}`,
    source: "github-atom-fallback",
    assets: []
  };
}

async function handleGitHubAccel(request, env, url, ctx) {
  const path = url.pathname;
  const colo = request.cf?.colo || "EDGE";

  if (path === "/gh/latest") {
    // 1. 内存热缓存（5 分钟）
    if (MEM_REL && Date.now() < MEM_REL.exp) {
      return jsonResp(MEM_REL.data, 200, {
        "Cache-Control": "public, max-age=300, stale-while-revalidate=86400",
        "X-Edge-Colo": colo,
        "X-Edge-Cache": "MEM-HIT"
      });
    }

    const cache = caches.default;
    const cacheKey = new Request("https://edge-cache.local/gh/latest/v52");
    const cached = await cache.match(cacheKey);

    const fetchFreshRelease = async () => {
      // 第一层：优先无 403 限流的官方 Web expanded_assets（若后台配了 GITHUB_TOKEN 则走 API）
      const ghTok = env && env.GITHUB_TOKEN ? String(env.GITHUB_TOKEN).trim() : "";
      if (ghTok) {
        try {
          const r = await fetchWithTimeout(
            `https://api.github.com/repos/${REPO}/releases/latest`,
            { headers: { "User-Agent": "XoDouyin-Edge-v5", "Accept": "application/vnd.github+json", "Authorization": `Bearer ${ghTok}` } },
            5000
          );
          if (r.ok) {
            const j = await r.json();
            j.source = "github-api-auth";
            return j;
          }
        } catch {}
      }

      // 第二层（核心！零限流，绝不 403）：GitHub Web 302 + expanded_assets 直读
      try {
        const webRel = await fetchLatestReleaseViaWeb();
        if (webRel.assets.length > 0) return webRel;
      } catch {}

      // 第三层：尝试匿名 API，再回退 Atom Feed
      try {
        const r = await fetchWithTimeout(
          `https://api.github.com/repos/${REPO}/releases/latest`,
          { headers: { "User-Agent": "XoDouyin-Edge-v5", "Accept": "application/vnd.github+json" } },
          4500
        );
        if (r.ok) {
          const j = await r.json();
          j.source = "github-api";
          return j;
        }
      } catch {}

      return await fetchLatestReleaseViaAtom();
    };

    if (cached) {
      const age = Number(cached.headers.get("Age") || 0);
      if (age > 900) {
        ctx.waitUntil((async () => {
          try {
            const fresh = await fetchFreshRelease();
            MEM_REL = { data: fresh, exp: Date.now() + 300 * 1000 };
            const resp = jsonResp(fresh, 200, { "Cache-Control": "public, max-age=900, stale-while-revalidate=86400", "X-Edge-Colo": colo });
            await cache.put(cacheKey, resp);
          } catch {}
        })());
      }
      const h = new Headers(cached.headers);
      h.set("X-Edge-Cache", "HIT");
      return new Response(cached.body, { status: cached.status, headers: h });
    }

    try {
      const data = await fetchFreshRelease();
      MEM_REL = { data, exp: Date.now() + 300 * 1000 };
      const resp = jsonResp(data, 200, {
        "Cache-Control": "public, max-age=900, stale-while-revalidate=86400",
        "X-Edge-Colo": colo,
        "X-Edge-Version": VERSION,
        "X-Edge-Cache": "MISS"
      });
      ctx.waitUntil(cache.put(cacheKey, resp.clone()));
      return resp;
    } catch (e) {
      return jsonResp({ ok: false, error: String(e) }, 502);
    }
  }

  // /gh/dl/<tag>/<file>：支持 HEAD / Range 断点续传 + 多线程下载器 + Cloudflare 24 小时边缘缓存加速
  const m = path.match(/^\/gh\/dl\/([^/]+)\/([^/]+)$/);
  if (m) {
    const tag = decodeURIComponent(m[1]);
    const file = decodeURIComponent(m[2]);
    if (!/^[a-zA-Z0-9._-]+$/.test(tag) || !/^[a-zA-Z0-9._()+ -]+$/.test(file) || file.includes("..")) {
      return jsonResp({ error: "invalid release path" }, 400);
    }
    const dlUrl = `https://github.com/${REPO}/releases/download/${encodeURIComponent(tag)}/${encodeURIComponent(file)}`;
    const reqHdrs = new Headers({ "User-Agent": DESKTOP_UA });
    const rng = request.headers.get("Range");
    if (rng) reqHdrs.set("Range", rng);
    const ifRng = request.headers.get("If-Range");
    if (ifRng) reqHdrs.set("If-Range", ifRng);

    const upstream = await fetch(dlUrl, {
      method: request.method === "HEAD" ? "HEAD" : "GET",
      headers: reqHdrs,
      redirect: "follow",
      cf: { cacheEverything: true, cacheTtl: 86400 }
    });

    const outHdrs = new Headers();
    for (const k of ["content-type", "content-length", "content-range", "accept-ranges", "etag", "last-modified"]) {
      const v = upstream.headers.get(k);
      if (v) outHdrs.set(k, v);
    }
    outHdrs.set("Content-Disposition", `attachment; filename="${file.replace(/"/g, "")}"`);
    outHdrs.set("Accept-Ranges", "bytes");
    outHdrs.set("Cache-Control", "public, max-age=86400");
    outHdrs.set("Access-Control-Allow-Origin", "*");
    outHdrs.set("X-Edge-Colo", colo);
    outHdrs.set("X-Edge-Version", VERSION);
    const cfCache = upstream.headers.get("cf-cache-status");
    if (cfCache) outHdrs.set("X-Edge-Cache", cfCache);

    return new Response(request.method === "HEAD" ? null : upstream.body, {
      status: upstream.status,
      headers: outHdrs
    });
  }
  return jsonResp({ error: "not found" }, 404);
}

function handleSpeedTest(url, request) {
  const kb = Math.max(64, Math.min(4096, Number(url.searchParams.get("kb") || 1024)));
  const totalBytes = kb * 1024;
  const chunk = new Uint8Array(65536);
  let sent = 0;
  const stream = new ReadableStream({
    pull(controller) {
      if (sent >= totalBytes) { controller.close(); return; }
      const remain = totalBytes - sent;
      if (remain >= chunk.byteLength) { controller.enqueue(chunk); sent += chunk.byteLength; }
      else { controller.enqueue(chunk.subarray(0, remain)); sent += remain; }
    }
  });
  const colo = request.cf?.colo || "EDGE";
  const country = request.cf?.country || "";
  return new Response(stream, {
    status: 200,
    headers: corsHeaders({
      "Content-Type": "application/octet-stream",
      "Content-Length": String(totalBytes),
      "Cache-Control": "no-store",
      "X-Edge-Colo": colo,
      "X-Edge-Country": country,
      "X-Edge-Cross-Ocean": isCrossOceanForClient(country, colo) ? "1" : "0",
      "X-Edge-Version": VERSION
    })
  });
}

function renderDashboardHTML(request, url) {
  const cf = request.cf || {};
  const colo = cf.colo || "EDGE";
  const country = cf.country || "-";
  const city = cf.city || "-";
  const isp = cf.asOrganization || "-";
  const ip = request.headers.get("CF-Connecting-IP") || "-";
  const ecs = getClientECS(request) || "auto";
  const crossOcean = isCrossOceanForClient(country, colo);
  const origin = url.origin;

  const hintClass = crossOcean ? "hint warn" : "hint";
  const modeHint = crossOcean
    ? `检测到跨洋落点：你位于 ${country}，Cloudflare 免费版 Anycast 当前路由至 ${colo}。客户端已自动启用「国内三路极速直连防绕路 + 全球 Anycast 自动择优 + 真实 IP ECS 解析(${ecs})」，国内视频绝不绕道海外！`
    : country === "CN"
    ? `亚太近距机房直达（${colo}）：国内走阿里/腾讯 ECS 极速解析(${ecs})，海外流启用 8MB 分片边缘缓存 + 双分片 64MB 深度预读`
    : `全球动态就近模式（${country} → ${colo}）：已按你的真实网段(${ecs})启用智能分流 + 8MB 视频分片边缘缓存 + 64MB 双片并发预读 + 零限流 Release 加速下载`;

  return `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>XoDouyin Edge Turbo v5.2</title>
<style>
  :root { color-scheme: dark; }
  * { box-sizing: border-box; }
  body {
    margin: 0; font-family: -apple-system, BlinkMacSystemFont, "SF Pro Display", "Segoe UI", sans-serif;
    background: radial-gradient(circle at 18% 8%, #341029 0%, #090b14 48%, #040507 100%);
    color: #f5f7ff; min-height: 100vh; padding: 26px 16px 64px;
  }
  .wrap { max-width: 920px; margin: 0 auto; }
  .hero { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 12px; margin-bottom: 14px; }
  .title { font-size: 26px; font-weight: 800; letter-spacing: -0.4px; }
  .badge { background: rgba(254,44,85,0.18); border: 1px solid rgba(254,44,85,0.45); color: #ff6b8b;
    padding: 6px 12px; border-radius: 999px; font-size: 12px; font-weight: 700; }
  .hint { font-size: 12px; color: #9ecbff; background: rgba(59,130,246,0.12); border: 1px solid rgba(59,130,246,0.28);
    padding: 10px 14px; border-radius: 12px; margin-bottom: 16px; line-height: 1.5; }
  .hint.warn { color: #fde68a; background: rgba(245,158,11,0.13); border-color: rgba(245,158,11,0.36); }
  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(190px, 1fr)); gap: 12px; margin-bottom: 16px; }
  .card {
    background: rgba(255,255,255,0.05); border: 1px solid rgba(255,255,255,0.11);
    backdrop-filter: blur(18px); -webkit-backdrop-filter: blur(18px);
    border-radius: 18px; padding: 16px; margin-bottom: 14px;
  }
  .grid .card { margin-bottom: 0; }
  .k { font-size: 12px; color: rgba(255,255,255,0.56); margin-bottom: 6px; font-weight: 600; }
  .v { font-size: 17px; font-weight: 700; word-break: break-all; }
  .row { display: flex; gap: 8px; flex-wrap: wrap; margin-top: 8px; }
  input {
    flex: 1; min-width: 180px; background: rgba(0,0,0,0.42); border: 1px solid rgba(255,255,255,0.16);
    color: #fff; border-radius: 12px; padding: 10px 14px; font-size: 13px; outline: none;
  }
  button {
    background: linear-gradient(135deg, #fe2c55, #ff5e7e); color: #fff; border: none;
    border-radius: 12px; padding: 10px 15px; font-size: 13px; font-weight: 700; cursor: pointer;
  }
  button.sec { background: rgba(255,255,255,0.09); border: 1px solid rgba(255,255,255,0.15); }
  pre {
    margin: 12px 0 0; background: rgba(0,0,0,0.48); border: 1px solid rgba(255,255,255,0.08);
    border-radius: 12px; padding: 12px; font-size: 12px; overflow: auto; max-height: 260px; color: #b7f5d0;
  }
  .plat-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 10px; margin-top: 10px; }
  .plat { background: rgba(0,0,0,0.34); border: 1px solid rgba(255,255,255,0.1); border-radius: 12px; padding: 10px 12px; }
  .dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; margin-right: 6px; }
  .dl-list { display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 10px; margin-top: 12px; }
  .dl-item {
    display: block; text-decoration: none; color: #fff; padding: 12px 14px; border-radius: 14px;
    background: rgba(255,255,255,0.06); border: 1px solid rgba(255,255,255,0.12);
    transition: border-color .15s, background .15s;
  }
  .dl-item:hover { border-color: #fe2c55; background: rgba(254,44,85,0.1); }
  .dl-sub { font-size: 11px; color: rgba(255,255,255,0.58); margin-top: 4px; }
  details { margin-top: 10px; font-size: 12px; color: rgba(255,255,255,0.65); }
</style>
</head>
<body>
<div class="wrap">
  <div class="hero">
    <div class="title">XoDouyin Edge Turbo v5.2</div>
    <div class="badge">⚡ 8MB CHUNK + 64MB LOOKAHEAD · ${colo}</div>
  </div>
  <div class="${hintClass}">⚡ ${modeHint}</div>

  <div class="grid">
    <div class="card"><div class="k">边缘机房 / 路由状态</div><div class="v">${colo} (${country} / ${city})<br><span style="font-size:12px;opacity:.75">${crossOcean ? "跨洋落点 · 客户端自动直连保护" : "就近边缘落点"}</span></div></div>
    <div class="card"><div class="k">客户端 IP / ECS / 运营商</div><div class="v">${ip}<br><span style="font-size:12px;opacity:.7">ECS: ${ecs} · ${isp}</span></div></div>
    <div class="card"><div class="k">平均延迟 / 抖动</div><div class="v" id="pingVal">测试中…</div></div>
    <div class="card"><div class="k">下行带宽 / 评级</div><div class="v" id="speedVal">点击综合体检</div></div>
  </div>

  <div class="card">
    <div class="k">防毒化智能 DNS 竞速（纯中文三路 ECS） · 批量预热 · 综合体检 · 私人加密 DoH</div>
    <div class="row">
      <input id="hostInput" value="v26-web.douyinvod.com" placeholder="输入任意域名测试智能 DNS 竞速" />
      <button onclick="testDNS()">单域名竞速</button>
      <button class="sec" onclick="testBatch()">批量预热</button>
      <button class="sec" onclick="fullCheck()">全面网络体检</button>
      <button class="sec" onclick="copyText('${origin}/dns-query', '已复制私人加密 DoH 地址，可直接填入系统或浏览器安全 DNS')">复制加密 DoH</button>
    </div>
    <details>
      <summary>高级安全：已免密直连；如你在 CF 后台重新设置了 EDGE_TOKEN 密码，点此填写</summary>
      <div class="row"><input id="tokInput" placeholder="输入 EDGE_TOKEN（可选）" /></div>
    </details>
    <pre id="out">XoDouyin Edge Turbo v5.2 (${VERSION}) 就绪：${origin}
已全面升级：8MB 视频分片缓存（完美对齐客户端 4MB 块）+ 64MB 双片并发预读 + 防签名失效缓存 Key + 零限流防 403 Release 加速下载</pre>
  </div>

  <div class="card">
    <div class="row" style="justify-content:space-between;align-items:center;margin-top:0">
      <div class="k" style="margin:0">五大平台边缘节点连通性体检</div>
      <button class="sec" onclick="probePlatforms()">立即体检</button>
    </div>
    <div class="plat-grid" id="platGrid"><div style="font-size:12px;opacity:.6">点击右上角「立即体检」查看各平台实时延迟…</div></div>
  </div>

  <div class="card">
    <div class="k">视频分享短链展开 · 智能分流诊断 · 边缘首片预热测试</div>
    <div class="row">
      <input id="shortInput" placeholder="粘贴 v.douyin.com / b23.tv / youtu.be 短链，或白名单视频直链" />
      <button onclick="expandLink()">展开短链</button>
      <button class="sec" onclick="smartRoute()">智能分流诊断</button>
      <button class="sec" onclick="prewarmMedia()">边缘预热 8MB</button>
    </div>
    <pre id="expandOut" style="display:none"></pre>
  </div>

  <div class="card">
    <div class="row" style="justify-content:space-between;align-items:center;margin-top:0">
      <div class="k" style="margin:0">XoDouyin 最新版边缘加速下载（三层防 403 零限流 + 24h 边缘缓存 + 断点续传）</div>
      <button class="sec" onclick="loadRelease()">刷新版本</button>
    </div>
    <div id="relMeta" style="font-size:13px;opacity:.85;margin-top:8px">正在读取最新 Release…</div>
    <div class="dl-list" id="dlList"></div>
  </div>
</div>
<script>
const out = document.getElementById('out');
function hdrs() {
  const t = (document.getElementById('tokInput')?.value || '').trim();
  return t ? { 'X-Edge-Token': t } : {};
}
function copyText(txt, msg) {
  navigator.clipboard?.writeText(txt).then(() => { out.textContent = msg + '\\n' + txt; });
}
async function measureRTT(n = 4) {
  const times = [];
  for (let i = 0; i < n; i++) {
    const t0 = performance.now();
    await fetch('/ping?t=' + i);
    times.push(Math.round(performance.now() - t0));
  }
  const avg = Math.round(times.reduce((a, b) => a + b, 0) / times.length);
  const jitter = Math.max(...times) - Math.min(...times);
  document.getElementById('pingVal').textContent = avg + ' ms / ±' + jitter + ' ms';
  return { avg, jitter };
}
async function testDNS() {
  const h = document.getElementById('hostInput').value.trim();
  out.textContent = '正在多路防毒化竞速解析 ' + h + ' ...';
  const r = await fetch('/dns?name=' + encodeURIComponent(h), { headers: hdrs() });
  out.textContent = JSON.stringify(await r.json(), null, 2);
}
async function testBatch() {
  out.textContent = '正在批量预热核心域名...';
  const r = await fetch('/dns/batch', { headers: hdrs() });
  out.textContent = JSON.stringify(await r.json(), null, 2);
}
async function fullCheck() {
  document.getElementById('speedVal').textContent = '测速中…';
  const rtt = await measureRTT(5);
  const t0 = performance.now();
  const r = await fetch('/speed?kb=1024', { headers: hdrs() });
  const buf = await r.arrayBuffer();
  const sec = (performance.now() - t0) / 1000;
  const mbps = buf.byteLength / 1024 / 1024 / sec;
  const grade = (rtt.avg < 120 && mbps >= 8) ? 'S 极速' : (rtt.avg < 260 && mbps >= 3) ? 'A 流畅' : (mbps >= 1) ? 'B 良好' : 'C 一般';
  document.getElementById('speedVal').textContent = mbps.toFixed(2) + ' MB/s · ' + grade;
  await probePlatforms();
}
async function probePlatforms() {
  const g = document.getElementById('platGrid');
  g.innerHTML = '<div style="font-size:12px;opacity:.7">正在并发检测 5 大平台…</div>';
  const r = await fetch('/platforms/health', { headers: hdrs() });
  const j = await r.json();
  g.innerHTML = '';
  for (const p of (j.platforms || [])) {
    const color = !p.ok ? '#ef4444' : p.ms < 300 ? '#22c55e' : '#eab308';
    const d = document.createElement('div');
    d.className = 'plat';
    d.innerHTML = '<div style="font-size:13px;font-weight:700"><span class="dot" style="background:' + color + '"></span>' + p.name + '</div><div style="font-size:12px;opacity:.75;margin-top:4px">' + (p.ok ? (p.ms + ' ms (HTTP ' + p.status + ')') : ('异常 (HTTP ' + p.status + ')')) + '</div>';
    g.appendChild(d);
  }
}
async function expandLink() {
  const val = document.getElementById('shortInput').value.trim();
  const box = document.getElementById('expandOut');
  box.style.display = 'block';
  box.textContent = '正在展开短链…';
  const r = await fetch('/expand?url=' + encodeURIComponent(val), { headers: hdrs() });
  box.textContent = JSON.stringify(await r.json(), null, 2);
}
async function smartRoute() {
  const val = document.getElementById('shortInput').value.trim();
  const box = document.getElementById('expandOut');
  box.style.display = 'block';
  box.textContent = '正在分析最优播放链路…';
  const r = await fetch('/smart/route?url=' + encodeURIComponent(val), { headers: hdrs() });
  box.textContent = JSON.stringify(await r.json(), null, 2);
}
async function prewarmMedia() {
  const val = document.getElementById('shortInput').value.trim();
  const box = document.getElementById('expandOut');
  box.style.display = 'block';
  box.textContent = '正在将前 2×4MB (8MB) 预热进 Cloudflare 边缘缓存…';
  const r = await fetch('/media/prewarm?wait=1&chunks=2&size=4194304&url=' + encodeURIComponent(val), { headers: hdrs() });
  box.textContent = JSON.stringify(await r.json(), null, 2);
}
async function loadRelease() {
  try {
    const r = await fetch('/gh/latest', { headers: hdrs() });
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const j = await r.json();
    const srcMap = {
      'github-web-no-ratelimit': '免限流直读',
      'github-api-auth': 'GitHub API',
      'github-api': 'GitHub API',
      'github-atom-fallback': 'Atom 兜底'
    };
    const srcText = srcMap[j.source] || '边缘镜像';
    document.getElementById('relMeta').textContent = '最新版本：' + j.tag_name + '（' + srcText + ' · 通过当前 ${colo} 边缘节点直链加速，支持断点续传）';
    const list = document.getElementById('dlList');
    list.innerHTML = '';
    const assets = j.assets || [];
    if (!assets.length && j.html_url) {
      const el = document.createElement('a');
      el.className = 'dl-item';
      el.href = j.html_url;
      el.target = '_blank';
      el.innerHTML = '<div style="font-weight:700;font-size:13px">前往 GitHub 查看 ' + j.tag_name + '</div><div class="dl-sub">当前版本暂未读取到附件列表</div>';
      list.appendChild(el);
      return;
    }
    for (const a of assets) {
      const el = document.createElement('a');
      el.className = 'dl-item';
      el.href = '/gh/dl/' + encodeURIComponent(j.tag_name) + '/' + encodeURIComponent(a.name);
      const sz = a.size > 0 ? ((a.size / 1048576).toFixed(2) + ' MB') : (a.size_label || '边缘直链');
      el.innerHTML = '<div style="font-weight:700;font-size:13px">' + a.name + '</div><div class="dl-sub">' + sz + ' · ${colo} 24h 边缘缓存加速下载</div>';
      list.appendChild(el);
    }
  } catch (e) {
    document.getElementById('relMeta').textContent = '暂未加载 Release：' + e.message;
  }
}
measureRTT(3);
loadRelease();
</script>
</body>
</html>`;
}

export default {
  async fetch(request, env, ctx) {
    const url = new URL(request.url);
    if (request.method === "OPTIONS") {
      return new Response(null, { status: 204, headers: corsHeaders() });
    }
    const colo = request.cf?.colo || "EDGE";
    const country = request.cf?.country || "";
    const crossOcean = isCrossOceanForClient(country, colo);

    if (url.pathname === "/") {
      return new Response(renderDashboardHTML(request, url), {
        status: 200,
        headers: {
          "Content-Type": "text/html; charset=utf-8",
          "X-Edge-Colo": colo,
          "X-Edge-Version": VERSION
        }
      });
    }
    if (url.pathname === "/health" || url.pathname === "/ping") {
      return jsonResp({
        ok: true,
        service: "XoDouyin Edge Turbo v5.2",
        version: VERSION,
        ts: Date.now(),
        colo,
        country,
        continent: request.cf?.continent || "",
        city: request.cf?.city || "",
        asn: request.cf?.asn || 0,
        isp: request.cf?.asOrganization || "",
        crossOcean,
        ecs: getClientECS(request),
        maxChunkMB: MAX_CACHEABLE_CHUNK / (1024 * 1024),
        lookaheadWindowMB: MAX_LOOKAHEAD_WINDOW / (1024 * 1024),
        lookaheadDepth: LOOKAHEAD_DEPTH
      }, 200, {
        "X-Edge-Colo": colo,
        "X-Edge-Country": country,
        "X-Edge-Cross-Ocean": crossOcean ? "1" : "0",
        "X-Edge-Version": VERSION
      });
    }
    if (!checkAuth(request, env, url)) {
      return jsonResp({ error: "unauthorized" }, 401);
    }
    if (url.pathname === "/app/config") {
      return jsonResp(
        {
          ok: true,
          version: 5,
          semver: VERSION,
          colo,
          country,
          crossOcean,
          maxChunkBytes: MAX_CACHEABLE_CHUNK,
          prewarmChunkBytes: DEFAULT_PREWARM_CHUNK,
          lookaheadWindowBytes: MAX_LOOKAHEAD_WINDOW,
          lookaheadDepth: LOOKAHEAD_DEPTH,
          prewarmHosts: PREWARM_HOSTS,
          dohEndpoint: `${url.origin}/dns`,
          batchEndpoint: `${url.origin}/dns/batch`,
          imgEndpoint: `${url.origin}/img`,
          mediaEndpoint: `${url.origin}/media`,
          mediaPrewarmEndpoint: `${url.origin}/media/prewarm`,
          mediaRaceEndpoint: `${url.origin}/media/race`,
          hlsEndpoint: `${url.origin}/hls`,
          smartRouteEndpoint: `${url.origin}/smart/route`,
          probeEndpoint: `${url.origin}/cdn/probe`,
          platformsEndpoint: `${url.origin}/platforms/health`,
          expandEndpoint: `${url.origin}/expand`,
          releaseEndpoint: `${url.origin}/gh/latest`
        },
        200,
        { "Cache-Control": "public, max-age=300" }
      );
    }
    if (url.pathname === "/platforms/health") return handlePlatformsHealth(request);
    if (url.pathname === "/expand") return handleExpandShortLink(url);
    if (url.pathname === "/smart/route") return handleSmartRoute(request, url);
    if (url.pathname === "/speed") return handleSpeedTest(url, request);
    if (url.pathname === "/dns") {
      const ecs = getClientECS(request);
      const res = await resolveOne(url.searchParams.get("name") || "", url.searchParams.get("type") || "A", ecs);
      return jsonResp({ ...res, colo, country, ecs: ecs || "auto", version: VERSION }, 200, { "Cache-Control": `public, max-age=${res.ttl}` });
    }
    if (url.pathname === "/dns/batch") return handleDNSBatch(request, url, ctx);
    if (url.pathname === "/cdn/probe") return handleCDNProbe(request, url);
    if (url.pathname === "/dns-query") {
      const target = `https://cloudflare-dns.com/dns-query${url.search}`;
      const upstream = await fetch(target, {
        method: request.method,
        headers: { "Accept": "application/dns-message", "Content-Type": request.headers.get("Content-Type") || "application/dns-message" },
        body: request.method === "POST" ? request.body : undefined
      });
      return new Response(upstream.body, {
        status: upstream.status,
        headers: corsHeaders({ "Content-Type": upstream.headers.get("Content-Type") || "application/dns-message" })
      });
    }
    if (url.pathname === "/img") return handleImageProxy(request, url, ctx);
    if (url.pathname === "/media/prewarm") return handleMediaPrewarm(request, url, ctx);
    if (url.pathname === "/media") return handleMediaProxy(request, url, ctx);
    if (url.pathname === "/media/race") return handleMediaRace(request, url, ctx);
    if (url.pathname === "/hls") return handleHLSProxy(request, url);
    if (url.pathname.startsWith("/gh/")) return handleGitHubAccel(request, env, url, ctx);
    return jsonResp({ error: "not found", version: VERSION }, 404);
  }
};
