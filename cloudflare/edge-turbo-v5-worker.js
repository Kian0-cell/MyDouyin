/**
 * XoDouyin Edge Turbo v5.1 — Cloudflare Worker (全球动态就近路由 + 用户真实 IP ECS 智能解析)
 *
 * 部署说明：
 * 1. 全选粘贴到 Cloudflare Worker (edge.661299.xyz) 替换旧代码，点击「部署」即可。
 * 2. 免密直连：未绑定 EDGE_TOKEN 时直接免密开放；若未来在后台绑定 EDGE_TOKEN 密钥，自动启用 X-Edge-Token 鉴权。
 * 3. 为什么之前大陆用户看到机房是 Seattle (SEA)？
 *    - Cloudflare 免费版 Anycast 默认把中国大陆运营商流量跨洋路由到美西 (SEA/SJC/LAX)，
 *      国内机房仅企业版 China Network 开放；Worker JS 代码本身不固定任何地区！
 *    - 德国用户自动进 FRA，日本进 NRT，香港进 HKG，全部由 BGP Anycast 动态就近决定。
 * 4. v5.1 两大核心升级：
 *    - /dns & /dns/batch 读取请求方真实 IP (CF-Connecting-IP 脱敏 /24) 透传 EDNS Client Subnet (ECS)：
 *      国内域名走阿里 DoH + ECS，海外域名走 Google/CF DoH + ECS。
 *      无论请求落到哪个机房（哪怕是 SEA 或 FRA），返回的都是离「用户真实所在地运营商」最近的 CDN IP！
 *    - /ping & /media 返回真实机房 colo、用户国家 country、大洲 continent、是否跨洋绕路 crossOcean，
 *      配合客户端「全球动态 Anycast 自动择优」自动绕开美西绕路、锁定最近的香港/日本/新加坡/欧洲节点！
 */

const VERSION = "5.1.0";

const ALLOWED_MEDIA_SUFFIXES = [
  "douyinvod.com", "douyincdn.com", "zjcdn.com", "bytecdn.cn", "snssdk.com", "ixigua.com",
  "bilivideo.com", "bilivideo.cn", "akamaized.net", "hdslb.com",
  "googlevideo.com",
  "tiktokcdn.com", "tiktokcdn-us.com", "tiktokv.com",
  "fqnovelvod.com", "fqnovel.com",
  "rr.tv", "rrsp.com",
];

const DOMESTIC_DNS_SUFFIXES = [
  "douyin.com", "douyinpic.com", "douyinvod.com", "douyincdn.com",
  "bytedance.com", "byteimg.com", "bytecdn.cn", "zjcdn.com", "snssdk.com", "ixigua.com", "amemv.com",
  "bilibili.com", "bilivideo.com", "bilivideo.cn", "hdslb.com", "biliapi.net", "biliapi.com",
  "fqnovelpic.com", "fqnovelvod.com", "fqnovel.com", "pstatp.com", "toutiao.com",
];

// 亚太 / 中国周边近距 Cloudflare 机房 IATA 集合（用于识别大陆用户是否被免费版 Anycast 跨洋拉到美西/欧洲）
const NEAR_CN_COLOS = new Set([
  "HKG", "MFM", "TPE", "KHH", "SIN", "NRT", "HND", "KIX", "OKA", "FUK", "ICN",
  "BKK", "KUL", "MNL", "SGN", "HAN", "CGK",
  // 若升级为企业版 China Network，以下中国大陆节点也会自动识别为近距机房
  "PEK", "PKX", "PVG", "SHA", "CAN", "SZX", "CTU", "CKG", "TSN", "TAO", "FOC",
  "XMN", "WUH", "XIY", "CSX", "NKG", "HGH", "NGB", "CGO", "SHE", "DLC", "TYN",
  "TNA", "HRB", "URC", "KMG", "HFE", "KHN", "HAK", "SYX", "ZUH", "SJW", "LHW",
]);

const BATCH_HOSTS = [
  "www.douyin.com", "v26-web.douyinvod.com", "p3-pc.douyinpic.com",
  "api.bilibili.com", "upos-sz-mirrorcos.bilivideo.com", "i0.hdslb.com",
  "www.youtube.com", "youtubei.googleapis.com", "i.ytimg.com",
  "www.tiktok.com", "api.github.com",
];

const DEFAULT_UA =
  "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36";

function hostMatches(host, suffixes) {
  const h = (host || "").toLowerCase();
  if (!h) return false;
  for (const s of suffixes) {
    if (h === s || h.endsWith("." + s)) return true;
  }
  return false;
}

function defaultRefererFor(host) {
  const h = (host || "").toLowerCase();
  if (h.includes("bili") || h.includes("hdslb") || h.includes("akamaized")) {
    return "https://www.bilibili.com/";
  }
  if (h.includes("douyin") || h.includes("zjcdn") || h.includes("byte") || h.includes("snssdk") || h.includes("ixigua")) {
    return "https://www.douyin.com/";
  }
  if (h.includes("tiktok")) {
    return "https://www.tiktok.com/";
  }
  if (h.includes("googlevideo") || h.includes("youtube")) {
    return "https://www.youtube.com/";
  }
  return "";
}

// 从请求方真实 IP 提取脱敏子网前缀（IPv4 /24 或 IPv6 /48），用于 EDNS Client Subnet 动态就近解析
function clientSubnetPrefix(request) {
  const raw = (request.headers.get("CF-Connecting-IP") || "").trim();
  if (!raw) return "";
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(raw)) {
    const parts = raw.split(".");
    return `${parts[0]}.${parts[1]}.${parts[2]}.0/24`;
  }
  if (raw.includes(":")) {
    const parts = raw.split(":").slice(0, 3).map((p) => p || "0");
    return `${parts.join(":")}::/48`;
  }
  return "";
}

function isCrossOceanForClient(country, colo) {
  const cc = (country || "").toUpperCase();
  const c = (colo || "").toUpperCase();
  if (!c || c === "UNKNOWN") return false;
  if (cc === "CN" || cc === "HK" || cc === "MO" || cc === "TW") {
    return !NEAR_CN_COLOS.has(c);
  }
  return false;
}

function checkAuth(request, env) {
  const expected = env && typeof env.EDGE_TOKEN === "string" ? env.EDGE_TOKEN.trim() : "";
  if (!expected) return true; // 免密模式：未绑定 EDGE_TOKEN 时直接放行
  const got = (request.headers.get("X-Edge-Token") || new URL(request.url).searchParams.get("token") || "").trim();
  return got === expected;
}

function jsonResp(data, status = 200, extraHeaders = {}) {
  return new Response(JSON.stringify(data), {
    status,
    headers: {
      "Content-Type": "application/json; charset=utf-8",
      "Cache-Control": "no-store",
      "Access-Control-Allow-Origin": "*",
      ...extraHeaders,
    },
  });
}

async function resolveDoH(name, type = "A", ecs = "", clientCountry = "") {
  const isDomestic = hostMatches(name, DOMESTIC_DNS_SUFFIXES);
  const ecsParam = ecs ? `&edns_client_subnet=${encodeURIComponent(ecs)}` : "";
  const isCNClient = (clientCountry || "").toUpperCase() === "CN";

  const endpoints = isDomestic
    ? [
        // 国内域名：阿里 DoH + 客户端真实子网 ECS，返回离用户最近的国内运营商 CDN IP（绝不返回美西 IP）
        `https://dns.alidns.com/resolve?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}${ecsParam}`,
        `https://dns.google/resolve?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}${ecsParam}`,
        `https://cloudflare-dns.com/dns-query?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}`,
      ]
    : isCNClient
    ? [
        `https://dns.google/resolve?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}${ecsParam}`,
        `https://cloudflare-dns.com/dns-query?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}`,
      ]
    : [
        // 海外用户（如德国/日本/美国）：Google DoH + ECS 动态返回离该国用户最近的节点，兜底 CF DoH
        `https://dns.google/resolve?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}${ecsParam}`,
        `https://cloudflare-dns.com/dns-query?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}`,
      ];

  for (const ep of endpoints) {
    try {
      const resp = await fetch(ep, {
        headers: { Accept: "application/dns-json" },
        cf: { cacheTtl: ecs ? 90 : 180, cacheEverything: true },
      });
      if (!resp.ok) continue;
      const data = await resp.json();
      const answers = Array.isArray(data.Answer) ? data.Answer : [];
      const ips = [];
      let minTTL = 300;
      for (const a of answers) {
        if ((type === "A" && a.type === 1) || (type === "AAAA" && a.type === 28)) {
          if (a.data && !ips.includes(a.data)) ips.push(a.data);
          if (typeof a.TTL === "number" && a.TTL > 0 && a.TTL < minTTL) minTTL = a.TTL;
        }
      }
      if (ips.length > 0) {
        return { ips, ttl: Math.max(60, Math.min(600, minTTL)) };
      }
    } catch (_) {
      // try next DoH upstream
    }
  }
  return { ips: [], ttl: 60 };
}

async function handleMedia(request, colo, country, crossOcean) {
  const reqURL = new URL(request.url);
  const rawTarget = reqURL.searchParams.get("url") || "";
  let target;
  try {
    target = new URL(rawTarget);
  } catch {
    return jsonResp({ ok: false, error: "invalid url" }, 400);
  }
  if (target.protocol !== "https:" && target.protocol !== "http:") {
    return jsonResp({ ok: false, error: "unsupported scheme" }, 400);
  }
  if (!hostMatches(target.hostname, ALLOWED_MEDIA_SUFFIXES)) {
    return jsonResp({ ok: false, error: "host not in allowlist" }, 403);
  }

  const headers = new Headers();
  const ua = request.headers.get("X-Orig-UA") || DEFAULT_UA;
  headers.set("User-Agent", ua);
  const referer = request.headers.get("X-Orig-Referer") || defaultRefererFor(target.hostname);
  if (referer) headers.set("Referer", referer);
  const range = request.headers.get("Range");
  if (range) headers.set("Range", range);
  headers.set("Accept", "*/*");
  headers.set("Accept-Encoding", "identity");

  const upstream = await fetch(target.toString(), {
    method: request.method === "HEAD" ? "HEAD" : "GET",
    headers,
    redirect: "follow",
    cf: {
      cacheEverything: true,
      cacheTtlByStatus: { "200-206": 300, "400-599": 0 },
    },
  });

  const outHeaders = new Headers();
  const passThrough = [
    "content-type",
    "content-length",
    "content-range",
    "accept-ranges",
    "etag",
    "last-modified",
  ];
  for (const h of passThrough) {
    const v = upstream.headers.get(h);
    if (v) outHeaders.set(h, v);
  }
  outHeaders.set("Cache-Control", "public, max-age=300");
  outHeaders.set("Access-Control-Allow-Origin", "*");
  outHeaders.set("X-Edge-Colo", colo);
  outHeaders.set("X-Edge-Country", country || "");
  outHeaders.set("X-Edge-Cross-Ocean", crossOcean ? "1" : "0");
  outHeaders.set("X-Edge-Version", VERSION);
  const cfCache = upstream.headers.get("cf-cache-status");
  if (cfCache) outHeaders.set("X-Edge-Cache", cfCache);

  // Zero-copy streaming passthrough: never buffer body in Worker RAM!
  return new Response(request.method === "HEAD" ? null : upstream.body, {
    status: upstream.status,
    statusText: upstream.statusText,
    headers: outHeaders,
  });
}

async function handleSpeed(request, colo, crossOcean) {
  const kb = Math.max(64, Math.min(4096, parseInt(new URL(request.url).searchParams.get("kb") || "1024", 10) || 1024));
  const totalBytes = kb * 1024;
  const chunk = new Uint8Array(65536);
  for (let i = 0; i < chunk.length; i += 64) chunk[i] = (i >> 6) & 255;

  let sent = 0;
  const stream = new ReadableStream({
    pull(controller) {
      if (sent >= totalBytes) {
        controller.close();
        return;
      }
      const left = totalBytes - sent;
      if (left >= chunk.length) {
        controller.enqueue(chunk);
        sent += chunk.length;
      } else {
        controller.enqueue(chunk.subarray(0, left));
        sent += left;
      }
    },
  });

  return new Response(stream, {
    status: 200,
    headers: {
      "Content-Type": "application/octet-stream",
      "Content-Length": String(totalBytes),
      "Cache-Control": "no-store",
      "X-Edge-Colo": colo,
      "X-Edge-Cross-Ocean": crossOcean ? "1" : "0",
      "X-Edge-Version": VERSION,
    },
  });
}

async function handlePlatformsHealth(colo, country, crossOcean) {
  const targets = [
    { id: "douyin", name: "抖音", url: "https://www.douyin.com/favicon.ico" },
    { id: "bilibili", name: "B站", url: "https://api.bilibili.com/x/web-interface/nav" },
    { id: "youtube", name: "YouTube", url: "https://www.youtube.com/generate_204" },
    { id: "tiktok", name: "TikTok", url: "https://www.tiktok.com/favicon.ico" },
    { id: "github", name: "GitHub", url: "https://api.github.com/zen" },
  ];
  const probes = await Promise.all(
    targets.map(async (t) => {
      const start = Date.now();
      try {
        const ctrl = new AbortController();
        const timer = setTimeout(() => ctrl.abort(), 3500);
        const r = await fetch(t.url, {
          method: "HEAD",
          headers: { "User-Agent": DEFAULT_UA },
          signal: ctrl.signal,
        });
        clearTimeout(timer);
        return { id: t.id, name: t.name, ok: r.status < 500, status: r.status, ms: Date.now() - start };
      } catch {
        return { id: t.id, name: t.name, ok: false, status: 0, ms: Date.now() - start };
      }
    })
  );
  return jsonResp({ ok: true, colo, country, crossOcean, version: VERSION, platforms: probes });
}

async function handleExpand(request) {
  const raw = (new URL(request.url).searchParams.get("url") || "").trim();
  if (!raw) return jsonResp({ ok: false, error: "missing url" }, 400);
  try {
    const resp = await fetch(raw, {
      method: "GET",
      redirect: "follow",
      headers: { "User-Agent": DEFAULT_UA },
    });
    const expanded = resp.url || raw;
    let extractedId = "";
    const m = expanded.match(/(?:video|note|BV|v=)([A-Za-z0-9_-]{6,32})/);
    if (m) extractedId = m[1];
    return jsonResp({ ok: true, input: raw, expanded, extractedId });
  } catch (err) {
    return jsonResp({ ok: false, input: raw, error: String(err) }, 502);
  }
}

export default {
  async fetch(request, env) {
    if (request.method === "OPTIONS") {
      return new Response(null, {
        status: 204,
        headers: {
          "Access-Control-Allow-Origin": "*",
          "Access-Control-Allow-Methods": "GET, HEAD, OPTIONS",
          "Access-Control-Allow-Headers": "Range, X-Edge-Token, X-Orig-Referer, X-Orig-UA",
        },
      });
    }

    const url = new URL(request.url);
    const cf = request.cf || {};
    const colo = cf.colo || "UNKNOWN";
    const country = cf.country || "";
    const continent = cf.continent || "";
    const crossOcean = isCrossOceanForClient(country, colo);
    const ecs = clientSubnetPrefix(request);

    // /ping 永远免密、零外部请求、<1ms 返回当前动态分配的就近机房与地区信息
    if (url.pathname === "/ping" || url.pathname === "/") {
      return jsonResp({
        ok: true,
        version: VERSION,
        colo,
        country,
        continent,
        city: cf.city || "",
        isp: cf.asOrganization || "",
        httpProtocol: cf.httpProtocol || "",
        crossOcean,
        ecs,
        ts: Date.now(),
      }, 200, {
        "X-Edge-Colo": colo,
        "X-Edge-Country": country,
        "X-Edge-Cross-Ocean": crossOcean ? "1" : "0",
      });
    }

    if (!checkAuth(request, env)) {
      return jsonResp({ ok: false, error: "unauthorized" }, 401);
    }

    if (url.pathname === "/media") {
      return handleMedia(request, colo, country, crossOcean);
    }

    if (url.pathname === "/dns") {
      const name = (url.searchParams.get("name") || "").trim();
      const type = (url.searchParams.get("type") || "A").toUpperCase();
      if (!name) return jsonResp({ ok: false, error: "missing name" }, 400);
      const res = await resolveDoH(name, type, ecs, country);
      return jsonResp({ ok: true, name, type, colo, country, ecs, ttl: res.ttl, ips: res.ips });
    }

    if (url.pathname === "/dns/batch") {
      const records = {};
      let minTTL = 300;
      await Promise.all(
        BATCH_HOSTS.map(async (h) => {
          const r = await resolveDoH(h, "A", ecs, country);
          if (r.ips.length > 0) {
            records[h] = r.ips;
            if (r.ttl < minTTL) minTTL = r.ttl;
          }
        })
      );
      return jsonResp({ ok: true, colo, country, crossOcean, ecs, version: VERSION, ttl: minTTL, records });
    }

    if (url.pathname === "/speed") {
      return handleSpeed(request, colo, crossOcean);
    }

    if (url.pathname === "/platforms/health") {
      return handlePlatformsHealth(colo, country, crossOcean);
    }

    if (url.pathname === "/expand") {
      return handleExpand(request);
    }

    return jsonResp({ ok: false, error: "not found", version: VERSION }, 404);
  },
};
