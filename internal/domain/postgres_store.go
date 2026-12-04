package domain

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresStore struct {
	writer *pgxpool.Pool
	reader *pgxpool.Pool
}

func NewPostgresStore(ctx context.Context, writerDSN, readerDSN string) (*PostgresStore, error) {
	writer, err := pgxpool.New(ctx, writerDSN)
	if err != nil {
		return nil, fmt.Errorf("create PostgreSQL writer pool: %w", err)
	}
	if err := writer.Ping(ctx); err != nil {
		writer.Close()
		return nil, fmt.Errorf("ping PostgreSQL writer: %w", err)
	}

	if readerDSN == "" {
		readerDSN = writerDSN
	}
	reader, err := pgxpool.New(ctx, readerDSN)
	if err != nil {
		writer.Close()
		return nil, fmt.Errorf("create PostgreSQL reader pool: %w", err)
	}
	if err := reader.Ping(ctx); err != nil {
		writer.Close()
		reader.Close()
		return nil, fmt.Errorf("ping PostgreSQL reader: %w", err)
	}
	return &PostgresStore{writer: writer, reader: reader}, nil
}

func (s *PostgresStore) Close() {
	s.writer.Close()
	s.reader.Close()
}

func (s *PostgresStore) Ping(ctx context.Context) error {
	if err := s.writer.Ping(ctx); err != nil {
		return fmt.Errorf("ping PostgreSQL: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetByIdempotencyKey(ctx context.Context, key string) (CreateUrlOutput, bool, error) {
	out, found, err := s.findURL(ctx, s.reader, `SELECT u.short_code, u.long_url, u.custom_alias, u.expires_at
		FROM idempotency_keys i
		JOIN short_code_registry r ON r.short_code = i.short_code
		JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
		WHERE i.idempotency_key = $1`, key)
	if err != nil || found {
		return out, found, err
	}
	return s.findURL(ctx, s.writer, `SELECT u.short_code, u.long_url, u.custom_alias, u.expires_at
		FROM idempotency_keys i
		JOIN short_code_registry r ON r.short_code = i.short_code
		JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
		WHERE i.idempotency_key = $1`, key)
}

func (s *PostgresStore) GetByShortCode(ctx context.Context, code string) (CreateUrlOutput, bool, error) {
	out, found, err := s.findURL(ctx, s.reader, `SELECT u.short_code, u.long_url, u.custom_alias, u.expires_at
		FROM short_code_registry r
		JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
		WHERE r.short_code = $1`, code)
	if err != nil || found {
		return out, found, err
	}
	// A just-created URL may not have reached the read replica yet.
	return s.findURL(ctx, s.writer, `SELECT u.short_code, u.long_url, u.custom_alias, u.expires_at
		FROM short_code_registry r
		JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
		WHERE r.short_code = $1`, code)
}

func (s *PostgresStore) findURL(ctx context.Context, pool *pgxpool.Pool, query, value string) (CreateUrlOutput, bool, error) {
	var out CreateUrlOutput
	var customAlias pgtype.Text
	var expiresAt pgtype.Timestamptz
	err := pool.QueryRow(ctx, query, value).Scan(&out.ShortCode, &out.LongURL, &customAlias, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return CreateUrlOutput{}, false, nil
	}
	if err != nil {
		return CreateUrlOutput{}, false, err
	}
	out.ShortURL = "https://short.ly/" + out.ShortCode
	if customAlias.Valid {
		out.CustomAlias = customAlias.String
	}
	if expiresAt.Valid {
		expiry := expiresAt.Time
		out.ExpiresAt = &expiry
	}
	return out, true, nil
}

func (s *PostgresStore) Create(ctx context.Context, in CreateUrlInput, code string) (CreateUrlOutput, error) {
	tx, err := s.writer.Begin(ctx)
	if err != nil {
		return CreateUrlOutput{}, err
	}
	defer tx.Rollback(ctx)

	if in.IdempotencyKey != "" {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, in.IdempotencyKey); err != nil {
			return CreateUrlOutput{}, err
		}
		var existingCode string
		var existingFingerprint pgtype.Text
		err = tx.QueryRow(ctx,
			`SELECT short_code, request_fingerprint FROM idempotency_keys WHERE idempotency_key = $1`,
			in.IdempotencyKey,
		).Scan(&existingCode, &existingFingerprint)
		if err == nil {
			fingerprint := requestFingerprint(in)
			if existingFingerprint.Valid && existingFingerprint.String != fingerprint {
				return CreateUrlOutput{}, ErrIdempotencyConflict
			}
			if err := tx.Commit(ctx); err != nil {
				return CreateUrlOutput{}, err
			}
			out, found, err := s.findURL(ctx, s.writer, `SELECT u.short_code, u.long_url, u.custom_alias, u.expires_at
				FROM short_code_registry r
				JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
				WHERE r.short_code = $1`, existingCode)
			if err != nil {
				return CreateUrlOutput{}, err
			}
			if !found {
				return CreateUrlOutput{}, fmt.Errorf("idempotency key %q references missing URL %q", in.IdempotencyKey, existingCode)
			}
			return out, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return CreateUrlOutput{}, err
		}
	}

	if in.CustomAlias == "" {
		var sequenceValue int64
		if err := tx.QueryRow(ctx, `SELECT nextval('url_code_seq')`).Scan(&sequenceValue); err != nil {
			return CreateUrlOutput{}, err
		}
		code = encodeBase62(sequenceValue)
	}

	var createdAt time.Time
	err = tx.QueryRow(ctx,
		`INSERT INTO urls (short_code, long_url, custom_alias, idempotency_key, expires_at)
		 VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5)
		 RETURNING created_at`,
		code, in.LongURL, in.CustomAlias, in.IdempotencyKey, in.ExpiresAt,
	).Scan(&createdAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return CreateUrlOutput{}, fmt.Errorf("%w: %s", ErrAliasTaken, code)
		}
		return CreateUrlOutput{}, err
	}

	_, err = tx.Exec(ctx,
		`INSERT INTO short_code_registry (short_code, created_at) VALUES ($1, $2)`,
		code, createdAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return CreateUrlOutput{}, fmt.Errorf("%w: %s", ErrAliasTaken, code)
		}
		return CreateUrlOutput{}, err
	}

	if in.IdempotencyKey != "" {
		_, err = tx.Exec(ctx,
			`INSERT INTO idempotency_keys (idempotency_key, short_code, request_fingerprint) VALUES ($1, $2, $3)`,
			in.IdempotencyKey, code, requestFingerprint(in),
		)
		if err != nil {
			return CreateUrlOutput{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return CreateUrlOutput{}, err
	}

	return CreateUrlOutput{
		ShortURL:    "https://short.ly/" + code,
		ShortCode:   code,
		LongURL:     in.LongURL,
		CustomAlias: in.CustomAlias,
		ExpiresAt:   in.ExpiresAt,
	}, nil
}

func (s *PostgresStore) RecordClick(ctx context.Context, eventID, code string, occurredAt time.Time) error {
	tx, err := s.writer.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var inserted string
	err = tx.QueryRow(ctx, `INSERT INTO click_events (event_id, short_code, occurred_at)
		VALUES ($1, $2, $3) ON CONFLICT (event_id) DO NOTHING RETURNING event_id`,
		eventID, code, occurredAt).Scan(&inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO url_stats (short_code, click_count, updated_at)
		VALUES ($1, 1, clock_timestamp())
		ON CONFLICT (short_code) DO UPDATE
		SET click_count = url_stats.click_count + 1, updated_at = clock_timestamp()`, code)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) GetStats(ctx context.Context, code string) (UrlStats, bool, error) {
	var stats UrlStats
	err := s.reader.QueryRow(ctx, `SELECT short_code, click_count, updated_at
		FROM url_stats WHERE short_code = $1`, code).
		Scan(&stats.ShortCode, &stats.ClickCount, &stats.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		var createdAt time.Time
		err = s.reader.QueryRow(ctx, `SELECT u.created_at
			FROM short_code_registry r
			JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
			WHERE r.short_code = $1`, code).Scan(&createdAt)
		if errors.Is(err, pgx.ErrNoRows) {
			err = s.writer.QueryRow(ctx, `SELECT u.created_at
				FROM short_code_registry r
				JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
				WHERE r.short_code = $1`, code).Scan(&createdAt)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return UrlStats{}, false, nil
		}
		if err != nil {
			return UrlStats{}, false, err
		}
		return UrlStats{ShortCode: code, UpdatedAt: createdAt}, true, nil
	}
	if err != nil {
		return UrlStats{}, false, err
	}
	return stats, true, nil
}
