package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	overviewGraphQLBatchSizeDefault = 25
	overviewGraphQLBatchSizeMax     = 25
	overviewBatchConcurrency        = 1
	overviewChecksPerRepository     = 5
)

// Discovery deliberately returns only fields needed to identify and order repositories.
// Metrics and CI details are fetched later in bounded GraphQL batches.
const overviewGraphQLQuery = `query($after:String) {
	viewer {
		login
		repositories(first:100, after:$after, affiliations:[OWNER,COLLABORATOR,ORGANIZATION_MEMBER]) {
			nodes {
				id
				nameWithOwner
				name
				url
				isPrivate
				pushedAt
			object(expression:"HEAD:.github/workflows") {
				... on Tree { entries { name type } }
			}
			defaultBranchRef { name }
			}
			pageInfo { hasNextPage endCursor }
		}
	}
}`

type overviewGraphQLResponse struct {
	Data struct {
		Viewer struct {
			Login        string `json:"login"`
			Repositories struct {
				Nodes []overviewRepoRecord `json:"nodes"`
				Page  struct {
					HasNext bool   `json:"hasNextPage"`
					End     string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"repositories"`
		} `json:"viewer"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type overviewRepoRecord struct {
	ID       string `json:"id"`
	FullName string `json:"nameWithOwner"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Private  bool   `json:"isPrivate"`
	PushedAt string `json:"pushedAt"`
	WorkflowFiles json.RawMessage `json:"object"`
	Default  struct {
		Name string `json:"name"`
	} `json:"defaultBranchRef"`
}

type overviewBatchResponse struct {
	Data   map[string]*overviewRepoDetail `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type overviewActionsRunsResponse struct {
	TotalCount   int   `json:"total_count"`
	WorkflowRuns []run `json:"workflow_runs"`
}

type overviewRepoDetail struct {
	FullName string `json:"nameWithOwner"`
	Issues   struct {
		Total int `json:"totalCount"`
	} `json:"issues"`
	PRs struct {
		Total int `json:"totalCount"`
	} `json:"pullRequests"`
	Branches struct {
		Total int `json:"totalCount"`
	} `json:"refs"`
	Default *struct {
		Name   string `json:"name"`
		Target *struct {
			OID         string `json:"oid"`
			CheckSuites struct {
				Total int                  `json:"totalCount"`
				Nodes []overviewCheckSuite `json:"nodes"`
			} `json:"checkSuites"`
		} `json:"target"`
	} `json:"defaultBranchRef"`
}

type overviewCheckSuite struct {
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
	URL        string `json:"url"`
	Branch     struct {
		Name string `json:"name"`
	} `json:"branch"`
	WorkflowRun *struct {
		DatabaseID   int64  `json:"databaseId"`
		DisplayTitle string `json:"displayTitle"`
		CreatedAt    string `json:"createdAt"`
		UpdatedAt    string `json:"updatedAt"`
		URL          string `json:"url"`
		Workflow     struct {
			Name string `json:"name"`
		} `json:"workflow"`
	} `json:"workflowRun"`
}

type overviewMsg struct {
	login string
	repos []repository
	err   error
}

type overviewBatchMsg struct {
	requested []repository
	repos     []repository
	err       error
}

func overviewGraphQLBatchSize() int {
	size, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GH_FLEET_GRAPHQL_BATCH_SIZE")))
	if err != nil || size == 0 {
		return overviewGraphQLBatchSizeDefault
	}
	if size < 1 {
		return 1
	}
	if size > overviewGraphQLBatchSizeMax {
		return overviewGraphQLBatchSizeMax
	}
	return size
}

func (c *apiClient) fetchOverviewRepositoryListGraphQL(ctx context.Context, previous []repository) (string, []repository, error) {
	old := make(map[string]repository, len(previous))
	for _, repo := range previous {
		old[repo.FullName] = repo
	}

	var repos []repository
	var login, after string
	for {
		payload, _ := json.Marshal(map[string]any{
			"query":     overviewGraphQLQuery,
			"variables": map[string]any{"after": nullable(after)},
		})
		resp, err := c.request(ctx, http.MethodPost, graphQLURL, bytes.NewReader(payload), "")
		if err != nil {
			return "", nil, fmt.Errorf("discover Overview repositories: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err = responseError(resp)
			resp.Body.Close()
			return "", nil, fmt.Errorf("discover Overview repositories: %w", err)
		}
		var page overviewGraphQLResponse
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return "", nil, fmt.Errorf("decode Overview discovery query: %w", err)
		}
		if len(page.Errors) > 0 {
			return "", nil, fmt.Errorf("Overview discovery GraphQL: %s", page.Errors[0].Message)
		}
		if page.Data.Viewer.Login != "" {
			login = page.Data.Viewer.Login
		}
		for _, item := range page.Data.Viewer.Repositories.Nodes {
			if item.FullName == "" {
				continue
			}
			repo, ok := old[item.FullName]
			if !ok {
				repo = repository{FullName: item.FullName, Name: item.Name}
			}
			repo.FullName, repo.Name, repo.URL = item.FullName, item.Name, item.URL
			repo.GraphQLID = item.ID
			repo.Private, repo.PushedAt, repo.Default = item.Private, item.PushedAt, item.Default.Name
			if len(item.WorkflowFiles) > 0 {
				repo.CIKnown = true
				var workflowTree struct {
					Entries []struct {
						Name string `json:"name"`
						Type string `json:"type"`
					} `json:"entries"`
				}
				if string(item.WorkflowFiles) != "null" {
					if err := json.Unmarshal(item.WorkflowFiles, &workflowTree); err != nil {
						return "", nil, fmt.Errorf("decode workflow metadata for %s: %w", item.FullName, err)
					}
				}
				repo.WorkflowCount = len(workflowTree.Entries)
				repo.HasCI = repo.WorkflowCount > 0
			}
			// Preserve the last successful snapshot while this refresh is in flight.
			repo.OverviewPending = true
			repos = append(repos, repo)
		}
		if !page.Data.Viewer.Repositories.Page.HasNext {
			break
		}
		next := page.Data.Viewer.Repositories.Page.End
		if next == "" || next == after {
			return "", nil, fmt.Errorf("Overview discovery pagination did not advance")
		}
		after = next
	}

	sort.SliceStable(repos, func(i, j int) bool {
		ti, tj := parseTime(repos[i].PushedAt), parseTime(repos[j].PushedAt)
		if !ti.Equal(tj) {
			if ti.IsZero() {
				return false
			}
			if tj.IsZero() {
				return true
			}
			return ti.After(tj)
		}
		return repos[i].FullName < repos[j].FullName
	})
	return login, repos, nil
}

func (c *apiClient) fetchOverviewRepositoryList(ctx context.Context, previous []repository) (string, []repository, error) {
	return c.fetchOverviewRepositoryListGraphQL(ctx, previous)
}

func buildOverviewBatchQuery(repos []repository) (string, error) {
	if len(repos) == 0 || len(repos) > overviewGraphQLBatchSizeMax {
		return "", fmt.Errorf("Overview GraphQL batch size must be between 1 and %d", overviewGraphQLBatchSizeMax)
	}
	var query strings.Builder
	query.WriteString("query {")
	for i, repo := range repos {
		if repo.GraphQLID == "" {
			return "", fmt.Errorf("repository %q has no GraphQL node ID", repo.FullName)
		}
		fmt.Fprintf(&query, `
		r%d: node(id:%s) {
			... on Repository {
			nameWithOwner
			issues(states:OPEN, first:1) { totalCount }
			pullRequests(states:OPEN, first:1) { totalCount }
			refs(refPrefix:"refs/heads/", first:1) { totalCount }
			defaultBranchRef {
				name
				target {
					... on Commit {
						oid
						checkSuites(first:%d) {
							totalCount
							nodes {
								status
								conclusion
								createdAt
								updatedAt
								url
								branch { name }
								workflowRun {
									databaseId
									displayTitle
									createdAt
									updatedAt
									url
									workflow { name }
								}
							}
						}
					}
				}
			}
			}
		}`, i, strconv.Quote(repo.GraphQLID), overviewChecksPerRepository)
	}
	query.WriteString("}")
	return query.String(), nil
}

func overviewSuiteStatus(status string) string {
	switch strings.ToUpper(status) {
	case "IN_PROGRESS":
		return "in_progress"
	case "QUEUED", "WAITING", "PENDING", "REQUESTED":
		return "queued"
	case "COMPLETED":
		return "completed"
	default:
		return strings.ToLower(status)
	}
}

func overviewSuiteRun(suite overviewCheckSuite) run {
	item := run{
		Status:     overviewSuiteStatus(suite.Status),
		Conclusion: strings.ToLower(suite.Conclusion),
		CreatedAt:  suite.CreatedAt,
		StartedAt:  suite.CreatedAt,
		UpdatedAt:  suite.UpdatedAt,
		URL:        suite.URL,
		Branch:     suite.Branch.Name,
	}
	if suite.WorkflowRun != nil {
		item.ID = suite.WorkflowRun.DatabaseID
		item.Name = suite.WorkflowRun.Workflow.Name
		item.Title = suite.WorkflowRun.DisplayTitle
		if suite.WorkflowRun.CreatedAt != "" {
			item.CreatedAt = suite.WorkflowRun.CreatedAt
		}
		if suite.WorkflowRun.UpdatedAt != "" {
			item.UpdatedAt = suite.WorkflowRun.UpdatedAt
		}
		if suite.WorkflowRun.URL != "" {
			item.URL = suite.WorkflowRun.URL
		}
	}
	if item.Name == "" {
		item.Name = "GitHub check suite"
	}
	return item
}

func applyOverviewDetail(repo repository, detail *overviewRepoDetail, now time.Time) repository {
	repo.OverviewPending = false
	repo.OverviewCountsKnown = true
	repo.OverviewCountsFetchedAt = now
	repo.OverviewCountsError = ""
	repo.Issues, repo.PRs, repo.BranchN = detail.Issues.Total, detail.PRs.Total, detail.Branches.Total
	if detail.Default != nil {
		repo.Default = detail.Default.Name
	}
	repo.OverviewLatestCheck = run{}
	repo.OverviewLatestCheckKnown = true
	repo.OverviewLatestCheckFetchedAt = now
	repo.OverviewLatestCheckError = ""

	var suites []overviewCheckSuite
	totalSuites := 0
	if detail.Default != nil {
		if detail.Default.Target == nil {
			errText := "default-branch HEAD check suites unavailable"
			repo.OverviewLatestCheckKnown = false
			repo.OverviewLatestCheckError = errText
			repo.RunningWorkflowCountKnown, repo.RunningWorkflowError = false, errText
			repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowError = false, errText
			return repo
		}
		suites = detail.Default.Target.CheckSuites.Nodes
		totalSuites = detail.Default.Target.CheckSuites.Total
	}
	headRuns := make([]run, 0, len(suites))
	for _, suite := range suites {
		if suite.WorkflowRun == nil {
			continue
		}
		item := overviewSuiteRun(suite)
		headRuns = append(headRuns, item)
		if len(headRuns) == 1 || runUpdatedAt(item).After(runUpdatedAt(repo.OverviewLatestCheck)) {
			repo.OverviewLatestCheck = item
		}
	}

	// Repository-wide running/queued counts are populated from Actions REST status
	// filters. CheckSuite data is scoped to the default-branch HEAD and is used
	// only for the latest-check indicator, never as an all-branches count.
	if totalSuites > len(suites) {
		errText := fmt.Sprintf("default-branch HEAD has more than %d check suites; latest check unavailable", overviewChecksPerRepository)
		repo.OverviewLatestCheckKnown = false
		repo.OverviewLatestCheckError = errText
	}
	return repo
}

func overviewCheckSuitesOverflow(detail *overviewRepoDetail) bool {
	return detail != nil &&
		detail.Default != nil &&
		detail.Default.Target != nil &&
		detail.Default.Target.CheckSuites.Total > len(detail.Default.Target.CheckSuites.Nodes)
}

func (c *apiClient) fetchOverviewHeadActions(ctx context.Context, fullName, headSHA string) ([]run, error) {
	parts := strings.SplitN(fullName, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("invalid repository name %q for Actions fallback", fullName)
	}
	if len(headSHA) != 40 {
		return nil, fmt.Errorf("invalid default-branch HEAD SHA for %s", fullName)
	}
	for _, char := range headSHA {
		if !strings.ContainsRune("0123456789abcdef", char) {
			return nil, fmt.Errorf("invalid default-branch HEAD SHA for %s", fullName)
		}
	}

	const perPage = 100
	var runs []run
	total := -1
	seen := make(map[int64]struct{})
	for page := 1; ; page++ {
		endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/runs?head_sha=%s&per_page=%d&page=%d",
			apiRoot, url.PathEscape(parts[0]), url.PathEscape(parts[1]), url.QueryEscape(headSHA), perPage, page)
		resp, err := c.request(ctx, http.MethodGet, endpoint, nil, "")
		if err != nil {
			return nil, fmt.Errorf("request Actions runs for %s HEAD %s: %w", fullName, headSHA, err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err = responseError(resp)
			resp.Body.Close()
			return nil, fmt.Errorf("request Actions runs for %s HEAD %s: %w", fullName, headSHA, err)
		}
		var payload overviewActionsRunsResponse
		err = json.NewDecoder(resp.Body).Decode(&payload)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode Actions runs for %s HEAD %s: %w", fullName, headSHA, err)
		}
		if payload.TotalCount < 0 || len(payload.WorkflowRuns) > perPage {
			return nil, fmt.Errorf("GitHub returned an invalid Actions run page for %s HEAD %s", fullName, headSHA)
		}
		if total < 0 {
			total = payload.TotalCount
		} else if payload.TotalCount != total {
			return nil, fmt.Errorf("Actions run total changed while paginating %s HEAD %s", fullName, headSHA)
		}
		for _, item := range payload.WorkflowRuns {
			if item.SHA != headSHA {
				return nil, fmt.Errorf("GitHub returned Actions run %d for a different HEAD SHA", item.ID)
			}
			if item.ID == 0 {
				return nil, fmt.Errorf("GitHub returned an Actions run without an ID for %s", fullName)
			}
			if _, duplicate := seen[item.ID]; duplicate {
				return nil, fmt.Errorf("GitHub returned duplicate Actions run %d for %s", item.ID, fullName)
			}
			seen[item.ID] = struct{}{}
			item.Status = overviewSuiteStatus(item.Status)
			runs = append(runs, item)
		}
		if len(runs) == total {
			break
		}
		if len(payload.WorkflowRuns) == 0 || len(payload.WorkflowRuns) < perPage || len(runs) > total {
			return nil, fmt.Errorf("incomplete Actions run pagination for %s HEAD %s: received %d of %d",
				fullName, headSHA, len(runs), total)
		}
	}
	return runs, nil
}

func (c *apiClient) fetchOverviewWorkflowStatusCount(ctx context.Context, fullName, status string) (int, error) {
	parts := strings.SplitN(fullName, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return 0, fmt.Errorf("invalid repository name %q for Actions status lookup", fullName)
	}
	if status != "in_progress" && status != "queued" {
		return 0, fmt.Errorf("unsupported Actions status %q", status)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/runs?status=%s&per_page=1&page=1",
		apiRoot, url.PathEscape(parts[0]), url.PathEscape(parts[1]), url.QueryEscape(status))
	resp, err := c.request(ctx, http.MethodGet, endpoint, nil, "")
	if err != nil {
		return 0, fmt.Errorf("request %s Actions runs for %s: %w", status, fullName, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err = responseError(resp)
		resp.Body.Close()
		return 0, fmt.Errorf("request %s Actions runs for %s: %w", status, fullName, err)
	}
	var payload overviewActionsRunsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		resp.Body.Close()
		return 0, fmt.Errorf("decode %s Actions runs for %s: %w", status, fullName, err)
	}
	resp.Body.Close()
	if payload.TotalCount < 0 || len(payload.WorkflowRuns) > 1 {
		return 0, fmt.Errorf("GitHub returned an invalid %s Actions count for %s", status, fullName)
	}
	if payload.TotalCount > 0 &&
		(len(payload.WorkflowRuns) != 1 || overviewSuiteStatus(payload.WorkflowRuns[0].Status) != status) {
		return 0, fmt.Errorf("GitHub returned an inconsistent %s Actions count for %s", status, fullName)
	}
	return payload.TotalCount, nil
}

func (c *apiClient) fetchOverviewWorkflowCounts(ctx context.Context, fullName string) (int, int, error) {
	running, err := c.fetchOverviewWorkflowStatusCount(ctx, fullName, "in_progress")
	if err != nil {
		return 0, 0, err
	}
	queued, err := c.fetchOverviewWorkflowStatusCount(ctx, fullName, "queued")
	if err != nil {
		return 0, 0, err
	}
	return running, queued, nil
}

func applyOverviewWorkflowCounts(repo repository, running, queued int, now time.Time) repository {
	repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = running, true
	repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = now, ""
	repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = queued, true
	repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = now, ""
	return repo
}

func applyOverviewWorkflowStatusCount(repo repository, metric string, value int, now time.Time) repository {
	switch metric {
	case "running":
		repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = value, true
		repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = now, ""
	case "queued":
		repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = value, true
		repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = now, ""
	}
	return repo
}

func markOverviewWorkflowStatusCountError(repo repository, metric string, err error) repository {
	message := "repository-wide Actions " + metric + " count lookup failed: " + err.Error()
	switch metric {
	case "running":
		repo.RunningWorkflowCountKnown, repo.RunningWorkflowError = false, message
	case "queued":
		repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowError = false, message
	}
	return repo
}

func markOverviewWorkflowCountsError(repo repository, err error) repository {
	message := "repository-wide Actions status lookup failed: " + err.Error()
	repo.RunningWorkflowCountKnown, repo.RunningWorkflowError = false, message
	repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowError = false, message
	return repo
}

func overviewLatestCIEligible(item run) bool {
	switch strings.ToLower(item.Event) {
	case "issue_comment", "pull_request_review", "pull_request_review_comment":
		return false
	}
	return strings.ToLower(item.Conclusion) != "skipped"
}

func applyOverviewActionsRuns(repo repository, runs []run, now time.Time) repository {
	latestFound := false
	var latest run
	for _, item := range runs {
		if overviewLatestCIEligible(item) &&
			(!latestFound || runUpdatedAt(item).After(runUpdatedAt(latest))) {
			latest, latestFound = item, true
		}
	}

	repo.OverviewLatestCheck = latest
	repo.OverviewLatestCheckKnown = true
	repo.OverviewLatestCheckFetchedAt, repo.OverviewLatestCheckError = now, ""
	return repo
}

func markOverviewActionsFallbackError(repo repository, err error) repository {
	message := "exact HEAD Actions fallback failed: " + err.Error()
	repo.RunningWorkflowCountKnown, repo.RunningWorkflowError = false, message
	repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowError = false, message
	repo.OverviewLatestCheckKnown, repo.OverviewLatestCheckError = false, message
	return repo
}

func shouldRefreshOverviewActions(repo repository, now time.Time) bool {
	if repo.CIKnown && !repo.HasCI {
		return false
	}
	if (repo.RunningWorkflowCountKnown && repo.RunningWorkflowCount > 0) ||
		(repo.QueuedWorkflowCountKnown && repo.QueuedWorkflowCount > 0) {
		return true
	}
	pushed := parseTime(repo.PushedAt)
	if repo.ActionsLastProbePushAt != "" && repo.PushedAt != repo.ActionsLastProbePushAt {
		return true
	}
	if latest := runUpdatedAt(repo.OverviewLatestCheck); !latest.IsZero() &&
		!latest.After(now) && now.Sub(latest) <= 24*time.Hour {
		return true
	}
	if !repo.CIKnown {
		return !pushed.IsZero() && !pushed.After(now) && now.Sub(pushed) <= 14*24*time.Hour
	}
	if repo.ActionsLastProbeAt.IsZero() {
		return true
	}
	if !pushed.IsZero() && !pushed.After(now) && now.Sub(pushed) > 14*24*time.Hour {
		return now.Sub(repo.ActionsLastProbeAt) >= 7*24*time.Hour
	}
	return true
}

func applyOverviewNoCI(repo repository, now time.Time) repository {
	repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = 0, true
	repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = now, ""
	repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = 0, true
	repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = now, ""
	repo.OverviewLatestCheck, repo.OverviewLatestCheckKnown = run{}, true
	repo.OverviewLatestCheckFetchedAt, repo.OverviewLatestCheckError = now, ""
	repo.ActionsLastProbeAt = now
	repo.ActionsLastProbePushAt = repo.PushedAt
	return repo
}

func (c *apiClient) fetchOverviewBatch(ctx context.Context, requested []repository) ([]repository, error) {
	query, err := buildOverviewBatchQuery(requested)
	if err != nil {
		for _, repo := range requested {
			if repo.GraphQLID == "" {
				return c.fetchOverviewBatchFallback(ctx, requested, fmt.Errorf("GraphQL IDs unavailable after REST discovery: %w", err)), nil
			}
		}
		return nil, err
	}
	payload, _ := json.Marshal(map[string]string{"query": query})
	resp, err := c.request(ctx, http.MethodPost, graphQLURL, bytes.NewReader(payload), "")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err = responseError(resp)
		resp.Body.Close()
		return nil, err
	}
	var result overviewBatchResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("decode Overview GraphQL batch: %w", err)
	}
	var graphQLError string
	if len(result.Errors) > 0 {
		graphQLError = result.Errors[0].Message
		return nil, fmt.Errorf("Overview GraphQL batch: %s", graphQLError)
	}
	now := time.Now()
	updated := make([]repository, 0, len(requested))
	for i, repo := range requested {
		detail := result.Data[fmt.Sprintf("r%d", i)]
		if detail == nil {
			if graphQLError == "" {
				graphQLError = "GitHub returned no detail for this repository"
			}
			return nil, fmt.Errorf("Overview GraphQL detail for %s unavailable: %s", repo.FullName, graphQLError)
		}
		enriched := applyOverviewDetail(repo, detail, now)
		now := time.Now()
		if enriched.CIKnown && !enriched.HasCI {
			enriched = applyOverviewNoCI(enriched, now)
		} else if shouldRefreshOverviewActions(enriched, now) && c.reserveOverviewActionsProbe() {
			// GitHub has no cross-repository Actions status endpoint. Poll only
			// repositories with current/recent CI evidence and obey a fleet budget.
			running, runningErr := c.fetchOverviewWorkflowStatusCount(ctx, repo.FullName, "in_progress")
			if runningErr != nil {
				if c.requestPaused() {
					updated = append(updated, enriched)
					return updated, runningErr
				}
				enriched = markOverviewWorkflowStatusCountError(enriched, "running", runningErr)
			} else {
				enriched = applyOverviewWorkflowStatusCount(enriched, "running", running, time.Now())
			}
			queued, queuedErr := c.fetchOverviewWorkflowStatusCount(ctx, repo.FullName, "queued")
			if queuedErr != nil {
				if c.requestPaused() {
					updated = append(updated, enriched)
					return updated, queuedErr
				}
				enriched = markOverviewWorkflowStatusCountError(enriched, "queued", queuedErr)
			} else {
				enriched = applyOverviewWorkflowStatusCount(enriched, "queued", queued, time.Now())
			}
			if runningErr == nil && queuedErr == nil {
				enriched.ActionsLastProbeAt = time.Now()
				enriched.ActionsLastProbePushAt = enriched.PushedAt
			}
		}
		updated = append(updated, enriched)
	}
	return updated, nil
}

// fetchOverviewRepositories is retained as a synchronous helper for tests and
// non-interactive callers. The TUI uses discovery + streamed batches instead.
func (c *apiClient) fetchOverviewRepositories(ctx context.Context, previous []repository) ([]repository, error) {
	_, repos, err := c.fetchOverviewRepositoryList(ctx, previous)
	if err != nil {
		return nil, err
	}
	size := overviewGraphQLBatchSize()
	for start := 0; start < len(repos); start += size {
		end := min(start+size, len(repos))
		batch, err := c.fetchOverviewBatch(ctx, repos[start:end])
		if err != nil {
			for i := start; i < end; i++ {
				repos[i].OverviewPending = false
				repos[i].OverviewCountsError = err.Error()
				repos[i].RunningWorkflowError = err.Error()
				repos[i].QueuedWorkflowError = err.Error()
				repos[i].OverviewLatestCheckError = err.Error()
			}
			continue
		}
		copy(repos[start:end], batch)
	}
	return repos, nil
}

func fetchOverviewCmd(c *apiClient, login string, previous []repository) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		discoveredLogin, repos, err := c.fetchOverviewRepositoryList(ctx, previous)
		if discoveredLogin == "" {
			discoveredLogin = login
		}
		return overviewMsg{login: discoveredLogin, repos: repos, err: err}
	}
}

func fetchOverviewBatchCmd(c *apiClient, requested []repository) tea.Cmd {
	snapshot := append([]repository(nil), requested...)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
		defer cancel()
		repos, err := c.fetchOverviewBatch(ctx, snapshot)
		return overviewBatchMsg{requested: snapshot, repos: repos, err: err}
	}
}
