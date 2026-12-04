package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestStartupAndTabNavigationIssueNoGitHubRequests(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client := &apiClient{
		token: "test",
		http:  server.Client(),
		etags: map[string]string{},
		cache: map[string][]run{},
	}
	m := newModel(client, filepath.Join(t.TempDir(), "cache.json"))
	m.animationEnabled = false

	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init should retain its local keyboard-capability timeout")
	} else {
		// The only Init command is local timer state; executing it must not
		// contact GitHub or any other server.
		_ = cmd()
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("startup sent %d server requests, want 0", got)
	}

	for _, key := range []tea.KeyPressMsg{
		{Code: tea.KeyTab},
		{Code: tea.KeyTab},
		{Code: tea.KeyTab},
		{Code: tea.KeyTab},
		{Code: tea.KeyLeft},
		{Code: tea.KeyRight},
		{Code: '1', Text: "1"},
		{Code: '2', Text: "2"},
		{Code: '3', Text: "3"},
		{Code: '4', Text: "4"},
	} {
		updated, cmd := m.Update(key)
		m = updated.(model)
		if cmd != nil {
			t.Fatalf("navigation key %q returned a command; tab changes must be local", key.String())
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("startup and tab navigation sent %d server requests, want 0", got)
	}
}
