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
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	overviewGraphQLBatchSizeDefault = 25
	overviewGraphQLBatchSizeMax     = 25
	overviewBatchConcurrency        = 4
	overviewActionsProbeBudget       = 50
)

// Discovery deliberately returns only fields needed to identify and order repositories.
// Actions counts are fetched later through narrowly allowlisted, status-filtered REST queries.
const overviewGraphQLQuery = `query($after:String) {
	rateLimit { cost remaining resetAt }
	viewer {
		login
		repositories(first:50, after:$after, affiliations:[OWNER,COLLABORATOR,ORGANIZATION_MEMBER]) {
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

type overviewGraphQLRateLimit struct {
	Cost      int    `json:"cost"`
	Remaining int    `json:"remaining"`
	ResetAt   string `json:"resetAt"`
}

type overviewGraphQLResponse struct {
	Data struct {
		RateLimit overviewGraphQLRateLimit `json:"rateLimit"`
		Viewer    struct {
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
	NodeID        string          `json:"id"`
	FullName      string          `json:"nameWithOwner"`
	Name          string          `json:"name"`
	URL           string          `json:"url"`
	Private       bool            `json:"isPrivate"`
	PushedAt      string          `json:"pushedAt"`
	WorkflowFiles json.RawMessage `json:"object"`
	Default       struct {
		Name string `json:"name"`
	} `json:"defaultBranchRef"`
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
		c.observeGraphQLRateLimit(page.Data.RateLimit)
		if len(page.Errors) > 0 {
			c.pauseForGraphQLFailure(page.Errors[0].Message)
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
			// Cached ERR values came from the removed Actions REST count path.
			// Keep the cached numbers and timestamps, but do not keep that obsolete error state.
			repo.RunningWorkflowError, repo.QueuedWorkflowError = "", ""
			repo.FullName, repo.Name, repo.URL = item.FullName, item.Name, item.URL
			repo.NodeID = item.NodeID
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
				for _, entry := range workflowTree.Entries {
					name := strings.ToLower(entry.Name)
					if entry.Type == "blob" && (strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml")) {
						repo.WorkflowCount++
					}
				}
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
		active := func(repo repository) bool {
			return (repo.RunningWorkflowCountKnown && repo.RunningWorkflowCount > 0) ||
				(repo.QueuedWorkflowCountKnown && repo.QueuedWorkflowCount > 0) ||
				repo.OverviewLatestCheck.Status == "in_progress" ||
				overviewSuiteStatus(repo.OverviewLatestCheck.Status) == "queued"
		}
		ai, aj := active(repos[i]), active(repos[j])
		if ai != aj {
			return ai
		}
		li, lj := repos[i].ActionsLastProbeAt, repos[j].ActionsLastProbeAt
		if !li.Equal(lj) {
			if li.IsZero() {
				return true
			}
			if lj.IsZero() {
				return false
			}
			return li.Before(lj)
		}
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

func applyOverviewWorkflowCounts(repo repository, running, queued int, now time.Time) repository {
	repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = running, true
	repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = now, ""
	repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = queued, true
	repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = now, ""
	return repo
}

const (
	overviewActiveCIPollInterval    = 3 * time.Minute
	overviewRecentCIPollInterval    = 15 * time.Minute
	overviewRecentPushInterval      = 5 * time.Minute
	overviewWarmRepoPollInterval    = time.Hour
	overviewDormantRepoPollInterval = 7 * 24 * time.Hour
)

func shouldRefreshOverviewActions(repo repository, now time.Time) bool {
	if repo.CIKnown && !repo.HasCI {
		return false
	}
	if repo.HasCI && repo.ActionsCountVersion < 2 {
		return true
	}
	pushed := parseTime(repo.PushedAt)
	if repo.ActionsLastProbePushAt != "" && repo.PushedAt != repo.ActionsLastProbePushAt {
		return true
	}
	if repo.ActionsLastProbeAt.IsZero() {
		if repo.CIKnown {
			return repo.HasCI
		}
		return !pushed.IsZero() && !pushed.After(now) && now.Sub(pushed) <= 14*24*time.Hour
	}

	latest := repo.OverviewLatestCheck
	active := (repo.RunningWorkflowCountKnown && repo.RunningWorkflowCount > 0) ||
		(repo.QueuedWorkflowCountKnown && repo.QueuedWorkflowCount > 0) ||
		latest.Status == "in_progress" || overviewSuiteStatus(latest.Status) == "queued"
	if active {
		return now.Sub(repo.ActionsLastProbeAt) >= overviewActiveCIPollInterval
	}
	if latestAt := runUpdatedAt(latest); !latestAt.IsZero() && !latestAt.After(now) &&
		now.Sub(latestAt) <= 24*time.Hour {
		return now.Sub(repo.ActionsLastProbeAt) >= overviewRecentCIPollInterval
	}
	if pushed.IsZero() || pushed.After(now) {
		return false
	}
	age := now.Sub(pushed)
	switch {
	case age <= 3*24*time.Hour:
		return now.Sub(repo.ActionsLastProbeAt) >= overviewRecentPushInterval
	case age <= 14*24*time.Hour:
		return now.Sub(repo.ActionsLastProbeAt) >= overviewWarmRepoPollInterval
	default:
		return now.Sub(repo.ActionsLastProbeAt) >= overviewDormantRepoPollInterval
	}
}

func applyOverviewNoCI(repo repository, now time.Time) repository {
	repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = 0, true
	repo.ActionsCountVersion = 2
	repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = now, ""
	repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = 0, true
	repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = now, ""
	repo.OverviewLatestCheck, repo.OverviewLatestCheckKnown = run{}, true
	repo.OverviewLatestCheckFetchedAt, repo.OverviewLatestCheckError = now, ""
	repo.CIRunsTruncated = false
	repo.Runs = nil
	repo.ActionsLastProbeAt = now
	repo.ActionsLastProbePushAt = repo.PushedAt
	return repo
}

type workflowRunCountResponse struct {
	TotalCount int `json:"total_count"`
}

var overviewWorkflowRunStatuses = []string{"in_progress", "queued", "pending", "waiting", "requested"}

func (c *apiClient) fetchWorkflowRunCount(ctx context.Context, fullName, status string) (int, error) {
	parts := strings.SplitN(fullName, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return 0, fmt.Errorf("invalid repository name %q", fullName)
	}
	query := url.Values{}
	query.Set("status", status)
	query.Set("per_page", "1")
	endpoint := "https://api.github.com/repos/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1]) + "/actions/runs?" + query.Encode()
	resp, err := c.request(ctx, http.MethodGet, endpoint, nil, "")
	if err != nil {
		return 0, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err = responseError(resp)
		resp.Body.Close()
		return 0, fmt.Errorf("list %s workflow runs for %s: %w", status, fullName, err)
	}
	defer resp.Body.Close()
	var result workflowRunCountResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, fmt.Errorf("decode %s workflow-run count for %s: %w", status, fullName, err)
	}
	if result.TotalCount < 0 {
		return 0, fmt.Errorf("GitHub returned a negative %s workflow-run count for %s", status, fullName)
	}
	return result.TotalCount, nil
}

// fetchRepositoryWorkflowCounts uses GitHub's authoritative Actions run filters.
// total_count is exact and does not depend on branch or commit sampling.
func (c *apiClient) fetchRepositoryWorkflowCounts(ctx context.Context, repo repository) (repository, error) {
	running, err := c.fetchWorkflowRunCount(ctx, repo.FullName, "in_progress")
	if err != nil {
		return repo, err
	}
	queued := 0
	for _, status := range overviewWorkflowRunStatuses[1:] {
		count, countErr := c.fetchWorkflowRunCount(ctx, repo.FullName, status)
		if countErr != nil {
			return repo, countErr
		}
		queued += count
	}
	now := time.Now()
	repo = applyOverviewWorkflowCounts(repo, running, queued, now)
	repo.ActionsLastProbeAt = now
	repo.ActionsLastProbePushAt = repo.PushedAt
	repo.ActionsCountVersion = 2
	repo.CIRunsTruncated = false
	repo.Runs = nil
	repo.OverviewLatestCheck = run{}
	repo.OverviewLatestCheckKnown = false
	repo.OverviewLatestCheckFetchedAt = now
	repo.OverviewLatestCheckError = ""
	repo.CIFetchedAt = now
	repo.Fetched = now
	repo.CIKnown = true
	return repo, nil
}

func (c *apiClient) fetchOverviewBatch(ctx context.Context, requested []repository) ([]repository, error) {
	now := time.Now()
	updated := make([]repository, len(requested))
	type candidate struct {
		index int
		repo  repository
	}
	var candidates []candidate
	for i, repo := range requested {
		repo.OverviewPending = false
		repo.OverviewActionsProbe = false
		if repo.CIKnown && !repo.HasCI {
			updated[i] = applyOverviewNoCI(repo, now)
			continue
		}
		if shouldRefreshOverviewActions(repo, now) && c.reserveOverviewActionsProbe() {
			repo.OverviewActionsProbe = true
			candidates = append(candidates, candidate{index: i, repo: repo})
		}
		updated[i] = repo
	}

	// Four workers share the API client's global concurrency, pacing, and
	// rate-limit controls. Each repository needs one count query per run state.
	sem := make(chan struct{}, overviewBatchConcurrency)
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var batchErr error
	for _, item := range candidates {
		wg.Add(1)
		go func(item candidate) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				errMu.Lock()
				if batchErr == nil {
					batchErr = ctx.Err()
				}
				errMu.Unlock()
				return
			}
			defer func() { <-sem }()
			enriched, err := c.fetchRepositoryWorkflowCounts(ctx, item.repo)
			if err != nil {
				updated[item.index].RunningWorkflowError = err.Error()
				updated[item.index].QueuedWorkflowError = err.Error()
				errMu.Lock()
				if batchErr == nil {
					batchErr = fmt.Errorf("%s: %w", item.repo.FullName, err)
				}
				errMu.Unlock()
				return
			}
			enriched.OverviewPending = false
			enriched.OverviewActionsProbe = false
			updated[item.index] = enriched
		}(item)
	}
	wg.Wait()
	return updated, batchErr
}

func (c *apiClient) fetchOverviewRepositories(ctx context.Context, previous []repository) ([]repository, error) {
	c.resetOverviewActionsBudget(overviewActionsProbeBudget)
	_, repos, err := c.fetchOverviewRepositoryList(ctx, previous)
	if err != nil {
		return nil, err
	}
	size := overviewGraphQLBatchSize()
	for start := 0; start < len(repos); start += size {
		end := min(start+size, len(repos))
		batch, err := c.fetchOverviewBatch(ctx, repos[start:end])
		if len(batch) > 0 {
			copy(repos[start:end], batch)
		}
		if err != nil {
			return repos, fmt.Errorf("Overview batch %d-%d: %w", start+1, end, err)
		}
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
