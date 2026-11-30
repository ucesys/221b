#!/usr/bin/env bash
# Starts the bundled database's image (221b-postgres) and runs its scripts
# the way Patroni runs them, without Patroni or Kubernetes: PostgreSQL is
# initialized and started in the container by hand, then post-bootstrap.sh
# and extensions.sh are called with Patroni's arguments, and entrypoint.sh
# with a stand-in for patroni that prints the configuration it was given.
# Each case starts a fresh container; a case that takes an extension away
# deletes its control file there first. Run it after building the image:
#
#   make image-postgres TAG=dev
#   deploy/postgres/check-image.sh ghcr.io/ucesys/221b-postgres:dev
#
# SCRIPTS=deploy/postgres mounts that folder's scripts over the image's, to
# try a change of them before a rebuild. DOCKER is the docker command
# (sudo docker where the user is not in the docker group).
set -euo pipefail
image=${1:?usage: check-image.sh IMAGE}
read -r -a docker <<<"${DOCKER:-docker}"
mounts=()
if [ -n "${SCRIPTS:-}" ]; then
  src=$(cd "$SCRIPTS" && pwd)
  for f in entrypoint.sh post-bootstrap.sh extensions.sh; do mounts+=(-v "$src/$f:/usr/local/bin/$f:ro"); done
fi

# What every case runs first, as the user postgres: the environment the
# chart gives the database's container (PGUSER is the superuser's name;
# Patroni takes the PATRONI_ variables out of its environment before it
# runs a script), and start_db, which makes and starts a database whose
# superuser is $1 (postgres by default).
prelude='
set -uo pipefail
export PGDATA=/tmp/pg/data PGHOST=/var/run/postgresql PGUSER=${SU:-postgres}
export DB_APP_USER=app_221b DB_APP_DATABASE=221b DB_APP_PASSWORD=not-a-real-password
start_db() {
  initdb -D "$PGDATA" -U "$PGUSER" --auth-local=trust --encoding UTF8 --locale C.UTF-8 > /tmp/initdb.log 2>&1 &&
    pg_ctl -D "$PGDATA" -w -l /tmp/pg.log -o "-c listen_addresses= -c unix_socket_directories=/var/run/postgresql" start > /dev/null
}
q() { psql -X -qAt -d "${2:-221b}" -c "$1"; }
exts() { q "SELECT string_agg(extname, '"' '"' ORDER BY extname) FROM pg_extension WHERE extname <> '"'plpgsql'"'"; }
'

fail=0
# in_image IMAGE REMOVE BODY [docker run options]: runs BODY in a fresh
# container of IMAGE, as postgres, after deleting the control file of the
# extension REMOVE (or none).
in_image() {
  local img=$1 remove=$2 body=$3
  shift 3
  "${docker[@]}" run --rm --user 0 --entrypoint /bin/bash "${mounts[@]}" "$@" -e REMOVE="$remove" -e BODY="$prelude$body" -e SU="${SU:-}" "$img" -c '
      set -e
      if [ -n "$REMOVE" ]; then rm -f /usr/share/postgresql18/extension/"$REMOVE".control; fi
      mkdir -p /run/patroni /tmp/pg && chown postgres:postgres /run/patroni /tmp/pg
      exec su postgres -s /bin/bash -c "bash -c \"\$BODY\""' 2>&1
}
# check NAME REMOVE BODY: in_image of the image checked, said ok or FAIL.
check() {
  local name=$1 remove=$2 body=$3 out
  if out=$(in_image "$image" "$remove" "$body"); then
    echo "ok: $name"
  else
    echo "FAIL: $name"
    sed 's/^/    /' <<<"$out"
    fail=1
  fi
}

# A new database: the console's role and database, and both extensions;
# extensions.sh on the primary has nothing left to do, on a standby it
# does nothing.
check "a new database gets the console's role, its database and both extensions" "" '
start_db || exit 1
/usr/local/bin/post-bootstrap.sh || exit 1
[ "$(q "SELECT count(*) FROM pg_roles WHERE rolname = '"'app_221b'"'" postgres)" = 1 ] || exit 1
[ "$(exts)" = "pg_trgm vector" ] || { echo "extensions: $(exts)"; exit 1; }
/usr/local/bin/extensions.sh on_start primary 221b-db || exit 1
/usr/local/bin/extensions.sh on_start replica 221b-db
'

# The deploy review, finding 9: an extension that cannot be made does not
# fail the bootstrap (which Patroni would answer by moving the data aside
# and starting over); the role and the database are made, the other
# extension too, and the log says why.
check "a missing extension leaves the bootstrap to succeed, and the log says why" vector '
start_db || exit 1
/usr/local/bin/post-bootstrap.sh 2> /tmp/err; rc=$?
cat /tmp/err
[ "$rc" = 0 ] || { echo "post-bootstrap.sh exited $rc"; exit 1; }
[ "$(q "SELECT count(*) FROM pg_database WHERE datname = '"'221b'"'" postgres)" = 1 ] || exit 1
[ "$(exts)" = pg_trgm ] || { echo "extensions: $(exts)"; exit 1; }
grep -q "vector could not be created in 221b: .*vector" /tmp/err
'

# The deploy review, finding 11: each extension is made on its own, so one
# that fails does not keep the other from being made, and the log names
# what is missing with PostgreSQL's reason, not both names alike.
check "extensions.sh makes the extension it can and says why the other failed" pg_trgm '
start_db || exit 1
q "CREATE DATABASE \"221b\"" postgres || exit 1
DB_EXTENSIONS_WAIT=3 /usr/local/bin/extensions.sh on_start primary 221b-db 2> /tmp/err; rc=$?
cat /tmp/err
[ "$rc" != 0 ] && [ "$(exts)" = vector ] || { echo "rc $rc, extensions: $(exts)"; exit 1; }
grep -q "pg_trgm could not be created in 221b: .*pg_trgm" /tmp/err && ! grep -q "vector could not" /tmp/err
'

# The deploy review, cut list 3: an extension made by an earlier image is
# brought to the version this image ships (ALTER EXTENSION ... UPDATE),
# so a newer pgvector or pg_trgm takes effect without anyone's hand.
check "an extension of an earlier version is updated to the image's" "" '
start_db || exit 1
q "CREATE DATABASE \"221b\"" postgres && q "CREATE EXTENSION pg_trgm VERSION '"'1.3'"'" || exit 1
/usr/local/bin/extensions.sh on_role_change primary 221b-db || exit 1
want=$(q "SELECT default_version FROM pg_available_extensions WHERE name = '"'pg_trgm'"'")
got=$(q "SELECT extversion FROM pg_extension WHERE extname = '"'pg_trgm'"'")
[ "$got" = "$want" ] || { echo "pg_trgm is $got, the image ships $want"; exit 1; }
'

# The deploy review, finding 10: a primary that is not ready when Patroni
# runs the script is tried again: extensions.sh waits for it, and Patroni
# also runs it when the member restarts (on_restart).
check "extensions.sh waits for a database that is not up yet" "" '
initdb -D "$PGDATA" -U "$PGUSER" --auth-local=trust --encoding UTF8 --locale C.UTF-8 > /dev/null 2>&1 || exit 1
DB_EXTENSIONS_WAIT=60 /usr/local/bin/extensions.sh on_start primary 221b-db & pid=$!
sleep 5
pg_ctl -D "$PGDATA" -w -l /tmp/pg.log -o "-c listen_addresses= -c unix_socket_directories=/var/run/postgresql" start > /dev/null || exit 1
q "CREATE DATABASE \"221b\"" postgres || exit 1
wait "$pid" && [ "$(exts)" = "pg_trgm vector" ]
'
check "Patroni runs extensions.sh when a member starts, restarts or changes role" "" '
mkdir -p /tmp/fake && printf "#!/bin/sh\ncat \"\$1\"\n" > /tmp/fake/patroni && chmod +x /tmp/fake/patroni
PATH=/tmp/fake:$PATH PATRONI_KUBERNETES_POD_IP=10.0.0.1 PATRONI_REPLICATION_USERNAME=replicator /usr/local/bin/entrypoint.sh > /tmp/patroni.yml || exit 1
for cb in on_start on_restart on_role_change; do
  grep -q "^    $cb: /usr/local/bin/extensions.sh$" /tmp/patroni.yml || { echo "no $cb callback"; sed -n "/callbacks:/,/parameters:/p" /tmp/patroni.yml; exit 1; }
done
'

# The deploy review, cut list 4: Patroni takes PATRONI_SUPERUSER_USERNAME
# out of the environment before it runs a script, so the scripts sign in
# as PGUSER, which the chart sets to the superuser's name.
SU=dbsuper check "the scripts sign in as PGUSER, the superuser's name, not as postgres by default" "" '
start_db || exit 1
[ "$PGUSER" = dbsuper ] || exit 1
/usr/local/bin/post-bootstrap.sh || exit 1
[ "$(exts)" = "pg_trgm vector" ] && /usr/local/bin/extensions.sh on_start primary 221b-db
'

exit "$fail"
