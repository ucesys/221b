#!/bin/bash
# Patroni runs this when PostgreSQL starts or restarts and when a member
# changes role (postgresql.callbacks, entrypoint.sh): on the primary it
# creates the two extensions the knowledge index uses in the console's
# database, pg_trgm (fuzzy matching) and vector (pgvector, the passages'
# embeddings), as the superuser over the local socket, and brings each to
# the version this image ships (ALTER EXTENSION ... UPDATE), so a newer
# pgvector or pg_trgm takes effect at the first start on a new image. The
# console's role may create pg_trgm itself (it is trusted) but not vector.
# A database made before 0.13.2 gets them at its first start on this
# image; post-bootstrap.sh calls this for a new one. Standbys get them by
# replication. Each extension is tried on its own, so one that fails does
# not hold back the other, and the last error of each is printed when it
# gives up. Patroni does not wait for it, and a later callback ends it: it
# tries for DB_EXTENSIONS_WAIT seconds (ten minutes; a promotion can leave
# the database read-only for a while), then gives up, and the console
# searches without what is missing (KN-51). Its output goes to the
# container's log.
#   extensions.sh ACTION ROLE CLUSTER
set -uo pipefail

role=${2:-}
case "$role" in
  primary|master|promoted) ;;
  *) exit 0 ;;
esac
: "${DB_APP_DATABASE:?}"

# Patroni takes the PATRONI_ variables out of the environment before it
# runs a script, so the superuser's name is PGUSER, which the chart sets.
user=${PGUSER:-postgres}
deadline=$((SECONDS + ${DB_EXTENSIONS_WAIT:-600}))
missing=(pg_trgm vector)
declare -A why
while :; do
  left=()
  for ext in "${missing[@]}"; do
    if ! out=$(psql -X -v ON_ERROR_STOP=1 -qAt -h /var/run/postgresql -U "$user" -d "$DB_APP_DATABASE" \
        -c "CREATE EXTENSION IF NOT EXISTS $ext" -c "ALTER EXTENSION $ext UPDATE" 2>&1); then
      left+=("$ext")
      why[$ext]=${out//$'\n'/ }
    fi
  done
  [ "${#left[@]}" -eq 0 ] && exit 0
  missing=("${left[@]}")
  [ "$SECONDS" -lt "$deadline" ] || break
  sleep 2
done
for ext in "${missing[@]}"; do
  echo "extensions.sh: $ext could not be created in $DB_APP_DATABASE: ${why[$ext]}" >&2
done
exit 1
