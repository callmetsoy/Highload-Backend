package domain

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestInMemoryServiceResolvesAndDeduplicatesClicks(t *testing.T) {
	ctx := context.Background()
	service := NewUrlService()
	created, err := service.Create(ctx, CreateUrlInput{
		LongURL:        "https://example.com/article",
		IdempotencyKey: "create-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	resolved, found, err := service.Resolve(ctx, created.ShortCode)
	if err != nil || !found {
		t.Fatalf("Resolve() = (%v, %v), want a result", err, found)
	}
	if resolved.LongURL != "https://example.com/article" {
		t.Fatalf("resolved URL = %q", resolved.LongURL)
	}

	for i := 0; i < 2; i++ {
		if err := service.RecordClick(ctx, "event-1", created.ShortCode, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	stats, found, err := service.GetStats(ctx, created.ShortCode)
	if err != nil || !found {
		t.Fatalf("GetStats() = (%v, %v), want a result", err, found)
	}
	if stats.ClickCount != 1 {
		t.Fatalf("click count = %d, want 1", stats.ClickCount)
	}
}

func TestIdempotencyKeyRejectsDifferentRequest(t *testing.T) {
	service := NewUrlService()
	ctx := context.Background()
	_, err := service.Create(ctx, CreateUrlInput{
		LongURL:        "https://example.com/first",
		IdempotencyKey: "same-key",
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.Create(ctx, CreateUrlInput{
		LongURL:        "https://example.com/second",
		IdempotencyKey: "same-key",
	})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("Create() error = %v, want ErrIdempotencyConflict", err)
	}
}

func TestIdempotencyKeyRejectsAliasChange(t *testing.T) {
	service := NewUrlService()
	ctx := context.Background()
	_, err := service.Create(ctx, CreateUrlInput{
		LongURL:        "https://example.com/same",
		CustomAlias:    "custom",
		IdempotencyKey: "same-key",
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.Create(ctx, CreateUrlInput{
		LongURL:        "https://example.com/same",
		IdempotencyKey: "same-key",
	})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("Create() error = %v, want ErrIdempotencyConflict", err)
	}
}

func TestAliasCannotReplaceGeneratedCode(t *testing.T) {
	service := NewUrlService()
	created, err := service.Create(context.Background(), CreateUrlInput{LongURL: "https://example.com/first"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.Create(context.Background(), CreateUrlInput{
		LongURL:     "https://example.com/second",
		CustomAlias: created.ShortCode,
	})
	if !errors.Is(err, ErrAliasTaken) {
		t.Fatalf("Create() error = %v, want ErrAliasTaken", err)
	}
}

func TestCreateRejectsUnsafeAlias(t *testing.T) {
	_, err := NewUrlService().Create(context.Background(), CreateUrlInput{
		LongURL:     "https://example.com/unsafe",
		CustomAlias: "path/segment",
	})
	if !errors.Is(err, ErrInvalidAlias) {
		t.Fatalf("Create() error = %v, want ErrInvalidAlias", err)
	}
}

func TestCreateRejectsNonHTTPURL(t *testing.T) {
	_, err := NewUrlService().Create(context.Background(), CreateUrlInput{LongURL: "file:///etc/passwd"})
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("Create() error = %v, want ErrInvalidURL", err)
	}
}

func TestIdempotencyAcceptsPostgresTimestampPrecision(t *testing.T) {
	requested := time.Date(2026, 12, 4, 12, 0, 0, 123456789, time.UTC)
	stored := requested.Truncate(time.Microsecond)
	if !matchesInput(
		CreateUrlOutput{
			LongURL:   "https://example.com/expiry",
			ExpiresAt: &stored,
		},
		CreateUrlInput{
			LongURL:   "https://example.com/expiry",
			ExpiresAt: &requested,
		},
	) {
		t.Fatal("stored PostgreSQL timestamp precision should match the request")
	}
}
