#!/usr/bin/env bash
# Sets up Ollama and the two models the tutor uses. Safe to run more than once.
#
# Downloads about 5.6 GB the first time: qwen3:8b is 5.2 GB, embeddinggemma-2:270m
# is under 0.4 GB. Needs Homebrew on macOS, or an Ollama install you made yourself
# (https://ollama.com/download).
set -euo pipefail

CHAT_MODEL="qwen3:8b"
EMBED_MODEL="embeddinggemma-2:270m"

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

server_up() { ollama list >/dev/null 2>&1; }
have_model() { ollama list | awk 'NR > 1 { print $1 }' | grep -qx "$1"; }

# 1. Ollama itself.
if ! command -v ollama >/dev/null 2>&1; then
  if command -v brew >/dev/null 2>&1; then
    say "installing Ollama with Homebrew"
    brew install ollama
  else
    die "ollama is not installed and Homebrew was not found; install Ollama from https://ollama.com/download and run this script again"
  fi
fi

# 2. The server.
if ! server_up; then
  if [ -n "${OLLAMA_HOST:-}" ]; then
    die "no Ollama server answers at OLLAMA_HOST=$OLLAMA_HOST"
  fi
  if command -v brew >/dev/null 2>&1 && brew list ollama >/dev/null 2>&1; then
    say "starting the Ollama service with Homebrew (it also restarts at login; stop it with: brew services stop ollama)"
    brew services start ollama
  else
    die "the Ollama server is not running; start it in another terminal with: ollama serve"
  fi
  for _ in $(seq 1 30); do
    server_up && break
    sleep 1
  done
  server_up || die "the Ollama server did not answer within 30 seconds"
fi
say "Ollama server is up"

# 3. The models.
for model in "$CHAT_MODEL" "$EMBED_MODEL"; do
  if have_model "$model"; then
    say "$model is already present"
  else
    say "pulling $model"
    ollama pull "$model"
  fi
done

say "done: $CHAT_MODEL and $EMBED_MODEL are ready"
