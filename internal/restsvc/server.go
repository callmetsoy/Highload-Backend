package restsvc

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"sis2/internal/clickevents"
	"sis2/internal/domain"
	"sis2/internal/urlcache"
)

type Server struct {
	svc       *domain.UrlService
	cache     urlcache.Cache
	publisher clickevents.Enqueuer
	dropped   atomic.Uint64
}

func NewServer(svc *domain.UrlService, cache urlcache.Cache, publisher clickevents.Enqueuer) *Server {
	return &Server{svc: svc, cache: cache, publisher: publisher}
}

type createReq struct {
	LongURL        string     `json:"long_url"`
	CustomAlias    string     `json:"custom_alias"`
	IdempotencyKey string     `json:"idempotency_key"`
	ExpiresAt      *time.Time `json:"expires_at"`
}

type createResp struct {
	ShortURL  string     `json:"short_url"`
	ShortCode string     `json:"short_code"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type statsResp struct {
	ShortCode  string    `json:"short_code"`
	ClickCount int64     `json:"click_count"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (s *Server) CreateURL(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
		return
	}

	if req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now()) {
		http.Error(w, `{"error":"expires_at must be in the future"}`, http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	res, err := s.svc.Create(ctx, domain.CreateUrlInput{
		LongURL:        req.LongURL,
		CustomAlias:    req.CustomAlias,
		IdempotencyKey: req.IdempotencyKey,
		ExpiresAt:      req.ExpiresAt,
	})
	if err != nil {
		if errors.Is(err, domain.ErrInvalidAlias) || errors.Is(err, domain.ErrInvalidURL) {
			http.Error(w, `{"error":"invalid input"}`, http.StatusBadRequest)
			return
		}
		if errors.Is(err, domain.ErrAliasTaken) || errors.Is(err, domain.ErrIdempotencyConflict) {
			http.Error(w, `{"error":"conflict"}`, http.StatusConflict)
			return
		}
		log.Printf("create URL: %v", err)
		http.Error(w, `{"error":"temporarily unavailable"}`, http.StatusServiceUnavailable)
		return
	}

	s.cacheURL(r, res)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(createResp{
		ShortURL:  res.ShortURL,
		ShortCode: res.ShortCode,
		ExpiresAt: res.ExpiresAt,
	})
}

func (s *Server) Redirect(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	var res domain.CreateUrlOutput
	found := false
	if s.cache != nil {
		cached, ok, err := s.cache.Get(r.Context(), code)
		if err != nil {
			log.Printf("URL cache lookup for %q: %v", code, err)
		} else if ok {
			res, found = cached, true
		}
	}
	if !found {
		var err error
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		res, found, err = s.svc.Resolve(ctx, code)
		cancel()
		if err != nil {
			log.Printf("resolve URL %q: %v", code, err)
			http.Error(w, `{"error":"temporarily unavailable"}`, http.StatusServiceUnavailable)
			return
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		s.cacheURL(r, res)
	}
	if res.ExpiresAt != nil && !res.ExpiresAt.After(time.Now()) {
		http.Error(w, "link expired", http.StatusGone)
		return
	}
	if res.LongURL == "" {
		log.Printf("resolved URL %q has an empty destination", code)
		http.Error(w, `{"error":"temporarily unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	if s.publisher == nil || !s.publisher.Enqueue(code) {
		s.dropped.Add(1)
	}
	http.Redirect(w, r, res.LongURL, http.StatusFound)
}

func (s *Server) Stats(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	stats, found, err := s.svc.GetStats(ctx, code)
	if err != nil {
		log.Printf("read URL stats for %q: %v", code, err)
		http.Error(w, `{"error":"temporarily unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(statsResp{
		ShortCode:  stats.ShortCode,
		ClickCount: stats.ClickCount,
		UpdatedAt:  stats.UpdatedAt,
	})
}

func (s *Server) Metrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	_, _ = w.Write([]byte("# HELP click_events_dropped_total Click events not enqueued for Kafka.\n# TYPE click_events_dropped_total counter\n"))
	_, _ = w.Write([]byte("click_events_dropped_total "))
	_, _ = w.Write([]byte(strconv.FormatUint(s.dropped.Load(), 10)))
	_, _ = w.Write([]byte("\n"))
	if publisher, ok := s.publisher.(interface{ Dropped() uint64 }); ok {
		_, _ = w.Write([]byte("# HELP kafka_publish_dropped_total Click events dropped by the asynchronous Kafka publisher.\n# TYPE kafka_publish_dropped_total counter\n"))
		_, _ = w.Write([]byte("kafka_publish_dropped_total "))
		_, _ = w.Write([]byte(strconv.FormatUint(publisher.Dropped(), 10)))
		_, _ = w.Write([]byte("\n"))
	}
}

func (s *Server) Ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := s.svc.Ready(ctx); err != nil {
		log.Printf("readiness check failed: %v", err)
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) cacheURL(r *http.Request, res domain.CreateUrlOutput) {
	if s.cache == nil {
		return
	}
	ttl := time.Hour
	if res.ExpiresAt != nil {
		remaining := time.Until(*res.ExpiresAt)
		if remaining < ttl {
			ttl = remaining
		}
	}
	if err := s.cache.Set(r.Context(), res, ttl); err != nil {
		log.Printf("cache URL %q: %v", res.ShortCode, err)
	}
}

func (s *Server) Router() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/urls", s.CreateURL)
	mux.HandleFunc("GET /api/v1/urls/{code}/stats", s.Stats)
	mux.HandleFunc("GET /{code}", s.Redirect)
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /health/ready", s.Ready)
	mux.HandleFunc("GET /metrics", s.Metrics)
	return mux
}
