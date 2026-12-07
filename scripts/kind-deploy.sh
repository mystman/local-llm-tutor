#!/usr/bin/env bash
# Runs the tutor in a local Kind cluster on Podman: PostgreSQL, the two load Jobs and the service,
# from the files in deploy/. Ollama stays on the Mac and must be running (scripts/setup-ollama.sh).
#
# Safe to run more than once. It creates the cluster when it is missing (kind then makes kind-tutor
# the current kubectl context), builds the image and loads it into the cluster (no registry), makes
# the ConfigMaps from the repository, then starts PostgreSQL, the Jobs and the tutor, each after
# the one before is ready. The Jobs run again on every call; they replace their tenant's chunks.
# The database keeps its data until the PVC or the cluster is deleted; scripts/kind-delete.sh
# deletes the cluster.
#
# The database passwords are made at random on the first run and kept only in the cluster, in the
# Secret tutor-db. Later runs leave the Secret alone: the database was created with those passwords.
# To read one: kubectl --context kind-tutor -n tutor get secret tutor-db -o jsonpath='{.data.TUTOR_APP_PASSWORD}' | base64 -d
#
# Needs kind, kubectl, podman and openssl. Nothing from .env or scripts/setup-postgres.sh.
# Overrides, mainly for testing: TUTOR_KIND_CLUSTER (default tutor), and KUBECONFIG as usual.
set -euo pipefail

CLUSTER="${TUTOR_KIND_CLUSTER:-tutor}"
NS="tutor"
IMAGE="localhost/local-llm-tutor:dev"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY="$ROOT/deploy"

export KIND_EXPERIMENTAL_PROVIDER=podman

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
# Every kubectl call names the context, so the script never acts on another cluster.
k() { kubectl --context "kind-$CLUSTER" "$@"; }

# 1. What the script needs.
for cmd in kind kubectl podman curl openssl; do
  command -v "$cmd" >/dev/null 2>&1 || die "$cmd is not installed"
done
curl -sf -o /dev/null http://127.0.0.1:11434/api/version \
  || die "Ollama does not answer on 127.0.0.1:11434; start it (see scripts/setup-ollama.sh)"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# 2. The cluster.
if kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
  say "cluster $CLUSTER exists"
else
  say "creating cluster $CLUSTER"
  kind create cluster --name "$CLUSTER"
fi

# 3. The image, built here and copied into the cluster's node. The tag is not :latest, so the
#    kubelet does not try to pull it.
say "building $IMAGE"
podman build -q -t "$IMAGE" "$ROOT" >/dev/null
podman save -q -o "$TMP/image.tar" "$IMAGE"
say "loading the image into the cluster"
kind load image-archive "$TMP/image.tar" --name "$CLUSTER"

# 4. The namespace, the addresses and the Ollama Service.
k apply -f "$DEPLOY/namespace.yaml" -f "$DEPLOY/config.yaml" -f "$DEPLOY/ollama.yaml"

# 5. The Secret, only when it is missing. The passwords go through a file in $TMP (removed on
#    exit) rather than the command line, where other processes could see them.
if k -n "$NS" get secret tutor-db >/dev/null 2>&1; then
  say "Secret tutor-db exists; keeping its passwords"
else
  say "making new database passwords (kept only in the Secret tutor-db)"
  (
    umask 077
    for key in POSTGRES_PASSWORD TUTOR_OWNER_PASSWORD TUTOR_APP_PASSWORD; do
      printf '%s=%s\n' "$key" "$(openssl rand -hex 24)"
    done > "$TMP/db.env"
  )
  k -n "$NS" create secret generic tutor-db --from-env-file="$TMP/db.env"
fi

# 6. The ConfigMaps, made from the repository so that nothing is written twice.
#    "create --dry-run | apply" updates them when they already exist.
apply_generated() { "$@" --dry-run=client -o yaml | k apply -f -; }

shopt -s nullglob
schema=("$ROOT"/db/[0-9]*.sql)
[ ${#schema[@]} -gt 0 ] || die "no schema files in $ROOT/db"
from_files=()
for f in "${schema[@]}"; do from_files+=(--from-file="$f"); done
apply_generated k -n "$NS" create configmap postgres-init "${from_files[@]}"

repo="$(sed -n 's/^REPO_URL="\(.*\)"$/\1/p' "$ROOT/scripts/fetch-corpus.sh")"
commit="$(sed -n 's/^COMMIT="\(.*\)"$/\1/p' "$ROOT/scripts/fetch-corpus.sh")"
[ -n "$repo" ] && [ -n "$commit" ] || die "could not read REPO_URL and COMMIT from scripts/fetch-corpus.sh"
apply_generated k -n "$NS" create configmap corpus \
  --from-literal=repo="$repo" --from-literal=commit="$commit" \
  --from-file=files.txt="$ROOT/corpus/files.txt"

# 7. PostgreSQL. The first start downloads the image and runs the schema files.
say "starting PostgreSQL"
k apply -f "$DEPLOY/postgres.yaml"
k -n "$NS" rollout status statefulset/postgres --timeout=10m

# 8. The load Jobs. A Job's pod template cannot change, so the old Jobs go first.
say "loading the chunks (two Jobs, each embeds the book through Ollama)"
k -n "$NS" delete job load-school-a load-school-b --ignore-not-found >/dev/null
k apply -f "$DEPLOY/load-jobs.yaml"
wait_job() {
  local job="$1" state
  for _ in $(seq 1 180); do
    state="$(k -n "$NS" get job "$job" -o jsonpath='{range .status.conditions[?(@.status=="True")]}{.type} {end}')"
    case " $state " in
      *" Complete "*) say "job $job complete"; return 0 ;;
      *" Failed "*)
        k -n "$NS" logs "job/$job" --all-containers --tail=20 >&2 || true
        die "job $job failed (logs above)" ;;
    esac
    sleep 5
  done
  die "job $job did not finish in 15 minutes"
}
wait_job load-school-a
wait_job load-school-b

# 9. The tutor. The image tag stays the same between builds, so a running Deployment is restarted
#    to pick up the image loaded above.
say "starting the tutor"
had_tutor=false
k -n "$NS" get deployment tutor >/dev/null 2>&1 && had_tutor=true
k apply -f "$DEPLOY/tutor.yaml"
if $had_tutor; then
  k -n "$NS" rollout restart deployment/tutor
fi
k -n "$NS" rollout status deployment/tutor --timeout=5m

say "done. To reach the tutor at http://127.0.0.1:8081/ run:"
printf '    kubectl --context kind-%s -n %s port-forward service/tutor 8081:8080\n' "$CLUSTER" "$NS"
