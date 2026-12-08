package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func overviewTestClient(fn roundTripFunc) *apiClient {
	return &apiClient{
		token: "test",
		http:  &http.Client{Transport: fn},
		etags: map[string]string{},
	}
}

func overviewResponse(req *http.Request, status int, body string, headers http.Header) *http.Response {
	if headers == nil {
		headers = make(http.Header)
	}
	return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

func overviewGraphQLPayload(nodes string, hasNext bool, cursor string) string {
	return fmt.Sprintf(`{"data":{"viewer":{"login":"tester","repositories":{"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":%q}}}}}`, nodes, hasNext, cursor)
}

func overviewRepoNode(name string, issues, prs, branches int) string {
	return fmt.Sprintf(`{"nameWithOwner":%q,"name":%q,"url":%q,"isPrivate":false,"pushedAt":"2026-12-07T10:00:00Z","issues":{"totalCount":%d},"pullRequests":{"totalCount":%d},"refs":{"totalCount":%d}}`,
		"acme/"+name, name, "https://github.com/acme/"+name, issues, prs, branches)
}

func TestOverviewGraphQLAndActionsPopulateEveryDashboardMetric(t *testing.T) {
	var graphQLRequests, actionsRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.String() == graphQLURL:
			graphQLRequests.Add(1)
			body, _ := io.ReadAll(req.Body)
			query := string(body)
			for _, want := range []string{"repositories(first:100", "issues(states:OPEN,first:1)", "pullRequests(states:OPEN,first:1)", "refs(refPrefix:"} {
				if !strings.Contains(query, want) {
					t.Fatalf("minimal Overview GraphQL query missing %q: %s", want, query)
				}
			}
			if strings.Contains(query, "checkSuites") || strings.Contains(query, "history(") || strings.Contains(query, "pullRequests(states:OPEN, first:10") {
				t.Fatalf("Overview GraphQL query includes heavyweight detail fields: %s", query)
			}
			return overviewResponse(req, http.StatusOK, overviewGraphQLPayload(overviewRepoNode("api", 17, 4, 9), false, ""), nil), nil
		case req.URL.Path == "/repos/acme/api/actions/runs":
			actionsRequests.Add(1)
			if req.URL.Query().Get("per_page") != "100" || req.URL.Query().Has("status") {
				t.Fatalf("small-history Actions request = %s; want one unfiltered 100-run sample", req.URL)
			}
			return overviewResponse(req, http.StatusOK, `{"total_count":3,"workflow_runs":[
				{"id":30,"name":"CI","display_title":"latest build","head_branch":"main","status":"completed","conclusion":"failure","created_at":"2026-12-08T05:00:00Z","updated_at":"2026-12-08T05:03:00Z","html_url":"https://github.com/acme/api/actions/runs/30"},
				{"id":29,"name":"CI","status":"in_progress","run_started_at":"`+time.Now().Add(-15*time.Minute).UTC().Format(time.RFC3339)+`","created_at":"2026-12-08T04:00:00Z"},
				{"id":28,"name":"CI","status":"queued","created_at":"2026-12-08T03:00:00Z"}
			]}`, nil), nil
		default:
			t.Fatalf("unexpected Overview request: %s %s", req.Method, req.URL)
			return nil, nil
		}
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if graphQLRequests.Load() != 1 || actionsRequests.Load() != 1 {
		t.Fatalf("requests: GraphQL=%d Actions=%d; want 1 and 1", graphQLRequests.Load(), actionsRequests.Load())
	}
	if len(repos) != 1 {
		t.Fatalf("repositories=%d, want 1", len(repos))
	}
	got := repos[0]
	if got.FullName != "acme/api" || got.Issues != 17 || got.PRs != 4 || got.BranchN != 9 || !got.OverviewCountsKnown {
		t.Fatalf("repository metrics = %+v, want issues=17 PRs=4 branches=9", got)
	}
	if !got.RunningWorkflowCountKnown || got.RunningWorkflowCount != 1 || !got.QueuedWorkflowCountKnown || got.QueuedWorkflowCount != 1 {
		t.Fatalf("sample workflow counters = running:%d queued:%d; want 1 and 1", got.RunningWorkflowCount, got.QueuedWorkflowCount)
	}
	if !got.LatestWorkflowRunKnown || got.LatestWorkflowRun.ID != 30 || got.LatestWorkflowRun.Conclusion != "failure" || got.LatestWorkflowRun.Branch != "main" {
		t.Fatalf("latest workflow run = %+v, want failed run #30 on main", got.LatestWorkflowRun)
	}
}

func TestOverviewUsesExactStatusEndpointsOnlyWhenRunSampleIsTruncated(t *testing.T) {
	var actionsRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == graphQLURL {
			return overviewResponse(req, http.StatusOK, overviewGraphQLPayload(overviewRepoNode("api", 1, 2, 3), false, ""), nil), nil
		}
		actionsRequests.Add(1)
		switch req.URL.Query().Get("status") {
		case "":
			return overviewResponse(req, http.StatusOK, `{"total_count":101,"workflow_runs":[{"id":101,"status":"completed","conclusion":"success","created_at":"2026-12-08T05:00:00Z"}]}`, nil), nil
		case "in_progress":
			return overviewResponse(req, http.StatusOK, `{"total_count":2,"workflow_runs":[{"id":12,"status":"in_progress","run_started_at":"`+time.Now().Add(-15*time.Hour).UTC().Format(time.RFC3339)+`"},{"id":13,"status":"in_progress","run_started_at":"`+time.Now().Add(-15*time.Minute).UTC().Format(time.RFC3339)+`"}]}`, nil), nil
		case "queued":
			return overviewResponse(req, http.StatusOK, `{"total_count":7}`, nil), nil
		default:
			t.Fatalf("unexpected Actions status query: %s", req.URL)
			return nil, nil
		}
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if actionsRequests.Load() != 3 {
		t.Fatalf("Actions requests=%d, want sample + two exact status counts", actionsRequests.Load())
	}
	if repos[0].RunningWorkflowCount != 1 || repos[0].QueuedWorkflowCount != 7 ||
		!repos[0].RunningWorkflowCountKnown || !repos[0].QueuedWorkflowCountKnown {
		t.Fatalf("live running filter was not applied to exact totals: running=%d queued=%d", repos[0].RunningWorkflowCount, repos[0].QueuedWorkflowCount)
	}
}

func TestOverview304ReusesCompleteCachedActionsSnapshot(t *testing.T) {
	var sawValidator atomic.Bool
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == graphQLURL {
			return overviewResponse(req, http.StatusOK, overviewGraphQLPayload(overviewRepoNode("api", 8, 2, 5), false, ""), nil), nil
		}
		if req.URL.Query().Get("status") == "in_progress" {
			return overviewResponse(req, http.StatusOK, `{"total_count":1,"workflow_runs":[{"id":88,"status":"in_progress","run_started_at":"`+time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)+`"}]}`, nil), nil
		}
		if req.Header.Get("If-None-Match") != `"actions-v1"` {
			t.Fatalf("Actions request omitted cached ETag: %q", req.Header.Get("If-None-Match"))
		}
		sawValidator.Store(true)
		return overviewResponse(req, http.StatusNotModified, "", nil), nil
	})
	client.etags["overview-actions-all:acme/api"] = `"actions-v1"`
	oldTime := time.Now().Add(-time.Hour)
	previous := []repository{{
		FullName:             "acme/api",
		RunningWorkflowCount: 9, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: oldTime,
		QueuedWorkflowCount: 4, QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: oldTime,
		LatestWorkflowRun:      run{ID: 77, Status: "completed", Conclusion: "success"},
		LatestWorkflowRunKnown: true, ActionsSampleComplete: true, LatestWorkflowRunFetchedAt: oldTime,
	}}
	repos, err := client.fetchOverviewRepositories(context.Background(), previous)
	if err != nil {
		t.Fatalf("304 should reuse the cached Actions snapshot: %v", err)
	}
	got := repos[0]
	if !sawValidator.Load() || got.RunningWorkflowCount != 1 || got.QueuedWorkflowCount != 4 || got.LatestWorkflowRun.ID != 77 {
		t.Fatalf("304 cache reuse/recount failed: %+v", got)
	}
	if time.Since(got.LatestWorkflowRunFetchedAt) > time.Second || time.Since(got.RunningWorkflowFetchedAt) > time.Second {
		t.Fatal("304 should refresh validation timestamps")
	}
}

func TestOverviewPreservesLastGoodActionsMetricsWhenLatestRequestFails(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == graphQLURL {
			return overviewResponse(req, http.StatusOK, overviewGraphQLPayload(overviewRepoNode("api", 3, 1, 2), false, ""), nil), nil
		}
		return overviewResponse(req, http.StatusServiceUnavailable, "temporary failure", nil), nil
	})
	oldTime := time.Now().Add(-time.Hour)
	previous := []repository{{
		FullName:             "acme/api",
		RunningWorkflowCount: 5, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: oldTime,
		QueuedWorkflowCount: 6, QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: oldTime,
		LatestWorkflowRun:      run{ID: 7, Status: "completed", Conclusion: "failure"},
		LatestWorkflowRunKnown: true, LatestWorkflowRunFetchedAt: oldTime,
	}}
	repos, err := client.fetchOverviewRepositories(context.Background(), previous)
	if err != nil {
		t.Fatalf("per-repository Actions failure must not discard GraphQL metrics: %v", err)
	}
	got := repos[0]
	if got.RunningWorkflowCount != 5 || got.QueuedWorkflowCount != 6 || got.LatestWorkflowRun.ID != 7 {
		t.Fatalf("last-known Actions metrics were lost: %+v", got)
	}
	if got.RunningWorkflowError == "" || got.QueuedWorkflowError == "" || got.LatestWorkflowRunError == "" {
		t.Fatalf("failed refresh was not marked stale/unavailable: %+v", got)
	}
	if got.Issues != 3 || got.PRs != 1 || got.BranchN != 2 || !got.OverviewCountsKnown {
		t.Fatalf("GraphQL metrics should remain independently available: %+v", got)
	}
}

func TestOverviewGraphQLPaginationUsesOneHundredRepositoriesPerRequest(t *testing.T) {
	var graphQLRequests, actionsRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == graphQLURL {
			page := graphQLRequests.Add(1)
			if page == 1 {
				var nodes strings.Builder
				for i := 0; i < 100; i++ {
					if i > 0 {
						nodes.WriteByte(',')
					}
					fmt.Fprintf(&nodes, `{"nameWithOwner":"acme/r%03d","name":"r%03d","issues":{"totalCount":0},"pullRequests":{"totalCount":0},"refs":{"totalCount":0}}`, i, i)
				}
				return overviewResponse(req, http.StatusOK, overviewGraphQLPayload(nodes.String(), true, "cursor-100"), nil), nil
			}
			return overviewResponse(req, http.StatusOK, overviewGraphQLPayload(overviewRepoNode("last", 0, 0, 0), false, ""), nil), nil
		}
		actionsRequests.Add(1)
		return overviewResponse(req, http.StatusOK, `{"total_count":0,"workflow_runs":[]}`, nil), nil
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("paginated Overview fetch: %v", err)
	}
	if graphQLRequests.Load() != 2 || actionsRequests.Load() != 101 || len(repos) != 101 {
		t.Fatalf("GraphQL=%d Actions=%d repos=%d; want 2, 101, 101", graphQLRequests.Load(), actionsRequests.Load(), len(repos))
	}
}

func TestOverviewBoundsConcurrentActionsRequests(t *testing.T) {
	var active, maximum atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == graphQLURL {
			var nodes strings.Builder
			for i := 0; i < 20; i++ {
				if i > 0 {
					nodes.WriteByte(',')
				}
				fmt.Fprintf(&nodes, `{"nameWithOwner":"acme/r%02d","name":"r%02d","issues":{"totalCount":0},"pullRequests":{"totalCount":0},"refs":{"totalCount":0}}`, i, i)
			}
			return overviewResponse(req, http.StatusOK, overviewGraphQLPayload(nodes.String(), false, ""), nil), nil
		}
		now := active.Add(1)
		for seen := maximum.Load(); now > seen && !maximum.CompareAndSwap(seen, now); seen = maximum.Load() {
		}
		time.Sleep(10 * time.Millisecond)
		active.Add(-1)
		return overviewResponse(req, http.StatusOK, `{"total_count":0,"workflow_runs":[]}`, nil), nil
	})
	if _, err := client.fetchOverviewRepositories(context.Background(), nil); err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if got := maximum.Load(); got > overviewActionsConcurrency {
		t.Fatalf("maximum concurrent Actions requests=%d, limit=%d", got, overviewActionsConcurrency)
	}
}

func TestOverviewSpaceRefreshUsesBatchedMetricsSnapshot(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == graphQLURL {
			return overviewResponse(req, http.StatusOK, overviewGraphQLPayload(overviewRepoNode("api", 2, 3, 4), false, ""), nil), nil
		}
		return overviewResponse(req, http.StatusOK, `{"total_count":0,"workflow_runs":[]}`, nil), nil
	})
	m := model{api: client, focus: 0}
	cmds := m.refreshActiveTab(false)
	if len(cmds) != 1 || !m.busyRepos {
		t.Fatalf("Overview refresh must start one snapshot command: cmds=%d busy=%v", len(cmds), m.busyRepos)
	}
	msg, ok := cmds[0]().(overviewMsg)
	if !ok || msg.err != nil || len(msg.repos) != 1 {
		t.Fatalf("Overview refresh message = %#v, want one overviewMsg", msg)
	}
	got := msg.repos[0]
	if got.Issues != 2 || got.PRs != 3 || got.BranchN != 4 || !got.RunningWorkflowCountKnown || !got.QueuedWorkflowCountKnown {
		t.Fatalf("Overview refresh omitted dashboard metrics: %+v", got)
	}
}

func TestOverviewExactRunningCountExcludesRunsOlderThanTwoHours(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("status") != "in_progress" || req.URL.Query().Get("per_page") != "100" {
			t.Fatalf("running count request = %s", req.URL)
		}
		return overviewResponse(req, http.StatusOK, `{"total_count":2,"workflow_runs":[
			{"id":1,"status":"in_progress","run_started_at":"`+time.Now().Add(-15*time.Hour).UTC().Format(time.RFC3339)+`"},
			{"id":2,"status":"in_progress","run_started_at":"`+time.Now().Add(-15*time.Minute).UTC().Format(time.RFC3339)+`"}
		]}`, nil), nil
	})
	got, _, err := client.fetchOverviewStatusCount(context.Background(), "acme/api", "in_progress", 0, false)
	if err != nil {
		t.Fatalf("fetchOverviewStatusCount: %v", err)
	}
	if got != 1 {
		t.Fatalf("live running count = %d, want 1 (exclude 15-hour stale run)", got)
	}
}

func TestAPIRequestStatsTrackSentRequestsAndInflightRequests(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-release
		return overviewResponse(req, http.StatusOK, `{}`, nil), nil
	})
	done := make(chan error, 1)
	go func() {
		resp, err := client.request(context.Background(), http.MethodGet, "https://api.github.com/test", nil, "")
		if err == nil {
			resp.Body.Close()
		}
		done <- err
	}()
	<-started
	total, inFlight := client.apiRequestStats()
	if total != 1 || inFlight != 1 {
		t.Fatalf("during request: total=%d in-flight=%d; want 1 and 1", total, inFlight)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("request: %v", err)
	}
	total, inFlight = client.apiRequestStats()
	if total != 1 || inFlight != 0 {
		t.Fatalf("after request: total=%d in-flight=%d; want 1 and 0", total, inFlight)
	}
}

func TestIsCurrentRunningRequiresFreshStartTime(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name string
		item run
		want bool
	}{
		{name: "recent start despite old update", item: run{Status: "in_progress", StartedAt: now.Add(-20 * time.Minute).UTC().Format(time.RFC3339), UpdatedAt: now.Add(-8 * time.Hour).UTC().Format(time.RFC3339)}, want: true},
		{name: "old start despite recent update", item: run{Status: "in_progress", StartedAt: now.Add(-8 * time.Hour).UTC().Format(time.RFC3339), UpdatedAt: now.UTC().Format(time.RFC3339)}, want: false},
		{name: "missing start", item: run{Status: "in_progress", CreatedAt: now.UTC().Format(time.RFC3339), UpdatedAt: now.UTC().Format(time.RFC3339)}, want: false},
		{name: "future start", item: run{Status: "in_progress", StartedAt: now.Add(time.Minute).UTC().Format(time.RFC3339)}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isCurrentRunning(tt.item, now); got != tt.want {
				t.Fatalf("isCurrentRunning()=%v, want %v", got, tt.want)
			}
		})
	}
}

func TestOverviewWorkflowCountLabelHidesStaleCachedCounts(t *testing.T) {
	now := time.Now()
	if got := overviewWorkflowCountLabel(23, true, now.Add(-6*time.Minute), "", now); got != "?" {
		t.Fatalf("stale cached count label=%q, want ?", got)
	}
	if got := overviewWorkflowCountLabel(23, true, now.Add(-time.Minute), "", now); got != "23" {
		t.Fatalf("fresh count label=%q, want 23", got)
	}
	if got := overviewWorkflowCountLabel(0, true, now.Add(-time.Minute), "", now); got != "-" {
		t.Fatalf("fresh zero label=%q, want -", got)
	}
	if got := overviewWorkflowCountLabel(23, true, now, "GitHub API unavailable", now); got != "ERR" {
		t.Fatalf("failed refresh label=%q, want ERR", got)
	}
}
