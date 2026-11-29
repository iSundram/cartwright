#!/usr/bin/env bash
# Every commit, including rewritten history, must belong to the configured
# submission identity.
set -euo pipefail
cd "$(dirname "$0")/.."

# Pinned to the submission author so the check works in CI, where the
# checkout runner has its own git identity.
want_name='iSundram'
want_email='abhayshankart1@gmail.com'
bad=$(git log --format='%an <%ae>|%cn <%ce>' | sort -u | grep -v "^${want_name} <${want_email}>|${want_name} <${want_email}>$" || true)
if [ -n "$bad" ]; then
  echo "unexpected commit identities:"
  echo "$bad"
  exit 1
fi
echo "identity check: $(git rev-list --count HEAD) commits, all ${want_name} <redacted>"
