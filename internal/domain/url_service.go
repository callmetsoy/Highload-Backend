package domain

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

var ErrAliasTaken = errors.New("alias already taken")

type CreateUrlInput struct {
	LongURL        string
	CustomAlias    string
	IdempotencyKey string
}

type CreateUrlOutput struct {
	ShortURL  string
	ShortCode string
	LongURL   string
}

type Store interface {
	GetByIdempotencyKey(ctx context.Context, key string) (CreateUrlOutput, bool, error)
	GetByShortCode(ctx context.Context, code string) (CreateUrlOutput, bool, error)
	Create(ctx context.Context, in CreateUrlInput, code string) (CreateUrlOutput, error)
}

type UrlService struct {
	mu      sync.Mutex
	counter int64
	idem    map[string]CreateUrlOutput
	aliases map[string]struct{}
	store   Store
}

func NewUrlService() *UrlService {
	return &UrlService{
		idem:    make(map[string]CreateUrlOutput),
		aliases: make(map[string]struct{}),
	}
}

func NewUrlServiceWithStore(store Store) *UrlService {
	return &UrlService{store: store}
}

func (s *UrlService) Create(ctx context.Context, in CreateUrlInput) (CreateUrlOutput, error) {
	if err := ctx.Err(); err != nil {
		return CreateUrlOutput{}, fmt.Errorf("context cancelled: %w", err)
	}

	if s.store != nil {
		if in.IdempotencyKey != "" {
			cached, found, err := s.store.GetByIdempotencyKey(ctx, in.IdempotencyKey)
			if err != nil {
				return CreateUrlOutput{}, err
			}
			if found {
				return cached, nil
			}
		}

		code := in.CustomAlias
		if code == "" {
			s.mu.Lock()
			s.counter++
			codeNumber := s.counter
			s.mu.Unlock()
			code = encodeBase62(codeNumber)
		}
		return s.store.Create(ctx, in, code)
	}

	if in.IdempotencyKey != "" {
		s.mu.Lock()
		if cached, ok := s.idem[in.IdempotencyKey]; ok {
			s.mu.Unlock()
			return cached, nil
		}
		s.mu.Unlock()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var code string
	if in.CustomAlias != "" {
		if _, taken := s.aliases[in.CustomAlias]; taken {
			return CreateUrlOutput{}, fmt.Errorf("%w: %s", ErrAliasTaken, in.CustomAlias)
		}
		code = in.CustomAlias
		s.aliases[code] = struct{}{}
	} else {
		s.counter++
		code = fmt.Sprintf("c%06d", s.counter) // Упрощенный Base62
	}

	out := CreateUrlOutput{
		ShortURL:  "https://short.ly/" + code,
		ShortCode: code,
	}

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
	// The in-memory implementation does not retain generated URLs by short code.
	return CreateUrlOutput{}, false, nil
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
