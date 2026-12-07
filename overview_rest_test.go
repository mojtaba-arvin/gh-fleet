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

func TestOverviewRESTUsesExactActionsTotalCount(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/user/repos":
			if req.Method != http.MethodGet || req.URL.Query().Get("per_page") != "100" {
				t.Fatalf("repository discovery request = %s %s", req.Method, req.URL)
			}
			return overviewResponse(req, http.StatusOK, `[{"full_name":"acme/api","name":"api","html_url":"https://github.com/acme/api","pushed_at":"2026-12-07T10:00:00Z","default_branch":"main"}]`, nil), nil
		case req.URL.Path == "/repos/acme/api/actions/runs":
			if req.URL.Query().Get("status") != "in_progress" || req.URL.Query().Get("per_page") != "1" {
				t.Fatalf("Actions count request must ask for in_progress with a one-item sample: %s", req.URL)
			}
			return overviewResponse(req, http.StatusOK, `{"total_count":23,"workflow_runs":[{"id":1}]}`, nil), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
			return nil, nil
		}
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if len(repos) != 1 || !repos[0].RunningWorkflowCountKnown || repos[0].RunningWorkflowCount != 23 {
		t.Fatalf("Overview count = %+v, want exact total_count 23 (not the one returned sample)", repos)
	}
	if repos[0].PushedAt == "" || repos[0].FullName != "acme/api" {
		t.Fatalf("minimal repository metadata missing: %+v", repos[0])
	}
}

func TestOverviewRESTIsolatesCountFailuresAndPreservesLastGoodValue(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/user/repos" {
			return overviewResponse(req, http.StatusOK, `[
				{"full_name":"acme/a","name":"a","pushed_at":"2026-12-07T10:00:00Z"},
				{"full_name":"acme/b","name":"b","pushed_at":"2026-12-07T09:00:00Z"}
			]`, nil), nil
		}
		if strings.Contains(req.URL.Path, "/acme/a/") {
			return overviewResponse(req, http.StatusServiceUnavailable, "temporary failure", nil), nil
		}
		return overviewResponse(req, http.StatusOK, `{"total_count":4}`, nil), nil
	})
	previous := []repository{{FullName: "acme/a", RunningWorkflowCount: 7, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: time.Now().Add(-time.Hour)}}
	repos, err := client.fetchOverviewRepositories(context.Background(), previous)
	if err != nil {
		t.Fatalf("repository-level count failure must not fail the whole snapshot: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("got %d repositories, want 2", len(repos))
	}
	if !repos[0].RunningWorkflowCountKnown || repos[0].RunningWorkflowCount != 7 || repos[0].RunningWorkflowError == "" {
		t.Fatalf("last good count was not preserved as stale after failure: %+v", repos[0])
	}
	if !repos[1].RunningWorkflowCountKnown || repos[1].RunningWorkflowCount != 4 || repos[1].RunningWorkflowError != "" {
		t.Fatalf("successful repository count was lost due to another failure: %+v", repos[1])
	}
}

func TestOverviewREST304ReusesPreviousExactCount(t *testing.T) {
	var sawValidator atomic.Bool
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/user/repos" {
			return overviewResponse(req, http.StatusOK, `[{"full_name":"acme/api","name":"api"}]`, nil), nil
		}
		if req.Header.Get("If-None-Match") != `"count-v1"` {
			t.Fatalf("Actions request omitted cached ETag: %q", req.Header.Get("If-None-Match"))
		}
		sawValidator.Store(true)
		return overviewResponse(req, http.StatusNotModified, "", nil), nil
	})
	client.etags["overview-actions:acme/api"] = `"count-v1"`
	previous := []repository{{FullName: "acme/api", RunningWorkflowCount: 9, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: time.Now().Add(-time.Minute)}}
	repos, err := client.fetchOverviewRepositories(context.Background(), previous)
	if err != nil {
		t.Fatalf("304 should reuse the cached count: %v", err)
	}
	if !sawValidator.Load() || len(repos) != 1 || repos[0].RunningWorkflowCount != 9 || !repos[0].RunningWorkflowCountKnown {
		t.Fatalf("304 cache reuse failed: %+v", repos)
	}
	if time.Since(repos[0].RunningWorkflowFetchedAt) > time.Second {
		t.Fatalf("304 should refresh validation timestamp: %s", repos[0].RunningWorkflowFetchedAt)
	}
}

func TestOverviewRESTPaginatesRepositoryDiscovery(t *testing.T) {
	var pages, counts atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/user/repos" {
			page := req.URL.Query().Get("page")
			pages.Add(1)
			if page == "1" {
				var b strings.Builder
				b.WriteString("[")
				for i := 0; i < 100; i++ {
					if i > 0 {
						b.WriteString(",")
					}
					fmt.Fprintf(&b, `{"full_name":"acme/r%03d","name":"r%03d"}`, i, i)
				}
				b.WriteString("]")
				return overviewResponse(req, http.StatusOK, b.String(), nil), nil
			}
			return overviewResponse(req, http.StatusOK, `[{"full_name":"acme/last","name":"last"}]`, nil), nil
		}
		counts.Add(1)
		return overviewResponse(req, http.StatusOK, `{"total_count":0}`, nil), nil
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("paginated Overview fetch: %v", err)
	}
	if pages.Load() != 2 || counts.Load() != 101 || len(repos) != 101 {
		t.Fatalf("pages=%d Actions counts=%d repositories=%d; want 2, 101, 101", pages.Load(), counts.Load(), len(repos))
	}
}

func TestOverviewSpaceRefreshUsesRESTSnapshot(t *testing.T) {
	var graphQLRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/graphql" {
			graphQLRequests.Add(1)
			t.Fatalf("Overview refresh must not issue GraphQL: %s", req.URL)
		}
		if req.URL.Path == "/user/repos" {
			return overviewResponse(req, http.StatusOK, `[{"full_name":"acme/api","name":"api"}]`, nil), nil
		}
		if req.URL.Path == "/repos/acme/api/actions/runs" {
			return overviewResponse(req, http.StatusOK, `{"total_count":2}`, nil), nil
		}
		t.Fatalf("unexpected Overview request: %s", req.URL)
		return nil, nil
	})
	m := model{api: client, focus: 0}
	cmds := m.refreshActiveTab(false)
	if len(cmds) != 1 {
		t.Fatalf("Overview refresh returned %d commands, want 1", len(cmds))
	}
	msg, ok := cmds[0]().(overviewMsg)
	if !ok || msg.err != nil || len(msg.repos) != 1 || msg.repos[0].RunningWorkflowCount != 2 {
		t.Fatalf("Overview refresh message = %#v, want one REST snapshot with count 2", msg)
	}
	if graphQLRequests.Load() != 0 {
		t.Fatalf("Overview issued %d GraphQL requests, want 0", graphQLRequests.Load())
	}
}

func TestOverviewRESTPreservesCachedDetailSnapshots(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/user/repos" {
			return overviewResponse(req, http.StatusOK, `[{"full_name":"acme/api","name":"api","html_url":"https://github.com/acme/api","pushed_at":"2026-12-07T10:00:00Z"}]`, nil), nil
		}
		return overviewResponse(req, http.StatusOK, `{"total_count":5}`, nil), nil
	})
	previous := []repository{{
		FullName: "acme/api", Name: "old-name", PRs: 1, Issues: 2,
		PullRequests:              []pullRequestSummary{{Number: 10}},
		Runs:                      []run{{ID: 11, Status: "completed"}},
		Branches:                  []branch{{Name: "feature"}},
		Commits:                   []commitInfo{{SHA: "commit"}},
		RunningWorkflowCount:      3,
		RunningWorkflowCountKnown: true,
	}}
	repos, err := client.fetchOverviewRepositories(context.Background(), previous)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("repositories = %d, want 1", len(repos))
	}
	got := repos[0]
	if got.Name != "api" || got.PushedAt == "" || got.RunningWorkflowCount != 5 {
		t.Fatalf("Overview-owned fields were not refreshed: %+v", got)
	}
	if got.PRs != 1 || got.Issues != 2 || len(got.PullRequests) != 1 || got.PullRequests[0].Number != 10 ||
		len(got.Runs) != 1 || got.Runs[0].ID != 11 || len(got.Branches) != 1 || got.Branches[0].Name != "feature" ||
		len(got.Commits) != 1 || got.Commits[0].SHA != "commit" {
		t.Fatalf("lightweight Overview refresh discarded cached detail data: %+v", got)
	}
}


func TestOverviewRESTBoundsConcurrentActionsRequests(t *testing.T) {
	var active, maximum atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/user/repos" {
			var b strings.Builder
			b.WriteString("[")
			for i := 0; i < 20; i++ {
				if i > 0 {
					b.WriteString(",")
				}
				fmt.Fprintf(&b, `{"full_name":"acme/r%02d","name":"r%02d"}`, i, i)
			}
			b.WriteString("]")
			return overviewResponse(req, http.StatusOK, b.String(), nil), nil
		}
		now := active.Add(1)
		for seen := maximum.Load(); now > seen && !maximum.CompareAndSwap(seen, now); seen = maximum.Load() {
		}
		time.Sleep(10 * time.Millisecond)
		active.Add(-1)
		return overviewResponse(req, http.StatusOK, `{"total_count":0}`, nil), nil
	})
	if _, err := client.fetchOverviewRepositories(context.Background(), nil); err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if got := maximum.Load(); got > overviewActionsConcurrency {
		t.Fatalf("maximum concurrent Actions requests = %d, limit is %d", got, overviewActionsConcurrency)
	}
}
