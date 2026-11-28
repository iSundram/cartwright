#!/usr/bin/env bash
# Every commit, including rewritten history, must belong to the configured
# submission identity.
set -euo pipefail
cd "$(dirname "$0")/.."

want_name=$(git config user.name)
want_email=$(git config user.email)
bad=$(git log --format='%an <%ae>|%cn <%ce>' | sort -u | grep -v "^${want_name} <${want_email}>|${want_name} <${want_email}>$" || true)
if [ -n "$bad" ]; then
  echo "unexpected commit identities:"
  echo "$bad"
  exit 1
fi
echo "identity check: $(git rev-list --count HEAD) commits, all ${want_name} <${want_email}>"
