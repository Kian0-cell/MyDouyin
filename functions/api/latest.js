// Cloudflare Pages Function: /api/latest
// Returns the latest XoDouyin release metadata from R2 (if uploaded) or
// edge-cached GitHub Releases API so visitors in China get <80ms instant response.

const REPO = "Kian0-cell/MyDouyin";

function jsonResp(data, status = 200, extra = {}) {
  return new Response(JSON.stringify(data), {
    status,
    headers: {
      "Content-Type": "application/json; charset=utf-8",
      "Access-Control-Allow-Origin": "*",
      "Cache-Control": "public, max-age=120, stale-while-revalidate=300",
      ...extra
    }
  });
}

export async function onRequestGet(context) {
  const { env, request } = context;
  const origin = new URL(request.url).origin;
  const publicR2Base = "https://xo.976896.xyz/mydouyin";
  const hasR2 = Boolean(env && env.R2_BUCKET);

  // 1. Prefer R2-hosted release-latest.json when present (direct bucket binding or custom R2 domain).
  if (hasR2) {
    for (const key of ["mydouyin/release-latest.json", "release-latest.json"]) {
      const obj = await env.R2_BUCKET.get(key);
      if (obj) {
        const meta = await obj.json().catch(() => null);
        if (meta && meta.tag_name) {
          return jsonResp({ ...meta, r2Ready: true, r2_base: meta.r2_base || publicR2Base }, 200, { "X-XoDouyin-Source": "cloudflare-r2" });
        }
      }
    }
  }
  try {
    const r2Resp = await fetch(`${publicR2Base}/release-latest.json`, { cf: { cacheTtl: 60, cacheEverything: true } });
    if (r2Resp.ok) {
      const meta = await r2Resp.json().catch(() => null);
      if (meta && meta.tag_name) {
        return jsonResp({ ...meta, r2Ready: true, r2_base: meta.r2_base || publicR2Base }, 200, { "X-XoDouyin-Source": "xo.976896.xyz-r2" });
      }
    }
  } catch (_) {}

  // 2. Fetch GitHub latest release from Cloudflare Edge with edge cache.
  try {
    const [relResp, repoResp] = await Promise.all([
      fetch(`https://api.github.com/repos/${REPO}/releases/latest`, {
        headers: { "User-Agent": "XoDouyin-CF-Pages", "Accept": "application/vnd.github+json" },
        cf: { cacheTtl: 120, cacheEverything: true }
      }),
      fetch(`https://api.github.com/repos/${REPO}`, {
        headers: { "User-Agent": "XoDouyin-CF-Pages", "Accept": "application/vnd.github+json" },
        cf: { cacheTtl: 300, cacheEverything: true }
      })
    ]);
    if (!relResp.ok) {
      return jsonResp({ ok: false, error: `github HTTP ${relResp.status}`, r2Ready: hasR2, r2_base: publicR2Base }, 502);
    }
    const rel = await relResp.json();
    const repo = repoResp.ok ? await repoResp.json() : {};
    const assets = (rel.assets || []).map((a) => ({
      name: a.name,
      size: a.size || 0,
      browser_download_url: a.browser_download_url,
      r2_url: `${publicR2Base}/${encodeURIComponent(a.name)}`
    }));
    return jsonResp({
      ok: true,
      tag_name: rel.tag_name,
      published_at: rel.published_at,
      stars: typeof repo.stargazers_count === "number" ? repo.stargazers_count : null,
      r2Ready: true,
      r2_base: publicR2Base,
      pagesOrigin: origin,
      assets
    });
  } catch (e) {
    return jsonResp({ ok: false, error: String(e), r2Ready: hasR2, r2_base: publicR2Base }, 502);
  }
}
