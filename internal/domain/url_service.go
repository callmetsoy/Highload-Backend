package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"
)

var ErrAliasTaken = errors.New("alias already taken")
var ErrIdempotencyConflict = errors.New("idempotency key already used for a different request")
var ErrInvalidAlias = errors.New("alias must contain 1-64 letters, digits, underscores, or hyphens")
var ErrInvalidURL = errors.New("long URL must be an absolute HTTP(S) URL")

type CreateUrlInput struct {
	LongURL        string
	CustomAlias    string
	IdempotencyKey string
	ExpiresAt      *time.Time
}

type CreateUrlOutput struct {
	ShortURL    string
	ShortCode   string
	LongURL     string
	CustomAlias string
	ExpiresAt   *time.Time
}

type UrlStats struct {
	ShortCode  string
	ClickCount int64
	UpdatedAt  time.Time
}

type Store interface {
	GetByIdempotencyKey(ctx context.Context, key string) (CreateUrlOutput, bool, error)
	GetByShortCode(ctx context.Context, code string) (CreateUrlOutput, bool, error)
	Create(ctx context.Context, in CreateUrlInput, code string) (CreateUrlOutput, error)
	RecordClick(ctx context.Context, eventID, code string, occurredAt time.Time) error
	GetStats(ctx context.Context, code string) (UrlStats, bool, error)
	Ping(ctx context.Context) error
}

type UrlService struct {
	mu      sync.Mutex
	counter int64
	idem    map[string]CreateUrlOutput
	urls    map[string]CreateUrlOutput
	clicks  map[string]int64
	events  map[string]struct{}
	store   Store
}

func NewUrlService() *UrlService {
	return &UrlService{
		idem:   make(map[string]CreateUrlOutput),
		urls:   make(map[string]CreateUrlOutput),
		clicks: make(map[string]int64),
		events: make(map[string]struct{}),
	}
}

func NewUrlServiceWithStore(store Store) *UrlService {
	return &UrlService{store: store}
}

func (s *UrlService) Create(ctx context.Context, in CreateUrlInput) (CreateUrlOutput, error) {
	if err := ctx.Err(); err != nil {
		return CreateUrlOutput{}, fmt.Errorf("context cancelled: %w", err)
	}
	if !validLongURL(in.LongURL) {
		return CreateUrlOutput{}, ErrInvalidURL
	}
	if in.CustomAlias != "" && !validAlias(in.CustomAlias) {
		return CreateUrlOutput{}, ErrInvalidAlias
	}

	if s.store != nil {
		if in.IdempotencyKey != "" {
			cached, found, err := s.store.GetByIdempotencyKey(ctx, in.IdempotencyKey)
			if err != nil {
				return CreateUrlOutput{}, err
			}
			if found {
				if !matchesInput(cached, in) {
					return CreateUrlOutput{}, ErrIdempotencyConflict
				}
				return cached, nil
			}
		}

		return s.store.Create(ctx, in, in.CustomAlias)
	}

	if in.IdempotencyKey != "" {
		s.mu.Lock()
		if cached, ok := s.idem[in.IdempotencyKey]; ok {
			s.mu.Unlock()
			if !matchesInput(cached, in) {
				return CreateUrlOutput{}, ErrIdempotencyConflict
			}
			return cached, nil
		}
		s.mu.Unlock()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var code string
	if in.CustomAlias != "" {
		if _, taken := s.urls[in.CustomAlias]; taken {
			return CreateUrlOutput{}, fmt.Errorf("%w: %s", ErrAliasTaken, in.CustomAlias)
		}
		code = in.CustomAlias
	} else {
		for {
			s.counter++
			code = fmt.Sprintf("c%06d", s.counter) // Упрощенный Base62
			if _, taken := s.urls[code]; !taken {
				break
			}
		}
	}

	out := CreateUrlOutput{
		ShortURL:    "https://short.ly/" + code,
		ShortCode:   code,
		LongURL:     in.LongURL,
		CustomAlias: in.CustomAlias,
		ExpiresAt:   in.ExpiresAt,
	}
	s.urls[code] = out

	if in.IdempotencyKey != "" {
		s.idem[in.IdempotencyKey] = out
	}

	return out, nil
}

func (s *UrlService) Resolve(ctx context.Context, code string) (CreateUrlOutput, bool, error) {
	if err := ctx.Err(); err != nil {
		return CreateUrlOutput{}, false, fmt.Errorf("context cancelled: %w", err)
	}
	if s.store != nil {
		out, found, err := s.store.GetByShortCode(ctx, code)
		return out, found, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out, found := s.urls[code]
	return out, found, nil
}

func (s *UrlService) RecordClick(ctx context.Context, eventID, code string, occurredAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context cancelled: %w", err)
	}
	if s.store != nil {
		return s.store.RecordClick(ctx, eventID, code, occurredAt)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, seen := s.events[eventID]; seen {
		return nil
	}
	s.events[eventID] = struct{}{}
	s.clicks[code]++
	return nil
}

func (s *UrlService) GetStats(ctx context.Context, code string) (UrlStats, bool, error) {
	if err := ctx.Err(); err != nil {
		return UrlStats{}, false, fmt.Errorf("context cancelled: %w", err)
	}
	if s.store != nil {
		return s.store.GetStats(ctx, code)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.urls[code]; !found {
		return UrlStats{}, false, nil
	}
	return UrlStats{ShortCode: code, ClickCount: s.clicks[code], UpdatedAt: time.Now().UTC()}, true, nil
}

func (s *UrlService) Ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context cancelled: %w", err)
	}
	if s.store != nil {
		return s.store.Ping(ctx)
	}
	return nil
}

func validLongURL(value string) bool {
	parsed, err := url.ParseRequestURI(value)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func validAlias(alias string) bool {
	if len(alias) > 64 {
		return false
	}
	for _, char := range alias {
		if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '_' || char == '-') {
			return false
		}
	}
	return true
}

func requestFingerprint(in CreateUrlInput) string {
	expiry := ""
	if in.ExpiresAt != nil {
		expiry = in.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	sum := sha256.Sum256([]byte(in.LongURL + "\x00" + in.CustomAlias + "\x00" + expiry))
	return hex.EncodeToString(sum[:])
}

func matchesInput(out CreateUrlOutput, in CreateUrlInput) bool {
	if out.LongURL != in.LongURL {
		return false
	}
	if out.CustomAlias != in.CustomAlias {
		return false
	}
	if (out.ExpiresAt == nil) != (in.ExpiresAt == nil) {
		return false
	}
	if out.ExpiresAt == nil {
		return true
	}
	delta := out.ExpiresAt.Sub(*in.ExpiresAt)
	return delta >= -time.Microsecond && delta <= time.Microsecond
}

func encodeBase62(n int64) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if n == 0 {
		return "0"
	}
	var buf [64]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = alphabet[n%62]
		n /= 62
	}
	return string(buf[i:])
}
