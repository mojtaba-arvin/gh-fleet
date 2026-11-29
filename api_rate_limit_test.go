package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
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

	client := &apiClient{token: "test", http: server.Client(), etags: map[string]string{}, cache: map[string][]run{}}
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

	client := &apiClient{token: "test", http: server.Client(), etags: map[string]string{}, cache: map[string][]run{}}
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
