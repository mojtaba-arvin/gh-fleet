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
	var login, after string
	for {
		payload, _ := json.Marshal(map[string]any{
			"query": overviewGraphQLQuery,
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
		login = page.Data.Viewer.Login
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

	// Surface failed or active repositories first, then most recently pushed.
	sort.SliceStable(repos, func(i, j int) bool {
		pi, pj := overviewRepoPriority(repos[i]), overviewRepoPriority(repos[j])
		if pi != pj {
			return pi < pj
		}
		ti, tj := parseTime(repos[i].PushedAt), parseTime(repos[j].PushedAt)
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return repos[i].FullName < repos[j].FullName
	})
	return repos, nil
}

func overviewRepoPriority(repo repository) int {
	if repo.LatestWorkflowRunKnown && repo.LatestWorkflowRun.Status == "completed" && repo.LatestWorkflowRun.Conclusion == "failure" {
		return 0
	}
	if repo.RunningWorkflowCountKnown && repo.RunningWorkflowCount > 0 {
		return 1
	}
	if repo.QueuedWorkflowCountKnown && repo.QueuedWorkflowCount > 0 {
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
	repo.RunningWorkflowError = message
	repo.QueuedWorkflowError = message
	repo.LatestWorkflowRunError = message
}

func (c *apiClient) fetchOverviewActions(ctx context.Context, fullName string, previous repository) repository {
	repo := previous
	endpoint := fmt.Sprintf("%s/repos/%s/actions/runs?per_page=100", apiRoot, fullName)
	key := "overview-actions-all:" + fullName
	resp, err := c.request(ctx, http.MethodGet, endpoint, nil, key)
	if err != nil {
		repo.LatestWorkflowRunError = err.Error()
	} else if resp.StatusCode == http.StatusNotModified {
		resp.Body.Close()
		if repo.LatestWorkflowRunKnown {
			repo.LatestWorkflowRunFetchedAt = time.Now()
			repo.LatestWorkflowRunError = ""
		} else {
			c.deleteETag(key)
			resp, err = c.request(ctx, http.MethodGet, endpoint, nil, "")
			if err != nil {
				repo.LatestWorkflowRunError = err.Error()
			} else {
				c.applyLatestAndSampleCounts(ctx, fullName, &repo, resp)
			}
		}
	} else {
		c.applyLatestAndSampleCounts(ctx, fullName, &repo, resp)
	}

	// A 304 validates the previous complete sample. If old cache data lacks one
	// of the new counters, fetch just that exact counter rather than invent zero.
	if repo.LatestWorkflowRunError != "" {
		// The latest-run endpoint failed. Keep the last known counters but mark
		// them stale; only fetch a filtered count if no cached value exists.
		if repo.RunningWorkflowCountKnown {
			repo.RunningWorkflowError = repo.LatestWorkflowRunError
		} else {
			count, fetched, countErr := c.fetchOverviewStatusCount(ctx, fullName, "in_progress", 0, false)
			if countErr != nil {
				repo.RunningWorkflowError = countErr.Error()
			} else {
				repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = count, true
				repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = fetched, ""
			}
		}
		if repo.QueuedWorkflowCountKnown {
			repo.QueuedWorkflowError = repo.LatestWorkflowRunError
		} else {
			count, fetched, countErr := c.fetchOverviewStatusCount(ctx, fullName, "queued", 0, false)
			if countErr != nil {
				repo.QueuedWorkflowError = countErr.Error()
			} else {
				repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = count, true
				repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = fetched, ""
			}
		}
		return repo
	}
	if repo.RunningWorkflowCountKnown && repo.QueuedWorkflowCountKnown &&
		repo.RunningWorkflowError == "" && repo.QueuedWorkflowError == "" {
		return repo
	}
	// The 100-run sample was truncated, or the cache lacked a count. Fetch
	// only the exact status counters needed; never present sample sizes as totals.
	if !repo.RunningWorkflowCountKnown || repo.RunningWorkflowError != "" {
		count, fetched, countErr := c.fetchOverviewStatusCount(ctx, fullName, "in_progress", repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown)
		if countErr != nil {
			repo.RunningWorkflowError = countErr.Error()
		} else {
			repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = count, true
			repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = fetched, ""
		}
	}
	if !repo.QueuedWorkflowCountKnown || repo.QueuedWorkflowError != "" {
		count, fetched, countErr := c.fetchOverviewStatusCount(ctx, fullName, "queued", repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown)
		if countErr != nil {
			repo.QueuedWorkflowError = countErr.Error()
		} else {
			repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = count, true
			repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = fetched, ""
		}
	}
	return repo
}

func (c *apiClient) applyLatestAndSampleCounts(ctx context.Context, fullName string, repo *repository, resp *http.Response) {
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
	if result.TotalCount <= len(result.WorkflowRuns) {
		running, queued := countOverviewRunStatuses(result.WorkflowRuns)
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

func countOverviewRunStatuses(runs []run) (running, queued int) {
	for _, item := range runs {
		switch item.Status {
		case "in_progress":
			running++
		case "queued":
			queued++
		}
	}
	return running, queued
}

func (c *apiClient) fetchOverviewStatusCount(ctx context.Context, fullName, status string, previous int, known bool) (int, time.Time, error) {
	key := "overview-actions-" + status + ":" + fullName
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
		repos, fetchedLogin, err := c.fetchOverviewRepositories(ctx, previous)
		if login == "" {
			login = fetchedLogin
		}
		return overviewMsg{login: login, repos: repos, err: err}
	}
}
