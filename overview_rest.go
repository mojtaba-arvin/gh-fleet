package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	overviewGraphQLBatchSizeDefault = 5
	overviewGraphQLBatchSizeMax     = 10
	overviewBatchConcurrency        = 2
	overviewChecksPerRepository     = 20
)

// Discovery deliberately returns only fields needed to identify and order repositories.
// Metrics and CI details are fetched later in bounded GraphQL batches.
const overviewGraphQLQuery = `query($after:String) {
	viewer {
		login
		repositories(first:100, after:$after, affiliations:[OWNER,COLLABORATOR,ORGANIZATION_MEMBER]) {
			nodes {
				nameWithOwner
				name
				url
				isPrivate
				pushedAt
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
	FullName string `json:"nameWithOwner"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Private  bool   `json:"isPrivate"`
	PushedAt string `json:"pushedAt"`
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
			CheckSuites struct {
				Total int                   `json:"totalCount"`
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

func (c *apiClient) fetchOverviewRepositoryList(ctx context.Context, previous []repository) (string, []repository, error) {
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
			repo.Private, repo.PushedAt, repo.Default = item.Private, item.PushedAt, item.Default.Name
			// Keep unrelated local/history data, but do not display old Overview values
			// as if they belonged to this refresh.
			repo.OverviewPending = true
			repo.OverviewCountsKnown = false
			repo.OverviewCountsFetchedAt = time.Time{}
			repo.OverviewCountsError = ""
			repo.RunningWorkflowCountKnown = false
			repo.RunningWorkflowFetchedAt = time.Time{}
			repo.RunningWorkflowError = ""
			repo.QueuedWorkflowCountKnown = false
			repo.QueuedWorkflowFetchedAt = time.Time{}
			repo.QueuedWorkflowError = ""
			repo.OverviewLatestCheckKnown = false
			repo.OverviewLatestCheckFetchedAt = time.Time{}
			repo.OverviewLatestCheckError = ""
			repo.OverviewLatestCheck = run{}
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

func buildOverviewBatchQuery(repos []repository) (string, error) {
	if len(repos) == 0 || len(repos) > overviewGraphQLBatchSizeMax {
		return "", fmt.Errorf("Overview GraphQL batch size must be between 1 and %d", overviewGraphQLBatchSizeMax)
	}
	var query strings.Builder
	query.WriteString("query {")
	for i, repo := range repos {
		owner, name, ok := strings.Cut(repo.FullName, "/")
		if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			return "", fmt.Errorf("invalid repository name %q", repo.FullName)
		}
		fmt.Fprintf(&query, `
		r%d: repository(owner:%s, name:%s) {
			nameWithOwner
			issues(states:OPEN, first:1) { totalCount }
			pullRequests(states:OPEN, first:1) { totalCount }
			refs(refPrefix:"refs/heads/", first:1) { totalCount }
			defaultBranchRef {
				name
				target {
					... on Commit {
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
		}`, i, strconv.Quote(owner), strconv.Quote(name), overviewChecksPerRepository)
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

	if totalSuites <= len(suites) {
		running, queued := 0, 0
		for _, item := range headRuns {
			switch item.Status {
			case "in_progress":
				if isCurrentRunning(item, now) {
					running++
				}
			case "queued":
				queued++
			}
		}
		repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown = running, true
		repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError = now, ""
		repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown = queued, true
		repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError = now, ""
	} else {
		errText := fmt.Sprintf("default-branch HEAD has more than %d check suites; exact counts unavailable", overviewChecksPerRepository)
		repo.OverviewLatestCheckKnown = false
		repo.OverviewLatestCheckError = errText
		repo.RunningWorkflowCountKnown, repo.RunningWorkflowError = false, errText
		repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowError = false, errText
	}
	return repo
}

func (c *apiClient) fetchOverviewBatch(ctx context.Context, requested []repository) ([]repository, error) {
	query, err := buildOverviewBatchQuery(requested)
	if err != nil {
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
	}
	now := time.Now()
	updated := make([]repository, 0, len(requested))
	for i, repo := range requested {
		detail := result.Data[fmt.Sprintf("r%d", i)]
		if detail == nil {
			if graphQLError == "" {
				graphQLError = "GitHub returned no detail for this repository"
			}
			repo.OverviewPending = false
			repo.OverviewCountsError = graphQLError
			repo.RunningWorkflowError = graphQLError
			repo.QueuedWorkflowError = graphQLError
			repo.OverviewLatestCheckError = graphQLError
			updated = append(updated, repo)
			continue
		}
		updated = append(updated, applyOverviewDetail(repo, detail, now))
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
