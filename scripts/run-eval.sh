#!/usr/bin/env bash
# Runs the whole eval, one run after the other, and keeps every report.
#
#   answer, 300-word chunks, min-score 0.76
#   answer, 300-word chunks, min-score 0.70
#   answer, 150-word chunks, min-score 0.76
#   baseline (the chat model alone, no passages)
#
# It needs Ollama running with both models pulled and the corpus fetched. It
# takes tens of minutes, because each answer run calls the chat model. The
# reports, the raw outcomes (JSON) and the progress logs go to
# .cache/eval-runs/<date and time>/. A run that fails does not stop the others.
#
# EVAL_ARGS adds flags to every run, for a quick check of the script itself:
#   EVAL_ARGS="-only q24,q25" bash scripts/run-eval.sh
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

OUT="$ROOT/.cache/eval-runs/$(date +%Y%m%d-%H%M)"
BIN="$ROOT/.cache/eval-bin"
mkdir -p "$OUT"

go build -o "$BIN" ./cmd/eval || exit 1

# Keep a Mac awake while the script runs (the flag -w waits for this process).
if command -v caffeinate >/dev/null 2>&1; then
  caffeinate -i -w $$ &
fi

# Word splitting is intended: EVAL_ARGS holds several flags.
# shellcheck disable=SC2206
EXTRA=(${EVAL_ARGS:-})

trap 'echo "interrupted; the run in progress left a partial report" >&2; exit 130' INT

failed=0
run() {
  local name="$1"
  shift
  echo "== $name, started $(date +%H:%M:%S)"
  if "$BIN" "$@" ${EXTRA[@]+"${EXTRA[@]}"} -raw "$OUT/$name.json" >"$OUT/$name.md" 2>"$OUT/$name.log"; then
    grep -E '^ *- (answerable|near-miss|off-topic|answers that|first model|first reply|errors|answer time|replies with low)' "$OUT/$name.md" | sed 's/^/   /'
  else
    echo "   FAILED, see $OUT/$name.log" >&2
    failed=$((failed + 1))
  fi
}

run answer-300-min0.76 -mode answer -chunk-words 300 -min-score 0.76
run answer-300-min0.70 -mode answer -chunk-words 300 -min-score 0.70
run answer-150-min0.76 -mode answer -chunk-words 150 -min-score 0.76
run baseline -mode baseline

echo "== finished $(date +%H:%M:%S), $failed failed run(s). Reports: $OUT"
[ "$failed" -eq 0 ]
