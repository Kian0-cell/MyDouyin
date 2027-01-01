#!/usr/bin/env bash
# Build MyDouyinCore.xcframework powered by the self-developed Xo Rust Core (xo-ffi).
# Drop-in replacement for scripts/build-ios-core.sh (replaces upstream Go cmd/ioscore).
#
# Usage:
#   ./scripts/build-xo-core.sh [--out DIR] [--slice device|simulator]... [--copy-to DIR]
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/build.noindex/xo-ios-core"
COPY_TO=""
SLICES=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --slice) SLICES+=("$2"); shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    --copy-to) COPY_TO="$2"; shift 2 ;;
    -h|--help) sed -n '2,6p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

[[ ${#SLICES[@]} -gt 0 ]] || SLICES=(device)
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

SYMBOLS=(_MyDouyinCoreFreeString _MyDouyinCoreResume _MyDouyinCoreStart _MyDouyinCoreStop _MyDouyinCoreSuspend _MyDouyinCoreTrim)

HEADERS="$OUT/headers"
rm -rf "$HEADERS" "$OUT/MyDouyinCore.xcframework"
mkdir -p "$HEADERS"
cp "$ROOT/xo/crates/xo-ffi/include/xo_core.h" "$HEADERS/mydouyin_core.h"
cat >"$HEADERS/module.modulemap" <<'EOF'
module MyDouyinCore {
    header "mydouyin_core.h"
    export *
    link "resolv"
    link framework "CoreFoundation"
    link framework "Security"
    link framework "SystemConfiguration"
}
EOF

cd "$ROOT/xo"
XCF_ARGS=()

for slice in "${SLICES[@]}"; do
  case "$slice" in
    device) target="aarch64-apple-ios" ;;
    simulator) target="aarch64-apple-ios-sim" ;;
    *) echo "unsupported slice $slice (supported: device, simulator)" >&2; exit 2 ;;
  esac

  echo "==> Building Xo Rust Core ($slice -> $target)"
  rustup target add "$target" >/dev/null 2>&1 || true
  # Build a pure native Mach-O staticlib with LTO & strip disabled so every
  # #[unsafe(no_mangle)] C-ABI symbol stays intact in libxo_core.a (Xcode strips
  # the final app binary at link time).
  CARGO_PROFILE_RELEASE_LTO=false CARGO_PROFILE_RELEASE_STRIP=none \
    cargo rustc --release --lib -p xo-ffi --target "$target" --crate-type staticlib

  lib="$ROOT/xo/target/$target/release/libxo_core.a"
  [[ -f "$lib" ]] || { echo "missing static library: $lib" >&2; exit 1; }

  # Always use Xcode's Apple nm (-gU = global + defined-only), never GNU nm.
  NM="$(xcrun --find nm 2>/dev/null || command -v nm)"
  syms="$("$NM" -gU "$lib" 2>/dev/null | awk '{print $NF}' | grep '^_MyDouyinCore' | sort -u || true)"
  want="$(printf '%s\n' "${SYMBOLS[@]}")"
  if [[ "$syms" != "$want" ]]; then
    echo "ERROR: $lib exported MyDouyinCore symbols mismatch:" >&2
    echo "NM=$NM" >&2
    ls -lh "$lib" >&2 || true
    file "$lib" >&2 || true
    echo "--- got ---" >&2
    echo "$syms" >&2
    echo "--- want ---" >&2
    echo "$want" >&2
    echo "--- nm stderr / sample ---" >&2
    "$NM" -gU "$lib" 2>&1 | grep -iE 'MyDouyinCore|XoCore|error|warning|no symbols' | head -n 40 >&2 || true
    exit 1
  fi
  echo "    $(du -h "$lib" | cut -f1 | tr -d ' ')  ${lib#$ROOT/}  (${#SYMBOLS[@]} MyDouyinCore + XoCore symbols)"
  XCF_ARGS+=(-library "$lib" -headers "$HEADERS")
done

xcodebuild -create-xcframework "${XCF_ARGS[@]}" -output "$OUT/MyDouyinCore.xcframework"

if [[ -n "$COPY_TO" ]]; then
  mkdir -p "$COPY_TO"
  rm -rf "$COPY_TO/MyDouyinCore.xcframework"
  cp -R "$OUT/MyDouyinCore.xcframework" "$COPY_TO/MyDouyinCore.xcframework"
  echo "    -> $COPY_TO/MyDouyinCore.xcframework"
fi

echo "==> Xo Rust Core MyDouyinCore.xcframework ready at $OUT/MyDouyinCore.xcframework"
