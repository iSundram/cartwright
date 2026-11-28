#!/usr/bin/env python3
"""Fail if any relative Markdown link points at a missing file."""
from pathlib import Path
import re
import sys

root = Path(__file__).resolve().parent.parent
bad = []
for path in root.rglob("*.md"):
    for link in re.findall(r"\[[^\]]*\]\(([^)]+)\)", path.read_text()):
        if link.startswith(("http://", "https://", "#", "mailto:")):
            continue
        target = (path.parent / link.split("#")[0]).resolve()
        if link.split("#")[0] and not target.exists():
            bad.append((path.relative_to(root), link))
if bad:
    for path, link in bad:
        print(f"broken link: {path} -> {link}")
    sys.exit(1)
print(f"link check: {len(list(root.rglob('*.md')))} markdown files, no broken relative links")
