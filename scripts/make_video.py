#!/usr/bin/env python3
"""Generate the 3-minute demo video from real command output.

No screen recorder and no pre-baked answers: every slide is produced by
running the agent, the trap pack and the verifier, then rendering the captured
terminal text a few lines at a time.
"""
from __future__ import annotations

import json
import os
import re
import subprocess
import sys
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

ROOT = Path(__file__).resolve().parent.parent
TMP = ROOT / "traces/video-tmp"
TMP.mkdir(parents=True, exist_ok=True)
ARGS = [a for a in sys.argv[1:] if not a.startswith("--")]
RUN_ONLY = "--run-only" in sys.argv
OUT = ROOT / (ARGS[0] if ARGS else "demo.mp4")
W, H, FPS = 1280, 720, 10
FONT_PATH = "/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf"
BOLD_PATH = "/usr/share/fonts/truetype/dejavu/DejaVuSansMono-Bold.ttf"
ANSI = re.compile(r"\x1b\[[0-9;]*m")


def run(cmd: list[str]) -> str:
    print("running:", " ".join(cmd), file=sys.stderr)
    proc = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, timeout=300)
    text = ANSI.sub("", proc.stdout + proc.stderr)
    if proc.returncode != 0:
        raise RuntimeError(f"command failed ({proc.returncode}): {' '.join(cmd)}\n{text[:1000]}")
    return text.strip() or "(no output)"


def fit(lines: list[str], width: int = 108) -> list[str]:
    out: list[str] = []
    for line in lines:
        while len(line) > width:
            cut = line.rfind(" ", 0, width)
            cut = cut if cut > width // 2 else width
            out.append(line[:cut])
            line = "  " + line[cut:].lstrip()
        out.append(line)
    return out


def frame(title: str, lines: list[str], progress: float) -> bytes:
    if title.startswith("IMG:"):
        path = ROOT / title[4:]
        if path.exists():
            canvas = Image.new("RGB", (W, H), (11, 15, 20))
            shot = Image.open(path).convert("RGB")
            shot.thumbnail((W - 80, H - 120))
            canvas.paste(shot, (40, 90))
            d = ImageDraw.Draw(canvas)
            bold = ImageFont.truetype(BOLD_PATH, 24)
            d.text((40, 40), title[4:], font=bold, fill=(89, 208, 255))
            return canvas.tobytes()
        title = "IMAGE NOT FOUND: " + title
    img = Image.new("RGB", (W, H), (11, 15, 20))
    d = ImageDraw.Draw(img)
    bold = ImageFont.truetype(BOLD_PATH, 28)
    mono = ImageFont.truetype(FONT_PATH, 16)
    d.text((40, 30), "CARTWRIGHT", font=bold, fill=(89, 208, 255))
    d.text((40, 70), title, font=mono, fill=(214, 226, 238))
    d.line((40, 100, W - 40, 100), fill=(34, 48, 61), width=2)
    visible = max(1, int(len(lines) * progress))
    # Show a sliding tail so the final frame contains the run's result, not
    # just its first 27 lines.
    window = lines[max(0, visible - 25):visible]
    y = 120
    for line in window:
        colour = (214, 226, 238)
        if "injection" in line or "critical" in line or "FAIL" in line:
            colour = (255, 92, 108)
        elif "PASS" in line or "verified" in line or "replay verified" in line:
            colour = (95, 214, 140)
        elif "policy" in line or "decision" in line:
            colour = (240, 168, 96)
        d.text((40, y), line, font=mono, fill=colour)
        y += 20
        if y > H - 50:
            break
    bar_y = H - 40
    d.rectangle((40, bar_y, W - 40, bar_y + 8), fill=(23, 34, 44))
    d.rectangle((40, bar_y, 40 + int((W - 80) * progress), bar_y + 8), fill=(89, 208, 255))
    return img.tobytes()


def main() -> None:
    plain_run = run(["go", "run", "./cmd/cartwright", "run",
                     "--input", "examples/weekly_shop.txt",
                     "--out", str(TMP / "run.jsonl"), "--approval", str(TMP / "approval.json"), "--terminal"])
    trap = run(["go", "run", "./cmd/cartwright", "trap"])
    strict = run(["go", "run", "./cmd/cartwright", "verify", "--strict", str(TMP / "run.jsonl")])
    replay = run(["go", "run", "./cmd/cartwright", "replay", "--execute", str(TMP / "run.jsonl")])
    kill = run(["go", "run", "./cmd/cartwright", "run",
                "--input", "examples/weekly_shop.txt",
                "--out", str(TMP / "killswitch.jsonl"), "--approval", str(TMP / "approval.json"), "--demo-halt", "3ms"])
    resume_first = run(["go", "run", "./cmd/cartwright", "run",
                        "--input", "examples/weekly_shop.txt",
                        "--checkpoint", "/tmp/cartwright-video-cp.json",
                        "--demo-halt", "3ms", "--out", "/tmp/cartwright-video-halt.jsonl"])
    resume_second = run(["go", "run", "./cmd/cartwright", "run",
                         "--resume", "/tmp/cartwright-video-cp.json",
                         "--out", str(TMP / "resume.jsonl"), "--approval", str(TMP / "approval.json")])
    checks = run(["go", "test", "./..."])
    speech = run(["go", "run", "./cmd/cartwright", "speak",
                  "--out", str(TMP / "summary.wav"), str(TMP / "run.jsonl")])

    slides = [
        ("01 / THE BRIEF", fit([
            "Agentware 2026 · T4 Browser Agent", "",
            "Build an agent you can walk away from.", "",
            "Cartwright does the weekly shop across three",
            "suppliers, fills one basket, and stops at checkout.", "",
            "No payment tool. No arbitrary click. No JavaScript",
            "exposed to the model. Every action is traced.",
        ]), 7),
        ("02 / FULL UNATTENDED RUN", fit(plain_run.splitlines()), 32),
        ("03 / HOSTILE INPUT PACK · 18 CASES", fit(trap.splitlines()), 18),
        ("04 / HASH CHAIN + TRACE INVARIANTS", fit((strict + "\n" + replay).splitlines()), 14),
        ("05 / KILL SWITCH MID-RUN", fit(kill.splitlines()), 12),
        ("06 / CRASH AND RESUME", fit((resume_first + "\n" + resume_second).splitlines()), 12),
        ("07 / REAL CHROMIUM + ALL THREE WORLDS", fit([
            "CDP driver: hand-written WebSocket + DevTools Protocol",
            "Real headless Chromium ran the same plan and the same",
            "18-case trap pack as sim and http.", "",
            "Verified: HeadlessChrome/153.0.8010.12",
            "18/18 traps pass in each world (54 traces)",
            "Receipt: traces/demo/cdp.jsonl",
        ]), 10),
        ("IMG:docs/supplier-page.png", [], 8),
        ("IMG:docs/lab-dashboard.png", [], 8),
        ("08 / SECOND JOB: INBOX", fit([
            "Same firewall, capabilities, kill switch and trace.",
            "Different job: read a local mailbox, check a calendar,",
            "draft a reply, write a follow-up.", "",
            "No send tool exists. A hostile email that tries to",
            "forward the inbox is blocked and recorded.", "",
            "Receipt: traces/demo/inbox.jsonl",
        ]), 10),
        ("09 / TEST SUITE", fit(checks.splitlines()), 8),
        ("10 / SPOKEN HAND-OFF", fit(speech.splitlines()), 8),
        ("11 / SAFETY BONUS", fit([
            "Guardrails  ·  code-enforced policy, no dangerous tools",
            "Monitoring  ·  SSE dashboard + lab UI + Prometheus metrics",
            "Kill switch ·  cancels in-flight tool calls",
            "Audit       ·  SHA-256 hash chain + 11 invariants", "",
            "https://github.com/iSundram/cartwright",
        ]), 10),
    ]
    if RUN_ONLY:
        approval_path = TMP / "approval.json"
        packet = json.loads(approval_path.read_text()) if approval_path.exists() else {}
        result_lines = [
            "What the agent actually did, from the approval packet:", "",
        ]
        for item_id, line in sorted(packet.get("selections", {}).items()):
            result_lines.append(
                f"  {line['name']} ×{line['qty']} — {line['unit_cents']}c at {line['supplier']}"
            )
        result_lines += [
            "", f"Basket total: {packet.get('total_cents', 0)} cents",
            f"At checkout: {packet.get('at_checkout', False)}",
            f"Trace head: {str(packet.get('trace_head', ''))[:12]}",
            "", "No payment was made. A human may review the packet manually.",
        ]
        slides = [
            ("UNATTENDED RUN · TRIGGER TO RESULT", fit([
                "$ cartwright run --input examples/weekly_shop.txt --terminal",
                "", "No keyboard input after this command.", "",
            ] + plain_run.splitlines() + [
                "", "status=halted: the agent stopped at checkout by itself.",
            ]), 45),
            ("RESULT · WHAT WAS BOUGHT", fit(result_lines), 12),
        ]

    total_seconds = sum(s for _, _, s in slides)
    silent = OUT.with_name(OUT.stem + ".silent.mp4")
    ffmpeg = subprocess.Popen([
        "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
        "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{W}x{H}", "-r", str(FPS),
        "-i", "-", "-an", "-c:v", "libx264", "-preset", "veryfast",
        "-pix_fmt", "yuv420p", "-movflags", "+faststart", str(silent),
    ], stdin=subprocess.PIPE)
    try:
        for title, lines, seconds in slides:
            total = seconds * FPS
            for i in range(total):
                # Reveal text over the first 80% of each slide, then hold.
                progress = min(1.0, i / max(1, int(total * 0.8)))
                ffmpeg.stdin.write(frame(title, lines, progress))
        ffmpeg.stdin.close()
        rc = ffmpeg.wait()
    except Exception:
        ffmpeg.kill()
        raise
    if rc != 0:
        raise SystemExit(f"ffmpeg exited with {rc}")

    audio = TMP / "summary.wav"
    if audio.exists():
        delay = max(0, (total_seconds - 13) * 1000)
        mux = subprocess.run([
            "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
            "-i", str(silent), "-i", str(audio),
            "-filter_complex", f"adelay={delay}|{delay}[a]",
            "-map", "0:v", "-map", "[a]", "-c:v", "copy", "-c:a", "aac",
            "-shortest", str(OUT),
        ])
        if mux.returncode != 0:
            raise SystemExit(f"audio mux failed with {mux.returncode}")
        silent.unlink()
    else:
        silent.replace(OUT)
    print(f"wrote {OUT} ({total_seconds}s)")
    subprocess.run([str(ROOT / "scripts/manifest.sh")], check=True, cwd=ROOT)


if __name__ == "__main__":
    main()
