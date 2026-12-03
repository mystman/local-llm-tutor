#!/usr/bin/env bash
# Fetches the Kubebuilder book sources into corpus/kubebuilder at a pinned commit.
#
# Only docs/book/src and the files in the repository root are checked out, and
# only one commit is downloaded. The result is not committed to this repository
# (see .gitignore). Safe to run more than once.
set -euo pipefail

REPO_URL="https://github.com/kubernetes-sigs/kubebuilder.git"
COMMIT="787494174c14a220a32fe5fa4c754badd0fbb06e"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEST="$ROOT/corpus/kubebuilder"
MANIFEST="$ROOT/corpus/files.txt"

if [ -d "$DEST/.git" ] && [ "$(git -C "$DEST" rev-parse HEAD 2>/dev/null)" = "$COMMIT" ]; then
  echo "corpus/kubebuilder is already at $COMMIT"
else
  if [ -n "$(ls -A "$DEST" 2>/dev/null)" ] && [ ! -d "$DEST/.git" ]; then
    echo "error: $DEST exists and is not a git checkout; remove it and run again" >&2
    exit 1
  fi

  mkdir -p "$DEST"
  if [ ! -d "$DEST/.git" ]; then
    git -C "$DEST" init -q
    git -C "$DEST" remote add origin "$REPO_URL"
    git -C "$DEST" sparse-checkout set --cone docs/book/src
  fi

  echo "fetching $COMMIT from $REPO_URL"
  git -C "$DEST" fetch -q --depth 1 origin "$COMMIT"
  git -C "$DEST" checkout -q --detach FETCH_HEAD
fi

# Every file the tutor reads must be there.
missing=0
while IFS= read -r f; do
  if [ ! -f "$DEST/docs/book/src/$f" ]; then
    echo "missing: docs/book/src/$f" >&2
    missing=1
  fi
done < "$MANIFEST"
[ "$missing" -eq 0 ] || exit 1

echo "ok: $(wc -l < "$MANIFEST" | tr -d ' ') files from the manifest are present"
