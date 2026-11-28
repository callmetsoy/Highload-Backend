#!/bin/sh
set -e

if [ ! -f "$PGDATA/PG_VERSION" ]; then
  until pg_isready -h postgres-primary -p 5432 -U app -d urls; do
    sleep 1
  done
  PGPASSWORD=replicator pg_basebackup \
    -h postgres-primary -D "$PGDATA" -U replicator -v -P -R \
    -X stream
fi

exec docker-entrypoint.sh postgres
