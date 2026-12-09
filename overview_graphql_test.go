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

func TestOverviewDiscoveryIsLightweightAndActionsPollingHasFleetBudget(t *testing.T) {
	t.Setenv("GH_FLEET_GRAPHQL_BATCH_SIZE", "5")
	var discoveryRequests, enrichmentRequests, ciRequests, totalGraphQL atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.String() != graphQLURL {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
		body, _ := io.ReadAll(req.Body)
		query := string(body)
		totalGraphQL.Add(1)
		if strings.Contains(query, "repositories(first:50") {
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
		if strings.Contains(query, "checkSuites") {
			ciRequests.Add(1)
			count := strings.Count(query, "node(id:")
			if count < 1 || count > 10 {
				t.Fatalf("CI snapshot contains %d repositories; want 1..10", count)
			}
			first := int(ciRequests.Load()-1) * 5
			return overviewResponse(req, http.StatusOK, overviewCISnapshotPayload(count, first, false), nil), nil
		}
		enrichmentRequests.Add(1)
		if !strings.Contains(query, "defaultBranchRef { name") || strings.Contains(query, "issues(") || strings.Contains(query, "pullRequests(") || strings.Contains(query, "refs(") {
			t.Fatalf("metadata query must fetch only the default branch identity: %s", query)
		}
		if strings.Contains(query, "checkSuites") {
			t.Fatalf("metadata query unexpectedly loaded CI: %s", query)
		}
		count := strings.Count(query, "node(id:")
		if count < 1 || count > 5 {
			t.Fatalf("metadata batch contains %d repositories; want 1..5", count)
		}
		return overviewResponse(req, http.StatusOK, overviewBatchPayloadWithoutChecks(count, int(enrichmentRequests.Load()-1)*5), nil), nil
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatalf("fetchOverviewRepositories: %v", err)
	}
	if discoveryRequests.Load() != 1 || enrichmentRequests.Load() != 3 || ciRequests.Load() != 2 || totalGraphQL.Load() != 6 {
		t.Fatalf("requests: discovery=%d metadata=%d CI=%d total=%d; want 1,3,2,6", discoveryRequests.Load(), enrichmentRequests.Load(), ciRequests.Load(), totalGraphQL.Load())
	}
	if len(repos) != 12 {
		t.Fatalf("repositories=%d, want 12", len(repos))
	}
	for i, repo := range repos {
		if !repo.OverviewCountsKnown || repo.Issues != 0 || repo.PRs != 0 || repo.BranchN != 0 {
			t.Fatalf("repo %s retained out-of-scope metadata: %+v", repo.FullName, repo)
		}
		if repo.OverviewPending {
			t.Fatalf("repo %s remained pending", repo.FullName)
		}
		if i < 10 {
			if !repo.RunningWorkflowCountKnown || repo.RunningWorkflowCount != 1 || !repo.QueuedWorkflowCountKnown || repo.QueuedWorkflowCount != 1 {
				t.Fatalf("repo %s GraphQL-derived counts=%d/%d; want 1/1", repo.FullName, repo.RunningWorkflowCount, repo.QueuedWorkflowCount)
			}
			if !repo.OverviewLatestCheckKnown || repo.OverviewLatestCheck.Name != "GitHub Actions" || repo.OverviewLatestCheck.Branch != "main" {
				t.Fatalf("repo %s latest check=%+v", repo.FullName, repo.OverviewLatestCheck)
			}
		} else if repo.RunningWorkflowCountKnown || repo.QueuedWorkflowCountKnown || repo.OverviewLatestCheckKnown {
			t.Fatalf("repo %s exceeded the ten-repository CI snapshot budget", repo.FullName)
		}
		if i > 0 && parseTime(repos[i-1].PushedAt).Before(parseTime(repo.PushedAt)) {
			t.Fatal("repositories are not sorted by most recent push")
		}
	}
}

func TestOverviewBatchQueryUsesAliasesAndBoundedCheckSuiteFields(t *testing.T) {
	repos := []repository{
		{FullName: "acme/api", NodeID: "gid-api", CIKnown: true, HasCI: true, OverviewActionsProbe: true},
		{FullName: "acme/web", NodeID: "gid-web", CIKnown: true, HasCI: true, OverviewActionsProbe: true},
		{FullName: "acme/worker", NodeID: "gid-worker", CIKnown: true, HasCI: true, OverviewActionsProbe: true},
	}
	query, err := buildOverviewBatchQuery(repos)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"r0: node(id:\"gid-api\")", "r1: node(id:\"gid-web\")", "r2: node(id:\"gid-worker\")", "defaultBranchRef { name"} {
		if !strings.Contains(query, want) {
			t.Fatalf("metadata query missing %q: %s", want, query)
		}
	}
	if strings.Contains(query, "checkSuites") || strings.Contains(query, "workflowRun") {
		t.Fatalf("lightweight metadata query included CI details: %s", query)
	}
	ciQuery, err := buildRepositoryCISnapshotQuery(repos)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"checkSuites(last:5)", "nodes { id status", "refs(refPrefix:\"refs/heads/\", first:10)", "recentHistory: history(first:2)", "checkSuites(last:2)", "workflowRun { databaseId runNumber event url createdAt updatedAt displayTitle }"} {
		if !strings.Contains(ciQuery, want) {
			t.Fatalf("follow-up CI query missing %q: %s", want, ciQuery)
		}
	}
	if _, err := buildOverviewBatchQuery(make([]repository, overviewGraphQLBatchSizeMax+1)); err == nil {
		t.Fatal("batch builder accepted more than maximum repositories")
	}
}

func TestOverviewTruncatedHeadCheckSuiteSampleDoesNotTriggerRESTFanout(t *testing.T) {
	var graphqlRequests, actionsRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost {
			actionsRequests.Add(1)
			t.Fatalf("unexpected REST request: %s", req.URL)
		}
		graphqlRequests.Add(1)
		body, _ := io.ReadAll(req.Body)
		query := string(body)
		if strings.Contains(query, "repositories(first:50") {
			return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
		}
		if strings.Contains(query, "checkSuites") {
			return overviewResponse(req, http.StatusOK, overviewCISnapshotPayload(1, 0, true), nil), nil
		}
		return overviewResponse(req, http.StatusOK, `{"data":{"r0":{"issues":{"totalCount":1},"pullRequests":{"totalCount":2},"refs":{"totalCount":3},"defaultBranchRef":{"name":"main"}}}}`, nil), nil
	})
	repos, err := client.fetchOverviewRepositories(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := repos[0]
	if graphqlRequests.Load() != 3 || actionsRequests.Load() != 0 {
		t.Fatalf("GraphQL=%d REST=%d; want 3 GraphQL and zero REST", graphqlRequests.Load(), actionsRequests.Load())
	}
	if !got.RunningWorkflowCountKnown || got.RunningWorkflowCount != 1 || !got.QueuedWorkflowCountKnown || got.QueuedWorkflowCount != 1 || !got.CIRunsTruncated {
		t.Fatalf("sampled counts should be known lower bounds: %+v", got)
	}
	running, queued, _, _, _, _ := overviewRowMetrics(&got, time.Now(), 0, false)
	if running != "≥1" || queued != "≥1" {
		t.Fatalf("truncated row labels=%s/%s; want lower bounds", running, queued)
	}
	if !got.OverviewLatestCheckKnown {
		t.Fatalf("default HEAD latest check should remain available from the GraphQL snapshot: %+v", got)
	}
	if !got.OverviewCountsKnown || got.Issues != 0 || got.PRs != 0 || got.BranchN != 0 {
		t.Fatalf("out-of-scope repository metadata was fetched: %+v", got)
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
		if req.Method != http.MethodPost {
			t.Fatalf("unexpected non-GraphQL request: %s", req.URL)
		}
		body, _ := io.ReadAll(req.Body)
		query := string(body)
		if strings.Contains(query, "repositories(first:50") {
			return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
		}
		if strings.Contains(query, "checkSuites") {
			return overviewResponse(req, http.StatusOK, overviewCISnapshotPayload(1, 0, false), nil), nil
		}
		return overviewResponse(req, http.StatusOK, overviewBatchPayloadWithoutChecks(1, 0), nil), nil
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
	if got.overviewBatchInFlight != overviewBatchConcurrency || got.overviewBatchTotal != 12 || len(got.overviewPending) != 7 {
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

func TestOverviewGraphQLBatchTimeoutDoesNotFanOutREST(t *testing.T) {
	var graphqlCalls, restCalls atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			graphqlCalls.Add(1)
			body, _ := io.ReadAll(req.Body)
			if strings.Contains(string(body), "repositories(first:50") {
				return overviewResponse(req, http.StatusOK, overviewDiscoveryPayload(overviewDiscoveryNode("api"), false, ""), nil), nil
			}
			return nil, context.DeadlineExceeded
		}
		restCalls.Add(1)
		t.Fatalf("unexpected REST fallback request after GraphQL timeout: %s", req.URL)
		return nil, fmt.Errorf("unexpected request")
	})
	previous := []repository{{
		FullName: "acme/api", RunningWorkflowCount: 7, RunningWorkflowCountKnown: true,
		QueuedWorkflowCount: 2, QueuedWorkflowCountKnown: true, Issues: 9, PRs: 3, BranchN: 4,
		OverviewCountsKnown: true,
	}}
	repos, err := client.fetchOverviewRepositories(context.Background(), previous)
	if err == nil {
		t.Fatal("GraphQL batch timeout should be reported")
	}
	if graphqlCalls.Load() != 2 || restCalls.Load() != 0 {
		t.Fatalf("requests: GraphQL=%d REST=%d; want two GraphQL and zero REST", graphqlCalls.Load(), restCalls.Load())
	}
	if len(repos) != 1 || repos[0].RunningWorkflowCount != 7 || repos[0].QueuedWorkflowCount != 2 ||
		repos[0].Issues != 9 || repos[0].PRs != 3 || repos[0].BranchN != 4 {
		t.Fatalf("last successful snapshot was not preserved: %+v", repos)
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
		PushedAt: oldPush, ActionsLastProbeAt: lastProbe, ActionsLastProbePushAt: oldPush,
		RunningWorkflowCount: 0, RunningWorkflowCountKnown: true,
		QueuedWorkflowCount: 0, QueuedWorkflowCountKnown: true,
		OverviewLatestCheck: oldRun, OverviewLatestCheckKnown: true,
	}}
	var actionsRequests atomic.Int32
	client := overviewTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			body, _ := io.ReadAll(req.Body)
			if strings.Contains(string(body), "repositories(first:50") {
				node := strings.Replace(overviewDiscoveryNode("api"), "2026-12-07T10:00:00Z", oldPush, 1)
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

func TestAdaptiveActionsPollingIntervals(t *testing.T) {
	now := time.Now()
	oldPush := now.Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	base := repository{
		CIKnown: true, HasCI: true, WorkflowCount: 1, PushedAt: oldPush,
		ActionsLastProbeAt: now.Add(-time.Hour), ActionsLastProbePushAt: oldPush,
		OverviewLatestCheck: run{Status: "completed", UpdatedAt: now.Add(-20 * 24 * time.Hour).UTC().Format(time.RFC3339)},
	}
	if shouldRefreshOverviewActions(base, now) {
		t.Fatal("dormant repository was polled before its seven-day interval")
	}
	base.ActionsLastProbeAt = now.Add(-8 * 24 * time.Hour)
	if !shouldRefreshOverviewActions(base, now) {
		t.Fatal("dormant repository was not eligible after seven days")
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

	active := base
	active.RunningWorkflowCountKnown = true
	active.RunningWorkflowCount = 1
	active.ActionsLastProbeAt = now.Add(-30 * time.Second)
	if shouldRefreshOverviewActions(active, now) {
		t.Fatal("active workflow was polled more than once per minute")
	}
	active.ActionsLastProbeAt = now.Add(-61 * time.Second)
	if !shouldRefreshOverviewActions(active, now) {
		t.Fatal("active workflow was not polled after one minute")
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
		if req.Method != http.MethodPost || req.URL.String() != graphQLURL {
			t.Fatalf("expected GraphQL CI snapshot POST, got %s %s", req.Method, req.URL)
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
	if requests.Load() != 1 || len(updated) != 2 {
		t.Fatalf("requests=%d updated=%d; want one request and both repository results", requests.Load(), len(updated))
	}
	if !updated[0].RunningWorkflowCountKnown || updated[0].RunningWorkflowCount != 1 || !updated[0].QueuedWorkflowCountKnown || updated[0].QueuedWorkflowCount != 1 {
		t.Fatalf("successful alias was not applied: %+v", updated[0])
	}
	if updated[1].RunningWorkflowCount != 7 || updated[1].QueuedWorkflowCount != 4 || updated[1].RunningWorkflowFetchedAt != checkedAt || updated[1].QueuedWorkflowFetchedAt != checkedAt {
		t.Fatalf("failed alias did not preserve its cached values: %+v", updated[1])
	}
}

func TestAPIClientRejectsGitHubRESTRequests(t *testing.T) {
	client := &apiClient{}
	for _, rawURL := range []string{"https://api.github.com/repos/acme/api", "http://api.github.com/repos/acme/api", "https://api.github.com/graphql?query=viewer", "https://github.com/api/v3/repos/acme/api"} {
		if _, err := client.request(context.Background(), http.MethodGet, rawURL, nil, ""); err == nil || !strings.Contains(err.Error(), "REST API requests are disabled") {
			t.Fatalf("GitHub REST/alternate endpoint %q error = %v, want explicit GraphQL-only rejection", rawURL, err)
		}
	}
	if _, err := client.request(context.Background(), http.MethodGet, graphQLURL, nil, ""); err == nil || !strings.Contains(err.Error(), "GraphQL requests must use POST") {
		t.Fatalf("GraphQL GET error = %v, want POST-only rejection", err)
	}
}
