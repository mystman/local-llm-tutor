#!/usr/bin/env bash
# Builds the tutor database from the files in db/, in file name order (001, 002, ...).
#
#   scripts/apply-schema.sh           builds it when neither the database nor its roles exist yet
#   scripts/apply-schema.sh --reset   first deletes the database and its roles, with all data in them
#
# The files run once each and are not tracked, so a database that already exists is left alone:
# after a new file is added to db/, rebuild with --reset and load the chunks again.
# Needs the container from scripts/setup-postgres.sh and the passwords it writes to .env.
#
# Overrides, mainly for testing: TUTOR_PG_CONTAINER, TUTOR_PG_ENV_FILE.
set -euo pipefail

DB="tutor"
ROLES=(tutor_app tutor_owner)
CONTAINER="${TUTOR_PG_CONTAINER:-tutor-pg}"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENV_FILE="${TUTOR_PG_ENV_FILE:-$ROOT/.env}"

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

RESET=false
case "${1:-}" in
  "") ;;
  --reset) RESET=true ;;
  *) die "unknown argument: $1 (the only option is --reset)" ;;
esac

# Values are read with sed, not by sourcing the file, so nothing in .env is ever run.
value_in_file() { [ -f "$ENV_FILE" ] && sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1; }
psql_admin() { podman exec -i "$CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -q "$@"; }
query() { podman exec "$CONTAINER" psql -U postgres -At -c "$1"; }

[ "$(podman inspect "$CONTAINER" --format '{{.State.Running}}' 2>/dev/null)" = "true" ] \
  || die "container $CONTAINER is not running; start it with: scripts/setup-postgres.sh"

TUTOR_OWNER_PASSWORD="$(value_in_file TUTOR_OWNER_PASSWORD || true)"
TUTOR_APP_PASSWORD="$(value_in_file TUTOR_APP_PASSWORD || true)"
[ -n "$TUTOR_OWNER_PASSWORD" ] && [ -n "$TUTOR_APP_PASSWORD" ] \
  || die "$ENV_FILE has no TUTOR_OWNER_PASSWORD or TUTOR_APP_PASSWORD; run scripts/setup-postgres.sh"
export TUTOR_OWNER_PASSWORD TUTOR_APP_PASSWORD

db_exists="$(query "SELECT count(*) FROM pg_database WHERE datname = '$DB'")"
roles_found="$(query "SELECT coalesce(string_agg(rolname, ' ' ORDER BY rolname), '') FROM pg_roles WHERE rolname IN ('tutor_app', 'tutor_owner')")"

if [ "$db_exists" != "0" ] || [ -n "$roles_found" ]; then
  if ! $RESET; then
    die "the $DB database or its roles already exist (roles: ${roles_found:-none}); to delete them and build again from db/, run: scripts/apply-schema.sh --reset"
  fi
  say "deleting database $DB and roles ${roles_found:-(none)}"
  # FORCE closes open connections, such as a running service, instead of failing on them.
  psql_admin -c "DROP DATABASE IF EXISTS $DB WITH (FORCE)"
  for role in "${ROLES[@]}"; do
    psql_admin -c "DROP ROLE IF EXISTS $role"
  done
fi

say "creating database $DB"
psql_admin -c "CREATE DATABASE $DB"

shopt -s nullglob
files=("$ROOT"/db/[0-9]*.sql)
[ ${#files[@]} -gt 0 ] || die "no schema files found in $ROOT/db"
for f in "${files[@]}"; do
  say "applying db/$(basename "$f")"
  # -e without a value passes the variable from this script, so the passwords are not on the command line.
  podman exec -i -e TUTOR_OWNER_PASSWORD -e TUTOR_APP_PASSWORD "$CONTAINER" \
    psql -U postgres -d "$DB" -v ON_ERROR_STOP=1 -q < "$f" \
    || die "db/$(basename "$f") failed; the database is only partly built, fix the file and run: scripts/apply-schema.sh --reset"
done

tables="$(podman exec "$CONTAINER" psql -U postgres -d "$DB" -At -c \
  "SELECT string_agg(tablename || ' (owner ' || tableowner || ')', ', ' ORDER BY tablename) FROM pg_tables WHERE schemaname = 'public'")"
say "done: database $DB with tables $tables"
