package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type checkRunRoundTripper func(*http.Request) (*http.Response, error)

func (f checkRunRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestRepositoryCISnapshotQueryUsesNodeIDsAndSelectsCheckSuiteIDs(t *testing.T) {
	query, err := buildRepositoryCISnapshotQuery([]repository{{FullName: "acme/api", NodeID: "R_kgDOapi"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `node(id:"R_kgDOapi")`) {
		t.Fatalf("query did not use stable repository node ID: %s", query)
	}
	if strings.Count(query, "nodes { id status") != 2 {
		t.Fatalf("both CheckSuite selections must include node IDs: %s", query)
	}
	const raw = `{"nameWithOwner":"acme/api","defaultBranchRef":{"name":"main","target":{"checkSuites":{"totalCount":1,"nodes":[{"id":"CS_node_123","status":"COMPLETED","conclusion":"SUCCESS","createdAt":"2026-12-09T00:00:00Z","updatedAt":"2026-12-09T00:01:00Z","url":"https://github.com/acme/api/runs/123","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":123,"runNumber":1,"event":"push","url":"https://github.com/acme/api/actions/runs/123","createdAt":"2026-12-09T00:00:00Z","updatedAt":"2026-12-09T00:01:00Z","displayTitle":"build"}}]}}}}`
	var snapshot repositoryCISnapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		t.Fatal(err)
	}
	got := applyRepositoryCISnapshot(repository{}, &snapshot, time.Now())
	if len(got.Runs) != 1 || got.Runs[0].CheckSuiteNodeID != "CS_node_123" {
		t.Fatalf("CheckSuite node ID not carried into run: %+v", got.Runs)
	}
}

func TestLoadCacheMigratesLegacyGraphQLIDToNodeID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	legacy := `{"repos":[{"full_name":"acme/api","graphql_id":"R_kgDOlegacy"}]}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	cache := loadCache(path)
	if len(cache.Repos) != 1 {
		t.Fatalf("repositories=%d, want 1", len(cache.Repos))
	}
	if cache.Repos[0].NodeID != "R_kgDOlegacy" || cache.Repos[0].LegacyGraphQLID != "" {
		t.Fatalf("legacy cache not migrated: %+v", cache.Repos[0])
	}
	encoded, err := json.Marshal(cache.Repos[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"node_id":"R_kgDOlegacy"`) || strings.Contains(string(encoded), "graphql_id") {
		t.Fatalf("cache did not serialize only node_id: %s", encoded)
	}
}

func TestFetchCheckSuiteDetailsUsesOneBoundedGraphQLPost(t *testing.T) {
	requests := 0
	transport := checkRunRoundTripper(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.Method != http.MethodPost || req.URL.String() != graphQLURL {
			t.Fatalf("request %s %s, want exact GraphQL POST", req.Method, req.URL)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(payload.Query, "node(id:$id)") || !strings.Contains(payload.Query, "checkRuns(first:10)") || !strings.Contains(payload.Query, "output { title summary }") {
			t.Fatalf("not a bounded CheckSuite detail query: %s", payload.Query)
		}
		if payload.Variables["id"] != "CS_node_123" {
			t.Fatalf("node ID variable=%q", payload.Variables["id"])
		}
		response := `{"data":{"rateLimit":{"cost":2,"remaining":3998,"resetAt":"2026-12-09T00:00:00Z"},"node":{"checkRuns":{"nodes":[{"name":"Build","status":"COMPLETED","conclusion":"SUCCESS","output":{"title":"Build summary","summary":"All packages built."}},{"name":"Tests","status":"COMPLETED","conclusion":"SUCCESS","output":{"title":"Test summary","summary":"120 tests passed."}}],"pageInfo":{"hasNextPage":false}}}}}`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(response)), Request: req}, nil
	})
	client := &apiClient{token: "test-token", http: &http.Client{Transport: transport}, etags: map[string]string{}}
	got, err := client.fetchCheckSuiteDetails(context.Background(), "CS_node_123")
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatalf("GraphQL requests=%d, want one", requests)
	}
	for _, want := range []string{"Build summary", "All packages built.", "Test summary", "120 tests passed."} {
		if !strings.Contains(got, want) {
			t.Fatalf("details omitted %q: %s", want, got)
		}
	}
}

func TestFetchCheckSuiteDetailsPreservesPartialGraphQLData(t *testing.T) {
	transport := checkRunRoundTripper(func(req *http.Request) (*http.Response, error) {
		response := `{"data":{"rateLimit":{"cost":2,"remaining":3998,"resetAt":"2026-12-09T00:00:00Z"},"node":{"checkRuns":{"nodes":[{"name":"Build","status":"COMPLETED","conclusion":"SUCCESS","output":{"title":"Build summary","summary":"Build passed."}}],"pageInfo":{"hasNextPage":true}}}},"errors":[{"message":"one output field is unavailable","path":["node","checkRuns","nodes",1,"output"]}]}`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(response)), Request: req}, nil
	})
	client := &apiClient{token: "test-token", http: &http.Client{Transport: transport}, etags: map[string]string{}}
	got, err := client.fetchCheckSuiteDetails(context.Background(), "CS_node_123")
	if err != nil {
		t.Fatalf("partial data should be retained: %v", err)
	}
	if !strings.Contains(got, "Build passed.") || !strings.Contains(got, "first 10 CheckRuns") || !strings.Contains(got, "Partial GraphQL response") {
		t.Fatalf("partial details not preserved: %s", got)
	}
}
