#!/usr/bin/env bash
# Deletes the Kind cluster that scripts/kind-deploy.sh made, with everything in it: the database,
# the loaded chunks and the jobs. kind also removes the cluster's context from the kubeconfig.
# Nothing is lost that kind-deploy.sh cannot make again: it builds the schema and runs the load
# Jobs on every call. Ollama and the local PostgreSQL container are not touched.
#
# Overrides, mainly for testing: TUTOR_KIND_CLUSTER (default tutor), and KUBECONFIG as usual.
set -euo pipefail

CLUSTER="${TUTOR_KIND_CLUSTER:-tutor}"

export KIND_EXPERIMENTAL_PROVIDER=podman

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

command -v kind >/dev/null 2>&1 || die "kind is not installed"

if ! kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
  say "there is no cluster $CLUSTER; nothing to delete"
  exit 0
fi
say "deleting cluster $CLUSTER"
kind delete cluster --name "$CLUSTER"
