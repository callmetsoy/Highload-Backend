#!/bin/sh
set -eu

export PGPASSWORD="${PGPASSWORD:-app}"
PSQL="psql -h localhost -p 6432 -U app -d urls"

$PSQL -f db/upgrade-sis4.sql
$PSQL -f db/seed.sql

echo "Before tuning: seeded date range without created_at index"
$PSQL -c "DROP INDEX IF EXISTS urls_created_at_idx;"
$PSQL -c "EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM urls WHERE created_at >= timestamp '2026-01-01' AND created_at < timestamp '2026-01-02';"

echo "After tuning: same seeded date range with created_at index"
$PSQL -c "CREATE INDEX urls_created_at_idx ON urls (created_at DESC);"
$PSQL -c "EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM urls WHERE created_at >= timestamp '2026-01-01' AND created_at < timestamp '2026-01-02';"

$PSQL -c "EXPLAIN (ANALYZE, BUFFERS) SELECT short_code, long_url FROM urls WHERE created_at >= timestamp '2026-02-01' AND created_at < timestamp '2026-02-02' AND short_code = 'bench-00090000';"
