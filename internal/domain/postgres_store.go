package domain

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

	readerDSN = readerDSN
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

func (s *PostgresStore) GetByIdempotencyKey(ctx context.Context, key string) (CreateUrlOutput, bool, error) {
	var out CreateUrlOutput
	err := s.reader.QueryRow(ctx,
		`SELECT u.short_code, u.long_url
		   FROM idempotency_keys i
		   JOIN urls u ON u.short_code = i.short_code
		  WHERE i.idempotency_key = $1
		  LIMIT 1`, key,
	).Scan(&out.ShortCode, &out.LongURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return CreateUrlOutput{}, false, nil
	}
	if err != nil {
		return CreateUrlOutput{}, false, err
	}
	out.ShortURL = "https://short.ly/" + out.ShortCode
	return out, true, nil
}

func (s *PostgresStore) GetByShortCode(ctx context.Context, code string) (CreateUrlOutput, bool, error) {
	var out CreateUrlOutput
	err := s.reader.QueryRow(ctx,
		`SELECT short_code, long_url FROM urls WHERE short_code = $1 LIMIT 1`, code,
	).Scan(&out.ShortCode, &out.LongURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return CreateUrlOutput{}, false, nil
	}
	if err != nil {
		return CreateUrlOutput{}, false, err
	}
	out.ShortURL = "https://short.ly/" + out.ShortCode
	return out, true, nil
}

func (s *PostgresStore) Create(ctx context.Context, in CreateUrlInput, code string) (CreateUrlOutput, error) {
	tx, err := s.writer.Begin(ctx)
	if err != nil {
		return CreateUrlOutput{}, err
	}
	defer tx.Rollback(ctx)

	if in.IdempotencyKey != "" {
		var existingCode string
		err = tx.QueryRow(ctx,
			`SELECT short_code FROM idempotency_keys WHERE idempotency_key = $1`,
			in.IdempotencyKey,
		).Scan(&existingCode)
		if err == nil {
			if err := tx.Commit(ctx); err != nil {
				return CreateUrlOutput{}, err
			}
			return CreateUrlOutput{
				ShortURL:  "https://short.ly/" + existingCode,
				ShortCode: existingCode,
			}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return CreateUrlOutput{}, err
		}
	}

	err = tx.QueryRow(ctx,
		`INSERT INTO urls (short_code, long_url, custom_alias, idempotency_key)
		 VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''))
		 RETURNING short_code`,
		code, in.LongURL, in.CustomAlias, in.IdempotencyKey,
	).Scan(&code)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return CreateUrlOutput{}, fmt.Errorf("%w: %s", ErrAliasTaken, code)
		}
		return CreateUrlOutput{}, err
	}

	if in.IdempotencyKey != "" {
		_, err = tx.Exec(ctx,
			`INSERT INTO idempotency_keys (idempotency_key, short_code) VALUES ($1, $2)`,
			in.IdempotencyKey, code,
		)
		if err != nil {
			return CreateUrlOutput{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return CreateUrlOutput{}, err
	}

	return CreateUrlOutput{
		ShortURL:  "https://short.ly/" + code,
		ShortCode: code,
	}, nil
}
