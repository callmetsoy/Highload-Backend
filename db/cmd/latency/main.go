package main

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func percentile(values []time.Duration, pct float64) time.Duration {
	index := int(float64(len(values)-1) * pct)
	return values[index]
}

func main() {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://app:app@localhost:5432/urls"
	}
	runs := 5000
	if len(os.Args) > 1 {
		runs, _ = strconv.Atoi(os.Args[1])
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		panic(err)
	}
	defer pool.Close()

	latencies := make([]time.Duration, 0, runs)
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	for i := 0; i < runs+100; i++ {
		key := fmt.Sprintf("idem-%08d", rng.Intn(100000)+1)
		start := time.Now()
		var code, longURL string
		err := pool.QueryRow(ctx, `
			SELECT u.short_code, u.long_url
			FROM idempotency_keys i
			JOIN short_code_registry r ON r.short_code = i.short_code
			JOIN urls u ON u.short_code = r.short_code AND u.created_at = r.created_at
			WHERE i.idempotency_key = $1
			LIMIT 1`, key,
		).Scan(&code, &longURL)
		if err != nil {
			panic(err)
		}
		elapsed := time.Since(start)
		if i >= 100 {
			latencies = append(latencies, elapsed)
		}
	}

	sort.Slice(latencies, func(i, j int) bool {
		return latencies[i] < latencies[j]
	})
	fmt.Printf("n=%d p50=%s p95=%s p99=%s max=%s\n",
		len(latencies),
		percentile(latencies, 0.50),
		percentile(latencies, 0.95),
		percentile(latencies, 0.99),
		latencies[len(latencies)-1],
	)
}
