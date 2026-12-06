package main

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestStartupAndTabNavigationIssueNoGitHubRequests(t *testing.T) {
	var requests atomic.Int32
	client := &apiClient{
		token: "test",
		http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests.Add(1)
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		})},
		etags: map[string]string{},
		cache: map[string][]run{},
	}
	m := newModel(client, filepath.Join(t.TempDir(), "cache.json"))
	m.animationEnabled = false
	m.agentEventsPath = ""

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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestOverviewRepositorySnapshotUsesGraphQLCheckSuiteData(t *testing.T) {
	var requests atomic.Int32
	payload := `{"data":{"viewer":{"login":"tester","repositories":{"nodes":[{"nameWithOwner":"acme/api","name":"api","url":"https://github.com/acme/api","pushedAt":"2026-12-01T00:00:00Z","defaultBranchRef":{"name":"main","target":{"checkSuites":{"nodes":[{"status":"IN_PROGRESS","conclusion":null,"createdAt":"2026-12-01T00:00:00Z","updatedAt":"2026-12-01T00:01:00Z","url":"https://github.com/acme/api/runs/9","app":{"name":"CI"}}]}}},"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":1,"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	client := &apiClient{
		token: "test",
		http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests.Add(1)
			if req.Method != http.MethodPost || req.URL.String() != graphQLURL {
				t.Fatalf("Overview request = %s %s, want GraphQL POST", req.Method, req.URL)
			}
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), "checkSuites(last:20)") {
				t.Fatal("Overview GraphQL request does not query the default-branch CheckSuite")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(payload)),
				Request:    req,
			}, nil
		})},
		etags: map[string]string{},
		cache: map[string][]run{},
	}

	_, repos, err := client.fetchRepositories(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("fetchRepositories: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("Overview made %d GraphQL requests for one repository page, want 1", got)
	}
	if len(repos) != 1 || len(repos[0].Runs) != 1 {
		t.Fatalf("GraphQL CheckSuite was not mapped into repository CI state: %+v", repos)
	}
	if repos[0].Runs[0].Status != "in_progress" || repos[0].Runs[0].Name != "CI" {
		t.Fatalf("mapped CheckSuite = %+v, want in_progress CI", repos[0].Runs[0])
	}
}

func TestOverviewBaselineIsFetchedInTheSameGraphQLRequest(t *testing.T) {
	baseline := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	payload := `{"data":{"viewer":{"login":"tester","repositories":{"nodes":[{"nameWithOwner":"acme/api","name":"api","url":"https://github.com/acme/api","pushedAt":"2026-12-06T10:10:00Z","defaultBranchRef":{"name":"main","target":{"checkSuites":{"nodes":[]},"history":{"totalCount":2,"nodes":[{"committedDate":"2026-12-06T10:08:00Z"}]}}},"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":1,"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	var requests atomic.Int32
	client := &apiClient{
		token: "test",
		http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests.Add(1)
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), `"hasBaseline":true`) || !strings.Contains(string(body), baseline.Format(time.RFC3339)) {
				t.Fatalf("GraphQL request omitted fixed baseline variables: %s", body)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload)), Request: req}, nil
		})},
		etags: map[string]string{},
		cache: map[string][]run{},
	}

	_, repos, err := client.fetchRepositories(context.Background(), baseline)
	if err != nil {
		t.Fatalf("fetchRepositories with baseline: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("baseline Overview made %d requests, want one batched GraphQL request", got)
	}
	if len(repos) != 1 || !repos[0].BaselineCountKnown || repos[0].BaselineCommitCount != 2 || repos[0].BaselineLastCommitAt != "2026-12-06T10:08:00Z" {
		t.Fatalf("baseline result = %+v, want 2 commits and newest timestamp", repos)
	}
}

