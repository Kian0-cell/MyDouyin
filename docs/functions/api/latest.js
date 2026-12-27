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
  const hasR2 = Boolean(env && env.R2_BUCKET);

  // 1. Prefer R2-hosted release-latest.json when present.
  if (hasR2) {
    for (const key of ["mydouyin/release-latest.json", "release-latest.json"]) {
      const obj = await env.R2_BUCKET.get(key);
      if (obj) {
        const meta = await obj.json().catch(() => null);
        if (meta && meta.tag_name) {
          return jsonResp({ ...meta, r2Ready: true, r2Base: `${origin}/r2` }, 200, { "X-XoDouyin-Source": "cloudflare-r2" });
        }
      }
    }
  }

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
      return jsonResp({ ok: false, error: `github HTTP ${relResp.status}`, r2Ready: hasR2, r2Base: `${origin}/r2` }, 502);
    }
    const rel = await relResp.json();
    const repo = repoResp.ok ? await repoResp.json() : {};
    const assets = (rel.assets || []).map((a) => ({
      name: a.name,
      size: a.size || 0,
      browser_download_url: a.browser_download_url,
      r2_url: `${origin}/r2/${encodeURIComponent(a.name)}`
    }));
    return jsonResp({
      ok: true,
      tag_name: rel.tag_name,
      published_at: rel.published_at,
      stars: typeof repo.stargazers_count === "number" ? repo.stargazers_count : null,
      r2Ready: hasR2,
      r2Base: `${origin}/r2`,
      assets
    });
  } catch (e) {
    return jsonResp({ ok: false, error: String(e), r2Ready: hasR2, r2Base: `${origin}/r2` }, 502);
  }
}
