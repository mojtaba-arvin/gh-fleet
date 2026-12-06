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
	payload := `{"data":{"viewer":{"login":"tester","repositories":{"nodes":[{"nameWithOwner":"acme/api","name":"api","url":"https://github.com/acme/api","pushedAt":"2026-12-01T00:00:00Z","defaultBranchRef":{"name":"main","target":{"checkSuites":{"nodes":[{"status":"IN_PROGRESS","conclusion":null,"createdAt":"2026-12-01T00:00:00Z","updatedAt":"2026-12-01T00:01:00Z","url":"https://github.com/acme/api/runs/9","app":{"name":"CI","slug":"github-actions"},"workflowRun":{"databaseId":9,"runNumber":1,"event":"push","url":"https://github.com/acme/api/actions/runs/9"}}]}}},"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":1,"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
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

func TestOverviewBaselineKeepsRepositorySnapshotWhenOneHistoryFieldFails(t *testing.T) {
	baseline := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	payload := `{"data":{"viewer":{"login":"tester","repositories":{"nodes":[
		{"nameWithOwner":"acme/pushed-feature","name":"pushed-feature","url":"https://github.com/acme/pushed-feature","pushedAt":"2026-12-06T10:30:00Z","defaultBranchRef":{"name":"main","target":{"checkSuites":{"nodes":[]},"history":null}},"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":1,"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}},
		{"nameWithOwner":"acme/default-activity","name":"default-activity","url":"https://github.com/acme/default-activity","pushedAt":"2026-12-06T10:25:00Z","defaultBranchRef":{"name":"main","target":{"checkSuites":{"nodes":[]},"history":{"totalCount":2,"nodes":[{"committedDate":"2026-12-06T10:20:00Z"}]}}},"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":1,"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}
	],"pageInfo":{"hasNextPage":false,"endCursor":""}}}},"errors":[{"message":"history field unavailable for this repository","path":["viewer","repositories","nodes",0,"defaultBranchRef","target","history"]}]} `
	var requests atomic.Int32
	client := &apiClient{
		token: "test",
		http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests.Add(1)
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), `"hasBaseline":true`) || !strings.Contains(string(body), baseline.Format(time.RFC3339)) {
				t.Fatalf("GraphQL request omitted baseline: %s", body)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload)), Request: req}, nil
		})},
		etags: map[string]string{}, cache: map[string][]run{},
	}

	_, repos, err := client.fetchRepositories(context.Background(), baseline)
	if err != nil {
		t.Fatalf("partial history error must not discard repository snapshot: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("made %d requests, want one batched GraphQL request", got)
	}
	if len(repos) != 2 {
		t.Fatalf("got %d repositories, want both repository records", len(repos))
	}
	var failed, good *repository
	for i := range repos {
		switch repos[i].FullName {
		case "acme/pushed-feature":
			failed = &repos[i]
		case "acme/default-activity":
			good = &repos[i]
		}
	}
	if failed == nil || failed.PushedAt == "" || failed.BaselineCountKnown || failed.BaselineError == "" {
		t.Fatalf("failed history repository lost push or error state: %+v", failed)
	}
	if good == nil || !good.BaselineCountKnown || good.BaselineCommitCount != 2 || good.BaselineLastCommitAt != "2026-12-06T10:20:00Z" {
		t.Fatalf("successful history result was damaged by another node's error: %+v", good)
	}
}

func TestOverviewBaselineDoesNotSwallowUnrelatedGraphQLErrors(t *testing.T) {
	_, err := repositoryHistoryErrors([]graphQLError{{Message: "viewer repositories unavailable", Path: []any{"viewer", "repositories"}}})
	if err == nil || !strings.Contains(err.Error(), "viewer repositories unavailable") {
		t.Fatalf("unrelated GraphQL error = %v, want fatal error", err)
	}
}

func TestOverviewBaselineHandlesMissingHistoryAndDefaultBranch(t *testing.T) {
	baseline := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	payload := `{"data":{"viewer":{"login":"tester","repositories":{"nodes":[
		{"nameWithOwner":"acme/empty","name":"empty","url":"https://github.com/acme/empty","pushedAt":"2026-12-06T09:00:00Z","defaultBranchRef":{"name":"main","target":{"checkSuites":{"nodes":[]},"history":{"totalCount":0,"nodes":[]}}},"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}},
		{"nameWithOwner":"acme/no-default","name":"no-default","url":"https://github.com/acme/no-default","pushedAt":"2026-12-06T10:15:00Z","defaultBranchRef":null,"pullRequests":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false}},"issues":{"totalCount":0},"refs":{"totalCount":0,"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}
	],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}} `
	client := &apiClient{
		token: "test",
		http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload)), Request: req}, nil
		})},
		etags: map[string]string{}, cache: map[string][]run{},
	}
	_, repos, err := client.fetchRepositories(context.Background(), baseline)
	if err != nil {
		t.Fatalf("fetchRepositories: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("got %d repos, want 2", len(repos))
	}
	if !repos[0].BaselineCountKnown || repos[0].BaselineCommitCount != 0 {
		t.Fatalf("empty successful history must be a known zero: %+v", repos[0])
	}
	if repos[1].BaselineError != "no default branch" || repos[1].BaselineCountKnown {
		t.Fatalf("missing default branch must be distinct from zero commits: %+v", repos[1])
	}
}
