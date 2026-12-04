package urlcache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"sis2/internal/domain"
)

type Cache interface {
	Get(ctx context.Context, code string) (domain.CreateUrlOutput, bool, error)
	Set(ctx context.Context, value domain.CreateUrlOutput, ttl time.Duration) error
}

type RedisCache struct {
	client *redis.Client
}

func NewRedisCache(ctx context.Context, address string) (*RedisCache, error) {
	client := redis.NewClient(&redis.Options{
		Addr:         address,
		DialTimeout:  200 * time.Millisecond,
		ReadTimeout:  100 * time.Millisecond,
		WriteTimeout: 100 * time.Millisecond,
		PoolTimeout:  100 * time.Millisecond,
		MaxRetries:   -1,
	})
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("connect to Redis: %w", err)
	}
	return &RedisCache{client: client}, nil
}

func (c *RedisCache) Get(ctx context.Context, code string) (domain.CreateUrlOutput, bool, error) {
	payload, err := c.client.Get(ctx, "url:"+code).Bytes()
	if errors.Is(err, redis.Nil) {
		return domain.CreateUrlOutput{}, false, nil
	}
	if err != nil {
		return domain.CreateUrlOutput{}, false, err
	}
	var value domain.CreateUrlOutput
	if err := json.Unmarshal(payload, &value); err != nil {
		return domain.CreateUrlOutput{}, false, fmt.Errorf("decode cached URL %q: %w", code, err)
	}
	return value, true, nil
}

func (c *RedisCache) Set(ctx context.Context, value domain.CreateUrlOutput, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode cached URL %q: %w", value.ShortCode, err)
	}
	return c.client.Set(ctx, "url:"+value.ShortCode, payload, ttl).Err()
}

func (c *RedisCache) Close() error {
	return c.client.Close()
}
