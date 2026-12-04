CREATE TABLE IF NOT EXISTS short_code_registry (
    short_code varchar(64) PRIMARY KEY,
    created_at timestamptz NOT NULL
);

DO $$
BEGIN
    IF EXISTS (
        SELECT short_code
        FROM urls
        GROUP BY short_code
        HAVING count(*) > 1
    ) THEN
        RAISE EXCEPTION 'urls contains duplicate short codes; resolve them before SIS #4 migration';
    END IF;
END $$;

INSERT INTO short_code_registry (short_code, created_at)
SELECT short_code, created_at FROM urls
ON CONFLICT (short_code) DO NOTHING;

ALTER TABLE idempotency_keys
    ADD COLUMN IF NOT EXISTS request_fingerprint varchar(64);

CREATE TABLE IF NOT EXISTS click_events (
    event_id varchar(64) PRIMARY KEY,
    short_code varchar(64) NOT NULL,
    occurred_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS url_stats (
    short_code varchar(64) PRIMARY KEY,
    click_count bigint NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
