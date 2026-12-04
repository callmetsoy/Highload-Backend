INSERT INTO urls (short_code, long_url, idempotency_key, created_at, expires_at, click_count)
SELECT
    'bench-' || lpad(gs::text, 8, '0'),
    'https://example.com/' || gs,
    'idem-' || lpad(gs::text, 8, '0'),
    timestamptz '2026-01-01' + gs * interval '30 seconds',
    NULL,
    0
FROM generate_series(1, 100000) AS gs
ON CONFLICT DO NOTHING;

INSERT INTO short_code_registry (short_code, created_at)
SELECT short_code, created_at FROM urls
ON CONFLICT (short_code) DO NOTHING;

INSERT INTO idempotency_keys (idempotency_key, short_code)
SELECT
    'idem-' || lpad(gs::text, 8, '0'),
    'bench-' || lpad(gs::text, 8, '0')
FROM generate_series(1, 100000) AS gs
ON CONFLICT DO NOTHING;
