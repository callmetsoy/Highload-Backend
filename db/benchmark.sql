\timing on
\set repetitions 1000

-- Before: sequential scan and sort work with no indexes.
EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT)
SELECT *
FROM urls
WHERE idempotency_key = 'bench-key';

EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT)
SELECT short_code, long_url
FROM urls
WHERE short_code = 'bench-code';

-- After: partition pruning and covering index behavior.
EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT)
SELECT *
FROM urls
WHERE created_at >= now() - interval '24 hours'
  AND short_code = 'bench-code';
