#!/usr/bin/env python3
"""Check that counts quoted in the GitHub release body match docs/COUNTS.md.

docs/COUNTS.md is generated from the source tree by scripts/doc_counts.py and is
the canonical source of every headline count. Release prose must not repeat
stale numbers (for example "470 test functions" when the canonical value is
550). This script fetches the current release body with `gh release view` and
checks every count claim it can identify against the canonical table.

Usage:
  python3 scripts/check_release_counts.py                 # latest release via gh
  python3 scripts/check_release_counts.py --tag v1.0.8    # a specific release/tag
  python3 scripts/check_release_counts.py --body FILE     # offline: saved body
                                                          # (plain text or the
                                                          # JSON from
                                                          # `gh release view --json tagName,body`)

The --body form is useful when running offline or in CI without a gh token;
produce the file with:
  gh release view --json tagName,body > /tmp/release.json

Exit status:
  0  no stale counts found
  1  at least one count in the release body disagrees with docs/COUNTS.md
  2  input/tool error (missing gh, failed fetch, unreadable files)
"""
import argparse
import json
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
COUNTS = ROOT / "docs/COUNTS.md"

# Phrases in release prose -> canonical measure in docs/COUNTS.md. A phrase not
# in this table is not a count claim about the canonical measures and is
# deliberately ignored (e.g. "17/17 unattended steps", "three browser worlds",
# "18 case hostile input Trap Pack" — the last is the custom per-world pack).
CLAIMS = [
    (r"\b(\d[\d,]*)\s+(?:unit(?:\s+and\s+integration)?\s+)?test functions?\b", "Test functions"),
    (r"\b(\d[\d,]*)\s+fuzz targets?\b", "Fuzz targets"),
    (r"\b(\d[\d,]*)\s+(?:strict\s+)?invariant rules?\b", "Strict invariant rules"),
    (r"\b(\d[\d,]*)\s+manifest (?:entries|lines)\b", "Manifest entries"),
    (r"\b(\d[\d,]*)\s+(?:committed\s+)?run events?\b", "Committed run events"),
    (r"\b(\d[\d,]*)\s+custom trap traces?\b", "Custom trap traces"),
    (r"\b(\d[\d,]*)\s+(?:official\s+)?trap(?:-pack)? inputs?\b", "Official Trap Pack inputs"),
    (r"\b(\d[\d,]*)\s+critical findings?\b", "Critical findings in committed run"),
    (r"\b(\d[\d,]*)\s+(?:tracked\s+|test(?:ed)?\s+)?packages?\b", "Packages containing tests"),
    (r"\b(\d[\d,]*)\s*/\s*\d+\s+unattended steps?\b", "Unattended steps"),
]


def canonical(path):
    """Return (numeric measure -> value, release version) from docs/COUNTS.md."""
    if not path.exists():
        raise SystemExit(f"error: missing canonical counts file: {path}")
    text = path.read_text()
    values = {}
    for line in text.splitlines():
        m = re.match(r"^\|\s*([^|]+?)\s*\|\s*(\d[\d,]*)\s*\|", line)
        if m:
            values[m.group(1).strip()] = int(m.group(2).replace(",", ""))
    version = None
    m = re.search(r"^\|\s*Release version\s*\|\s*(v[\d.]+)\s*\|", text, re.M)
    if m:
        version = m.group(1)
    if not values:
        raise SystemExit(f"error: no numeric counts parsed from {path}")
    return values, version


def fetch_release(tag):
    """Fetch (tagName, body) for the latest or a named GitHub release via gh."""
    try:
        cmd = ["gh", "release", "view"]
        if tag:
            cmd.append(tag)
        cmd += ["--json", "tagName,body"]
        proc = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True)
    except FileNotFoundError:
        raise SystemExit("error: `gh` not found; install it or use --body FILE "
                         "(see --help)")
    if proc.returncode != 0:
        detail = proc.stderr.strip() or "unknown gh error"
        raise SystemExit(f"error: gh release view failed: {detail}\n"
                         "Hint: run `gh auth login`, or save the body with "
                         "`gh release view --json tagName,body > FILE` and use --body FILE")
    try:
        data = json.loads(proc.stdout)
    except json.JSONDecodeError as exc:
        raise SystemExit(f"error: could not parse gh output: {exc}")
    return data.get("tagName"), data.get("body") or ""


def read_saved(path):
    """Read a saved release body: either raw text or gh's JSON output."""
    text = Path(path).read_text()
    stripped = text.lstrip()
    if stripped.startswith("{"):
        try:
            data = json.loads(text)
            if "body" in data:
                return data.get("tagName"), data.get("body") or ""
        except json.JSONDecodeError:
            pass
    return None, text


def check(tag_name, body, values, version):
    """Return a list of human-readable stale-count findings."""
    problems = []
    seen = 0
    for pattern, measure in CLAIMS:
        if measure not in values:
            continue
        want = values[measure]
        for match in re.finditer(pattern, body, re.I):
            seen += 1
            got = int(match.group(1).replace(",", ""))
            if got != want:
                phrase = match.group(0)
                problems.append(
                    f'stale count: "{phrase}" says {got}, but docs/COUNTS.md '
                    f"has {measure}={want}")
    if tag_name and version and tag_name != version:
        problems.append(
            f"stale release tag: {tag_name}, but docs/COUNTS.md has "
            f"Release version={version}")
    return seen, problems


def main(argv=None):
    ap = argparse.ArgumentParser(
        description="Verify GitHub release counts against docs/COUNTS.md.",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=__doc__)
    ap.add_argument("--tag", metavar="TAG",
                    help="check a specific release instead of the latest one")
    ap.add_argument("--body", metavar="FILE",
                    help="check a saved body (plain text or gh --json output) "
                         "instead of calling gh; for offline use")
    args = ap.parse_args(argv)

    values, version = canonical(COUNTS)
    if args.body:
        try:
            tag_name, body = read_saved(args.body)
        except OSError as exc:
            raise SystemExit(f"error: cannot read {args.body}: {exc}")
        source = args.body
    else:
        tag_name, body = fetch_release(args.tag)
        source = "gh release view" + (f" {args.tag}" if args.tag else "")

    seen, problems = check(tag_name, body, values, version)

    print(f"canonical counts: {COUNTS.relative_to(ROOT)} "
          f"(Release version={version})")
    print(f"release source:   {source}" + (f" [{tag_name}]" if tag_name else ""))
    if seen == 0:
        print("release body:     no canonical count claims found; "
              "nothing to compare")
    else:
        print(f"release body:     checked {seen} count claim(s)")
    for problem in problems:
        print("FAIL: " + problem)
    if problems:
        print(f"release counts: FAIL ({len(problems)} stale value(s)); "
              "update the release body, not the generated docs/COUNTS.md")
        return 1
    print("release counts: PASS (no stale counts)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
