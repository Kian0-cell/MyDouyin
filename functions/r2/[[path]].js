// Cloudflare Pages Function: /r2/<filename>
// Serves XoDouyin installers, update manifests, and delta patches directly from
// the bound Cloudflare R2 bucket (R2_BUCKET) with full HTTP Range support, zero
// egress cost, and automatic fallback to GitHub Releases if not yet synced to R2.

const REPO = "Kian0-cell/MyDouyin";

function corsHeaders(extra = {}) {
  return {
    "Access-Control-Allow-Origin": "*",
    "Access-Control-Allow-Methods": "GET, HEAD, OPTIONS",
    "Access-Control-Allow-Headers": "Range, If-None-Match",
    "Access-Control-Expose-Headers": "Content-Length, Content-Range, Accept-Ranges, ETag, X-XoDouyin-Source",
    ...extra
  };
}

function isMutableManifest(name) {
  const low = name.toLowerCase();
  return low.endsWith(".json") || low === "sha256sums" || low.endsWith(".ps1") || low.endsWith(".sh");
}

function inferContentType(name) {
  const low = name.toLowerCase();
  if (low.endsWith(".json")) return "application/json; charset=utf-8";
  if (low.endsWith(".exe") || low.endsWith(".msi")) return "application/vnd.microsoft.portable-executable";
  if (low.endsWith(".dmg")) return "application/x-apple-diskimage";
  if (low.endsWith(".zip")) return "application/zip";
  if (low.endsWith(".ipa")) return "application/octet-stream";
  if (low.endsWith(".apk")) return "application/vnd.android.package-archive";
  if (low.endsWith(".tar.gz") || low.endsWith(".tgz")) return "application/gzip";
  if (low.endsWith(".txt") || low === "sha256sums") return "text/plain; charset=utf-8";
  return "application/octet-stream";
}

function parseRangeHeader(hdr) {
  if (!hdr) return undefined;
  const m = hdr.match(/^bytes=(\d+)-(\d*)$/i);
  if (!m) return undefined;
  const start = Number(m[1]);
  if (!Number.isFinite(start)) return undefined;
  if (m[2] === "") return { offset: start };
  const end = Number(m[2]);
  if (!Number.isFinite(end) || end < start) return undefined;
  return { offset: start, length: end - start + 1 };
}

export async function onRequest(context) {
  const { request, env, params } = context;
  if (request.method === "OPTIONS") {
    return new Response(null, { status: 204, headers: corsHeaders() });
  }
  if (request.method !== "GET" && request.method !== "HEAD") {
    return new Response("Method Not Allowed", { status: 405, headers: corsHeaders() });
  }

  const rawParts = Array.isArray(params.path) ? params.path : [params.path || ""];
  const relPath = rawParts.filter(Boolean).join("/");
  if (!relPath || relPath.includes("..") || relPath.startsWith("/")) {
    return new Response("Invalid asset path", { status: 400, headers: corsHeaders() });
  }

  const fileName = relPath.split("/").pop();
  const keyCandidates = relPath.startsWith("mydouyin/")
    ? [relPath, fileName]
    : [`mydouyin/${relPath}`, relPath];

  // 1. Primary path: direct Cloudflare R2 object stream with full Range support.
  if (env && env.R2_BUCKET) {
    const rangeOpt = parseRangeHeader(request.headers.get("Range"));
    for (const key of keyCandidates) {
      const obj = request.method === "HEAD"
        ? await env.R2_BUCKET.head(key)
        : await env.R2_BUCKET.get(key, rangeOpt ? { range: rangeOpt } : undefined);
      if (!obj) continue;

      const headers = new Headers(corsHeaders());
      headers.set("Content-Type", obj.httpMetadata?.contentType || inferContentType(fileName));
      headers.set("Accept-Ranges", "bytes");
      if (obj.httpEtag) headers.set("ETag", obj.httpEtag);
      headers.set(
        "Cache-Control",
        isMutableManifest(fileName)
          ? "public, max-age=30, stale-while-revalidate=60"
          : "public, max-age=31536000, immutable"
      );
      headers.set("X-XoDouyin-Source", "cloudflare-r2");

      if (rangeOpt && obj.range && typeof obj.range.offset === "number") {
        const start = obj.range.offset;
        const len = obj.range.length ?? (obj.size - start);
        const end = start + len - 1;
        headers.set("Content-Range", `bytes ${start}-${end}/${obj.size}`);
        headers.set("Content-Length", String(len));
        return new Response(request.method === "HEAD" ? null : obj.body, { status: 206, headers });
      }
      headers.set("Content-Length", String(obj.size));
      return new Response(request.method === "HEAD" ? null : obj.body, { status: 200, headers });
    }
  }

  // 2. Resilient fallback: stream directly from GitHub Releases at Cloudflare Edge.
  const ghURL = `https://github.com/${REPO}/releases/latest/download/${encodeURIComponent(fileName)}`;
  const reqHeaders = new Headers({ "User-Agent": "XoDouyin-CF-R2-Gateway" });
  const rangeHdr = request.headers.get("Range");
  if (rangeHdr) reqHeaders.set("Range", rangeHdr);

  const upstream = await fetch(ghURL, {
    method: request.method,
    headers: reqHeaders,
    redirect: "follow"
  });
  if (!upstream.ok && upstream.status !== 206) {
    return new Response("Release asset not found in R2 or GitHub", { status: upstream.status || 404, headers: corsHeaders() });
  }
  const respHeaders = new Headers(corsHeaders());
  for (const k of ["content-type", "content-length", "content-range", "accept-ranges", "etag"]) {
    const v = upstream.headers.get(k);
    if (v) respHeaders.set(k, v);
  }
  respHeaders.set("X-XoDouyin-Source", "cf-edge-github-fallback");
  return new Response(request.method === "HEAD" ? null : upstream.body, { status: upstream.status, headers: respHeaders });
}
