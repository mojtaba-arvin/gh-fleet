package main

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestRepositoryMetadataQueryExcludesCIAndUsesBoundedPages(t *testing.T) {
	for _, want := range []string{
		"repositories(first:25, after:$after",
		`refs(refPrefix:"refs/heads/", first:10)`,
		"pullRequests(states:OPEN, first:10",
		"object(expression:\"HEAD:.github/workflows\")",
		"rateLimit { cost remaining resetAt }",
	} {
		if !strings.Contains(repoQuery, want) {
			t.Errorf("repository metadata query missing %q", want)
		}
	}
	for _, forbidden := range []string{"checkSuites(", "workflowRun {", "recentHistory:"} {
		if strings.Contains(repoQuery, forbidden) {
			t.Errorf("repository metadata query still loads CI details %q", forbidden)
		}
	}
	ciQuery, err := buildRepositoryCISnapshotQuery([]repository{{FullName: "acme/api", GraphQLID: "gid-api"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"checkSuites(last:5)",
		"refs(refPrefix:\"refs/heads/\", first:10)",
		"recentHistory: history(first:2)",
		"checkSuites(last:2)",
		"workflowRun { databaseId runNumber event url createdAt updatedAt displayTitle }",
	} {
		if !strings.Contains(ciQuery, want) {
			t.Errorf("eligible CI query missing %q", want)
		}
	}
}

func TestGraphQLSnapshotFeedsOverviewAndInFlightAcrossBranchesWithSelectiveCIQuery(t *testing.T) {
	recentAt := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	metadata := fmt.Sprintf(`{"data":{"rateLimit":{"cost":1,"remaining":4000,"resetAt":"2026-12-09T00:00:00Z"},"viewer":{"login":"tester","repositories":{"nodes":[{"id":"gid-api","nameWithOwner":"acme/api","name":"api","url":"https://github.com/acme/api","isPrivate":false,"isFork":false,"stargazerCount":0,"forkCount":0,"pushedAt":%q,"object":{"entries":[{"name":"ci.yml","type":"blob"}]},"defaultBranchRef":{"name":"main","target":{}},"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":2,"nodes":[{"name":"main","target":{"oid":"main-sha","committedDate":%q,"messageHeadline":"main"}},{"name":"feature/login","target":{"oid":"feature-sha","committedDate":%q,"messageHeadline":"feature"}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`, recentAt, recentAt, recentAt)
	ciSnapshot := fmt.Sprintf(`{"data":{"rateLimit":{"cost":2,"remaining":3998,"resetAt":"2026-12-09T00:00:00Z"},"r0":{"nameWithOwner":"acme/api","defaultBranchRef":{"name":"main","target":{"checkSuites":{"totalCount":1,"nodes":[{"status":"IN_PROGRESS","conclusion":null,"createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/api/actions/runs/101","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":101,"runNumber":7,"event":"push","url":"https://github.com/acme/api/actions/runs/101","createdAt":%q,"updatedAt":%q,"displayTitle":"Build main"}}]}}},"refs":{"nodes":[{"name":"main","target":{"recentHistory":{"nodes":[{"checkSuites":{"totalCount":1,"nodes":[{"status":"IN_PROGRESS","conclusion":null,"createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/api/actions/runs/101","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":101,"runNumber":7,"event":"push","url":"https://github.com/acme/api/actions/runs/101","createdAt":%q,"updatedAt":%q,"displayTitle":"Build main"}}]}}]}}},{"name":"feature/login","target":{"recentHistory":{"nodes":[{"checkSuites":{"totalCount":11,"nodes":[{"status":"QUEUED","conclusion":null,"createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/api/actions/runs/202","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":202,"runNumber":3,"event":"pull_request","url":"https://github.com/acme/api/actions/runs/202","createdAt":%q,"updatedAt":%q,"displayTitle":"Test feature"}},{"status":"IN_PROGRESS","conclusion":null,"createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/api/actions/runs/303","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":303,"runNumber":2,"event":"push","url":"https://github.com/acme/api/actions/runs/303","createdAt":%q,"updatedAt":%q,"displayTitle":"Previous feature build"}}]}}]}}}],"pageInfo":{"hasNextPage":false}}}}}`,
		recentAt, recentAt, recentAt, recentAt, recentAt, recentAt, recentAt, recentAt,
		recentAt, recentAt, recentAt, recentAt, recentAt, recentAt, recentAt, recentAt)
	var requests, graphqlRequests, actionsRequests atomic.Int32
	client := &apiClient{
		token: "test",
		http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests.Add(1)
			if req.Method == http.MethodGet {
				actionsRequests.Add(1)
				status := req.URL.Query().Get("status")
				if status != "in_progress" && status != "queued" {
					t.Fatalf("unexpected Actions status request: %s", req.URL)
				}
				count := 2
				if status == "queued" {
					count = 1
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"total_count":%d,"workflow_runs":[{"id":%d,"status":%q}]}`, count, count, status))), Request: req}, nil
			}
			graphqlRequests.Add(1)
			body, _ := io.ReadAll(req.Body)
			var graphQLRequest struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(body, &graphQLRequest); err != nil {
				t.Fatalf("decode GraphQL request: %v", err)
			}
			query := graphQLRequest.Query
			if graphqlRequests.Load() == 1 {
				if strings.Contains(query, "checkSuites") || strings.Contains(query, "workflowRun") {
					t.Fatalf("metadata query unexpectedly loaded CI: %s", query)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(metadata)), Request: req}, nil
			}
			if !strings.Contains(query, "refs(refPrefix:\"refs/heads/\", first:10)") ||
				!strings.Contains(query, "workflowRun { databaseId runNumber event url createdAt updatedAt displayTitle }") {
				t.Fatalf("selective CI query omitted bounded branch run fields: %s", query)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(ciSnapshot)), Request: req}, nil
		})},
		etags: map[string]string{},
	}
	client.resetOverviewActionsBudget(10)
	_, repos, err := client.fetchRepositories(context.Background(), time.Time{}, nil)
	if err != nil {
		t.Fatalf("fetchRepositories: %v", err)
	}
	if requests.Load() != 4 || graphqlRequests.Load() != 2 || actionsRequests.Load() != 2 {
		t.Fatalf("requests=%d GraphQL=%d Actions=%d; want 4, 2, 2 (one summary, one CI batch, two exact counts)", requests.Load(), graphqlRequests.Load(), actionsRequests.Load())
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
		t.Fatalf("Overview running total = %d, want 2", got)
	}
	if got := m.queuedCI(); got != 1 {
		t.Fatalf("Overview waiting total = %d, want 1", got)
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
