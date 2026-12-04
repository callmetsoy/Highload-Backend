package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sis2/internal/clickevents"
	"sis2/internal/domain"
	"sis2/internal/restsvc"
	"sis2/internal/urlcache"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	svc := domain.NewUrlService()
	if writerDSN := os.Getenv("DATABASE_URL"); writerDSN != "" {
		store, err := domain.NewPostgresStore(
			ctx,
			writerDSN,
			os.Getenv("DATABASE_READER_URL"),
		)
		if err != nil {
			return err
		}
		defer store.Close()
		svc = domain.NewUrlServiceWithStore(store)
	}
	var cache *urlcache.RedisCache
	if address := os.Getenv("REDIS_ADDR"); address != "" {
		cacheCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		createdCache, err := urlcache.NewRedisCache(cacheCtx, address)
		cancel()
		if err != nil {
			log.Printf("Redis unavailable; continuing without cache: %v", err)
		} else {
			cache = createdCache
			defer cache.Close()
		}
	}

	var publisher *clickevents.Publisher
	if brokers := splitList(os.Getenv("KAFKA_BROKERS")); len(brokers) > 0 {
		var err error
		publisher, err = clickevents.NewPublisher(brokers, envOrDefault("KAFKA_TOPIC", "url-clicks"), 4096)
		if err != nil {
			return err
		}
		defer publisher.Close()
	} else {
		log.Printf("KAFKA_BROKERS is not set; click events and statistics will not be processed")
	}

	var cacheBackend urlcache.Cache
	if cache != nil {
		cacheBackend = cache
	}
	var clickPublisher clickevents.Enqueuer
	if publisher != nil {
		clickPublisher = publisher
	}

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           restsvc.NewServer(svc, cacheBackend, clickPublisher).Router(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Println("REST server listening on :8080")
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- srv.ListenAndServe()
	}()
	select {
	case err := <-serverErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return nil
	}
}

func splitList(value string) []string {
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
