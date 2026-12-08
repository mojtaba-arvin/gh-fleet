package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequestPausesAllEndpointsAfterRateLimitExhaustion(t *testing.T) {
	var calls atomic.Int32
	reset := time.Now().Add(90 * time.Second).Unix()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset, 10))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := &apiClient{token: "test", http: server.Client(), etags: map[string]string{}}
	resp, err := client.request(context.Background(), http.MethodGet, server.URL+"/first", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	_, err = client.request(context.Background(), http.MethodGet, server.URL+"/second", nil, "")
	if err == nil || !strings.Contains(err.Error(), "rate limit reached") {
		t.Fatalf("second request error = %v, want rate-limit pause", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("server received %d requests, want exactly 1", got)
	}
}

func TestRequestHonorsRetryAfterForSecondaryRateLimit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	client := &apiClient{token: "test", http: server.Client(), etags: map[string]string{}}
	resp, err := client.request(context.Background(), http.MethodGet, server.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	_, err = client.request(context.Background(), http.MethodGet, server.URL, nil, "")
	if err == nil || !strings.Contains(err.Error(), "rate limit reached") {
		t.Fatalf("second request error = %v, want Retry-After pause", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("server received %d requests, want exactly 1", got)
	}
}

func TestPersistentRequestCountSurvivesReloadAndDoesNotDependOnTraceWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "requests")
	if err := persistRequestCount(path, 41); err != nil {
		t.Fatalf("persist initial count: %v", err)
	}
	if got := loadPersistentRequestCount(path); got != 41 {
		t.Fatalf("reloaded count = %d, want 41", got)
	}
	client := &apiClient{
		token:            "test",
		http:             http.DefaultClient,
		etags:            map[string]string{},
		requestCountPath: path,
		apiRequests:      loadPersistentRequestCount(path),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	resp, err := client.request(context.Background(), http.MethodGet, server.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := loadPersistentRequestCount(path); got != 42 {
		t.Fatalf("persisted count after request = %d, want 42", got)
	}
	restarted := &apiClient{apiRequests: loadPersistentRequestCount(path)}
	total, _ := restarted.apiRequestStats()
	if total != 42 {
		t.Fatalf("restarted total = %d, want 42", total)
	}
}

func TestPersistentRequestCountRejectsCorruptOrNegativeState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests")
	for _, value := range []string{"not-a-number", "-1", ""} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if got := loadPersistentRequestCount(path); got != 0 {
			t.Fatalf("value %q loaded as %d, want 0", value, got)
		}
	}
}

func TestRequestPausesAfterSecondaryRateLimitWithoutRetryAfter(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "4999")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary rate limit."}`))
	}))
	defer server.Close()

	client := &apiClient{token: "test", http: server.Client(), etags: map[string]string{}}
	resp, err := client.request(context.Background(), http.MethodGet, server.URL, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	_, err = client.request(context.Background(), http.MethodGet, server.URL+"/second", nil, "")
	if err == nil || !strings.Contains(err.Error(), "rate limit reached") {
		t.Fatalf("second request error=%v; want secondary-rate-limit cooldown", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("server received %d requests, want exactly one", calls.Load())
	}
}

func TestParseRetryAfterAcceptsSecondsAndHTTPDate(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if got := parseRetryAfter("45", now); !got.Equal(now.Add(45 * time.Second)) {
		t.Fatalf("seconds Retry-After=%v, want %v", got, now.Add(45*time.Second))
	}
	date := now.Add(2 * time.Minute).Format(http.TimeFormat)
	if got := parseRetryAfter(date, now); !got.Equal(now.Add(2 * time.Minute)) {
		t.Fatalf("date Retry-After=%v, want %v", got, now.Add(2*time.Minute))
	}
	if got := parseRetryAfter("invalid", now); !got.IsZero() {
		t.Fatalf("invalid Retry-After=%v, want zero", got)
	}
}

func TestGraphQLBudgetReservePausesBeforeQuotaExhaustion(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := &apiClient{token: "test", http: server.Client(), etags: map[string]string{}}
	reset := time.Now().Add(2 * time.Minute).UTC().Format(time.RFC3339)
	client.observeGraphQLRateLimit(overviewGraphQLRateLimit{Cost: 1, Remaining: 75, ResetAt: reset})
	_, err := client.request(context.Background(), http.MethodGet, server.URL, nil, "")
	if err == nil || !strings.Contains(err.Error(), "rate limit reached") {
		t.Fatalf("request error=%v; want proactive GraphQL quota pause", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("server received %d requests after reserve threshold, want zero", calls.Load())
	}
}

func TestGraphQLRateLimitErrorsOpenCooldown(t *testing.T) {
	client := &apiClient{}
	client.pauseForGraphQLFailure("You have exceeded the GraphQL API rate limit")
	if !client.requestPaused() {
		t.Fatal("GraphQL rate-limit error did not open the shared cooldown")
	}
}

func TestSharedClientCapsConcurrentGitHubRequests(t *testing.T) {
	var current, maximum atomic.Int32
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active := current.Add(1)
		for {
			old := maximum.Load()
			if active <= old || maximum.CompareAndSwap(old, active) {
				break
			}
		}
		started <- struct{}{}
		<-release
		current.Add(-1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := &apiClient{token: "test", http: server.Client(), etags: map[string]string{}}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, err := client.request(context.Background(), http.MethodGet,
				fmt.Sprintf("%s/%d", server.URL, i), nil, "")
			if err == nil {
				resp.Body.Close()
			}
			errs <- err
		}(i)
	}
	for i := 0; i < maxConcurrentGitHubRequests; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("did not admit four concurrent requests")
		}
	}
	select {
	case <-started:
		close(release)
		t.Fatal("shared client admitted more than four concurrent requests")
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := maximum.Load(); got > maxConcurrentGitHubRequests {
		t.Fatalf("maximum concurrency=%d, want <=%d", got, maxConcurrentGitHubRequests)
	}
}
