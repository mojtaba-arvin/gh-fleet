package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	ID            string          `json:"id"`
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

type overviewBatchResponse struct {
	Data   map[string]*overviewRepoDetail `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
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

func buildOverviewBatchQuery(repos []repository) (string, error) {
	if len(repos) == 0 || len(repos) > overviewGraphQLBatchSizeMax {
		return "", fmt.Errorf("Overview GraphQL batch size must be between 1 and %d", overviewGraphQLBatchSizeMax)
	}
	var query strings.Builder
	query.WriteString("query { rateLimit { cost remaining resetAt }")
	for i, repo := range repos {
		if repo.GraphQLID == "" {
			return "", fmt.Errorf("repository %q has no GraphQL node ID", repo.FullName)
		}
		fmt.Fprintf(&query, "\n r%d: node(id:%s) { ... on Repository { nameWithOwner issues(states:OPEN, first:1) { totalCount } pullRequests(states:OPEN, first:1) { totalCount } refs(refPrefix:\"refs/heads/\", first:1) { totalCount } defaultBranchRef { name", i, strconv.Quote(repo.GraphQLID))
		query.WriteString(" } } }")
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
	var suites []overviewCheckSuite
	totalSuites := 0
	if detail.Default == nil {
		repo.OverviewLatestCheckKnown = false
		repo.OverviewLatestCheckError = "default branch unavailable"
		return repo
	}
	if detail.Default.Target == nil {
		if !repo.OverviewLatestCheckKnown {
			repo.OverviewLatestCheckError = "default-branch CI has not been sampled yet"
		}
		return repo
	}
	repo.OverviewLatestCheck = run{}
	repo.OverviewLatestCheckKnown = true
	repo.OverviewLatestCheckFetchedAt = now
	repo.OverviewLatestCheckError = ""
	suites = detail.Default.Target.CheckSuites.Nodes
	totalSuites = detail.Default.Target.CheckSuites.Total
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

	// CI run counts are derived from the bounded GraphQL branch/check-suite snapshot.
	// The snapshot is explicitly marked partial when any nested connection is truncated.
	if totalSuites > len(suites) {
		errText := fmt.Sprintf("default-branch HEAD has more than %d check suites; latest check unavailable", overviewChecksPerRepository)
		repo.OverviewLatestCheckKnown = false
		repo.OverviewLatestCheckError = errText
	}
	return repo
}


func applyOverviewWorkflowCounts(repo repository, running, queued int, now time.Time) repository {
	repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = running, true
	repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = now, ""
	repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = queued, true
	repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = now, ""
	return repo
}

// These helpers keep the two displayed counters independently updateable when
// applying a partial GraphQL result. They do not issue network requests.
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
	message := "repository-wide GraphQL " + metric + " count unavailable: " + err.Error()
	switch metric {
	case "running":
		repo.RunningWorkflowCountKnown, repo.RunningWorkflowError = false, message
	case "queued":
		repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowError = false, message
	}
	return repo
}



const (
	overviewActiveCIPollInterval    = time.Minute
	overviewRecentCIPollInterval    = 15 * time.Minute
	overviewRecentPushInterval      = 5 * time.Minute
	overviewWarmRepoPollInterval    = time.Hour
	overviewDormantRepoPollInterval = 7 * 24 * time.Hour
)

func shouldRefreshOverviewActions(repo repository, now time.Time) bool {
	if repo.CIKnown && !repo.HasCI {
		return false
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

func (c *apiClient) fetchOverviewBatch(ctx context.Context, requested []repository) ([]repository, error) {
	for i := range requested {
		requested[i].OverviewActionsProbe = shouldRefreshOverviewActions(requested[i], time.Now()) && c.reserveOverviewActionsProbe()
	}
	query, err := buildOverviewBatchQuery(requested)
	if err != nil { return nil, err }
	payload, _ := json.Marshal(map[string]string{"query": query})
	resp, err := c.request(ctx, http.MethodPost, graphQLURL, bytes.NewReader(payload), "")
	if err != nil { return nil, err }
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err = responseError(resp); resp.Body.Close(); return nil, err
	}
	responseBody, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil { return nil, fmt.Errorf("read Overview GraphQL batch: %w", readErr) }
	var result overviewBatchResponse
	if err := json.Unmarshal(responseBody, &result); err != nil { return nil, fmt.Errorf("decode Overview GraphQL batch: %w", err) }
	var budget struct { Data struct { RateLimit overviewGraphQLRateLimit `json:"rateLimit"` } `json:"data"` }
	if err := json.Unmarshal(responseBody, &budget); err == nil { c.observeGraphQLRateLimit(budget.Data.RateLimit) }
	if len(result.Errors) > 0 {
		c.pauseForGraphQLFailure(result.Errors[0].Message)
		return nil, fmt.Errorf("Overview GraphQL batch: %s", result.Errors[0].Message)
	}
	now := time.Now()
	updated := make([]repository, 0, len(requested))
	var candidates []repository
	for i, repo := range requested {
		detail := result.Data[fmt.Sprintf("r%d", i)]
		if detail == nil { return updated, fmt.Errorf("Overview GraphQL detail for %s unavailable: GitHub returned no detail", repo.FullName) }
		enriched := applyOverviewDetail(repo, detail, now)
		if enriched.CIKnown && !enriched.HasCI {
			enriched = applyOverviewNoCI(enriched, now)
		} else if enriched.OverviewActionsProbe {
			candidates = append(candidates, enriched)
		}
		updated = append(updated, enriched)
	}
	// Only repositories admitted by the activity-aware scheduler receive a second,
	// GraphQL-only branch/check-suite snapshot. No per-repository REST fan-out.
	for start := 0; start < len(candidates); start += 10 {
		end := min(start+10, len(candidates))
		snapshot, snapshotErr := c.fetchRepositoryCISnapshot(ctx, candidates[start:end])
		for _, item := range snapshot {
			for i := range updated {
				if updated[i].FullName == item.FullName { updated[i] = item; break }
			}
		}
		if snapshotErr != nil { return updated, snapshotErr }
	}
	return updated, nil
}
// fetchOverviewRepositories is retained as a synchronous helper for tests and
// non-interactive callers. The TUI uses discovery + streamed batches instead.
func (c *apiClient) fetchOverviewRepositories(ctx context.Context, previous []repository) ([]repository, error) {
	c.resetOverviewActionsBudget(10)
	_, repos, err := c.fetchOverviewRepositoryList(ctx, previous)
	if err != nil {
		return nil, err
	}
	size := overviewGraphQLBatchSize()
	for start := 0; start < len(repos); start += size {
		end := min(start+size, len(repos))
		batch, err := c.fetchOverviewBatch(ctx, repos[start:end])
		if err != nil {
			return repos, fmt.Errorf("Overview batch %d-%d: %w", start+1, end, err)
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
