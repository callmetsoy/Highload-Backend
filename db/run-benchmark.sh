#!/bin/sh
set -eu

export PGPASSWORD="${PGPASSWORD:-app}"
PSQL="psql -h localhost -p 6432 -U app -d urls"

$PSQL -f db/seed.sql

echo "Before tuning: identical full-table lookup"
$PSQL -c "DROP INDEX IF EXISTS urls_created_at_idx;"
$PSQL -c "EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM urls WHERE created_at >= timestamp '2026-11-17' AND created_at < timestamp '2026-11-19';"

echo "After tuning: partition + index lookup"
$PSQL -c "CREATE INDEX urls_created_at_idx ON urls (created_at DESC);"
$PSQL -c "EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM urls WHERE created_at >= timestamp '2026-11-17' AND created_at < timestamp '2026-11-19';"

$PSQL -c "EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM urls WHERE created_at >= now() - interval '24 hours' AND short_code = 'bench-000900000';"
