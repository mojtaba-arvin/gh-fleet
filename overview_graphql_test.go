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
	return overviewDiscoveryNodeAt(name, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339))
}

func overviewDiscoveryNodeAt(name, pushedAt string) string {
	return fmt.Sprintf(`{"id":%q,"nameWithOwner":%q,"name":%q,"url":%q,"isPrivate":false,"pushedAt":%q,"issues":{"totalCount":3},"pullRequests":{"totalCount":2},"refs":{"totalCount":9},"object":{"entries":[{"name":"ci.yml","type":"blob"}]},"defaultBranchRef":{"name":"main"}}`,
		"node-"+name, "acme/"+name, name, "https://github.com/acme/"+name, pushedAt)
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

func overviewBatchPayloadWithoutChecks(aliasCount, firstIndex int) string {
	var data strings.Builder
	data.WriteString(`{"data":{`)
	for i := 0; i < aliasCount; i++ {
		if i > 0 {
			data.WriteByte(',')
		}
		fmt.Fprintf(&data, `"r%d":{"nameWithOwner":"acme/r%03d","issues":{"totalCount":17},"pullRequests":{"totalCount":4},"refs":{"totalCount":9},"defaultBranchRef":{"name":"main"}}`, i, firstIndex+i)
	}
	data.WriteString(`}}`)
	return data.String()
}

func overviewCISnapshotPayload(aliasCount, firstIndex int, truncated bool) string {
	var data strings.Builder
	data.WriteString(`{"data":{`)
	for i := 0; i < aliasCount; i++ {
		if i > 0 {
			data.WriteByte(',')
		}
		now := time.Now().UTC().Format(time.RFC3339)
		total := 2
		if truncated {
			total = 21
		}
		fmt.Fprintf(&data, `"r%d":{"nameWithOwner":"acme/r%03d","defaultBranchRef":{"name":"main","target":{"checkSuites":{"totalCount":%d,"nodes":[
			{"status":"IN_PROGRESS","createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/actions/runs/%d","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":%d,"runNumber":1,"event":"push","url":"https://github.com/acme/actions/runs/%d","createdAt":%q,"updatedAt":%q,"displayTitle":"build"}},
			{"status":"QUEUED","createdAt":%q,"updatedAt":%q,"url":"https://github.com/acme/actions/runs/%d","app":{"name":"GitHub Actions","slug":"github-actions"},"creator":{"login":"ci-bot"},"workflowRun":{"databaseId":%d,"runNumber":2,"event":"push","url":"https://github.com/acme/actions/runs/%d","createdAt":%q,"updatedAt":%q,"displayTitle":"queued build"}}
		]}}},"refs":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`, i, firstIndex+i, total, now, now, firstIndex+i+100, firstIndex+i+100, firstIndex+i+100, now, now, now, now, firstIndex+i+200, firstIndex+i+200, firstIndex+i+200, now, now)
	}
	data.WriteString(`}}`)
	return data.String()
}

func overviewRunListPayload(status string) string {
	switch status {
	case "in_progress":
		return `{"total_count":1,"workflow_runs":[{"id":123}]}`
	case "queued":
		return `{"total_count":1,"workflow_runs":[{"id":124}]}`
	case "waiting":
		return `{"total_count":1,"workflow_runs":[{"id":125}]}`
	default:
		return `{"total_count":0,"workflow_runs":[]}`
	}
}

func overviewJobsPayload(runID string) string {
	if runID == "123" {
		return `{"total_count":3,"jobs":[{"status":"in_progress"},{"status":"queued"},{"status":"completed"}]}`
	}
	if runID == "124" {
		return `{"total_count":3,"jobs":[{"status":"in_progress"},{"status":"queued"},{"status":"queued"}]}`
	}
	return `{"total_count":1,"jobs":[{"status":"waiting"}]}`
}

func TestOverviewDiscoveryIsLightweightAndActionsPollingHasFleetBudget(t *testing.T) {
	t.Setenv("GH_FLEET_GRAPHQL_BATCH_SIZE", "5")
	var discoveryRequests, runListRequests, jobRequests atomic.Int32
	statusRequests := map[string]*atomic.Int32{"in_progress": new(atomic.Int32), "queued": new(atomic.Int32), "waiting": new(atomic.Int32), "completed": new(atomic.Int32)}
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost && req.URL.String() == graphQLURL {
			discoveryRequests.Add(1)
			body, _ := io.ReadAll(req.Body)
			query := string(body)
			if !strings.Contains(query, `issues(states:OPEN) { totalCount }`) ||
				!strings.Contains(query, `pullRequests(states:OPEN) { totalCount }`) ||
				!strings.Contains(query, `refs(refPrefix:\"refs/heads/\", first:1) { totalCount }`) {
				t.Fatalf("discovery query is missing open issue, PR, or branch counts: %s", query)
			}
			for _, forbidden := range []string{"checkSuites", "history("} {
				if strings.Contains(query, forbidden) {
					t.Fatalf("discovery query contains %q: %s", forbidden, query)
				}
			}
			var nodes strings.Builder
			pushedAt := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
			for i := 0; i < 12; i++ {
				if i > 0 {
					nodes.WriteByte(',')
				}
				fmt.Fprintf(&nodes, `{"id":"node-r%03d","nameWithOwner":"acme/r%03d","name":"r%03d","url":"https://github.com/acme/r%03d","isPrivate":false,"pushedAt":%q,"issues":{"totalCount":3},"pullRequests":{"totalCount":2},"refs":{"totalCount":9},"object":{"entries":[{"name":"ci.yml","type":"blob"}]},"defaultBranchRef":{"name":"main"}}`, i, i, i, i, pushedAt)
			}
			return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(nodes.String(), false, ""), nil), nil
		}
		if req.Method != http.MethodGet {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		if len(parts) == 5 && parts[3] == "actions" && parts[4] == "runs" {
			runListRequests.Add(1)
			status := req.URL.Query().Get("status")
			counter, ok := statusRequests[status]
			if !ok || req.URL.Query().Get("per_page") != "100" || req.URL.Query().Get("page") != "1" {
				t.Fatalf("unexpected workflow-run query: %s", req.URL)
			}
			if status == "completed" && req.URL.Query().Get("branch") != "main" {
				t.Fatalf("completed-run query must be scoped to the default branch: %s", req.URL)
			}
			counter.Add(1)
			return overviewResponse(req, http.StatusOK, overviewRunListPayload(status), nil), nil
		}
		if len(parts) == 7 && parts[6] == "jobs" {
			jobRequests.Add(1)
			if req.URL.Query().Get("filter") != "latest" || req.URL.Query().Get("per_page") != "100" || req.URL.Query().Get("page") != "1" {
				t.Fatalf("unexpected workflow-job query: %s", req.URL)
			}
			return overviewResponse(req, http.StatusOK, overviewJobsPayload(parts[5]), nil), nil
		}
		t.Fatalf("unexpected Actions endpoint: %s", req.URL)
		return nil, fmt.Errorf("unexpected request")
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if discoveryRequests.Load() != 1 || runListRequests.Load() != 48 || jobRequests.Load() != 36 {
		t.Fatalf("requests: discovery=%d run-lists=%d jobs=%d; want 1,48,36", discoveryRequests.Load(), runListRequests.Load(), jobRequests.Load())
	}
	if len(repos) != 12 {
		t.Fatalf("repositories=%d, want 12", len(repos))
	}
	for i, repo := range repos {
		if repo.Issues != 3 || repo.PRs != 2 || repo.BranchN != 9 || repo.BranchesFetched.IsZero() {
			t.Fatalf("repo %s retained out-of-scope metadata: %+v", repo.FullName, repo)
		}
		if repo.OverviewPending {
			t.Fatalf("repo %s remained pending", repo.FullName)
		}
		if !repo.RunningWorkflowCountKnown || repo.RunningWorkflowCount != 2 || !repo.QueuedWorkflowCountKnown || repo.QueuedWorkflowCount != 4 {
			t.Fatalf("repo %s exact job counts=%d/%d; want 2/4", repo.FullName, repo.RunningWorkflowCount, repo.QueuedWorkflowCount)
		}
		if repo.CIRunsTruncated || repo.ActionsCountVersion != overviewActionsCountVersion {
			t.Fatalf("repo %s should have an exact job-count snapshot: %+v", repo.FullName, repo)
		}
		if i > 0 && parseTime(repos[i-1].PushedAt).Before(parseTime(repo.PushedAt)) {
			t.Fatal("repositories are not sorted by most recent push")
		}
	}
	for status, count := range statusRequests {
		if count.Load() != 12 {
			t.Fatalf("status %s queried %d times, want 12", status, count.Load())
		}
	}
}
func TestRepositoryCISnapshotQueryUsesBoundedCheckSuiteFields(t *testing.T) {
	repos := []repository{
		{FullName: "acme/api", NodeID: "gid-api", CIKnown: true, HasCI: true, OverviewActionsProbe: true},
		{FullName: "acme/web", NodeID: "gid-web", CIKnown: true, HasCI: true, OverviewActionsProbe: true},
		{FullName: "acme/worker", NodeID: "gid-worker", CIKnown: true, HasCI: true, OverviewActionsProbe: true},
	}
	query, err := buildRepositoryCISnapshotQuery(repos)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"r0: node(id:\"gid-api\")", "r1: node(id:\"gid-web\")", "r2: node(id:\"gid-worker\")", "checkSuites(last:5)", "refs(refPrefix:\"refs/heads/\", first:10)", "recentHistory: history(first:2)"} {
		if !strings.Contains(query, want) {
			t.Fatalf("CI snapshot query missing %q: %s", want, query)
		}
	}
	if _, err := buildRepositoryCISnapshotQuery(make([]repository, 11)); err == nil {
		t.Fatal("CI snapshot builder accepted more than ten repositories")
	}
}
func TestOverviewExactJobCountsAreIndependentOfBranchAndCommitSamples(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
		}
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		if len(parts) == 5 {
			return overviewResponse(req, http.StatusOK, overviewRunListPayload(req.URL.Query().Get("status")), nil), nil
		}
		return overviewResponse(req, http.StatusOK, overviewJobsPayload(parts[5]), nil), nil
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := repos[0]
	if !got.RunningWorkflowCountKnown || got.RunningWorkflowCount != 2 || !got.QueuedWorkflowCountKnown || got.QueuedWorkflowCount != 4 || got.CIRunsTruncated {
		t.Fatalf("job counts should be exact, not sampled workflow-run counts: %+v", got)
	}
	running, queued, _, _, _, _ := overviewRowMetrics(&got, time.Now(), 0, false)
	if running != "2" || queued != "4" {
		t.Fatalf("row labels=%s/%s; want exact 2/4 jobs", running, queued)
	}
	if got.ActionsCountVersion != overviewActionsCountVersion {
		t.Fatalf("count method version=%d, want %d", got.ActionsCountVersion, overviewActionsCountVersion)
	}
	if got.Issues != 3 || got.PRs != 2 || got.BranchN != 9 || got.BranchesFetched.IsZero() {
		t.Fatalf("out-of-scope repository metadata was fetched: %+v", got)
	}
}
func TestWorkflowRunAndJobPaginationCountsEveryPage(t *testing.T) {
	var runPages, jobPages atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		page := req.URL.Query().Get("page")
		switch {
		case len(parts) == 5 && parts[4] == "runs":
			runPages.Add(1)
			if page == "1" {
				var runs strings.Builder
				for id := 1; id <= 100; id++ {
					if id > 1 {
						runs.WriteByte(',')
					}
					fmt.Fprintf(&runs, `{"id":%d}`, id)
				}
				return overviewResponse(req, http.StatusOK, fmt.Sprintf(`{"total_count":101,"workflow_runs":[%s]}`, runs.String()), nil), nil
			}
			return overviewResponse(req, http.StatusOK, `{"total_count":101,"workflow_runs":[{"id":101}]}`, nil), nil
		case len(parts) == 7 && parts[6] == "jobs":
			jobPages.Add(1)
			if page == "1" {
				var jobs strings.Builder
				for i := 0; i < 100; i++ {
					if i > 0 {
						jobs.WriteByte(',')
					}
					status := "in_progress"
					if i >= 50 {
						status = "queued"
					}
					fmt.Fprintf(&jobs, `{"status":%q}`, status)
				}
				return overviewResponse(req, http.StatusOK, fmt.Sprintf(`{"total_count":101,"jobs":[%s]}`, jobs.String()), nil), nil
			}
			return overviewResponse(req, http.StatusOK, `{"total_count":101,"jobs":[{"status":"waiting"}]}`, nil), nil
		default:
			t.Fatalf("unexpected endpoint: %s", req.URL)
			return nil, fmt.Errorf("unexpected endpoint")
		}
	})
	runs, err := client.fetchWorkflowRuns(context.Background(), "acme/api", "in_progress")
	if err != nil {
		t.Fatalf("fetchWorkflowRuns: %v", err)
	}
	if len(runs) != 101 || runs[100].ID != 101 || runPages.Load() != 2 {
		t.Fatalf("workflow run pagination: count=%d last=%+v pages=%d", len(runs), runs[len(runs)-1], runPages.Load())
	}
	running, queued, err := client.fetchWorkflowRunJobCounts(context.Background(), "acme/api", 1)
	if err != nil {
		t.Fatalf("fetchWorkflowRunJobCounts: %v", err)
	}
	if running != 50 || queued != 51 || jobPages.Load() != 2 {
		t.Fatalf("job pagination counts=%d/%d pages=%d; want 50/51 across two pages", running, queued, jobPages.Load())
	}
}

func TestOverviewSummaryDoesNotPresentUnknownAsAnExactZero(t *testing.T) {
	if got := overviewTotalLabel(0, 1); got != "-" {
		t.Fatalf("partial zero label=%q, want -", got)
	}
	if got := overviewTotalLabel(4, 1); got != "-" {
		t.Fatalf("partial positive label=%q, want -", got)
	}
}

func TestOverviewDiscoveryAndBatchCommandsStreamSeparateMessages(t *testing.T) {
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
		}
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		if len(parts) == 5 {
			return overviewResponse(req, http.StatusOK, overviewRunListPayload(req.URL.Query().Get("status")), nil), nil
		}
		return overviewResponse(req, http.StatusOK, overviewJobsPayload(parts[5]), nil), nil
	})
	client.resetOverviewActionsBudget(overviewActionsProbeBudget)
	discovery, ok := fetchOverviewCmd(client, "tester", nil)().(overviewMsg)
	if !ok || discovery.err != nil || len(discovery.repos) != 1 || !discovery.repos[0].OverviewPending {
		t.Fatalf("discovery message = %#v; want one pending repository", discovery)
	}
	batch, ok := fetchOverviewBatchCmd(client, discovery.repos)().(overviewBatchMsg)
	if !ok || batch.err != nil || len(batch.repos) != 1 || batch.repos[0].OverviewPending {
		t.Fatalf("batch message = %#v; want one completed repository", batch)
	}
	if batch.repos[0].RunningWorkflowCount != 2 || batch.repos[0].QueuedWorkflowCount != 4 {
		t.Fatalf("streamed exact job counts=%d/%d; want 2/4", batch.repos[0].RunningWorkflowCount, batch.repos[0].QueuedWorkflowCount)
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
		resp, err := client.request(context.Background(), http.MethodGet, "https://example.test/test", nil, "")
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
	if got.overviewBatchInFlight != 3 || got.overviewBatchTotal != 12 || len(got.overviewPending) != 0 {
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
		completed[i] = applyOverviewNoCI(repo, time.Now())
		completed[i].OverviewPending = false
	}
	updated, cmd := m.Update(overviewBatchMsg{requested: requested, repos: completed})
	got := updated.(model)
	if cmd == nil || !got.repos[0].RunningWorkflowCountKnown || got.repos[0].OverviewPending {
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

func TestOverviewJobCountFailurePreservesLastSuccessfulSnapshot(t *testing.T) {
	var requested atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		requested.Add(1)
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		if len(parts) == 5 {
			return overviewResponse(req, http.StatusOK, overviewRunListPayload(req.URL.Query().Get("status")), nil), nil
		}
		return overviewResponse(req, http.StatusForbidden, `{"message":"Resource not accessible by integration"}`, nil), nil
	})
	client.resetOverviewActionsBudget(1)
	previous := []repository{{
		FullName: "acme/api", CIKnown: true, HasCI: true, ActionsCountVersion: overviewActionsCountVersion,
		PushedAt:             time.Now().Add(-time.Hour).Format(time.RFC3339),
		ActionsLastProbeAt:   time.Now().Add(-10 * time.Minute),
		RunningWorkflowCount: 7, RunningWorkflowCountKnown: true,
		QueuedWorkflowCount: 2, QueuedWorkflowCountKnown: true,
	}}
	updated, err := client.fetchOverviewBatch(context.Background(), previous)
	if err == nil {
		t.Fatal("permission failure should be reported")
	}
	if requested.Load() != 4 {
		t.Fatalf("requests=%d, want three run lists and one jobs query", requested.Load())
	}
	if len(updated) != 1 || updated[0].RunningWorkflowCount != 7 || updated[0].QueuedWorkflowCount != 2 ||
		!updated[0].RunningWorkflowCountKnown || !updated[0].QueuedWorkflowCountKnown {
		t.Fatalf("last successful counts were not preserved atomically: %+v", updated)
	}
	if updated[0].RunningWorkflowError == "" || updated[0].QueuedWorkflowError == "" {
		t.Fatalf("permission error was not retained: %+v", updated[0])
	}
}
func TestOverviewDiscoveryTimeoutDoesNotFallbackToREST(t *testing.T) {
	var graphqlCalls, restCalls atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			graphqlCalls.Add(1)
			return nil, context.DeadlineExceeded
		}
		restCalls.Add(1)
		t.Fatalf("unexpected REST discovery fallback: %s", req.URL)
		return nil, fmt.Errorf("unexpected request")
	})
	_, _, err := client.fetchOverviewRepositoryList(context.Background(), nil)
	if err == nil {
		t.Fatal("GraphQL discovery timeout should be returned")
	}
	if graphqlCalls.Load() != 1 || restCalls.Load() != 0 {
		t.Fatalf("requests: GraphQL=%d REST=%d; want one GraphQL and no REST", graphqlCalls.Load(), restCalls.Load())
	}
}

func TestDormantRepositorySkipsCheckSuiteAndActionsPolling(t *testing.T) {
	oldPush := "2026-10-01T10:00:00Z"
	lastProbe := time.Now().Add(-24 * time.Hour)
	oldRun := run{ID: 8, Status: "completed", Conclusion: "success", UpdatedAt: "2026-10-02T10:00:00Z"}
	previous := []repository{{
		FullName: "acme/api", NodeID: "node-api", Name: "api", CIKnown: true, HasCI: true, WorkflowCount: 1,
		PushedAt: oldPush, ActionsLastProbeAt: lastProbe, ActionsLastProbePushAt: oldPush, ActionsCountVersion: overviewActionsCountVersion,
		RunningWorkflowCount: 0, RunningWorkflowCountKnown: true,
		QueuedWorkflowCount: 0, QueuedWorkflowCountKnown: true,
		OverviewLatestCheck: oldRun, OverviewLatestCheckKnown: true,
	}}
	var actionsRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			body, _ := io.ReadAll(req.Body)
			if strings.Contains(string(body), "repositories(first:50") {
				node := overviewDiscoveryNodeAt("api", oldPush)
				return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(node, false, ""), nil), nil
			}
			if strings.Contains(string(body), "checkSuites") {
				t.Fatalf("dormant repository query unexpectedly requested CheckSuites: %s", body)
			}
			return overviewResponse(req, http.StatusOK,
				`{"data":{"r0":{"issues":{"totalCount":2},"pullRequests":{"totalCount":1},"refs":{"totalCount":3},"defaultBranchRef":{"name":"main"}}}}`, nil), nil
		}
		actionsRequests.Add(1)
		t.Fatalf("dormant repository unexpectedly triggered Actions request: %s", req.URL)
		return nil, fmt.Errorf("unexpected request")
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), previous)
	if err != nil {
		t.Fatal(err)
	}
	if actionsRequests.Load() != 0 {
		t.Fatalf("dormant repository caused %d Actions requests, want zero", actionsRequests.Load())
	}
	got := repos[0]
	if got.RunningWorkflowCount != 0 || !got.RunningWorkflowCountKnown ||
		got.QueuedWorkflowCount != 0 || !got.QueuedWorkflowCountKnown {
		t.Fatalf("dormant repository cached counts were not retained: %+v", got)
	}
	if !got.OverviewLatestCheckKnown || got.OverviewLatestCheck.ID != oldRun.ID {
		t.Fatalf("dormant repository latest CI was not retained: %+v", got.OverviewLatestCheck)
	}
}

func TestRepositoryWithoutWorkflowFilesSkipsActionsEndpoints(t *testing.T) {
	var actionsRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			body, _ := io.ReadAll(req.Body)
			if strings.Contains(string(body), "repositories(first:50") {
				node := strings.Replace(overviewDiscoveryNode("api"), `"object":{"entries":[{"name":"ci.yml","type":"blob"}]}`, `"object":null`, 1)
				return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(node, false, ""), nil), nil
			}
			if strings.Contains(string(body), "checkSuites") {
				t.Fatalf("repository without workflows requested CheckSuites: %s", body)
			}
			return overviewResponse(req, http.StatusOK,
				`{"data":{"r0":{"issues":{"totalCount":0},"pullRequests":{"totalCount":0},"refs":{"totalCount":1},"defaultBranchRef":{"name":"main"}}}}`, nil), nil
		}
		actionsRequests.Add(1)
		t.Fatalf("repository without workflows called Actions API: %s", req.URL)
		return nil, fmt.Errorf("unexpected request")
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := repos[0]
	if actionsRequests.Load() != 0 || !got.CIKnown || got.HasCI ||
		!got.RunningWorkflowCountKnown || got.RunningWorkflowCount != 0 ||
		!got.QueuedWorkflowCountKnown || got.QueuedWorkflowCount != 0 {
		t.Fatalf("no-CI repository did not resolve without Actions calls: %+v", got)
	}
}

func TestLegacySampledActionsCacheForcesExactJobRefresh(t *testing.T) {
	now := time.Now()
	repo := repository{
		FullName: "acme/api", CIKnown: true, HasCI: true, WorkflowCount: 1,
		ActionsCountVersion:    3,
		ActionsLastProbeAt:     now.Add(-time.Minute),
		ActionsLastProbePushAt: now.UTC().Format(time.RFC3339),
		PushedAt:               now.UTC().Format(time.RFC3339),
		RunningWorkflowCount:   0, RunningWorkflowCountKnown: true,
		QueuedWorkflowCount: 0, QueuedWorkflowCountKnown: true,
		CIRunsTruncated: true,
	}
	if !shouldRefreshOverviewActions(repo, now) {
		t.Fatal("version-3 sampled cache must be refreshed using exact job-level counting")
	}
}

func TestAdaptiveActionsPollingIntervals(t *testing.T) {
	now := time.Now()
	oldPush := now.Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	base := repository{
		CIKnown: true, HasCI: true, WorkflowCount: 1, ActionsCountVersion: overviewActionsCountVersion, PushedAt: oldPush,
		ActionsLastProbeAt: now.Add(-time.Hour), ActionsLastProbePushAt: oldPush,
		OverviewLatestCheck: run{Status: "completed", UpdatedAt: now.Add(-20 * 24 * time.Hour).UTC().Format(time.RFC3339)},
	}
	if shouldRefreshOverviewActions(base, now) {
		t.Fatal("dormant repository was polled before its seven-day interval")
	}
	base.ActionsLastProbeAt = now.Add(-8 * 24 * time.Hour)
	if shouldRefreshOverviewActions(base, now) {
		t.Fatal("repository older than seven days must not be polled")
	}

	recent := base
	recent.PushedAt = now.Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	recent.ActionsLastProbePushAt = recent.PushedAt
	recent.ActionsLastProbeAt = now.Add(-4 * time.Minute)
	if shouldRefreshOverviewActions(recent, now) {
		t.Fatal("recently pushed repository was polled before five minutes")
	}
	recent.ActionsLastProbeAt = now.Add(-6 * time.Minute)
	if !shouldRefreshOverviewActions(recent, now) {
		t.Fatal("recently pushed repository was not polled after five minutes")
	}

	active := recent
	active.RunningWorkflowCountKnown = true
	active.RunningWorkflowCount = 1
	active.ActionsLastProbeAt = now.Add(-2 * time.Minute)
	if shouldRefreshOverviewActions(active, now) {
		t.Fatal("active workflow was polled before the three-minute interval")
	}
	active.ActionsLastProbeAt = now.Add(-4 * time.Minute)
	if !shouldRefreshOverviewActions(active, now) {
		t.Fatal("active workflow was not polled after three minutes")
	}

	changed := base
	changed.PushedAt = now.UTC().Format(time.RFC3339)
	if !shouldRefreshOverviewActions(changed, now) {
		t.Fatal("new push did not trigger an immediate CI probe")
	}
	noCI := base
	noCI.HasCI = false
	if shouldRefreshOverviewActions(noCI, now) {
		t.Fatal("repository without workflow files was polled")
	}
}

func TestMergeRepositorySnapshotClearsLegacyActionsRESTErrors(t *testing.T) {
	checkedAt := time.Now().Add(-2 * time.Minute)
	previous := repository{
		FullName:             "acme/api",
		RunningWorkflowCount: 4, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: checkedAt, RunningWorkflowError: "HTTP 403: Actions access denied",
		QueuedWorkflowCount: 2, QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: checkedAt, QueuedWorkflowError: "HTTP 403: Actions access denied",
	}
	merged := mergeRepositorySnapshot(repository{FullName: "acme/api"}, previous)
	if merged.RunningWorkflowCount != 4 || !merged.RunningWorkflowCountKnown || merged.RunningWorkflowFetchedAt != checkedAt || merged.RunningWorkflowError != "" {
		t.Fatalf("legacy running error was not migrated while preserving cached data: %+v", merged)
	}
	if merged.QueuedWorkflowCount != 2 || !merged.QueuedWorkflowCountKnown || merged.QueuedWorkflowFetchedAt != checkedAt || merged.QueuedWorkflowError != "" {
		t.Fatalf("legacy queued error was not migrated while preserving cached data: %+v", merged)
	}
}

func TestCommitHistoryUsesOneBoundedGraphQLRequest(t *testing.T) {
	var requests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		requests.Add(1)
		if req.Method != http.MethodPost || req.URL.String() != graphQLURL {
			t.Fatalf("expected one GraphQL POST, got %s %s", req.Method, req.URL)
		}
		body, _ := io.ReadAll(req.Body)
		query := string(body)
		if !strings.Contains(query, "history(first:100,since:$since)") || strings.Contains(query, "$after") {
			t.Fatalf("commit history query is not bounded to one page: %s", query)
		}
		return overviewResponse(req, http.StatusOK, `{"data":{"rateLimit":{"cost":1,"remaining":3999,"resetAt":"2026-12-10T00:00:00Z"},"repository":{"ref":{"target":{"history":{"nodes":[{"oid":"sha-1","committedDate":"2026-12-08T10:00:00Z","messageHeadline":"fix: bounded history","author":{"name":"Alice","user":{"login":"alice"}}}]}}}}}}`, nil), nil
	})
	commits, err := client.fetchCommitHistory(context.Background(), repository{FullName: "acme/api", Default: "main"})
	if err != nil {
		t.Fatalf("fetchCommitHistory: %v", err)
	}
	if requests.Load() != 1 || len(commits) != 1 {
		t.Fatalf("requests=%d commits=%d; want one request and one commit", requests.Load(), len(commits))
	}
	if commits[0].SHA != "sha-1" || commits[0].AuthorLogin != "alice" || commits[0].Msg != "fix: bounded history" {
		t.Fatalf("unexpected GraphQL commit mapping: %+v", commits[0])
	}
}

func TestOverviewDiscoveryClearsLegacyActionsRESTErrors(t *testing.T) {
	checkedAt := time.Now().Add(-3 * time.Minute)
	previous := repository{
		FullName:             "acme/api",
		RunningWorkflowCount: 2, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: checkedAt, RunningWorkflowError: "HTTP 403: Actions access denied",
		QueuedWorkflowCount: 1, QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: checkedAt, QueuedWorkflowError: "HTTP 403: Actions access denied",
	}
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.String() != graphQLURL {
			t.Fatalf("expected GraphQL discovery POST, got %s %s", req.Method, req.URL)
		}
		return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
	})
	_, repos, err := client.fetchOverviewRepositoryList(context.Background(), []repository{previous})
	if err != nil {
		t.Fatalf("fetchOverviewRepositoryList: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("repositories=%d, want 1", len(repos))
	}
	got := repos[0]
	if got.RunningWorkflowCount != 2 || got.QueuedWorkflowCount != 1 || got.RunningWorkflowFetchedAt != checkedAt || got.QueuedWorkflowFetchedAt != checkedAt {
		t.Fatalf("cached counts and timestamps were not preserved: %+v", got)
	}
	if got.RunningWorkflowError != "" || got.QueuedWorkflowError != "" {
		t.Fatalf("legacy REST errors survived GraphQL discovery: running=%q queued=%q", got.RunningWorkflowError, got.QueuedWorkflowError)
	}
}

func TestRepositoryCISnapshotPreservesSuccessfulAliasesOnGraphQLError(t *testing.T) {
	var requests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		requests.Add(1)
		if req.Method == http.MethodGet && req.URL.Query().Get("status") == "completed" {
			return overviewResponse(req, http.StatusOK, `{"total_count":0,"workflow_runs":[]}`, nil), nil
		}
		if req.Method != http.MethodPost || req.URL.String() != graphQLURL {
			t.Fatalf("expected GraphQL CI snapshot POST or completed-runs GET, got %s %s", req.Method, req.URL)
		}
		body, _ := io.ReadAll(req.Body)
		if !strings.Contains(string(body), "checkSuites") {
			t.Fatalf("expected a CheckSuite GraphQL query: %s", body)
		}
		payload := strings.TrimSuffix(overviewCISnapshotPayload(1, 0, false), "}") + `,"errors":[{"message":"one repository unavailable"}]}`
		return overviewResponse(req, http.StatusOK, payload, nil), nil
	})
	checkedAt := time.Now().Add(-time.Minute)
	requested := []repository{
		{FullName: "acme/api", NodeID: "node-api", Default: "main", CIKnown: true, HasCI: true},
		{FullName: "acme/web", NodeID: "node-web", Default: "main", CIKnown: true, HasCI: true, RunningWorkflowCount: 7, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: checkedAt, QueuedWorkflowCount: 4, QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: checkedAt},
	}
	updated, err := client.fetchRepositoryCISnapshot(context.Background(), requested)
	if err == nil {
		t.Fatal("expected the partial GraphQL error to be reported")
	}
	if requests.Load() != 2 || len(updated) != 2 {
		t.Fatalf("requests=%d updated=%d; want one GraphQL request, one completed-runs lookup, and both repository results", requests.Load(), len(updated))
	}
	if !updated[0].RunningWorkflowCountKnown || updated[0].RunningWorkflowCount != 1 || !updated[0].QueuedWorkflowCountKnown || updated[0].QueuedWorkflowCount != 1 {
		t.Fatalf("successful alias was not applied: %+v", updated[0])
	}
	if updated[1].RunningWorkflowCount != 7 || updated[1].QueuedWorkflowCount != 4 || updated[1].RunningWorkflowFetchedAt != checkedAt || updated[1].QueuedWorkflowFetchedAt != checkedAt {
		t.Fatalf("failed alias did not preserve its cached values: %+v", updated[1])
	}
}

func TestAPIClientAllowsOnlyScopedActionsMonitoringRESTRequests(t *testing.T) {
	client := &apiClient{}
	for _, rawURL := range []string{
		"https://api.github.com/repos/acme/api",
		"http://api.github.com/repos/acme/api/actions/runs?status=in_progress&per_page=100&page=1",
		"https://api.github.com/repos/acme/api/actions/runs?status=completed&per_page=100&page=1",
		"https://api.github.com/repos/acme/api/actions/runs?status=in_progress&per_page=1&page=1",
		"https://api.github.com/repos/acme/api/actions/runs?status=in_progress&per_page=100",
		"https://api.github.com/repos/acme/api/actions/runs/0/jobs?filter=latest&per_page=100&page=1",
		"https://api.github.com/repos/acme/api/actions/runs/123/jobs?filter=all&per_page=100&page=1",
		"https://api.github.com/repos/acme/api/actions/runs/123/jobs?filter=latest&per_page=100",
		"https://api.github.com/repos/acme/api/actions/runs/123/jobs?filter=latest&per_page=100&page=1&extra=1",
		"https://api.github.com:443/repos/acme/api/actions/runs?status=in_progress&per_page=100&page=1",
		"https://github.com/api/v3/repos/acme/api/actions/runs?status=in_progress&per_page=100&page=1",
	} {
		if _, err := client.request(context.Background(), http.MethodGet, rawURL, nil, ""); err == nil {
			t.Fatalf("unsupported GitHub endpoint %q was accepted", rawURL)
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		if _, err := client.request(context.Background(), method, "https://api.github.com/repos/acme/api/actions/runs?status=in_progress&per_page=100&page=1", nil, ""); err == nil {
			t.Fatalf("REST method %s was accepted", method)
		}
	}
	if _, err := client.request(context.Background(), http.MethodGet, graphQLURL, nil, ""); err == nil || !strings.Contains(err.Error(), "GraphQL requests must use POST") {
		t.Fatalf("GraphQL GET error = %v, want POST-only rejection", err)
	}
}

func TestOverviewRefreshContinuesAfterRepositoryFailure(t *testing.T) {
	t.Setenv("GH_FLEET_GRAPHQL_BATCH_SIZE", "1")
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			return overviewResponse(req, http.StatusOK,
				overviewDiscoveryPayload(overviewDiscoveryNode("broken")+","+overviewDiscoveryNode("healthy"), false, ""), nil), nil
		}
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		if len(parts) == 5 {
			if strings.Contains(req.URL.Path, "/broken/") {
				return overviewResponse(req, http.StatusForbidden, `{"message":"Resource not accessible by integration"}`, nil), nil
			}
			return overviewResponse(req, http.StatusOK, overviewRunListPayload(req.URL.Query().Get("status")), nil), nil
		}
		return overviewResponse(req, http.StatusOK, overviewJobsPayload(parts[5]), nil), nil
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("refresh error=%v; want the failed repository error", err)
	}
	if len(repos) != 2 {
		t.Fatalf("repositories=%d; want both repositories despite first failure", len(repos))
	}
	var broken, healthy repository
	for _, repo := range repos {
		switch repo.Name {
		case "broken":
			broken = repo
		case "healthy":
			healthy = repo
		}
	}
	if broken.RunningWorkflowError == "" || broken.QueuedWorkflowError == "" {
		t.Fatalf("failed repository must retain actionable errors: %+v", broken)
	}
	if !healthy.RunningWorkflowCountKnown || healthy.RunningWorkflowCount != 2 ||
		!healthy.QueuedWorkflowCountKnown || healthy.QueuedWorkflowCount != 4 {
		t.Fatalf("later repository did not receive exact counts: %+v", healthy)
	}
}

func TestOverviewBatchRefreshesLatestCompletedDefaultBranchRun(t *testing.T) {
	now := time.Now().UTC()
	pushed := now.Add(-time.Hour).Format(time.RFC3339)
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
		if req.URL.Query().Get("status") == "completed" {
			if req.URL.Query().Get("branch") != "main" {
				t.Fatalf("completed-runs query branch=%q, want main", req.URL.Query().Get("branch"))
			}
			return overviewResponse(req, http.StatusOK,
				`{"total_count":1,"workflow_runs":[{"id":456,"head_branch":"main","status":"completed","conclusion":"success","updated_at":"2026-12-23T12:00:00Z"}]}`, nil), nil
		}
		return overviewResponse(req, http.StatusOK, `{"total_count":0,"workflow_runs":[]}`, nil), nil
	})
	client.resetOverviewActionsBudget(1)
	requested := []repository{{
		FullName: "acme/api", Default: "main", CIKnown: true, HasCI: true,
		ActionsCountVersion:    overviewActionsCountVersion,
		PushedAt:               pushed,
		ActionsLastProbePushAt: pushed,
		ActionsLastProbeAt:     now.Add(-10 * time.Minute),
	}}
	updated, err := client.fetchOverviewBatch(context.Background(), requested)
	if err != nil {
		t.Fatalf("fetchOverviewBatch: %v", err)
	}
	if len(updated) != 1 || !updated[0].OverviewLatestFinishedKnown {
		t.Fatalf("latest completed run was not marked known: %+v", updated)
	}
	got := updated[0].OverviewLatestFinished
	if got.ID != 456 || got.Status != "completed" || got.Conclusion != "success" || got.Branch != "main" {
		t.Fatalf("FINISHED run = %+v; want latest completed main run", got)
	}
	if updated[0].OverviewLatestCheckFetchedAt.IsZero() {
		t.Fatal("FINISHED refresh did not update its fetch timestamp")
	}
}

func TestOverviewBatchPreservesFinishedValueWhenCompletedRunLookupFails(t *testing.T) {
	now := time.Now().UTC()
	pushed := now.Add(-time.Hour).Format(time.RFC3339)
	previous := run{ID: 99, Branch: "main", Status: "completed", Conclusion: "failure", UpdatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339)}
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("status") == "completed" {
			return overviewResponse(req, http.StatusForbidden, `{"message":"Actions access denied"}`, nil), nil
		}
		return overviewResponse(req, http.StatusOK, `{"total_count":0,"workflow_runs":[]}`, nil), nil
	})
	client.resetOverviewActionsBudget(1)
	requested := []repository{{
		FullName: "acme/api", Default: "main", CIKnown: true, HasCI: true,
		ActionsCountVersion: overviewActionsCountVersion,
		PushedAt:            pushed, ActionsLastProbePushAt: pushed,
		ActionsLastProbeAt:     now.Add(-10 * time.Minute),
		OverviewLatestFinished: previous, OverviewLatestFinishedKnown: true,
	}}
	updated, err := client.fetchOverviewBatch(context.Background(), requested)
	if err != nil {
		t.Fatalf("completed-run lookup failure must not fail the job-count refresh: %v", err)
	}
	if len(updated) != 1 || !updated[0].OverviewLatestFinishedKnown || updated[0].OverviewLatestFinished.ID != previous.ID {
		t.Fatalf("last known FINISHED value was not preserved: %+v", updated)
	}
	if !strings.Contains(updated[0].OverviewLatestCheckError, "Actions access denied") {
		t.Fatalf("completed-run lookup error was not exposed: %q", updated[0].OverviewLatestCheckError)
	}
}
