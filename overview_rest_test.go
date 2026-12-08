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

func overviewDiscoveryPayload(nodes string, hasNext bool, cursor string) string {
	return fmt.Sprintf(`{"data":{"viewer":{"login":"tester","repositories":{"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":%q}}}}}`, nodes, hasNext, cursor)
}

func overviewDiscoveryNode(name string) string {
	return fmt.Sprintf(`{"id":%q,"nameWithOwner":%q,"name":%q,"url":%q,"isPrivate":false,"pushedAt":"2026-12-07T10:00:00Z","object":{"entries":[{"name":"ci.yml","type":"blob"}]},"defaultBranchRef":{"name":"main"}}`,
		"node-"+name, "acme/"+name, name, "https://github.com/acme/"+name)
}

func overviewBatchPayload(aliasCount, firstIndex int, runningAge time.Duration) string {
	var data strings.Builder
	data.WriteString(`{"data":{`)
	for i := 0; i < aliasCount; i++ {
		if i > 0 {
			data.WriteByte(',')
		}
		now := time.Now().UTC()
		started := now.Add(-runningAge).Format(time.RFC3339)
		updated := now.Add(-time.Minute).Format(time.RFC3339)
		fmt.Fprintf(&data, `"r%d":{"nameWithOwner":"acme/r%03d","issues":{"totalCount":17},"pullRequests":{"totalCount":4},"refs":{"totalCount":9},"defaultBranchRef":{"name":"main","target":{"checkSuites":{"totalCount":2,"nodes":[
			{"status":"IN_PROGRESS","createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/actions/runs/30","branch":{"name":"main"},"workflowRun":{"databaseId":30,"displayTitle":"build","createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/actions/runs/30","workflow":{"name":"CI"}}},
			{"status":"QUEUED","createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/actions/runs/31","branch":{"name":"main"},"workflowRun":{"databaseId":31,"displayTitle":"queued build","createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/actions/runs/31","workflow":{"name":"CI"}}}
		]}}}}`, i, firstIndex+i, started, updated, started, updated, started, updated, started, updated)
	}
	data.WriteString(`}}`)
	return data.String()
}

func TestOverviewDiscoveryIsLightweightAndActionsPollingHasFleetBudget(t *testing.T) {
	t.Setenv("GH_FLEET_GRAPHQL_BATCH_SIZE", "5")
	var discoveryRequests, enrichmentRequests, totalGraphQL atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet {
			status := req.URL.Query().Get("status")
			if status != "in_progress" && status != "queued" {
				t.Fatalf("unexpected Actions status query: %s", req.URL)
			}
			return overviewResponse(req, http.StatusOK, fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":1,"status":%q}]}`, status), nil), nil
		}
		if req.URL.String() != graphQLURL {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
		body, _ := io.ReadAll(req.Body)
		query := string(body)
		totalGraphQL.Add(1)
		if strings.Contains(query, "repositories(first:100") {
			discoveryRequests.Add(1)
			for _, forbidden := range []string{"issues(", "pullRequests(", "refs(", "checkSuites", "history("} {
				if strings.Contains(query, forbidden) {
					t.Fatalf("discovery query is not lightweight; contains %q: %s", forbidden, query)
				}
			}
			var nodes strings.Builder
			for i := 0; i < 12; i++ {
				if i > 0 {
					nodes.WriteByte(',')
				}
				fmt.Fprintf(&nodes, `{"id":"node-r%03d","nameWithOwner":"acme/r%03d","name":"r%03d","url":"https://github.com/acme/r%03d","isPrivate":false,"pushedAt":"2026-12-07T10:00:00Z","object":{"entries":[{"name":"ci.yml","type":"blob"}]},"defaultBranchRef":{"name":"main"}}`, i, i, i, i)
			}
			return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(nodes.String(), false, ""), nil), nil
		}
		enrichmentRequests.Add(1)
		if !strings.Contains(query, "checkSuites(first:5)") || !strings.Contains(query, "pullRequests(states:OPEN, first:1)") {
			t.Fatalf("enrichment query omitted required bounded details: %s", query)
		}
		count := strings.Count(query, "node(id:")
		if count < 1 || count > 5 {
			t.Fatalf("batch contains %d repositories; want 1..5", count)
		}
		return overviewResponse(req, http.StatusOK, overviewBatchPayload(count, int(enrichmentRequests.Load()-1)*5, 15*time.Minute), nil), nil
	})

	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if discoveryRequests.Load() != 1 || enrichmentRequests.Load() != 3 || totalGraphQL.Load() != 4 {
		t.Fatalf("requests: discovery=%d enrichment=%d total=%d; want 1, 3, 4", discoveryRequests.Load(), enrichmentRequests.Load(), totalGraphQL.Load())
	}
	if len(repos) != 12 {
		t.Fatalf("repositories=%d, want 12", len(repos))
	}
	for i, repo := range repos {
		if !repo.OverviewCountsKnown || repo.Issues != 17 || repo.PRs != 4 || repo.BranchN != 9 {
			t.Fatalf("repo %s metrics not enriched: %+v", repo.FullName, repo)
		}
		if repo.OverviewPending {
			t.Fatalf("repo %s remained pending after all batches", repo.FullName)
		}
		if i < 10 {
			if !repo.RunningWorkflowCountKnown || repo.RunningWorkflowCount != 1 || !repo.QueuedWorkflowCountKnown || repo.QueuedWorkflowCount != 1 {
				t.Fatalf("repo %s repository-wide Actions counts = %d/%d; want 1/1 within the ten-repository probe budget", repo.FullName, repo.RunningWorkflowCount, repo.QueuedWorkflowCount)
			}
		} else if repo.RunningWorkflowCountKnown || repo.QueuedWorkflowCountKnown {
			t.Fatalf("repo %s exceeded the fleet Actions probe budget", repo.FullName)
		}
		if !repo.OverviewLatestCheckKnown || repo.OverviewLatestCheck.Name != "CI" || repo.OverviewLatestCheck.Branch != "main" {
			t.Fatalf("repo %s latest default-branch check = %+v", repo.FullName, repo.OverviewLatestCheck)
		}
		if i > 0 && parseTime(repos[i-1].PushedAt).Before(parseTime(repo.PushedAt)) {
			t.Fatal("repositories are not sorted by most recent push")
		}
	}
}

func TestOverviewBatchQueryUsesAliasesAndBoundedCheckSuiteFields(t *testing.T) {
	repos := []repository{
		{FullName: "acme/api", GraphQLID: "gid-api", CIKnown: true, HasCI: true, PushedAt: time.Now().UTC().Format(time.RFC3339)},
		{FullName: "acme/web", GraphQLID: "gid-web", CIKnown: true, HasCI: true, PushedAt: time.Now().UTC().Format(time.RFC3339)},
		{FullName: "acme/worker", GraphQLID: "gid-worker", CIKnown: true, HasCI: true, PushedAt: time.Now().UTC().Format(time.RFC3339)},
	}
	query, err := buildOverviewBatchQuery(repos)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"r0: node(id:\"gid-api\")",
		"r1: node(id:\"gid-web\")",
		"r2: node(id:\"gid-worker\")",
		"issues(states:OPEN, first:1)",
		"pullRequests(states:OPEN, first:1)",
		"refs(refPrefix:\"refs/heads/\", first:1)",
		"checkSuites(first:20)",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch query missing %q: %s", want, query)
		}
	}
	if _, err := buildOverviewBatchQuery(make([]repository, overviewGraphQLBatchSizeMax+1)); err == nil {
		t.Fatal("batch builder accepted more than the maximum repository count")
	}
}

func TestOverviewTruncatedHeadCheckSuiteSampleFallsBackToExactActionsRuns(t *testing.T) {
	headSHA := strings.Repeat("a", 40)
	now := time.Now().UTC()
	started := now.Add(-2 * time.Minute).Format(time.RFC3339)
	queuedAt := now.Add(-5 * time.Minute).Format(time.RFC3339)
	successAt := now.Add(-time.Minute).Format(time.RFC3339)
	skippedAt := now.Format(time.RFC3339)
	var actionsRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			body, _ := io.ReadAll(req.Body)
			if strings.Contains(string(body), "repositories(first:100") {
				return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
			}
			if !strings.Contains(string(body), "oid") {
				t.Fatalf("enrichment query did not request the exact HEAD oid: %s", body)
			}
			return overviewResponse(req, http.StatusOK,
				`{"data":{"r0":{"issues":{"totalCount":1},"pullRequests":{"totalCount":2},"refs":{"totalCount":3},"defaultBranchRef":{"name":"main","target":{"oid":"`+headSHA+`","checkSuites":{"totalCount":21,"nodes":[]}}}}}}`, nil), nil
		}
		actionsRequests.Add(1)
		if req.URL.Query().Get("status") != "" {
			status := req.URL.Query().Get("status")
			count := 2
			if status == "queued" {
				count = 3
			}
			return overviewResponse(req, http.StatusOK, fmt.Sprintf(`{"total_count":%d,"workflow_runs":[{"id":99,"status":%q}]}`, count, status), nil), nil
		}
		if req.URL.Query().Get("head_sha") != headSHA || req.URL.Query().Get("per_page") != "100" || req.URL.Query().Get("page") != "1" {
			t.Fatalf("latest HEAD Actions fallback did not filter the exact HEAD: %s", req.URL.String())
		}
		payload := `{"total_count":4,"workflow_runs":[
			{"id":4,"name":"PR branch sync","head_branch":"main","head_sha":"` + headSHA + `","status":"completed","conclusion":"skipped","event":"issue_comment","created_at":"` + skippedAt + `","updated_at":"` + skippedAt + `","html_url":"https://example.test/4"},
			{"id":3,"name":"CI","head_branch":"main","head_sha":"` + headSHA + `","status":"completed","conclusion":"success","event":"push","created_at":"` + successAt + `","updated_at":"` + successAt + `","html_url":"https://example.test/3"},
			{"id":2,"name":"CI","head_branch":"main","head_sha":"` + headSHA + `","status":"queued","event":"push","created_at":"` + queuedAt + `","updated_at":"` + queuedAt + `","html_url":"https://example.test/2"},
			{"id":1,"name":"CI","head_branch":"main","head_sha":"` + headSHA + `","status":"in_progress","event":"push","created_at":"` + started + `","run_started_at":"` + started + `","updated_at":"` + started + `","html_url":"https://example.test/1"}
		]}`
		return overviewResponse(req, http.StatusOK, payload, nil), nil
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := repos[0]
	if actionsRequests.Load() != 3 {
		t.Fatalf("Actions requests=%d, want two repository-wide counts plus one HEAD fallback", actionsRequests.Load())
	}
	if !got.RunningWorkflowCountKnown || got.RunningWorkflowCount != 2 ||
		!got.QueuedWorkflowCountKnown || got.QueuedWorkflowCount != 3 {
		t.Fatalf("repository-wide Actions counts = %d/%d (known %v/%v), want 2/3",
			got.RunningWorkflowCount, got.QueuedWorkflowCount, got.RunningWorkflowCountKnown, got.QueuedWorkflowCountKnown)
	}
	if !got.OverviewLatestCheckKnown || got.OverviewLatestCheck.ID != 3 ||
		got.OverviewLatestCheck.Conclusion != "success" || got.OverviewLatestCheck.Event != "push" {
		t.Fatalf("latest HEAD CI included a skipped comment-triggered workflow: %+v", got.OverviewLatestCheck)
	}
	if !got.OverviewCountsKnown || got.Issues != 1 || got.PRs != 2 || got.BranchN != 3 {
		t.Fatalf("Actions fallback should preserve repository metrics: %+v", got)
	}
	if got.RunningWorkflowError != "" || got.QueuedWorkflowError != "" || got.OverviewLatestCheckError != "" {
		t.Fatalf("successful overflow fallback retained errors: %+v", got)
	}
}

func TestOverviewActionsFallbackPaginatesOnlyWhenMoreThanOneHundredRuns(t *testing.T) {
	headSHA := strings.Repeat("b", 40)
	var calls atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		page := req.URL.Query().Get("page")
		calls.Add(1)
		var runs strings.Builder
		count := 100
		if page == "2" {
			count = 1
		} else if page != "1" {
			t.Fatalf("unexpected Actions page %q", page)
		}
		for i := 0; i < count; i++ {
			if runs.Len() > 0 {
				runs.WriteByte(',')
			}
			id := i + 1
			if page == "2" {
				id = 101
			}
			fmt.Fprintf(&runs, `{"id":%d,"head_sha":%q,"status":"completed","event":"push"}`, id, headSHA)
		}
		payload := fmt.Sprintf(`{"total_count":101,"workflow_runs":[%s]}`, runs.String())
		return overviewResponse(req, http.StatusOK, payload, nil), nil
	})
	got, err := client.fetchOverviewHeadActions(context.Background(), "acme/api", headSHA)
	if err != nil {
		t.Fatalf("fetchOverviewHeadActions: %v", err)
	}
	if len(got) != 101 || calls.Load() != 2 {
		t.Fatalf("runs=%d requests=%d, want 101 runs across 2 pages", len(got), calls.Load())
	}
}

func TestOverviewSummaryDoesNotPresentUnknownAsAnExactZero(t *testing.T) {
	if got := overviewTotalLabel(0, 1); got != "?" {
		t.Fatalf("partial zero label=%q, want ?", got)
	}
	if got := overviewTotalLabel(4, 1); got != "≥4" {
		t.Fatalf("partial positive label=%q, want ≥4", got)
	}
}

func TestOverviewDiscoveryAndBatchCommandsStreamSeparateMessages(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet {
			return overviewResponse(req, http.StatusOK, `{"total_count":0,"workflow_runs":[]}`, nil), nil
		}
		body, _ := io.ReadAll(req.Body)
		if strings.Contains(string(body), "repositories(first:100") {
			return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
		}
		return overviewResponse(req, http.StatusOK, overviewBatchPayload(1, 0, time.Minute), nil), nil
	})
	discovery, ok := fetchOverviewCmd(client, "tester", nil)().(overviewMsg)
	if !ok || discovery.err != nil || len(discovery.repos) != 1 || !discovery.repos[0].OverviewPending {
		t.Fatalf("discovery message = %#v; want one pending repository", discovery)
	}
	batch, ok := fetchOverviewBatchCmd(client, discovery.repos)().(overviewBatchMsg)
	if !ok || batch.err != nil || len(batch.repos) != 1 || batch.repos[0].OverviewPending {
		t.Fatalf("batch message = %#v; want one completed repository", batch)
	}
}

func TestOverviewBatchSizeEnvironmentIsBounded(t *testing.T) {
	tests := []struct {
		value string
		want  int
	}{
		{value: "", want: overviewGraphQLBatchSizeDefault},
		{value: "3", want: 3},
		{value: "1", want: 1},
		{value: "100", want: overviewGraphQLBatchSizeMax},
		{value: "bad", want: overviewGraphQLBatchSizeDefault},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("GH_FLEET_GRAPHQL_BATCH_SIZE", tt.value)
			if got := overviewGraphQLBatchSize(); got != tt.want {
				t.Fatalf("batch size=%d, want %d", got, tt.want)
			}
		})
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

func TestOverviewSpinnerCyclesAcrossFrames(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		seen[overviewSpinner(i)] = true
	}
	if len(seen) != 4 {
		t.Fatalf("spinner frames=%v; want four distinct frames", seen)
	}
}

func TestOverviewUpdateStreamsDiscoveryAndSchedulesBoundedBatches(t *testing.T) {
	t.Setenv("GH_FLEET_GRAPHQL_BATCH_SIZE", "5")
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		return overviewResponse(req, http.StatusOK, `{}`, nil), nil
	})
	repos := make([]repository, 12)
	for i := range repos {
		repos[i] = repository{FullName: fmt.Sprintf("acme/r%02d", i), OverviewPending: true}
	}
	m := model{api: client, busyRepos: true}
	updated, cmd := m.Update(overviewMsg{login: "tester", repos: repos})
	got := updated.(model)
	if cmd == nil || !got.overviewLoading || !got.busyRepos {
		t.Fatalf("discovery update did not keep Overview loading: cmd=%v loading=%v busy=%v", cmd != nil, got.overviewLoading, got.busyRepos)
	}
	if got.overviewBatchInFlight != overviewBatchConcurrency || got.overviewBatchTotal != 12 || len(got.overviewPending) != 2 {
		t.Fatalf("batch scheduler state: in-flight=%d pending=%d total=%d", got.overviewBatchInFlight, len(got.overviewPending), got.overviewBatchTotal)
	}
}

func TestOverviewBatchCompletionUpdatesRowsBeforeAllBatchesFinish(t *testing.T) {
	t.Setenv("GH_FLEET_GRAPHQL_BATCH_SIZE", "5")
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		return overviewResponse(req, http.StatusOK, `{}`, nil), nil
	})
	requested := make([]repository, 5)
	for i := range requested {
		requested[i] = repository{FullName: fmt.Sprintf("acme/r%02d", i), OverviewPending: true}
	}
	m := model{
		api: client, repos: append([]repository(nil), requested...), busyRepos: true,
		overviewPending: make([]repository, 7), overviewBatchInFlight: 1,
		overviewBatchSize: 5, overviewBatchTotal: 12, overviewLoading: true,
	}
	for i := range m.overviewPending {
		m.overviewPending[i] = repository{FullName: fmt.Sprintf("acme/p%02d", i), OverviewPending: true}
	}
	completed := make([]repository, len(requested))
	for i, repo := range requested {
		detail := &overviewRepoDetail{}
		detail.Default = nil
		completed[i] = applyOverviewDetail(repo, detail, time.Now())
	}
	updated, cmd := m.Update(overviewBatchMsg{requested: requested, repos: completed})
	got := updated.(model)
	if cmd == nil || !got.repos[0].OverviewCountsKnown || got.repos[0].OverviewPending {
		t.Fatalf("first batch was not applied while later repositories remained: cmd=%v repo=%+v", cmd != nil, got.repos[0])
	}
	if !got.overviewLoading || !got.busyRepos || got.overviewBatchDone != 5 {
		t.Fatalf("progress state after first batch: loading=%v busy=%v done=%d", got.overviewLoading, got.busyRepos, got.overviewBatchDone)
	}
}

func TestPendingOverviewRowsUseStaticOrAnimatedPlaceholdersAsConfigured(t *testing.T) {
	repo := &repository{OverviewPending: true}
	sr, sq, sl, si, sb, sp := overviewRowMetrics(repo, time.Now(), 0, false)
	for _, value := range []string{sr, sq, sl, si, sb, sp} {
		if value != "..." {
			t.Fatalf("motion-disabled placeholder=%q, want ...", value)
		}
	}
	ar, aq, al, _, _, _ := overviewRowMetrics(repo, time.Now(), 0, true)
	if ar != "|" || aq != "|" || al != "|" {
		t.Fatalf("animated placeholders = %q/%q/%q; want spinner frame", ar, aq, al)
	}
}

func TestOverviewActionsFallbackFailureIsMarkedAsAnActualError(t *testing.T) {
	got := markOverviewActionsFallbackError(repository{}, fmt.Errorf("HTTP 403: Actions access denied"))
	if got.RunningWorkflowCountKnown || got.QueuedWorkflowCountKnown || got.OverviewLatestCheckKnown {
		t.Fatalf("failed fallback was marked as known: %+v", got)
	}
	if !strings.Contains(got.RunningWorkflowError, "HTTP 403") ||
		!strings.Contains(got.QueuedWorkflowError, "HTTP 403") ||
		!strings.Contains(got.OverviewLatestCheckError, "HTTP 403") {
		t.Fatalf("actual API failure was not exposed as ERR evidence: %+v", got)
	}
}

func TestOverviewWorkflowStatusErrorsDoNotEraseOtherStatusCounts(t *testing.T) {
	now := time.Now().UTC()
	repo := repository{}
	repo = applyOverviewWorkflowStatusCount(repo, "queued", 3, now)
	repo = markOverviewWorkflowStatusCountError(repo, "running", fmt.Errorf("HTTP 403: Actions access denied"))
	if repo.RunningWorkflowCountKnown || !strings.Contains(repo.RunningWorkflowError, "HTTP 403") {
		t.Fatalf("running status error was not retained: %+v", repo)
	}
	if !repo.QueuedWorkflowCountKnown || repo.QueuedWorkflowCount != 3 || repo.QueuedWorkflowError != "" {
		t.Fatalf("queued count was erased by unrelated running error: %+v", repo)
	}

	repo = applyOverviewWorkflowStatusCount(repo, "running", 5, now)
	if !repo.RunningWorkflowCountKnown || repo.RunningWorkflowCount != 5 || repo.RunningWorkflowError != "" {
		t.Fatalf("successful running refresh did not clear its own error: %+v", repo)
	}
	if !repo.QueuedWorkflowCountKnown || repo.QueuedWorkflowCount != 3 {
		t.Fatalf("running refresh changed queued count: %+v", repo)
	}
}

func TestOverviewGraphQLBatchTimeoutFallsBackToIndependentActionsRESTCounts(t *testing.T) {
	headSHA := strings.Repeat("c", 40)
	var discovery, actions atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			body, _ := io.ReadAll(req.Body)
			if strings.Contains(string(body), "repositories(first:100") {
				discovery.Add(1)
				return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
			}
			return nil, fmt.Errorf("Post %s: context deadline exceeded", graphQLURL)
		}
		switch {
		case strings.Contains(req.URL.Path, "/issues"):
			h := http.Header{"Link": []string{`<https://api.github.com/repos/acme/api/issues?state=open&per_page=1&page=7>; rel="last"`}}
			return overviewResponse(req, http.StatusOK, `[{"id":1}]`, h), nil
		case strings.Contains(req.URL.Path, "/pulls"):
			h := http.Header{"Link": []string{`<https://api.github.com/repos/acme/api/pulls?state=open&per_page=1&page=3>; rel="last"`}}
			return overviewResponse(req, http.StatusOK, `[{"id":2}]`, h), nil
		case strings.Contains(req.URL.Path, "/branches"):
			h := http.Header{"Link": []string{`<https://api.github.com/repos/acme/api/branches?per_page=1&page=5>; rel="last"`}}
			return overviewResponse(req, http.StatusOK, `[{"name":"main"}]`, h), nil
		case strings.Contains(req.URL.Path, "/commits/main"):
			return overviewResponse(req, http.StatusOK, fmt.Sprintf(`{"sha":%q}`, headSHA), nil), nil
		case strings.Contains(req.URL.Path, "/actions/runs") && req.URL.Query().Get("head_sha") != "":
			actions.Add(1)
			payload := fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":20,"name":"CI","head_sha":%q,"head_branch":"main","status":"completed","conclusion":"success","event":"push","created_at":"2026-12-08T10:00:00Z","updated_at":"2026-12-08T10:01:00Z","html_url":"https://example.test/20"}]}`, headSHA)
			return overviewResponse(req, http.StatusOK, payload, nil), nil
		case req.URL.Query().Get("status") == "in_progress":
			return overviewResponse(req, http.StatusOK, `{"total_count":4,"workflow_runs":[{"id":10,"status":"in_progress"}]}`, nil), nil
		case req.URL.Query().Get("status") == "queued":
			return overviewResponse(req, http.StatusOK, `{"total_count":2,"workflow_runs":[{"id":11,"status":"queued"}]}`, nil), nil
		default:
			t.Fatalf("unexpected REST request after GraphQL timeout: %s", req.URL)
			return nil, fmt.Errorf("unexpected request")
		}
	})

	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if discovery.Load() != 1 || actions.Load() != 1 {
		t.Fatalf("requests: discovery=%d HEAD Actions=%d; want 1 and 1", discovery.Load(), actions.Load())
	}
	if len(repos) != 1 {
		t.Fatalf("repositories=%d, want 1", len(repos))
	}
	got := repos[0]
	if got.OverviewPending {
		t.Fatal("repository remained pending after REST fallback")
	}
	if !got.RunningWorkflowCountKnown || got.RunningWorkflowCount != 4 {
		t.Fatalf("running count = %d known=%v; want 4 and known", got.RunningWorkflowCount, got.RunningWorkflowCountKnown)
	}
	if !got.QueuedWorkflowCountKnown || got.QueuedWorkflowCount != 2 {
		t.Fatalf("queued count = %d known=%v; want 2 and known", got.QueuedWorkflowCount, got.QueuedWorkflowCountKnown)
	}
	if !got.OverviewCountsKnown || got.Issues != 4 || got.PRs != 3 || got.BranchN != 5 {
		t.Fatalf("REST issue/PR/branch metrics not recovered: %+v", got)
	}
	if !got.OverviewLatestCheckKnown || got.OverviewLatestCheck.ID != 20 || got.OverviewLatestCheck.Conclusion != "success" {
		t.Fatalf("REST exact-HEAD CI fallback not recovered: %+v", got)
	}
	if got.OverviewCountsError != "" || got.OverviewLatestCheckError != "" ||
		got.RunningWorkflowError != "" || got.QueuedWorkflowError != "" {
		t.Fatalf("successful REST fallback retained errors: %+v", got)
	}
}

func TestOverviewDiscoveryTimeoutFallsBackToRESTAndHydratesRepository(t *testing.T) {
	headSHA := strings.Repeat("d", 40)
	var graphqlCalls, restDiscoveryCalls atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			graphqlCalls.Add(1)
			return nil, fmt.Errorf("Post %s: context deadline exceeded", graphQLURL)
		}
		switch {
		case req.URL.Path == "/user/repos":
			restDiscoveryCalls.Add(1)
			payload := `[{"full_name":"acme/api","name":"api","html_url":"https://github.com/acme/api","private":false,"pushed_at":"2026-12-08T10:00:00Z","default_branch":"main"}]`
			return overviewResponse(req, http.StatusOK, payload, nil), nil
		case strings.HasSuffix(req.URL.Path, "/issues"):
			h := http.Header{"Link": []string{`<https://api.github.com/repos/acme/api/issues?state=open&per_page=1&page=6>; rel="last"`}}
			return overviewResponse(req, http.StatusOK, `[{"id":1}]`, h), nil
		case strings.HasSuffix(req.URL.Path, "/pulls"):
			h := http.Header{"Link": []string{`<https://api.github.com/repos/acme/api/pulls?state=open&per_page=1&page=2>; rel="last"`}}
			return overviewResponse(req, http.StatusOK, `[{"id":2}]`, h), nil
		case strings.HasSuffix(req.URL.Path, "/branches"):
			h := http.Header{"Link": []string{`<https://api.github.com/repos/acme/api/branches?per_page=1&page=4>; rel="last"`}}
			return overviewResponse(req, http.StatusOK, `[{"name":"main"}]`, h), nil
		case strings.HasSuffix(req.URL.Path, "/commits/main"):
			return overviewResponse(req, http.StatusOK, fmt.Sprintf(`{"sha":%q}`, headSHA), nil), nil
		case req.URL.Query().Get("head_sha") == headSHA:
			return overviewResponse(req, http.StatusOK,
				fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":30,"head_sha":%q,"status":"completed","conclusion":"success","event":"push","created_at":"2026-12-08T10:00:00Z","updated_at":"2026-12-08T10:01:00Z"}]}`, headSHA), nil), nil
		case req.URL.Query().Get("status") == "in_progress":
			return overviewResponse(req, http.StatusOK, `{"total_count":3,"workflow_runs":[{"id":31,"status":"in_progress"}]}`, nil), nil
		case req.URL.Query().Get("status") == "queued":
			return overviewResponse(req, http.StatusOK, `{"total_count":1,"workflow_runs":[{"id":32,"status":"queued"}]}`, nil), nil
		default:
			t.Fatalf("unexpected REST request: %s", req.URL)
			return nil, fmt.Errorf("unexpected request")
		}
	})

	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if graphqlCalls.Load() != 1 || restDiscoveryCalls.Load() != 1 {
		t.Fatalf("discovery requests: GraphQL=%d REST=%d; want 1 each", graphqlCalls.Load(), restDiscoveryCalls.Load())
	}
	if len(repos) != 1 {
		t.Fatalf("repositories=%d, want 1", len(repos))
	}
	got := repos[0]
	if got.FullName != "acme/api" || got.Default != "main" || got.OverviewPending {
		t.Fatalf("REST-discovered repository was not hydrated: %+v", got)
	}
	if !got.OverviewCountsKnown || got.Issues != 4 || got.PRs != 2 || got.BranchN != 4 {
		t.Fatalf("repository metrics = issues:%d PRs:%d branches:%d known:%v",
			got.Issues, got.PRs, got.BranchN, got.OverviewCountsKnown)
	}
	if !got.RunningWorkflowCountKnown || got.RunningWorkflowCount != 3 ||
		!got.QueuedWorkflowCountKnown || got.QueuedWorkflowCount != 1 {
		t.Fatalf("Actions counts = %d/%d known=%v/%v", got.RunningWorkflowCount,
			got.QueuedWorkflowCount, got.RunningWorkflowCountKnown, got.QueuedWorkflowCountKnown)
	}
	if !got.OverviewLatestCheckKnown || got.OverviewLatestCheck.Conclusion != "success" {
		t.Fatalf("default-branch HEAD CI not recovered: %+v", got.OverviewLatestCheck)
	}
}
