#!/usr/bin/env bash
# Build MyDouyinCore.xcframework powered by the self-developed Xo Rust Core (xo-ffi).
# Drop-in replacement for scripts/build-ios-core.sh (replaces upstream Go cmd/ioscore).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/build.noindex/xo-ios-core"
COPY_TO=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="$2"; shift 2 ;;
    --copy-to) COPY_TO="$2"; shift 2 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

mkdir -p "$OUT"
cd "$ROOT/xo"

echo "==> Building Xo Rust Core (aarch64-apple-ios)"
cargo build --release -p xo-ffi --target aarch64-apple-ios

HEADERS="$OUT/headers"
rm -rf "$HEADERS" "$OUT/MyDouyinCore.xcframework"
mkdir -p "$HEADERS"
cp "$ROOT/xo/crates/xo-ffi/include/xo_core.h" "$HEADERS/mydouyin_core.h"
cat >"$HEADERS/module.modulemap" <<'EOF'
module MyDouyinCore {
    header "mydouyin_core.h"
    export *
}
EOF

xcodebuild -create-xcframework \
  -library "$ROOT/xo/target/aarch64-apple-ios/release/libxo_core.a" \
  -headers "$HEADERS" \
  -output "$OUT/MyDouyinCore.xcframework"

if [[ -n "$COPY_TO" ]]; then
  mkdir -p "$COPY_TO"
  rm -rf "$COPY_TO/MyDouyinCore.xcframework"
  cp -R "$OUT/MyDouyinCore.xcframework" "$COPY_TO/MyDouyinCore.xcframework"
fi

echo "==> Xo Rust Core MyDouyinCore.xcframework ready at $OUT/MyDouyinCore.xcframework"
