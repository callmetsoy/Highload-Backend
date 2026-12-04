\timing on
-- All literals below exist in db/seed.sql.
EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT)
SELECT i.idempotency_key, r.short_code, u.long_url
FROM idempotency_keys i
JOIN short_code_registry r ON r.short_code = i.short_code
JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
WHERE i.idempotency_key = 'idem-00000001';

EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT)
SELECT short_code, long_url
FROM urls
WHERE created_at >= timestamp '2026-02-01'
  AND created_at < timestamp '2026-02-02'
  AND short_code = 'bench-00090000';

EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT)
SELECT short_code, long_url
FROM urls
WHERE created_at >= timestamp '2026-01-01'
  AND created_at < timestamp '2026-01-02';
