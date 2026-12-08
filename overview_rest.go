package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

const overviewActionsConcurrency = 4

// Keep the GraphQL overview deliberately small: one connection page for up to
// 100 repositories and only scalar counts from the three repository connections.
const overviewGraphQLQuery = "query($after:String) { viewer { login repositories(first:100, after:$after, affiliations:[OWNER,COLLABORATOR,ORGANIZATION_MEMBER]) { nodes { nameWithOwner name url isPrivate pushedAt issues(states:OPEN,first:1) { totalCount } pullRequests(states:OPEN,first:1) { totalCount } refs(refPrefix:\"refs/heads/\",first:1) { totalCount } } pageInfo { hasNextPage endCursor } } } }"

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
	FullName string `json:"nameWithOwner"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Private  bool   `json:"isPrivate"`
	PushedAt string `json:"pushedAt"`
	Issues   struct {
		Total int `json:"totalCount"`
	} `json:"issues"`
	PRs struct {
		Total int `json:"totalCount"`
	} `json:"pullRequests"`
	Branches struct {
		Total int `json:"totalCount"`
	} `json:"refs"`
}

type overviewWorkflowRunsResponse struct {
	TotalCount   int   `json:"total_count"`
	WorkflowRuns []run `json:"workflow_runs"`
}

type overviewRunCount struct {
	TotalCount int `json:"total_count"`
}

// fetchOverviewRepositories uses one lightweight GraphQL request per 100
// repositories for metadata and exact issue/PR/branch counts. Actions has no
// cross-repository runs endpoint, so it uses one 100-run sample per repository;
// only repositories with more than 100 runs need two extra exact status counts.
func (c *apiClient) fetchOverviewRepositories(ctx context.Context, previous []repository) ([]repository, error) {
	old := make(map[string]repository, len(previous))
	for _, repo := range previous {
		old[repo.FullName] = repo
	}

	var repos []repository
	var after string
	for {
		payload, _ := json.Marshal(map[string]any{
			"query":     overviewGraphQLQuery,
			"variables": map[string]any{"after": nullable(after)},
		})
		resp, err := c.request(ctx, http.MethodPost, graphQLURL, bytes.NewReader(payload), "")
		if err != nil {
			return nil, fmt.Errorf("load Overview repository metrics: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err = responseError(resp)
			resp.Body.Close()
			return nil, fmt.Errorf("load Overview repository metrics: %w", err)
		}
		var page overviewGraphQLResponse
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode Overview GraphQL page: %w", err)
		}
		if len(page.Errors) > 0 {
			return nil, fmt.Errorf("Overview GraphQL: %s", page.Errors[0].Message)
		}
		fetchedAt := time.Now()
		for _, item := range page.Data.Viewer.Repositories.Nodes {
			if item.FullName == "" {
				continue
			}
			repo, ok := old[item.FullName]
			if !ok {
				repo = repository{FullName: item.FullName, Name: item.Name}
			}
			repo.FullName = item.FullName
			repo.Name = item.Name
			repo.URL = item.URL
			repo.Private = item.Private
			repo.PushedAt = item.PushedAt
			repo.Issues = item.Issues.Total
			repo.PRs = item.PRs.Total
			repo.BranchN = item.Branches.Total
			repo.OverviewCountsKnown = true
			repo.OverviewCountsFetchedAt = fetchedAt
			repo.OverviewCountsError = ""
			repo.Fetched = fetchedAt
			repos = append(repos, repo)
		}
		if !page.Data.Viewer.Repositories.Page.HasNext {
			break
		}
		if page.Data.Viewer.Repositories.Page.End == "" || page.Data.Viewer.Repositories.Page.End == after {
			return nil, fmt.Errorf("Overview GraphQL pagination did not advance")
		}
		after = page.Data.Viewer.Repositories.Page.End
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].FullName < repos[j].FullName })

	sem := make(chan struct{}, overviewActionsConcurrency)
	var wg sync.WaitGroup
	for i := range repos {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				markOverviewActionsError(&repos[i], ctx.Err())
				return
			}
			defer func() { <-sem }()
			repos[i] = c.fetchOverviewActions(ctx, repos[i].FullName, repos[i])
		}()
	}
	wg.Wait()

	// Overview is a chronological repository inventory: most recently pushed first.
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
	return repos, nil
}

func overviewRepoPriority(repo repository) int {
	if repo.LatestWorkflowRunKnown && repo.LatestWorkflowRun.Status == "completed" {
		switch repo.LatestWorkflowRun.Conclusion {
		case "failure", "startup_failure", "timed_out", "action_required":
			return 0
		}
	}
	now := time.Now()
	runningCountFresh := repo.RunningWorkflowCountKnown && repo.RunningWorkflowError == "" &&
		!repo.RunningWorkflowFetchedAt.IsZero() && now.Sub(repo.RunningWorkflowFetchedAt) <= allRefreshInterval
	if (runningCountFresh && repo.RunningWorkflowCount > 0) ||
		(repo.LatestWorkflowRunKnown && isCurrentRunning(repo.LatestWorkflowRun, now)) {
		return 1
	}
	if (repo.QueuedWorkflowCountKnown && repo.QueuedWorkflowCount > 0) ||
		(repo.LatestWorkflowRunKnown && (repo.LatestWorkflowRun.Status == "queued" || repo.LatestWorkflowRun.Status == "waiting")) {
		return 2
	}
	if !repo.RunningWorkflowCountKnown || !repo.QueuedWorkflowCountKnown || !repo.LatestWorkflowRunKnown || !repo.OverviewCountsKnown {
		return 3
	}
	return 4
}

func markOverviewActionsError(repo *repository, err error) {
	if err == nil {
		return
	}
	message := err.Error()
	repo.RunningWorkflowCountKnown = false
	repo.QueuedWorkflowCountKnown = false
	repo.RunningWorkflowError = message
	repo.QueuedWorkflowError = message
	repo.LatestWorkflowRunError = message
}

func (c *apiClient) fetchOverviewActions(ctx context.Context, fullName string, previous repository) repository {
	repo := previous
	endpoint := fmt.Sprintf("%s/repos/%s/actions/runs?per_page=100", apiRoot, fullName)
	key := "overview-actions-all:" + fullName
	resp, err := c.request(ctx, http.MethodGet, endpoint, nil, key)
	latestNotModified := false
	if err != nil {
		repo.LatestWorkflowRunError = err.Error()
	} else if resp.StatusCode == http.StatusNotModified {
		resp.Body.Close()
		if repo.LatestWorkflowRunKnown {
			latestNotModified = true
			repo.LatestWorkflowRunFetchedAt = time.Now()
			repo.LatestWorkflowRunError = ""
		} else {
			c.deleteETag(key)
			resp, err = c.request(ctx, http.MethodGet, endpoint, nil, "")
			if err != nil {
				repo.LatestWorkflowRunError = err.Error()
			} else {
				c.applyLatestAndSampleCounts(fullName, &repo, resp)
			}
		}
	} else {
		c.applyLatestAndSampleCounts(fullName, &repo, resp)
	}

	// A complete 100-run sample is sufficient to derive both exact counters.
	// If it was truncated, or the sample failed, validate/fetch the two exact
	// status totals independently. Their own ETags avoid unnecessary payloads.
	if repo.LatestWorkflowRunError != "" || !repo.ActionsSampleComplete || !repo.RunningWorkflowCountKnown || !repo.QueuedWorkflowCountKnown {
		count, fetched, countErr := c.fetchOverviewStatusCount(ctx, fullName, "in_progress", repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown)
		if countErr != nil {
			repo.RunningWorkflowCountKnown = false
			repo.RunningWorkflowError = countErr.Error()
		} else {
			repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = count, true
			repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = fetched, ""
		}
		count, fetched, countErr = c.fetchOverviewStatusCount(ctx, fullName, "queued", repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown)
		if countErr != nil {
			repo.QueuedWorkflowCountKnown = false
			repo.QueuedWorkflowError = countErr.Error()
		} else {
			repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = count, true
			repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = fetched, ""
		}
		return repo
	}

	// A 304 on a complete sample validates the counters derived from that same
	// sample, so refresh their validation timestamps without extra requests.
	if latestNotModified {
		// The cached run sample may be unchanged while an in_progress run
		// crosses the live-running age threshold. Recount the filtered live
		// status on every 304 instead of refreshing an aging cached count.
		count, fetched, countErr := c.fetchOverviewStatusCount(ctx, fullName, "in_progress", repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown)
		if countErr != nil {
			repo.RunningWorkflowError = countErr.Error()
		} else {
			repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = count, true
			repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = fetched, ""
		}
		if repo.QueuedWorkflowCountKnown {
			repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = time.Now(), ""
		}
	}
	return repo
}

func (c *apiClient) applyLatestAndSampleCounts(fullName string, repo *repository, resp *http.Response) {
	if resp == nil {
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := responseError(resp)
		resp.Body.Close()
		repo.LatestWorkflowRunError = err.Error()
		return
	}
	var result overviewWorkflowRunsResponse
	err := json.NewDecoder(resp.Body).Decode(&result)
	resp.Body.Close()
	if err != nil {
		repo.LatestWorkflowRunError = fmt.Errorf("decode latest Actions run for %s: %w", fullName, err).Error()
		return
	}
	now := time.Now()
	repo.LatestWorkflowRunKnown = true
	repo.LatestWorkflowRunFetchedAt = now
	repo.LatestWorkflowRunError = ""
	if len(result.WorkflowRuns) > 0 {
		repo.LatestWorkflowRun = result.WorkflowRuns[0]
	} else {
		repo.LatestWorkflowRun = run{}
	}
	repo.ActionsSampleComplete = result.TotalCount <= len(result.WorkflowRuns)
	if repo.ActionsSampleComplete {
		running, queued := countOverviewRunStatuses(result.WorkflowRuns, now)
		repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = running, true
		repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = now, ""
		repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = queued, true
		repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = now, ""
		return
	}
	// The sample is truncated. Never present sample counts as exact totals;
	// the caller will query the two status-filtered total_count endpoints.
	repo.RunningWorkflowError = "workflow run sample truncated; exact count required"
	repo.QueuedWorkflowError = "workflow run sample truncated; exact count required"
}

func countOverviewRunStatuses(runs []run, now time.Time) (running, queued int) {
	for _, item := range runs {
		switch item.Status {
		case "in_progress":
			if isCurrentRunning(item, now) {
				running++
			}
		case "queued":
			queued++
		}
	}
	return running, queued
}

func (c *apiClient) fetchOverviewStatusCount(ctx context.Context, fullName, status string, previous int, known bool) (int, time.Time, error) {
	key := "overview-actions-" + status + ":" + fullName
	if status != "in_progress" {
		endpoint := fmt.Sprintf("%s/repos/%s/actions/runs?status=%s&per_page=1", apiRoot, fullName, status)
		resp, err := c.request(ctx, http.MethodGet, endpoint, nil, key)
		if err != nil {
			return 0, time.Time{}, err
		}
		if resp.StatusCode == http.StatusNotModified {
			resp.Body.Close()
			if known {
				return previous, time.Now(), nil
			}
			c.deleteETag(key)
			resp, err = c.request(ctx, http.MethodGet, endpoint, nil, "")
			if err != nil {
				return 0, time.Time{}, err
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err = responseError(resp)
			resp.Body.Close()
			return 0, time.Time{}, err
		}
		var result overviewRunCount
		err = json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()
		if err != nil {
			return 0, time.Time{}, fmt.Errorf("decode %s Actions count for %s: %w", status, fullName, err)
		}
		return result.TotalCount, time.Now(), nil
	}

	// GitHub's status=in_progress total_count includes runs that can remain
	// stuck for many hours. Count only runs whose start time is within the
	// live-running window, paging the complete filtered result when necessary.
	const pageSize, maxPages = 100, 10
	total, reportedTotal := 0, 0
	for page := 1; page <= maxPages; page++ {
		endpoint := fmt.Sprintf("%s/repos/%s/actions/runs?status=in_progress&per_page=%d&page=%d", apiRoot, fullName, pageSize, page)
		resp, err := c.request(ctx, http.MethodGet, endpoint, nil, "")
		if err != nil {
			return 0, time.Time{}, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err = responseError(resp)
			resp.Body.Close()
			return 0, time.Time{}, err
		}
		var result overviewWorkflowRunsResponse
		err = json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()
		if err != nil {
			return 0, time.Time{}, fmt.Errorf("decode in-progress Actions runs for %s: %w", fullName, err)
		}
		if page == 1 {
			reportedTotal = result.TotalCount
		}
		now := time.Now()
		for _, item := range result.WorkflowRuns {
			if isCurrentRunning(item, now) {
				total++
			}
		}
		if len(result.WorkflowRuns) < pageSize || page*pageSize >= reportedTotal {
			return total, time.Now(), nil
		}
	}
	return 0, time.Time{}, fmt.Errorf("in-progress Actions sample for %s exceeds %d runs; refusing to report a partial running count", fullName, pageSize*maxPages)
}

func (c *apiClient) deleteETag(key string) {
	c.mu.Lock()
	delete(c.etags, key)
	c.mu.Unlock()
}

type overviewMsg struct {
	login string
	repos []repository
	err   error
}

func fetchOverviewCmd(c *apiClient, login string, previous []repository) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		repos, err := c.fetchOverviewRepositories(ctx, previous)
		return overviewMsg{login: login, repos: repos, err: err}
	}
}
