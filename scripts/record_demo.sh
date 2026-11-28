#!/usr/bin/env bash
# Produce the <=3 minute demo video from real command output.
# No X display, no keyboard input, no screen recorder, no fixed duration cap.
set -euo pipefail
cd "$(dirname "$0")/.."

if ! python3 -c 'import PIL' 2>/dev/null; then
  echo "Pillow is required: python3 -m pip install pillow" >&2
  exit 2
fi
if ! command -v ffmpeg >/dev/null 2>&1; then
  echo "ffmpeg is required to mux the audio track" >&2
  exit 2
fi

echo "Generating demo-run.mp4 (single unattended run)…"
python3 scripts/make_video.py demo-run.mp4 --run-only
echo "Generating demo.mp4 (full evidence walkthrough)…"
python3 scripts/make_video.py demo.mp4
./scripts/manifest.sh
echo "demo videos regenerated and manifest updated"
