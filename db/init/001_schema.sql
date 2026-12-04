CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE urls (
    id              bigint GENERATED ALWAYS AS IDENTITY,
    short_code      varchar(64) NOT NULL,
    long_url        text NOT NULL,
    custom_alias    varchar(64),
    idempotency_key varchar(128),
    expires_at      timestamptz,
    click_count     bigint NOT NULL DEFAULT 0,
    created_at      timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (id, created_at),
    UNIQUE (short_code, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE urls_2026 PARTITION OF urls
    FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
CREATE TABLE urls_2027 PARTITION OF urls
    FOR VALUES FROM ('2027-01-01') TO ('2028-01-01');
CREATE TABLE urls_default PARTITION OF urls DEFAULT;

CREATE INDEX urls_created_at_idx ON urls (created_at DESC);
CREATE INDEX urls_long_url_hash_idx ON urls (encode(digest(long_url, 'sha256'), 'hex'));

CREATE TABLE IF NOT EXISTS short_code_registry (
    short_code varchar(64) PRIMARY KEY,
    created_at timestamptz NOT NULL
);

INSERT INTO short_code_registry (short_code, created_at)
SELECT short_code, created_at FROM urls
ON CONFLICT (short_code) DO NOTHING;

CREATE TABLE idempotency_keys (
    idempotency_key varchar(128) PRIMARY KEY,
    short_code      varchar(64) NOT NULL,
    request_fingerprint varchar(64),
    created_at      timestamptz NOT NULL DEFAULT clock_timestamp()
);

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

CREATE SEQUENCE IF NOT EXISTS url_code_seq START WITH 1000000;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'replicator') THEN
        CREATE ROLE replicator WITH REPLICATION LOGIN PASSWORD 'replicator';
    END IF;
END $$;
