#!/usr/bin/env bash
set -u
OUT=demo-live.mp4
cd "$(dirname "$0")/.."
mkdir -p /tmp/cartwright-live-demo
go build -o /tmp/cartwright-live-demo/cw-capture ./cmd/cartwright
go build -o /tmp/cartwright-live-demo/supplierd-capture ./cmd/supplierd

Xvfb :99 -screen 0 1280x720x24 -nolisten tcp >/tmp/cartwright-live-demo/xvfb.log 2>&1 &
XVFB_PID=$!
export DISPLAY=:99

CARTWRIGHT_SUPPLIER_URL=http://127.0.0.1:8181 /tmp/cartwright-live-demo/supplierd-capture -addr :8181 -latency 900 >/tmp/cartwright-live-demo/supplier-capture.log 2>&1 &
SUP_PID=$!
CARTWRIGHT_SUPPLIER_URL=http://127.0.0.1:8181 /tmp/cartwright-live-demo/cw-capture lab -addr :8190 >/tmp/cartwright-live-demo/lab-capture.log 2>&1 &
LAB_PID=$!
sleep 3

cat > /tmp/cartwright-live-demo/show_dashboard.py <<'PY'
from playwright.sync_api import sync_playwright
import time
with sync_playwright() as p:
    b = p.chromium.launch(headless=False, args=["--no-sandbox", "--window-size=1280,720"])
    page = b.new_page(viewport={"width": 1280, "height": 700})
    page.goto("http://127.0.0.1:8190", wait_until="load")
    time.sleep(40)
    b.close()
PY
python3 /tmp/cartwright-live-demo/show_dashboard.py >/tmp/cartwright-live-demo/browser-capture.log 2>&1 &
BROWSER_PID=$!
sleep 4

ffmpeg -y -f x11grab -video_size 1280x720 -framerate 10 -i :99 -t 40 -c:v libx264 -preset ultrafast -pix_fmt yuv420p "$OUT" >/tmp/cartwright-live-demo/ffmpeg-capture.log 2>&1 &
FF_PID=$!
sleep 3

echo "trigger: $(curl -s -X POST http://127.0.0.1:8190/api/run -H 'Content-Type: application/json' -d '{"trigger":"examples/weekly_shop.txt","world":"http"}')"
sleep 4
echo "halt: $(curl -s -X POST http://127.0.0.1:8190/halt)"
sleep 12
echo "state: $(curl -s http://127.0.0.1:8190/api/state)"

wait "$FF_PID"
kill "$BROWSER_PID" "$LAB_PID" "$SUP_PID" "$XVFB_PID" 2>/dev/null || true
ffprobe -v error -show_entries format=duration,size -of default=noprint_wrappers=1 "$OUT"
