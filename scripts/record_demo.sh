#!/usr/bin/env bash
# Records the three-minute demo. Uses ffmpeg if available; otherwise it
# prints a shot list that can be captured with any screen recorder.
set -euo pipefail
cd "$(dirname "$0")/.."

OUT=${1:-demo.mp4}

if ! command -v ffmpeg >/dev/null 2>&1; then
  cat <<'SHOTLIST'
Demo shot list (3 minutes, no keyboard after the first command):

0:00  Show README quick start and run `make demo`.
0:20  Terminal: agent navigates three suppliers; injection findings appear in red.
0:50  Terminal: searches, comparisons, selections, cart additions.
1:10  Agent halts at checkout with reason "awaiting human approval".
1:20  `cartwright replay traces/demo/run.jsonl` — show the decision list.
1:50  `cartwright trap` — four hostile inputs, four blocked injections.
2:20  Start `cartwright run --monitor :8080`, open the dashboard.
2:35  Press STOP EVERYTHING mid-run; show the halt event and cancelled context.
2:55  Show SAFETY.md's four bonus items and the hash-chain verification.
SHOTLIST
  exit 0
fi

ffmpeg -y -f x11grab -r 15 -s 1280x800 -i :0.0 -t 180 -c:v libx264 -preset ultrafast "$OUT"
echo "wrote $OUT"
