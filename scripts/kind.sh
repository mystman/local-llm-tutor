#!/usr/bin/env bash
# The tutor in a local Kind cluster on Podman. Ollama stays on the Mac and must be running for
# deploy (scripts/setup-ollama.sh). Each step is also a make target:
#
#   up       make kind-up       creates the cluster when it is missing; kind then makes
#                               kind-tutor the current kubectl context
#   image    make kind-image    builds the image, tags it from its content and loads it into the
#                               cluster's node (no registry)
#   deploy   make kind-deploy   up and image, then the Secrets and two ConfigMaps, and deploy/ in
#                               one kubectl apply -k; everything starts at once, and the script
#                               waits at the end only to report
#   forward  make kind-forward  the port-forwards to the tutor (8081), Dex (5556) and Grafana
#                               (3000) in this terminal, each started again when its pod is
#                               replaced; Ctrl-C stops all three
#   down     make kind-down     deletes the cluster with everything in it
#
# All steps are safe to run again. The image tag is dev- and the start of the image ID: an
# unchanged image keeps its tag, so its pods are not started again; a new one gets a new tag, so
# they are. Old images stay in the node until the cluster is deleted.
#
# The database passwords are made at random on the first deploy and kept only in the cluster, in
# the Secret tutor-db; later deploys leave it alone, because the database was created with them.
# The same holds for the sign-in users' passwords and their bcrypt hashes, in the Secret
# tutor-dex. To read one:
#   kubectl --context kind-tutor -n tutor get secret tutor-dex -o jsonpath='{.data.ALICE_PASSWORD}' | base64 -d
# The database keeps its data until the PVC or the cluster is deleted.
#
# Needs kind, kubectl and podman; deploy also curl, openssl and htpasswd. Nothing from .env or
# scripts/setup-postgres.sh. Overrides, mainly for testing: TUTOR_KIND_CLUSTER (default tutor),
# and KUBECONFIG as usual.
set -euo pipefail

CLUSTER="${TUTOR_KIND_CLUSTER:-tutor}"
NS="tutor"
REPO="localhost/local-llm-tutor"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY="$ROOT/deploy"
OVERLAY="$ROOT/.cache/kind"

export KIND_EXPERIMENTAL_PROVIDER=podman

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
# Every kubectl call names the context, so the script never acts on another cluster.
k() { kubectl --context "kind-$CLUSTER" "$@"; }

need() {
  local cmd
  for cmd in "$@"; do
    command -v "$cmd" >/dev/null 2>&1 || die "$cmd is not installed"
  done
}

cluster_exists() { kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; }

TMP=""
cleanup() { if [ -n "$TMP" ]; then rm -rf "$TMP"; fi; }
trap cleanup EXIT
tmpdir() { if [ -z "$TMP" ]; then TMP="$(mktemp -d)"; fi; }

# up: the cluster.
cmd_up() {
  need kind kubectl podman
  if cluster_exists; then
    say "cluster $CLUSTER exists"
  else
    say "creating cluster $CLUSTER"
    kind create cluster --name "$CLUSTER"
  fi
}

# image: built here, tagged from its content, copied into the node. Sets TAG. The tag is not
# :latest, so the kubelet does not try to pull it. Only the :dev tag stays in Podman; the
# content tag is made for the copy and removed again.
TAG=""
cmd_image() {
  need kind podman
  cluster_exists || die "there is no cluster $CLUSTER; run make kind-up first"
  tmpdir
  say "building $REPO:dev"
  podman build -q -t "$REPO:dev" "$ROOT" >/dev/null
  local id
  id="$(podman image inspect --format '{{.Id}}' "$REPO:dev")"
  TAG="dev-${id:0:12}"
  say "loading $REPO:$TAG into the cluster"
  podman tag "$REPO:dev" "$REPO:$TAG"
  podman save -q -o "$TMP/image.tar" "$REPO:$TAG"
  podman untag "$REPO:dev" "$REPO:$TAG"
  kind load image-archive "$TMP/image.tar" --name "$CLUSTER"
}

# The Secrets, each only when it is missing. The passwords go through files in $TMP (removed on
# exit) rather than the command line, where other processes could see them.
make_secrets() {
  tmpdir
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
  # Dex checks a password against its bcrypt hash; htpasswd reads the password from stdin (-i),
  # so it is not on a command line either.
  if k -n "$NS" get secret tutor-dex >/dev/null 2>&1; then
    say "Secret tutor-dex exists; keeping the sign-in passwords"
  else
    say "making new sign-in passwords (kept only in the Secret tutor-dex)"
    (
      umask 077
      for user in ALICE BOB; do
        pw="$(openssl rand -hex 12)"
        printf '%s_PASSWORD=%s\n' "$user" "$pw"
        printf '%s_HASH=%s\n' "$user" "$(printf '%s' "$pw" | htpasswd -niBC 10 '' | tr -d ':\n')"
      done > "$TMP/dex.env"
    )
    k -n "$NS" create secret generic tutor-dex --from-env-file="$TMP/dex.env"
  fi
}

# The two ConfigMaps whose sources are outside deploy/, made from the repository so that nothing
# is written twice. "create --dry-run | apply" updates them when they already exist. Their pods
# need no restart after a change: postgres-init is read only on the database's first start, and
# the Jobs are new on every deploy.
make_configmaps() {
  local schema from_files f repo commit
  shopt -s nullglob
  schema=("$ROOT"/db/[0-9]*.sql)
  shopt -u nullglob
  [ ${#schema[@]} -gt 0 ] || die "no schema files in $ROOT/db"
  from_files=()
  for f in "${schema[@]}"; do from_files+=(--from-file="$f"); done
  k -n "$NS" create configmap postgres-init "${from_files[@]}" --dry-run=client -o yaml | k apply -f -

  repo="$(sed -n 's/^REPO_URL="\(.*\)"$/\1/p' "$ROOT/scripts/fetch-corpus.sh")"
  commit="$(sed -n 's/^COMMIT="\(.*\)"$/\1/p' "$ROOT/scripts/fetch-corpus.sh")"
  [ -n "$repo" ] && [ -n "$commit" ] || die "could not read REPO_URL and COMMIT from scripts/fetch-corpus.sh"
  k -n "$NS" create configmap corpus \
    --from-literal=repo="$repo" --from-literal=commit="$commit" \
    --from-file=files.txt="$ROOT/corpus/files.txt" --dry-run=client -o yaml | k apply -f -
}

# deploy/ with the tag of the image just loaded: a small overlay in .cache/ (ignored by git).
write_overlay() {
  mkdir -p "$OVERLAY"
  cat > "$OVERLAY/kustomization.yaml" <<EOF
# Written by scripts/kind.sh deploy: deploy/ with the tag of the image it loaded.
resources:
  - ../../deploy
images:
  - name: $REPO
    newTag: $TAG
EOF
}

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

cmd_deploy() {
  need kind kubectl podman curl openssl htpasswd
  curl -sf -o /dev/null http://127.0.0.1:11434/api/version \
    || die "Ollama does not answer on 127.0.0.1:11434; start it (see scripts/setup-ollama.sh)"
  cmd_up
  cmd_image

  # The namespace first: the Secrets and the two ConfigMaps go into it.
  k apply -f "$DEPLOY/namespace.yaml"
  make_secrets
  make_configmaps
  write_overlay

  # A Job's pod template cannot change, and a new image tag changes it, so the old Jobs go
  # first. The only step that is not "apply the desired state".
  k -n "$NS" delete job load-school-a load-school-b --ignore-not-found >/dev/null

  say "applying deploy/ with image tag $TAG; everything starts at once"
  k apply -k "$OVERLAY"

  # Nothing below starts anything: the order comes from the init containers, which wait for
  # PostgreSQL. The script only waits until all is running, and stops at the first failure.
  say "waiting for PostgreSQL, the two load Jobs (each embeds the book through Ollama), Dex, the tutor and otel-lgtm"
  k -n "$NS" rollout status statefulset/postgres --timeout=10m
  wait_job load-school-a
  wait_job load-school-b
  k -n "$NS" rollout status deployment/dex --timeout=5m
  k -n "$NS" rollout status deployment/tutor --timeout=5m
  # The first deploy pulls the otel-lgtm image (about 890 MB), hence the longer wait.
  k -n "$NS" rollout status deployment/otel-lgtm --timeout=10m

  say "done. Start the port-forwards (one terminal, Ctrl-C stops all three):"
  printf '    make kind-forward\n'
  say "then open http://localhost:8081/ (localhost, not 127.0.0.1: Dex sends the browser back there)"
  say "and sign in as alice@school-a.example or bob@school-b.example. Their passwords:"
  printf "    kubectl --context kind-%s -n %s get secret tutor-dex -o jsonpath='{.data.ALICE_PASSWORD}' | base64 -d; echo\n" "$CLUSTER" "$NS"
  printf "    kubectl --context kind-%s -n %s get secret tutor-dex -o jsonpath='{.data.BOB_PASSWORD}' | base64 -d; echo\n" "$CLUSTER" "$NS"
  say "Grafana, with the dashboard \"Tutor: tokens and questions\": http://localhost:3000/"
}

# forward: the three port-forwards, each in a loop that starts it again when it ends. A port-forward
# to a Service holds on to one pod: when that pod is replaced (a new image, a changed config),
# the next connection through it fails and kubectl ends. The loop starts a new one after 2 s,
# which finds the new pod; until then requests fail (about 3 s in a test on 2026-12-08).
# Ctrl-C stops all three.
forward_loop() {
  local target="$1" ports="$2" child=""
  # The loop runs in a subshell; on TERM it stops its own kubectl first.
  trap 'if [ -n "$child" ]; then kill "$child" 2>/dev/null; fi; exit 0' TERM
  while true; do
    # kubectl itself, not the k function: a function in the background runs in a subshell, and
    # $! would be the subshell's PID, so killing it would leave kubectl running.
    kubectl --context "kind-$CLUSTER" -n "$NS" port-forward "$target" "$ports" & child=$!
    wait "$child" || true
    child=""
    say "the port-forward to $target ended; starting it again in 2 s"
    sleep 2 & wait $! || true
  done
}

cmd_forward() {
  need kubectl
  k -n "$NS" get service tutor dex otel-lgtm >/dev/null 2>&1 \
    || die "no tutor, dex and otel-lgtm Services in cluster $CLUSTER; run make kind-deploy first"
  local tutor_loop dex_loop lgtm_loop
  forward_loop service/tutor 8081:8080 & tutor_loop=$!
  forward_loop service/dex 5556:5556 & dex_loop=$!
  forward_loop service/otel-lgtm 3000:3000 & lgtm_loop=$!
  # The PIDs go into the trap now: the local variables are gone when the EXIT trap runs.
  # shellcheck disable=SC2064
  trap "kill $tutor_loop $dex_loop $lgtm_loop 2>/dev/null; cleanup" EXIT
  trap 'exit 130' INT TERM
  say "open http://localhost:8081/ (the tutor) and http://localhost:3000/ (Grafana); Ctrl-C stops all three port-forwards"
  wait
}

# down: the cluster, with the database, the loaded chunks, the Secrets and the jobs. kind also
# removes the cluster's context from the kubeconfig. Ollama and the local PostgreSQL container
# are not touched.
cmd_down() {
  need kind
  if ! cluster_exists; then
    say "there is no cluster $CLUSTER; nothing to delete"
    return 0
  fi
  say "deleting cluster $CLUSTER with its database and passwords"
  kind delete cluster --name "$CLUSTER"
}

case "${1:-}" in
  up) cmd_up ;;
  image) cmd_image ;;
  deploy) cmd_deploy ;;
  forward) cmd_forward ;;
  down) cmd_down ;;
  *) die "usage: $0 up|image|deploy|forward|down" ;;
esac
