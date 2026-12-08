package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOverviewCountsRecentQueuedRunsButNotStaleCheckSuites(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 0, 0, 0, time.FixedZone("UTC+4", 4*60*60))
	recent := run{Status: "queued", CreatedAt: now.Add(-3 * time.Minute).Format(time.RFC3339)}
	stale := run{Status: "queued", CreatedAt: now.Add(-45 * time.Minute).Format(time.RFC3339)}

	if !isCurrentQueued(recent, now) {
		t.Fatal("recent queued workflow should count as waiting")
	}
	if isCurrentQueued(stale, now) {
		t.Fatal("stale queued check suite must not count as current waiting")
	}
	staleForState := run{Status: "queued", CreatedAt: time.Now().Add(-45 * time.Minute).Format(time.RFC3339)}
	recentForState := run{Status: "queued", CreatedAt: time.Now().Add(-3 * time.Minute).Format(time.RFC3339)}
	if got := repoCIState(repository{CIKnown: true, Runs: []run{staleForState}}); got != "STALE QUEUED" {
		t.Fatalf("stale queue state = %q, want STALE QUEUED", got)
	}
	if got := repoCIState(repository{CIKnown: true, Runs: []run{recentForState}}); got != "1 WAITING" {
		t.Fatalf("current queue state = %q, want 1 WAITING", got)
	}
	model := model{repos: []repository{{Runs: []run{recentForState, staleForState}}}}
	if got := model.queuedCI(); got != 1 {
		t.Fatalf("Overview queued total = %d, want 1 current queued workflow", got)
	}
}

func TestOverviewGraphQLUsesBoundedAllBranchHistoryAndRealWorkflowRuns(t *testing.T) {
	for _, want := range []string{
		"repositories(first:10, after:$after",
		`refs(refPrefix:"refs/heads/", first:20)`,
		"recentHistory: history(first:2)",
		"checkSuites(last:5) { totalCount",
		"checkSuites(last:10) { totalCount",
		"history(first:50,since:$baseline)",
		"workflowRun { databaseId runNumber event url createdAt updatedAt displayTitle }",
		"app { name slug }",
	} {
		if !strings.Contains(repoQuery, want) {
			t.Errorf("repository GraphQL query missing %q", want)
		}
	}
	if !strings.Contains(repoQuery, "refs(refPrefix:\"refs/heads/\", first:20)") {
		t.Fatal("repository GraphQL query does not load branch refs for commit counting")
	}
}

func TestGraphQLSnapshotFeedsOverviewAndInFlightAcrossBranchesWithoutRESTFanout(t *testing.T) {
	payload := `{"data":{"viewer":{"login":"tester","repositories":{"nodes":[{"nameWithOwner":"acme/api","name":"api","url":"https://github.com/acme/api","pushedAt":"2026-12-06T10:00:00Z","defaultBranchRef":{"name":"main","target":{"checkSuites":{"nodes":[{"status":"IN_PROGRESS","conclusion":null,"createdAt":"2026-12-06T10:00:00Z","updatedAt":"2026-12-06T10:01:00Z","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":101,"runNumber":7,"event":"push","url":"https://github.com/acme/api/actions/runs/101","createdAt":"2026-12-06T10:00:00Z","updatedAt":"2026-12-06T10:01:00Z","displayTitle":"Build main"}}],"totalCount":1}}},"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":2,"nodes":[{"name":"main","target":{"oid":"main-sha","committedDate":"2026-12-06T10:00:00Z","messageHeadline":"main","recentHistory":{"nodes":[{"oid":"main-sha","committedDate":"2026-12-06T10:00:00Z","checkSuites":{"nodes":[{"status":"IN_PROGRESS","conclusion":null,"createdAt":"2026-12-06T10:00:00Z","updatedAt":"2026-12-06T10:01:00Z","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":101,"runNumber":7,"event":"push","url":"https://github.com/acme/api/actions/runs/101","createdAt":"2026-12-06T10:00:00Z","updatedAt":"2026-12-06T10:01:00Z","displayTitle":"Build main"}}],"totalCount":1}}]}}},{"name":"feature/login","target":{"oid":"feature-sha","committedDate":"2026-12-06T10:02:00Z","messageHeadline":"feature","recentHistory":{"nodes":[{"oid":"feature-sha","committedDate":"2026-12-06T10:02:00Z","checkSuites":{"nodes":[{"status":"QUEUED","conclusion":null,"createdAt":"2026-12-06T10:02:00Z","updatedAt":"2026-12-06T10:02:00Z","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":202,"runNumber":3,"event":"pull_request","url":"https://github.com/acme/api/actions/runs/202","createdAt":"2026-12-06T10:02:00Z","updatedAt":"2026-12-06T10:02:00Z","displayTitle":"Test feature"}}],"totalCount":11}},{"oid":"feature-previous-sha","committedDate":"2026-12-06T10:01:00Z","checkSuites":{"nodes":[{"status":"IN_PROGRESS","conclusion":null,"createdAt":"2026-12-06T10:01:00Z","updatedAt":"2026-12-06T10:01:00Z","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":303,"runNumber":2,"event":"push","url":"https://github.com/acme/api/actions/runs/303","createdAt":"2026-12-06T10:01:00Z","updatedAt":"2026-12-06T10:01:00Z","displayTitle":"Previous feature build"}}],"totalCount":1}}]}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	recentAt := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	payload = strings.ReplaceAll(payload, "2026-12-06T10:00:00Z", recentAt)
	payload = strings.ReplaceAll(payload, "2026-12-06T10:01:00Z", recentAt)
	payload = strings.ReplaceAll(payload, "2026-12-06T10:02:00Z", recentAt)
	var requests atomic.Int32
	client := &apiClient{
		token: "test",
		http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests.Add(1)
			if req.Method != http.MethodPost || req.URL.String() != graphQLURL {
				t.Fatalf("CI snapshot made non-GraphQL request: %s %s", req.Method, req.URL)
			}
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), `refs(refPrefix:\"refs/heads/\", first:20)`) || !strings.Contains(string(body), "workflowRun { databaseId runNumber event url createdAt updatedAt displayTitle }") {
				t.Fatalf("GraphQL request omitted branch workflow-run fields: %s", body)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload)), Request: req}, nil
		})},
		etags: map[string]string{},
	}
	_, repos, err := client.fetchRepositories(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("fetchRepositories: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("snapshot made %d requests, want one batched GraphQL request and no per-repository REST fanout", got)
	}
	if len(repos) != 1 || len(repos[0].Runs) != 3 {
		t.Fatalf("deduplicated cross-branch workflow runs = %+v, want exactly 3", repos)
	}
	if !repos[0].CIRunsTruncated {
		t.Fatal("CheckSuite connection with totalCount greater than returned nodes must mark the CI sample partial")
	}
	if repos[0].Runs[0].ID != 101 || repos[0].Runs[0].Branch != "main" || repos[0].Runs[0].Actor.Login != "ci-bot" {
		t.Fatalf("default branch run mapping = %+v", repos[0].Runs[0])
	}
	if repos[0].Runs[1].ID != 202 || repos[0].Runs[1].Branch != "feature/login" || repos[0].Runs[1].Status != "queued" {
		t.Fatalf("feature branch run mapping = %+v", repos[0].Runs[1])
	}
	m := model{repos: repos}
	if got := m.runningCI(); got != 2 {
		t.Fatalf("Overview running count = %d, want 2", got)
	}
	if got := m.queuedCI(); got != 1 {
		t.Fatalf("Overview waiting count = %d, want 1", got)
	}
	items := collectInFlightItems(repos, time.Now())
	if len(items) != 3 {
		t.Fatalf("In Flight / Waiting items = %d, want 3", len(items))
	}
}

func TestRequestDoesNotRetryTransientGatewayFailuresAndOpensCircuitBreaker(t *testing.T) {
	var attempts atomic.Int32
	client := &apiClient{
		token: "test",
		http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return &http.Response{StatusCode: http.StatusBadGateway, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("temporary gateway failure")), Request: req}, nil
		})},
		etags: map[string]string{},
	}
	resp, err := client.request(context.Background(), http.MethodGet, "https://api.github.com/repos/acme/demo", nil, "")
	if err != nil {
		t.Fatalf("first request should return the upstream response: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || attempts.Load() != 1 {
		t.Fatalf("first request status=%d attempts=%d; want 502 and exactly one attempt", resp.StatusCode, attempts.Load())
	}
	_, err = client.request(context.Background(), http.MethodGet, "https://api.github.com/repos/acme/demo", nil, "")
	if err == nil || !strings.Contains(err.Error(), "circuit breaker") {
		t.Fatalf("second request error=%v; want circuit-breaker pause", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("circuit breaker allowed %d HTTP attempts; want exactly one", attempts.Load())
	}
}

func TestFormatTraceBodyTruncatesLargeResponses(t *testing.T) {
	body := strings.Repeat("x", maxTraceBodyBytes+10)
	got := formatTraceBody([]byte(body))
	if !strings.Contains(got, "trace body truncated: 10 bytes omitted") {
		t.Fatalf("large trace body was not marked as truncated")
	}
	if len(got) > maxTraceBodyBytes+100 {
		t.Fatalf("trace body retained too much data: %d bytes", len(got))
	}
}
