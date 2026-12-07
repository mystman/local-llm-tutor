#!/usr/bin/env bash
# Starts PostgreSQL with pgvector in a Podman container for the tutor. Safe to run more than once.
#
# The first run downloads the image (about 520 MB) and writes random passwords to .env in the
# repository root (git-ignored): the superuser's, and those of the two roles db/002_roles.sql creates. The data lives in a named Podman volume, so it survives the
# container being removed; only `podman volume rm` deletes it. The port is published on 127.0.0.1
# only. On macOS the Podman machine is started if it is not running.
#
# Overrides, mainly for testing: TUTOR_PG_CONTAINER, TUTOR_PG_VOLUME, TUTOR_PG_PORT, TUTOR_PG_ENV_FILE.
set -euo pipefail

IMAGE="docker.io/pgvector/pgvector:0.8.7-pg19-trixie"
CONTAINER="${TUTOR_PG_CONTAINER:-tutor-pg}"
VOLUME="${TUTOR_PG_VOLUME:-tutor-pg-data}"
PORT="${TUTOR_PG_PORT:-5432}"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENV_FILE="${TUTOR_PG_ENV_FILE:-$ROOT/.env}"

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

podman_up() { podman info >/dev/null 2>&1; }
container_exists() { podman container exists "$CONTAINER"; }
volume_exists() { podman volume exists "$VOLUME"; }
# Values are read with sed, not by sourcing the file, so nothing in .env is ever run.
value_in_file() { [ -f "$ENV_FILE" ] && sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1; }
password_in_container() {
  podman inspect "$CONTAINER" --format '{{range .Config.Env}}{{println .}}{{end}}' | sed -n 's/^POSTGRES_PASSWORD=//p'
}
save_value() {
  (umask 077; printf '%s=%s\n' "$1" "$2" >> "$ENV_FILE")
}

# 1. Podman and, on macOS, its Linux machine.
command -v podman >/dev/null 2>&1 || die "podman is not installed (on macOS: brew install podman)"
if ! podman_up; then
  [ "$(uname -s)" = "Darwin" ] || die "podman does not answer; check: podman info"
  [ -n "$(podman machine list --format '{{.Name}}')" ] || die "no Podman machine exists; create one with: podman machine init"
  say "starting the Podman machine"
  podman machine start
  podman_up || die "the Podman machine started but podman does not answer; check: podman info"
fi
say "Podman is up"

# 2. The superuser password. POSTGRES_PASSWORD only counts when the volume is still empty, so the
#    password must match the one the volume was created with.
PASSWORD="$(value_in_file POSTGRES_PASSWORD || true)"
if [ -z "$PASSWORD" ]; then
  if container_exists; then
    PASSWORD="$(password_in_container)"
    [ -n "$PASSWORD" ] || die "container $CONTAINER has no POSTGRES_PASSWORD; remove it and run again"
    save_value POSTGRES_PASSWORD "$PASSWORD"
    say "saved the password of the existing container to $ENV_FILE"
  elif volume_exists; then
    die "volume $VOLUME already holds a database, but $ENV_FILE has no POSTGRES_PASSWORD; add the password it was created with, or delete the data with: podman volume rm $VOLUME"
  else
    PASSWORD="$(openssl rand -hex 24)"
    save_value POSTGRES_PASSWORD "$PASSWORD"
    say "wrote a new superuser password to $ENV_FILE"
  fi
fi

# 3. Passwords for the two roles that db/002_roles.sql creates. Written only when missing; if the
#    roles already exist, a new value here does not change them.
for name in TUTOR_OWNER_PASSWORD TUTOR_APP_PASSWORD; do
  if [ -z "$(value_in_file "$name" || true)" ]; then
    save_value "$name" "$(openssl rand -hex 24)"
    say "wrote a new $name to $ENV_FILE"
  fi
done

# 4. The container.
if container_exists; then
  have_image="$(podman inspect "$CONTAINER" --format '{{.ImageName}}')"
  [ "$have_image" = "$IMAGE" ] || say "warning: $CONTAINER runs $have_image, this script expects $IMAGE"
  if [ "$(podman inspect "$CONTAINER" --format '{{.State.Running}}')" = "true" ]; then
    say "container $CONTAINER is already running"
  else
    say "starting container $CONTAINER"
    podman start "$CONTAINER" >/dev/null
  fi
else
  say "creating container $CONTAINER (the image is downloaded on the first run)"
  # -e without a value passes the variable from this shell, so the password is not on the command line.
  POSTGRES_PASSWORD="$PASSWORD" podman run -d --name "$CONTAINER" \
    -e POSTGRES_PASSWORD \
    -v "$VOLUME:/var/lib/postgresql" \
    -p "127.0.0.1:$PORT:5432" \
    "$IMAGE" >/dev/null
fi

# 5. Wait until the server takes TCP connections. On the first start the image runs a temporary
#    server on the Unix socket only, so checking over TCP waits for the real one.
for _ in $(seq 1 60); do
  podman exec "$CONTAINER" pg_isready -q -h 127.0.0.1 -U postgres && break
  sleep 1
done
podman exec "$CONTAINER" pg_isready -q -h 127.0.0.1 -U postgres || die "PostgreSQL did not accept connections within 60 seconds; see: podman logs $CONTAINER"

versions="$(podman exec "$CONTAINER" psql -U postgres -At -c \
  "SELECT current_setting('server_version') || ', pgvector ' || coalesce((SELECT default_version FROM pg_available_extensions WHERE name = 'vector'), 'missing')")"
say "done: PostgreSQL $versions on 127.0.0.1:$PORT"
say "connect inside the container: podman exec -it $CONTAINER psql -U postgres"
say "from this machine: host 127.0.0.1, port $PORT, user postgres, password in $ENV_FILE"
