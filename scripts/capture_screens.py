#!/usr/bin/env python3
"""Capture real browser screenshots of the sandbox and the live dashboard."""
from pathlib import Path
from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parent.parent
DOCS = ROOT / "docs"
DOCS.mkdir(exist_ok=True)

shots = [
    ("http://127.0.0.1:8081/supplier/freshmart", "supplier-page.png", 1280, 720),
    ("http://127.0.0.1:8081/search?q=oat", "search-page.png", 1280, 720),
    ("http://127.0.0.1:8094/", "lab-dashboard.png", 1280, 900),
]

with sync_playwright() as p:
    browser = p.chromium.launch(headless=True, args=["--no-sandbox"])
    for url, name, w, h in shots:
        page = browser.new_page(viewport={"width": w, "height": h})
        try:
            page.goto(url, wait_until="networkidle", timeout=15000)
            page.screenshot(path=str(DOCS / name))
            print("wrote", DOCS / name)
        except Exception as exc:
            print("skipped", url, exc)
        finally:
            page.close()
    browser.close()
