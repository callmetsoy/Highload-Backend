package restsvc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"sis2/internal/domain"
)

type testCache struct {
	value  domain.CreateUrlOutput
	found  bool
	set    bool
	setTTL time.Duration
}

func (c *testCache) Get(context.Context, string) (domain.CreateUrlOutput, bool, error) {
	return c.value, c.found, nil
}

func (c *testCache) Set(_ context.Context, value domain.CreateUrlOutput, ttl time.Duration) error {
	c.value = value
	c.set = true
	c.setTTL = ttl
	return nil
}

type testPublisher struct {
	codes []string
}

func (p *testPublisher) Enqueue(code string) bool {
	p.codes = append(p.codes, code)
	return true
}

func TestRedirectFallsBackToStoreAndEnqueuesClick(t *testing.T) {
	service := domain.NewUrlService()
	created, err := service.Create(context.Background(), domain.CreateUrlInput{
		LongURL: "https://example.com/destination",
	})
	if err != nil {
		t.Fatal(err)
	}
	cache := &testCache{}
	publisher := &testPublisher{}
	server := NewServer(service, cache, publisher)

	request := httptest.NewRequest(http.MethodGet, "/"+created.ShortCode, nil)
	request.SetPathValue("code", created.ShortCode)
	response := httptest.NewRecorder()
	server.Redirect(response, request)

	if response.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusFound)
	}
	if got := response.Header().Get("Location"); got != "https://example.com/destination" {
		t.Fatalf("Location = %q", got)
	}
	if !cache.set || cache.value.ShortCode != created.ShortCode {
		t.Fatal("resolved URL was not cached")
	}
	if len(publisher.codes) != 1 || publisher.codes[0] != created.ShortCode {
		t.Fatalf("published codes = %v", publisher.codes)
	}
}

func TestRedirectRejectsExpiredCachedURL(t *testing.T) {
	cache := &testCache{
		found: true,
		value: domain.CreateUrlOutput{
			ShortCode: "expired",
			LongURL:   "https://example.com/expired",
			ExpiresAt: timePointer(time.Now().Add(-time.Minute)),
		},
	}
	publisher := &testPublisher{}
	server := NewServer(domain.NewUrlService(), cache, publisher)

	request := httptest.NewRequest(http.MethodGet, "/expired", nil)
	request.SetPathValue("code", "expired")
	response := httptest.NewRecorder()
	server.Redirect(response, request)

	if response.Code != http.StatusGone {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusGone)
	}
	if len(publisher.codes) != 0 {
		t.Fatal("expired redirect was published as a click")
	}
}

func timePointer(value time.Time) *time.Time {
	return &value
}
