#!/usr/bin/env bash
# Full end-to-end run through a real Chromium instance.
# Requires a Chromium/Chrome binary with --remote-debugging-port support.
set -euo pipefail
cd "$(dirname "$0")/.."

CHROME=${CHROME_BIN:-}
if [ -z "$CHROME" ]; then
  for candidate in \
    /root/.cache/ms-playwright/chromium_headless_shell-*/chrome-headless-shell-linux-arm64/chrome-headless-shell \
    /root/.cache/ms-playwright/chromium-*/chrome-linux-arm64/chrome \
    /usr/bin/chromium /usr/bin/google-chrome; do
    for f in $candidate; do
      if [ -x "$f" ]; then CHROME=$f; break 2; fi
    done
  done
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
  --out traces/demo/cdp.jsonl \
  --terminal

go run ./cmd/cartwright verify --strict traces/demo/cdp.jsonl
