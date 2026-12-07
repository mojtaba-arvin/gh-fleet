package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

const overviewActionsConcurrency = 4

type overviewRepoRecord struct {
	FullName       string `json:"full_name"`
	Name           string `json:"name"`
	HTMLURL        string `json:"html_url"`
	Private        bool   `json:"private"`
	Fork           bool   `json:"fork"`
	Stars          int    `json:"stargazers_count"`
	Forks          int    `json:"forks_count"`
	PushedAt       string `json:"pushed_at"`
	DefaultBranch  string `json:"default_branch"`
}

type overviewRunCount struct {
	TotalCount int `json:"total_count"`
}

// fetchOverviewRepositories deliberately reads only repository identity, pushed_at,
// and the exact Actions in_progress total. Rich repository details remain in their
// existing, separately-triggered views.
func (c *apiClient) fetchOverviewRepositories(ctx context.Context, previous []repository) ([]repository, error) {
	old := make(map[string]repository, len(previous))
	for _, repo := range previous {
		old[repo.FullName] = repo
	}

	var repos []repository
	for page := 1; ; page++ {
		endpoint := fmt.Sprintf("%s/user/repos?affiliation=owner%%2Ccollaborator%%2Corganization_member&per_page=100&page=%d&sort=full_name&direction=asc", apiRoot, page)
		resp, err := c.request(ctx, http.MethodGet, endpoint, nil, "")
		if err != nil {
			return nil, fmt.Errorf("list accessible repositories (page %d): %w", page, err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err = responseError(resp)
			resp.Body.Close()
			return nil, fmt.Errorf("list accessible repositories (page %d): %w", page, err)
		}
		var pageRepos []overviewRepoRecord
		err = json.NewDecoder(resp.Body).Decode(&pageRepos)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode repository page %d: %w", page, err)
		}
		for _, item := range pageRepos {
			if item.FullName == "" {
				continue
			}
			repo := repository{
				FullName: item.FullName, Name: item.Name, URL: item.HTMLURL,
				Private: item.Private, Fork: item.Fork, Stars: item.Stars,
				Forks: item.Forks, PushedAt: item.PushedAt, Default: item.DefaultBranch, Fetched: time.Now(),
			}
			if previousRepo, ok := old[item.FullName]; ok {
				repo = mergeRepositorySnapshot(repo, previousRepo)
				repo.RunningWorkflowCount = previousRepo.RunningWorkflowCount
				repo.RunningWorkflowCountKnown = previousRepo.RunningWorkflowCountKnown
				repo.RunningWorkflowFetchedAt = previousRepo.RunningWorkflowFetchedAt
				repo.RunningWorkflowError = previousRepo.RunningWorkflowError
			}
			repos = append(repos, repo)
		}
		if len(pageRepos) < 100 {
			break
		}
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].FullName < repos[j].FullName })

	sem := make(chan struct{}, overviewActionsConcurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i := range repos {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				repos[i].RunningWorkflowError = ctx.Err().Error()
				mu.Unlock()
				return
			}
			defer func() { <-sem }()
			count, fetchedAt, err := c.fetchRunningWorkflowCount(ctx, repos[i].FullName, repos[i])
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				repos[i].RunningWorkflowError = err.Error()
				return
			}
			repos[i].RunningWorkflowCount = count
			repos[i].RunningWorkflowCountKnown = true
			repos[i].RunningWorkflowFetchedAt = fetchedAt
			repos[i].RunningWorkflowError = ""
		}()
	}
	wg.Wait()
	return repos, nil
}

func (c *apiClient) fetchRunningWorkflowCount(ctx context.Context, fullName string, previous repository) (int, time.Time, error) {
	key := "overview-actions:" + fullName
	endpoint := fmt.Sprintf("%s/repos/%s/actions/runs?status=in_progress&per_page=1", apiRoot, fullName)
	resp, err := c.request(ctx, http.MethodGet, endpoint, nil, key)
	if err != nil {
		return 0, time.Time{}, err
	}
	if resp.StatusCode == http.StatusNotModified {
		resp.Body.Close()
		if previous.RunningWorkflowCountKnown {
			return previous.RunningWorkflowCount, time.Now(), nil
		}
		// A persisted ETag without a corresponding usable count cannot establish
		// a value. Retry once without the validator instead of treating 304 as zero.
		c.mu.Lock()
		delete(c.etags, key)
		c.mu.Unlock()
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
		return 0, time.Time{}, fmt.Errorf("decode running Actions count for %s: %w", fullName, err)
	}
	return result.TotalCount, time.Now(), nil
}

type overviewMsg struct {
	login string
	repos []repository
	err   error
}

func fetchOverviewCmd(c *apiClient, login string, previous []repository) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		repos, err := c.fetchOverviewRepositories(ctx, previous)
		return overviewMsg{login: login, repos: repos, err: err}
	}
}
