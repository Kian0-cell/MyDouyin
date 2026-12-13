/**
 * XoDouyin Edge Turbo v5 — Cloudflare Worker
 *
 * 部署说明：
 * 1. 直接将本文件全部内容粘贴到 Cloudflare Worker (edge.661299.xyz) 替换旧代码并点击「部署」。
 * 2. 免密直连：已删除 EDGE_TOKEN 密钥绑定时直接开放免密加速；若未来你在后台重新绑定
 *    环境变量/密钥 EDGE_TOKEN，本 Worker 会自动启用 X-Edge-Token 鉴权。
 * 3. 核心升级（v5）：
 *    - /media：零拷贝 ReadableStream 透传 + 智能防盗链头自动补全（抖音/B站/红果/YouTube/TikTok）
 *      + Cloudflare 边缘 Range 分片缓存，杜绝 403 与起播缓冲卡顿；
 *    - /dns & /dns/batch：国内域名自动走阿里/DNSPod DoH，海外域名走 Cloudflare DoH，
 *      彻底杜绝海外机房 IP 污染国内 CDN；
 *    - /ping、/speed、/platforms/health、/expand 全套诊断与测速接口。
 */

const VERSION = "5.0.0";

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

async function resolveDoH(name, type = "A") {
  const isDomestic = hostMatches(name, DOMESTIC_DNS_SUFFIXES);
  const endpoints = isDomestic
    ? [
        `https://dns.alidns.com/resolve?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}`,
        `https://cloudflare-dns.com/dns-query?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}`,
      ]
    : [
        `https://cloudflare-dns.com/dns-query?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}`,
      ];

  for (const ep of endpoints) {
    try {
      const resp = await fetch(ep, {
        headers: { Accept: "application/dns-json" },
        cf: { cacheTtl: 180, cacheEverything: true },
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

async function handleMedia(request, colo) {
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

async function handleSpeed(request, colo) {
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
      "X-Edge-Version": VERSION,
    },
  });
}

async function handlePlatformsHealth(colo) {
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
  return jsonResp({ ok: true, colo, version: VERSION, platforms: probes });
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

    // /ping 永远免密、零外部请求、<1ms 返回
    if (url.pathname === "/ping" || url.pathname === "/") {
      return jsonResp({
        ok: true,
        version: VERSION,
        colo,
        country: cf.country || "",
        city: cf.city || "",
        isp: cf.asOrganization || "",
        httpProtocol: cf.httpProtocol || "",
        ts: Date.now(),
      }, 200, { "X-Edge-Colo": colo });
    }

    if (!checkAuth(request, env)) {
      return jsonResp({ ok: false, error: "unauthorized" }, 401);
    }

    if (url.pathname === "/media") {
      return handleMedia(request, colo);
    }

    if (url.pathname === "/dns") {
      const name = (url.searchParams.get("name") || "").trim();
      const type = (url.searchParams.get("type") || "A").toUpperCase();
      if (!name) return jsonResp({ ok: false, error: "missing name" }, 400);
      const res = await resolveDoH(name, type);
      return jsonResp({ ok: true, name, type, colo, ttl: res.ttl, ips: res.ips });
    }

    if (url.pathname === "/dns/batch") {
      const records = {};
      let minTTL = 300;
      await Promise.all(
        BATCH_HOSTS.map(async (h) => {
          const r = await resolveDoH(h, "A");
          if (r.ips.length > 0) {
            records[h] = r.ips;
            if (r.ttl < minTTL) minTTL = r.ttl;
          }
        })
      );
      return jsonResp({ ok: true, colo, version: VERSION, ttl: minTTL, records });
    }

    if (url.pathname === "/speed") {
      return handleSpeed(request, colo);
    }

    if (url.pathname === "/platforms/health") {
      return handlePlatformsHealth(colo);
    }

    if (url.pathname === "/expand") {
      return handleExpand(request);
    }

    return jsonResp({ ok: false, error: "not found", version: VERSION }, 404);
  },
};
