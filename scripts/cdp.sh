#!/usr/bin/env bash
# Full end-to-end run through a real Chromium instance.
# Requires a Chromium/Chrome binary with --remote-debugging-port support.
set -euo pipefail
cd "$(dirname "$0")/.."

CHROME=${CHROME_BIN:-}
if [ -z "$CHROME" ]; then
  for candidate in chromium chromium-browser google-chrome google-chrome-stable; do
    if command -v "$candidate" >/dev/null 2>&1; then
      CHROME=$(command -v "$candidate")
      break
    fi
  done
fi
if [ -z "$CHROME" ] && [ -d "$HOME/.cache/ms-playwright" ]; then
  for f in "$HOME"/.cache/ms-playwright/*/chrome-linux-"$(uname -m)"/chrome \
           "$HOME"/.cache/ms-playwright/*/chrome-linux-*/chrome \
           "$HOME"/.cache/ms-playwright/*/chrome-headless-shell-linux-*/chrome-headless-shell; do
    if [ -x "$f" ]; then CHROME=$f; break; fi
  done
fi
if [ -z "$CHROME" ] && [ -x "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" ]; then
  CHROME="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
fi
if [ -z "$CHROME" ]; then
  echo "No Chromium found. Install with: python3 -m playwright install chromium" >&2
  exit 2
fi

SUPPLIER_PID=""
CHROME_PID=""
cleanup() {
  [ -n "$SUPPLIER_PID" ] && kill "$SUPPLIER_PID" 2>/dev/null || true
  [ -n "$CHROME_PID" ] && kill "$CHROME_PID" 2>/dev/null || true
  return 0
}
trap cleanup EXIT

if ! curl -sf http://127.0.0.1:8081/health >/dev/null; then
  go run ./cmd/supplierd --addr :8081 &
  SUPPLIER_PID=$!
  sleep 2
fi

if ! curl -sf http://127.0.0.1:9222/json/version >/dev/null; then
  "$CHROME" --headless=new --no-sandbox --disable-gpu --disable-dev-shm-usage \
    --remote-debugging-port=9222 --user-data-dir=/tmp/cartwright-cdp about:blank >/tmp/cartwright-chrome.log 2>&1 &
  CHROME_PID=$!
  trap 'kill $CHROME_PID 2>/dev/null || true; cleanup' EXIT
  sleep 3
fi

go run -tags cdp ./cmd/cartwright run \
  --input examples/weekly_shop.txt \
  --world cdp \
  --out "${CDP_TRACE:-/tmp/cartwright-cdp.jsonl}" \
  --terminal

go run ./cmd/cartwright verify --strict "${CDP_TRACE:-/tmp/cartwright-cdp.jsonl}"
