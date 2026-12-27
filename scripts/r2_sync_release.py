#!/usr/bin/env python3
"""
Sync XoDouyin release artifacts to Cloudflare R2 using Cloudflare API Token
(CLOUDFLARE_API_TOKEN + CLOUDFLARE_ACCOUNT_ID) and enforce N-version retention
(default: keep newest 5 versions, automatically delete older versions).
"""

import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

SEMVER_RE = re.compile(r"(?:^|[/_\-])v?(\d+\.\d+\.\d+)(?:[^0-9]|$)")
NEVER_PRUNE_NAMES = {
    "release-latest.json",
    "r2-versions.json",
    "mobile-latest.json",
    "companion-latest.json",
    "sha256sums",
    "install.ps1",
    "install.sh",
}


def parse_semver(tag: str) -> tuple[int, int, int]:
    m = re.search(r"(\d+)\.(\d+)\.(\d+)", tag)
    if not m:
        return (0, 0, 0)
    return (int(m.group(1)), int(m.group(2)), int(m.group(3)))


def norm_tag(ver: str) -> str:
    m = re.search(r"(\d+\.\d+\.\d+)", ver)
    return f"v{m.group(1)}" if m else ver.strip()


def extract_version_from_key(key: str, prefix: str) -> str | None:
    rel = key[len(prefix):].lstrip("/") if key.startswith(prefix) else key
    # 1. Explicit versioned folder: mydouyin/releases/v0.3.52/...
    m = re.match(r"^releases/(v?\d+\.\d+\.\d+)/", rel)
    if m:
        return norm_tag(m.group(1))
    # 2. Versioned filename directly under mydouyin/: e.g. XoDouyin-v0.3.50-ios-arm64.ipa
    name = rel.split("/")[-1]
    low = name.lower()
    if low in NEVER_PRUNE_NAMES or low.startswith("update-"):
        return None
    m2 = SEMVER_RE.search(name)
    if m2:
        return f"v{m2.group(1)}"
    return None


def cf_api_request(method: str, url: str, token: str, data: bytes | None = None, content_type: str | None = None):
    headers = {
        "Authorization": f"Bearer {token}",
        "User-Agent": "XoDouyin-R2-Release-Sync/1.0",
    }
    if content_type:
        headers["Content-Type"] = content_type
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=180) as resp:
        return resp.status, resp.read()


def infer_content_type(name: str) -> str:
    low = name.lower()
    if low.endswith(".json"):
        return "application/json; charset=utf-8"
    if low.endswith(".exe") or low.endswith(".msi"):
        return "application/vnd.microsoft.portable-executable"
    if low.endswith(".dmg"):
        return "application/x-apple-diskimage"
    if low.endswith(".zip"):
        return "application/zip"
    if low.endswith(".apk"):
        return "application/vnd.android.package-archive"
    if low.endswith(".tar.gz") or low.endswith(".tgz"):
        return "application/gzip"
    if low.endswith(".txt") or low == "sha256sums":
        return "text/plain; charset=utf-8"
    return "application/octet-stream"


def upload_file(account_id: str, token: str, bucket: str, key: str, file_path: Path):
    ctype = infer_content_type(file_path.name)
    # Prefer direct Cloudflare R2 REST API (zero npx/wrangler dependency, clean & fast);
    # set R2_USE_WRANGLER=1 to opt into wrangler CLI uploads.
    use_wrangler = os.environ.get("R2_USE_WRANGLER", "0") == "1"
    if use_wrangler:
        cmd = [
            "npx", "--yes", "wrangler@3", "r2", "object", "put",
            f"{bucket}/{key}",
            "--file", str(file_path),
            "--content-type", ctype,
            "--remote",
        ]
        env = os.environ.copy()
        env["CLOUDFLARE_API_TOKEN"] = token
        env["CLOUDFLARE_ACCOUNT_ID"] = account_id
        try:
            res = subprocess.run(cmd, env=env, capture_output=True, text=True)
            if res.returncode == 0:
                print(f"[R2 PUT wrangler] {bucket}/{key} ({file_path.stat().st_size} bytes)")
                return
            print(f"[R2 WARN] wrangler failed ({res.stderr.strip()[:200]}), falling back to REST API")
        except OSError as exc:
            print(f"[R2 WARN] npx unavailable ({exc}), falling back to REST API")

    encoded_key = urllib.parse.quote(key, safe="/")
    url = f"https://api.cloudflare.com/client/v4/accounts/{account_id}/r2/buckets/{bucket}/objects/{encoded_key}"
    cf_api_request("PUT", url, token, data=file_path.read_bytes(), content_type=ctype)
    print(f"[R2 PUT rest] {bucket}/{key} ({file_path.stat().st_size} bytes)")


def upload_bytes(account_id: str, token: str, bucket: str, key: str, body: bytes, ctype: str = "application/json; charset=utf-8"):
    encoded_key = urllib.parse.quote(key, safe="/")
    url = f"https://api.cloudflare.com/client/v4/accounts/{account_id}/r2/buckets/{bucket}/objects/{encoded_key}"
    cf_api_request("PUT", url, token, data=body, content_type=ctype)
    print(f"[R2 PUT json] {bucket}/{key} ({len(body)} bytes)")


def get_json_object(account_id: str, token: str, bucket: str, key: str) -> dict | None:
    encoded_key = urllib.parse.quote(key, safe="/")
    url = f"https://api.cloudflare.com/client/v4/accounts/{account_id}/r2/buckets/{bucket}/objects/{encoded_key}"
    try:
        _, raw = cf_api_request("GET", url, token)
        return json.loads(raw.decode("utf-8"))
    except Exception:
        return None


def list_objects(account_id: str, token: str, bucket: str, prefix: str) -> list[str]:
    keys: list[str] = []
    cursor = ""
    while True:
        qs = urllib.parse.urlencode(
            {k: v for k, v in [("prefix", prefix), ("per_page", "1000"), ("cursor", cursor)] if v}
        )
        url = f"https://api.cloudflare.com/client/v4/accounts/{account_id}/r2/buckets/{bucket}/objects?{qs}"
        _, raw = cf_api_request("GET", url, token)
        payload = json.loads(raw.decode("utf-8"))
        result = payload.get("result") or []
        if isinstance(result, dict):
            result = result.get("objects") or []
        for obj in result:
            k = obj.get("key")
            if k:
                keys.append(k)
        info = payload.get("result_info") or {}
        next_cursor = info.get("cursor") or ""
        if not next_cursor or not info.get("is_truncated"):
            break
        cursor = next_cursor
    return keys


def delete_object(account_id: str, token: str, bucket: str, key: str):
    encoded_key = urllib.parse.quote(key, safe="/")
    url = f"https://api.cloudflare.com/client/v4/accounts/{account_id}/r2/buckets/{bucket}/objects/{encoded_key}"
    cf_api_request("DELETE", url, token)
    print(f"[R2 DELETE] {bucket}/{key}")


def compute_keys_to_prune(all_keys: list[str], prefix: str, current_tag: str, keep_versions: int) -> tuple[list[str], list[str], list[str]]:
    by_ver: dict[str, list[str]] = {}
    for key in all_keys:
        v = extract_version_from_key(key, prefix)
        if v:
            by_ver.setdefault(v, []).append(key)

    cur_norm = norm_tag(current_tag)
    if cur_norm:
        by_ver.setdefault(cur_norm, [])

    ordered = sorted(by_ver.keys(), key=parse_semver, reverse=True)
    kept = ordered[:max(1, keep_versions)]
    if cur_norm and cur_norm not in kept:
        kept = [cur_norm] + kept[:max(0, keep_versions - 1)]
    kept_set = set(kept)

    dropped_versions = [v for v in ordered if v not in kept_set]
    to_delete: list[str] = []
    for v in dropped_versions:
        to_delete.extend(by_ver[v])
    return kept, dropped_versions, sorted(set(to_delete))


def main() -> int:
    if len(sys.argv) < 3:
        print("Usage: r2_sync_release.py <dist_dir> <release_tag>", file=sys.stderr)
        return 2

    dist_dir = Path(sys.argv[1])
    tag = norm_tag(sys.argv[2])
    token = os.environ.get("CLOUDFLARE_API_TOKEN", "").strip()
    account_id = os.environ.get("CLOUDFLARE_ACCOUNT_ID", "").strip()
    bucket = os.environ.get("R2_BUCKET", "xodouyin").strip() or "xodouyin"
    prefix = os.environ.get("R2_PREFIX", "mydouyin").strip().strip("/") or "mydouyin"
    public_base = os.environ.get("R2_PUBLIC_BASE", "https://xo.976896.xyz").strip().rstrip("/") or "https://xo.976896.xyz"
    keep_versions = int(os.environ.get("R2_KEEP_VERSIONS", "5") or "5")
    repo = os.environ.get("GITHUB_REPOSITORY", "Kian0-cell/MyDouyin").strip() or "Kian0-cell/MyDouyin"

    if not token or not account_id:
        print("[R2 SKIP] CLOUDFLARE_API_TOKEN or CLOUDFLARE_ACCOUNT_ID not configured.")
        return 0
    if not dist_dir.is_dir():
        print(f"[R2 SKIP] dist dir not found: {dist_dir}")
        return 0

    files = sorted(p for p in dist_dir.iterdir() if p.is_file())
    if not files:
        print(f"[R2 SKIP] no files in {dist_dir}")
        return 0

    print(f"==> Syncing {len(files)} files for {tag} to Cloudflare R2 bucket '{bucket}' (prefix '{prefix}/', keep latest {keep_versions} versions)")

    # 1. Upload files to both mydouyin/<file> (latest direct path) and mydouyin/releases/<tag>/<file> (version archive).
    new_assets = {}
    for f in files:
        latest_key = f"{prefix}/{f.name}"
        ver_key = f"{prefix}/releases/{tag}/{f.name}"
        upload_file(account_id, token, bucket, latest_key, f)
        if f.name.lower() not in NEVER_PRUNE_NAMES and not f.name.lower().startswith("update-"):
            upload_file(account_id, token, bucket, ver_key, f)
        enc_name = urllib.parse.quote(f.name)
        low_name = f.name.lower()
        ext = ".tar.gz" if low_name.endswith(".tar.gz") else f.suffix.lower()
        plat = "other"
        if ext in {".exe", ".msi"} or "win" in low_name:
            plat = "windows"
        elif ext in {".dmg", ".pkg"} or "mac" in low_name or "darwin" in low_name:
            plat = "macos"
        elif ext in {".deb", ".rpm", ".appimage"} or "linux" in low_name:
            plat = "linux"
        elif ext in {".ipa", ".apk"} or "ios" in low_name or "android" in low_name:
            plat = "mobile"
        elif ext in {".zip", ".tar.gz"}:
            if "mac" in low_name or "darwin" in low_name:
                plat = "macos"
            elif "linux" in low_name:
                plat = "linux"
            else:
                plat = "windows"
        new_assets[f.name] = {
            "name": f.name,
            "size": f.stat().st_size,
            "ext": ext,
            "platform": plat,
            "r2_url": f"{public_base}/{prefix}/{enc_name}",
            "r2_versioned_url": f"{public_base}/{prefix}/releases/{tag}/{enc_name}",
            "browser_download_url": f"https://github.com/{repo}/releases/download/{tag}/{enc_name}",
        }

    # 2. Merge release-latest.json (preserves desktop + iOS assets when both workflows publish the same tag).
    latest_meta_key = f"{prefix}/release-latest.json"
    merged_assets = {}
    prev = get_json_object(account_id, token, bucket, latest_meta_key)
    if isinstance(prev, dict) and norm_tag(str(prev.get("tag_name", ""))) == tag:
        for a in prev.get("assets") or []:
            if isinstance(a, dict) and a.get("name"):
                merged_assets[a["name"]] = a
    merged_assets.update(new_assets)

    notes_body = ""
    notes_path = Path("RELEASE_NOTES.md")
    if notes_path.is_file():
        notes_body = notes_path.read_text(encoding="utf-8", errors="ignore").strip()

    latest_payload = {
        "ok": True,
        "tag_name": tag,
        "html_url": f"https://github.com/{repo}/releases/tag/{tag}",
        "body": notes_body,
        "bucket": bucket,
        "r2_base": f"{public_base}/{prefix}",
        "keep_versions": keep_versions,
        "published_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "assets": [merged_assets[k] for k in sorted(merged_assets.keys())],
    }
    upload_bytes(account_id, token, bucket, latest_meta_key, json.dumps(latest_payload, ensure_ascii=False, indent=2).encode("utf-8"))

    # 3. Enforce 5-version retention policy: delete oldest versions beyond keep_versions.
    all_keys = list_objects(account_id, token, bucket, f"{prefix}/")
    kept, dropped, to_delete = compute_keys_to_prune(all_keys, prefix, tag, keep_versions)
    print(f"==> R2 retention check: keeping {len(kept)} versions {kept}; pruning {len(dropped)} older versions {dropped} ({len(to_delete)} objects)")
    for k in to_delete:
        try:
            delete_object(account_id, token, bucket, k)
        except Exception as exc:
            print(f"[R2 WARN] failed to delete {k}: {exc}")

    # 4. Record current kept versions index.
    versions_payload = {
        "updated_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "keep_versions": keep_versions,
        "kept": kept,
        "pruned_last_run": dropped,
    }
    upload_bytes(account_id, token, bucket, f"{prefix}/r2-versions.json", json.dumps(versions_payload, ensure_ascii=False, indent=2).encode("utf-8"))
    print("==> Cloudflare R2 sync + 5-version retention complete!")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
