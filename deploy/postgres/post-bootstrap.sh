#!/bin/bash
# Patroni runs this once, on the primary, after it initialized a new
# database: the console's role, which owns the console's database and
# nothing else. The console makes its tables itself (its migrations). After a
# restore the role and the database are already there; only the password is
# set again, to the one this installation's Secret holds.
set -euo pipefail

: "${DB_APP_USER:?}" "${DB_APP_DATABASE:?}" "${DB_APP_PASSWORD:?}"

# Patroni takes the PATRONI_ variables out of the environment before it
# runs a script, so the superuser's name is PGUSER, which the chart sets.
psql -v ON_ERROR_STOP=1 -h /var/run/postgresql -U "${PGUSER:-postgres}" -d postgres \
  -v user="$DB_APP_USER" -v db="$DB_APP_DATABASE" -v pw="$DB_APP_PASSWORD" <<'SQL'
SELECT format('CREATE ROLE %I LOGIN', :'user')
  WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'user') \gexec
ALTER ROLE :"user" PASSWORD :'pw';
SELECT format('CREATE DATABASE %I OWNER %I', :'db', :'user')
  WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = :'db') \gexec
REVOKE ALL ON DATABASE :"db" FROM PUBLIC;
SQL

# The knowledge index's extensions (KN-51): pg_trgm and pgvector, in the
# console's database, as the superuser (the console's role may not create
# vector), tried once. One that cannot be made does not fail the bootstrap,
# which Patroni would answer by moving the new data aside and starting
# over: the console runs without it, the log says why (extensions.sh), and
# Patroni's on_start, which runs extensions.sh right after this, tries
# again.
DB_EXTENSIONS_WAIT=0 /usr/local/bin/extensions.sh post_bootstrap primary ||
  echo "post-bootstrap.sh: the database is made; an extension of the knowledge search is missing (above), and is tried again at the start" >&2
