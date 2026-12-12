package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestTraceCapturesCompleteExchangeAndRedactsCredentials(t *testing.T) {
	const requestBody = `{"query":"query { viewer { login } }","variables":{"after":null}}`
	const responseBody = `{"data":{"viewer":{"login":"operator"}},"extensions":{"cost":{"requestedQueryCost":1}}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		if string(body) != requestBody {
			t.Fatalf("request body = %q, want exact payload %q", body, requestBody)
		}
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Fatalf("authorization header was not sent to server")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, responseBody)
	}))
	defer server.Close()

	client := &apiClient{
		token: "test-secret", http: server.Client(),
		etags: map[string]string{},
	}
	resp, err := client.request(context.Background(), http.MethodPost, server.URL, strings.NewReader(requestBody), "")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	gotBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read restored response body: %v", err)
	}
	if string(gotBody) != responseBody {
		t.Fatalf("response body = %q, want %q", gotBody, responseBody)
	}

	entries := client.traceSnapshot()
	if len(entries) != 1 {
		t.Fatalf("trace entries = %d, want 1", len(entries))
	}
	entry := entries[0]
	if !strings.Contains(entry.Request, requestBody) {
		t.Fatalf("trace omitted complete request body: %s", entry.Request)
	}
	if strings.Contains(entry.Request, "test-secret") || !strings.Contains(entry.Request, "Authorization: [REDACTED]") {
		t.Fatalf("trace did not redact authorization: %s", entry.Request)
	}
	if !strings.Contains(entry.Response, responseBody) {
		t.Fatalf("trace omitted complete response body: %s", entry.Response)
	}
	if entry.Status != http.StatusOK {
		t.Fatalf("status = %d, want 200", entry.Status)
	}
}

func TestCommandTraceCapturesStdoutAndStderr(t *testing.T) {
	client := &apiClient{}
	client.appendCommandTrace("gh auth token --hostname github.com", "[REDACTED: authentication token]", "warning output", nil)
	entries := client.traceSnapshot()
	if len(entries) != 1 {
		t.Fatalf("trace entries = %d, want 1", len(entries))
	}
	if entries[0].Request != "gh auth token --hostname github.com" {
		t.Fatalf("command = %q", entries[0].Request)
	}
	if entries[0].Sequence != 1 {
		t.Fatalf("first request sequence = %d, want 1", entries[0].Sequence)
	}
	client.appendCommandTrace("second command", "ok", "", nil)
	if got := client.traceSnapshot()[1].Sequence; got != 2 {
		t.Fatalf("second request sequence = %d, want 2", got)
	}
	if !strings.Contains(entries[0].Response, "[REDACTED: authentication token]") || strings.Contains(entries[0].Response, "ghp_") || !strings.Contains(entries[0].Response, "STDERR:\nwarning output") {
		t.Fatalf("command output not fully captured: %q", entries[0].Response)
	}
}

func TestTracePanelShowsFullExchangeAndSupportsHistory(t *testing.T) {
	client := &apiClient{}
	client.appendTrace(exchangeLog{Kind: "HTTP", Title: "GET /first", Request: "GET /first\n\nrequest-one", Response: "HTTP 200\n\nresponse-one"})
	client.appendTrace(exchangeLog{Kind: "HTTP", Title: "POST /second", Request: "POST /second\n\nrequest-two", Response: "HTTP 201\n\nresponse-two"})
	m := model{api: client, traceSelected: 1}
	view := m.renderTracePanel(120, 8)
	if !strings.Contains(view, "request-one") || !strings.Contains(view, "response-one") {
		t.Fatalf("selected historical exchange missing from panel: %s", view)
	}
}

func TestTraceRetentionAndBodyCapacityAreExpanded(t *testing.T) {
	client := &apiClient{}
	for i := 0; i < 130; i++ {
		client.appendTrace(exchangeLog{Kind: "HTTP", Title: "request"})
	}
	if got := len(client.traceSnapshot()); got != 120 {
		t.Fatalf("retained trace entries = %d, want 120", got)
	}
	body := strings.Repeat("x", 100<<10)
	if got := len(formatTraceBody([]byte(body))); got <= 8<<10 || got > 65<<10 {
		t.Fatalf("formatted trace body length = %d, want expanded 64 KiB limit", got)
	}
	if maxLogBytes != 8<<20 {
		t.Fatalf("max log bytes = %d, want 8 MiB", maxLogBytes)
	}
}
