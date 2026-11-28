package main

import (
	"context"
	"log"
	"net/http"
	"os"

	"sis2/internal/domain"
	"sis2/internal/restsvc"
)

func main() {
	svc := domain.NewUrlService()
	if writerDSN := os.Getenv("DATABASE_URL"); writerDSN != "" {
		store, err := domain.NewPostgresStore(
			context.Background(),
			writerDSN,
			os.Getenv("DATABASE_READER_URL"),
		)
		if err != nil {
			log.Fatalf("failed to initialize PostgreSQL: %v", err)
		}
		defer store.Close()
		svc = domain.NewUrlServiceWithStore(store)
	}
	srv := restsvc.NewServer(svc)
	log.Println("REST server listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", srv.Router()))
}
