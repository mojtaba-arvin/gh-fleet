package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	ntSparkline "github.com/NimbleMarkets/ntcharts/sparkline"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	idleCIInactivityThreshold      = 10 * time.Minute
	recentPushWindow               = 3 * 24 * time.Hour
	idlePanelMaxHeight             = 8
	graphQLURL                     = "https://api.github.com/graphql"
	allRefreshInterval             = 5 * time.Minute
	staleRepoRefreshInterval       = 15 * time.Minute
	refsRefreshInterval            = 180 * time.Second
	activityRefreshInterval        = 5 * time.Minute
	selectedInterval               = 60 * time.Second
	logRefreshInterval             = 15 * time.Second
	maxConcurrentGitHubRequests    = 4
	minGitHubRequestSpacing        = 100 * time.Millisecond
	maxLogBytes                    = 8 << 20
	activityHistoryDays            = 30
	attentionFailureWindow         = 24 * time.Hour
	overviewCountDisplayStaleAfter = 2 * time.Hour
	queuedFollowUpAfter            = 15 * time.Minute
	runningFollowUpAfter           = 45 * time.Minute
	reviewFollowUpAfter            = 72 * time.Hour
)

var version = "dev"

type branch struct {
	Name             string       `json:"name"`
	SHA              string       `json:"sha"`
	Date             string       `json:"date"`
	Msg              string       `json:"message"`
	History          []commitInfo `json:"history"`
	HistoryTruncated bool         `json:"history_truncated,omitempty"`
}

type commitInfo struct {
	SHA         string `json:"sha"`
	Date        string `json:"date"`
	Msg         string `json:"message"`
	Author      string `json:"author"`
	AuthorLogin string `json:"author_login,omitempty"`
}

type pullRequestSummary struct {
	Number                      int      `json:"number"`
	Title                       string   `json:"title"`
	URL                         string   `json:"url"`
	IsDraft                     bool     `json:"is_draft"`
	CreatedAt                   string   `json:"created_at"`
	UpdatedAt                   string   `json:"updated_at"`
	ReviewDecision              string   `json:"review_decision"`
	MergeStateStatus            string   `json:"merge_state_status"`
	HeadRefName                 string   `json:"head_ref_name"`
	AuthorLogin                 string   `json:"author_login,omitempty"`
	RequestedReviewers          []string `json:"requested_reviewers,omitempty"`
	RequestedReviewersTruncated bool     `json:"requested_reviewers_truncated,omitempty"`
}

type run struct {
	ID               int64  `json:"id"`
	CheckSuiteNodeID string `json:"check_suite_node_id,omitempty"`
	Name             string `json:"name"`
	Title            string `json:"display_title"`
	Branch           string `json:"head_branch"`
	SHA              string `json:"head_sha"`
	Status           string `json:"status"`
	Conclusion       string `json:"conclusion"`
	Event            string `json:"event"`
	RunNumber        int    `json:"run_number"`
	CreatedAt        string `json:"created_at"`
	StartedAt        string `json:"run_started_at"`
	UpdatedAt        string `json:"updated_at"`
	Actor            struct {
		Login string `json:"login"`
	} `json:"actor"`
	URL string `json:"html_url"`
}

type repository struct {
	FullName                     string               `json:"full_name"`
	NodeID                       string               `json:"node_id,omitempty"`
	LegacyGraphQLID              string               `json:"graphql_id,omitempty"`
	Name                         string               `json:"name"`
	WorkflowCount                int                  `json:"workflow_count,omitempty"`
	HasCI                        bool                 `json:"has_ci"`
	CIKnown                      bool                 `json:"ci_known,omitempty"`
	CIRunsTruncated              bool                 `json:"ci_runs_truncated,omitempty"`
	URL                          string               `json:"url"`
	Private                      bool                 `json:"private"`
	Fork                         bool                 `json:"fork"`
	Stars                        int                  `json:"stars"`
	Forks                        int                  `json:"forks"`
	PushedAt                     string               `json:"pushed_at"`
	BaselineCommitCount          int                  `json:"baseline_commit_count,omitempty"`
	BaselineLastCommitAt         string               `json:"baseline_last_commit_at,omitempty"`
	BaselineCountKnown           bool                 `json:"baseline_count_known,omitempty"`
	BaselineError                string               `json:"baseline_error,omitempty"`
	Default                      string               `json:"default_branch"`
	PRs                          int                  `json:"open_prs"`
	PullRequests                 []pullRequestSummary `json:"pull_requests,omitempty"`
	PRsTruncated                 bool                 `json:"pull_requests_truncated,omitempty"`
	Issues                       int                  `json:"open_issues"`
	BranchN                      int                  `json:"branch_count"`
	Branches                     []branch             `json:"branches"`
	Commits                      []commitInfo         `json:"commits,omitempty"`
	CommitHistoryDays            int                  `json:"commit_history_days,omitempty"`
	BranchHistoryDays            int                  `json:"branch_history_days,omitempty"`
	Runs                         []run                `json:"runs"`
	Fetched                      time.Time            `json:"fetched"`
	CIFetchedAt                  time.Time            `json:"ci_fetched_at,omitempty"`
	OverviewCountsKnown          bool                 `json:"overview_counts_known"`
	OverviewPending              bool                 `json:"-"`
	OverviewActionsProbe         bool                 `json:"-"`
	OverviewCountsFetchedAt      time.Time            `json:"overview_counts_fetched_at,omitempty"`
	OverviewCountsError          string               `json:"overview_counts_error,omitempty"`
	OverviewLatestCheck          run                  `json:"overview_latest_check"`
	OverviewLatestCheckKnown     bool                 `json:"overview_latest_check_known"`
	OverviewLatestFinished       run                  `json:"overview_latest_finished"`
	OverviewLatestFinishedKnown  bool                 `json:"overview_latest_finished_known"`
	OverviewLatestCheckFetchedAt time.Time            `json:"overview_latest_check_fetched_at,omitempty"`
	OverviewLatestCheckError     string               `json:"overview_latest_check_error,omitempty"`
	ActionsLastProbeAt           time.Time            `json:"actions_last_probe_at,omitempty"`
	ActionsLastProbePushAt       string               `json:"actions_last_probe_push_at,omitempty"`
	ActionsCountVersion          int                  `json:"actions_count_version,omitempty"`
	QueuedWorkflowCount          int                  `json:"queued_workflow_count"`
	QueuedWorkflowCountKnown     bool                 `json:"queued_workflow_count_known"`
	QueuedWorkflowFetchedAt      time.Time            `json:"queued_workflow_fetched_at,omitempty"`
	QueuedWorkflowError          string               `json:"queued_workflow_error,omitempty"`
	RunningWorkflowCount         int                  `json:"running_workflow_count"`
	RunningWorkflowCountKnown    bool                 `json:"running_workflow_count_known"`
	RunningWorkflowFetchedAt     time.Time            `json:"running_workflow_fetched_at,omitempty"`
	RunningWorkflowError         string               `json:"running_workflow_error,omitempty"`
	LatestWorkflowRun            run                  `json:"latest_workflow_run"`
	LatestWorkflowRunKnown       bool                 `json:"latest_workflow_run_known"`
	ActionsSampleComplete        bool                 `json:"actions_sample_complete"`
	LatestWorkflowRunFetchedAt   time.Time            `json:"latest_workflow_run_fetched_at,omitempty"`
	LatestWorkflowRunError       string               `json:"latest_workflow_run_error,omitempty"`
	BranchesFetched              time.Time            `json:"branches_fetched"`
	CommitsFetched               time.Time            `json:"commits_fetched"`
}

type diskCache struct {
	Login            string            `json:"login"`
	Repos            []repository      `json:"repos"`
	SavedAt          time.Time         `json:"saved_at"`
	ActivityBaseline time.Time         `json:"activity_baseline,omitempty"`
	ETags            map[string]string `json:"etags,omitempty"`
}

type exchangeLog struct {
	Sequence int64
	At       time.Time
	Kind     string
	Title    string
	Request  string
	Response string
	Status   int
	Err      string
}

type apiClient struct {
	token                   string
	http                    *http.Client
	mu                      sync.Mutex
	traceMu                 sync.RWMutex
	trace                   []exchangeLog
	apiRequests             int64
	apiInFlight             int64
	startedAt               time.Time
	nextTraceID             int64
	etags                   map[string]string
	rateLimitUntil          time.Time
	transientCooldownUntil  time.Time
	transientCooldownReason string
	secondaryLimitFailures  int
	overviewActionsBudget   int
	requestSlots            chan struct{}
	nextRequestAt           time.Time
}

func (c *apiClient) nextTraceSequence() int64 {
	c.traceMu.Lock()
	defer c.traceMu.Unlock()
	c.nextTraceID++
	return c.nextTraceID
}

func (c *apiClient) appendTrace(entry exchangeLog) {
	c.traceMu.Lock()
	defer c.traceMu.Unlock()
	if entry.Sequence == 0 {
		c.nextTraceID++
		entry.Sequence = c.nextTraceID
	} else if entry.Sequence > c.nextTraceID {
		c.nextTraceID = entry.Sequence
	}
	c.trace = append(c.trace, entry)
	if len(c.trace) > 120 {
		c.trace = append([]exchangeLog(nil), c.trace[len(c.trace)-120:]...)
	}
}

func (c *apiClient) traceSnapshot() []exchangeLog {
	c.traceMu.RLock()
	defer c.traceMu.RUnlock()
	return append([]exchangeLog(nil), c.trace...)
}

func (c *apiClient) resetOverviewActionsBudget(limit int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.overviewActionsBudget = max(0, limit)
}

func (c *apiClient) observeGraphQLRateLimit(limit overviewGraphQLRateLimit) {
	if limit.Cost == 0 && limit.Remaining == 0 && limit.ResetAt == "" {
		return
	}
	if limit.Remaining > 100 {
		return
	}
	until := parseTime(limit.ResetAt)
	if until.IsZero() || !until.After(time.Now()) {
		until = time.Now().Add(time.Minute)
	}
	c.mu.Lock()
	if until.After(c.rateLimitUntil) {
		c.rateLimitUntil = until
	}
	c.mu.Unlock()
}

func (c *apiClient) pauseForGraphQLFailure(message string) {
	lower := strings.ToLower(message)
	if !strings.Contains(lower, "rate limit") && !strings.Contains(lower, "rate_limited") &&
		!strings.Contains(lower, "abuse detection") {
		return
	}
	c.mu.Lock()
	until := time.Now().Add(time.Minute)
	if until.After(c.rateLimitUntil) {
		c.rateLimitUntil = until
	}
	c.secondaryLimitFailures++
	c.mu.Unlock()
}

func (c *apiClient) requestPaused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	return c.rateLimitUntil.After(now) || c.transientCooldownUntil.After(now)
}

func (c *apiClient) reserveOverviewActionsProbe() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.overviewActionsBudget <= 0 {
		return false
	}
	c.overviewActionsBudget--
	return true
}

func (c *apiClient) apiRequestStats() (total, inFlight int64) {
	c.traceMu.RLock()
	defer c.traceMu.RUnlock()
	return c.apiRequests, c.apiInFlight
}

func formatTraceHeaders(headers http.Header) string {
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out strings.Builder
	for _, key := range keys {
		value := strings.Join(headers.Values(key), ", ")
		switch strings.ToLower(key) {
		case "authorization", "proxy-authorization", "cookie", "set-cookie":
			value = "[REDACTED]"
		}
		fmt.Fprintf(&out, "%s: %s\n", key, value)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

const maxTraceBodyBytes = 64 << 10

func formatTraceBody(body []byte) string {
	if len(body) == 0 {
		return "(empty)"
	}
	if len(body) > maxTraceBodyBytes {
		return string(body[:maxTraceBodyBytes]) + fmt.Sprintf("\n...[trace body truncated: %d bytes omitted]", len(body)-maxTraceBodyBytes)
	}
	return string(body)
}

func wrapTraceLine(line string, maxWidth int) []string {
	if maxWidth < 1 {
		return []string{line}
	}
	runes := []rune(line)
	if len(runes) == 0 {
		return []string{""}
	}
	var wrapped []string
	for len(runes) > maxWidth {
		wrapped = append(wrapped, string(runes[:maxWidth]))
		runes = runes[maxWidth:]
	}
	return append(wrapped, string(runes))
}

func (c *apiClient) appendCommandTrace(command, stdout, stderr string, err error) {
	entry := exchangeLog{
		At: time.Now(), Kind: "COMMAND", Title: command,
		Request: command, Response: stdout,
	}
	if stderr != "" {
		entry.Response += "\nSTDERR:\n" + stderr
	}
	if err != nil {
		entry.Err = err.Error()
		entry.Response += "\nEXIT ERROR: " + err.Error()
	}
	c.appendTrace(entry)
}

func newAPIClient() (*apiClient, error) {
	cmd := exec.Command("gh", "auth", "token", "--hostname", "github.com")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("could not read GitHub CLI login: %s", strings.TrimSpace(stderr.String()))
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return nil, errors.New("GitHub CLI returned an empty login token")
	}
	client := &apiClient{
		token: token,
		http: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		etags: map[string]string{}, startedAt: time.Now(),
	}
	client.appendCommandTrace("gh auth token --hostname github.com", "[REDACTED: authentication token]", "", nil)
	return client, nil
}

func parseRetryAfter(value string, now time.Time) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at
	}
	return time.Time{}
}

func (c *apiClient) request(ctx context.Context, method, rawURL string, body io.Reader, etagKey string) (*http.Response, error) {
	parsedURL, parseErr := url.Parse(rawURL)
	if parseErr != nil {
		return nil, fmt.Errorf("invalid GitHub API URL: %w", parseErr)
	}
	if parsedURL.Hostname() == "api.github.com" {
		if parsedURL.Scheme != "https" || parsedURL.Port() != "" || parsedURL.User != nil || parsedURL.Fragment != "" {
			return nil, fmt.Errorf("GitHub API requests must use a clean HTTPS URL")
		}
		if rawURL == graphQLURL {
			if method != http.MethodPost {
				return nil, fmt.Errorf("GitHub GraphQL requests must use POST")
			}
		} else {
			if method != http.MethodGet {
				return nil, fmt.Errorf("GitHub Actions monitoring requests must use GET")
			}
			parts := strings.Split(strings.Trim(parsedURL.Path, "/"), "/")
			query := parsedURL.Query()
			validPage := func() bool {
				page, err := strconv.Atoi(query.Get("page"))
				return err == nil && page >= 1
			}
			validPerPage := len(query["per_page"]) == 1 && query.Get("per_page") == "100"
			switch {
			case len(parts) == 5 && parts[0] == "repos" && parts[1] != "" && parts[2] != "" && parts[3] == "actions" && parts[4] == "runs":
				status := query.Get("status")
				activeQuery := len(query) == 3 && (status == "in_progress" || status == "queued" || status == "waiting")
				finishedQuery := len(query) == 4 && status == "completed" && len(query["branch"]) == 1 && strings.TrimSpace(query.Get("branch")) != ""
				if len(query["status"]) != 1 || (!activeQuery && !finishedQuery) ||
					!validPerPage || len(query["page"]) != 1 || !validPage() {
					return nil, fmt.Errorf("unsupported GitHub Actions workflow-run query")
				}
			case len(parts) == 7 && parts[0] == "repos" && parts[1] != "" && parts[2] != "" && parts[3] == "actions" && parts[4] == "runs" && parts[6] == "jobs":
				runID, err := strconv.ParseInt(parts[5], 10, 64)
				if err != nil || runID <= 0 || len(query) != 3 || len(query["filter"]) != 1 || query.Get("filter") != "latest" ||
					!validPerPage || len(query["page"]) != 1 || !validPage() {
					return nil, fmt.Errorf("unsupported GitHub Actions workflow-job query")
				}
			default:
				return nil, fmt.Errorf("unsupported GitHub REST API endpoint")
			}
		}
	} else if strings.Contains(strings.ToLower(parsedURL.Hostname()), "github") {
		return nil, fmt.Errorf("unsupported GitHub API host")
	}
	var requestBody []byte
	var err error
	if body != nil {
		requestBody, err = io.ReadAll(body)
		if err != nil {
			return nil, fmt.Errorf("read request body for trace: %w", err)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(requestBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}

	c.mu.Lock()
	if c.requestSlots == nil {
		c.requestSlots = make(chan struct{}, maxConcurrentGitHubRequests)
	}
	slots := c.requestSlots
	c.mu.Unlock()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	c.mu.Lock()
	now := time.Now()
	scheduledAt := c.nextRequestAt
	if scheduledAt.Before(now) {
		scheduledAt = now
	}
	c.nextRequestAt = scheduledAt.Add(minGitHubRequestSpacing)
	pauseUntil, pauseReason := c.rateLimitUntil, "GitHub rate limit reached"
	if c.transientCooldownUntil.After(pauseUntil) {
		pauseUntil, pauseReason = c.transientCooldownUntil, c.transientCooldownReason
	}
	if etagKey != "" {
		if etag := c.etags[etagKey]; etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
	}
	c.mu.Unlock()

	requestDump := fmt.Sprintf("%s %s\n%s\n\n%s", method, rawURL, formatTraceHeaders(req.Header), formatTraceBody(requestBody))
	entry := exchangeLog{Sequence: c.nextTraceSequence(), At: time.Now(), Kind: "HTTP", Title: method + " " + rawURL, Request: requestDump}
	if time.Now().Before(pauseUntil) {
		err = fmt.Errorf("%s; requests paused until %s", pauseReason, pauseUntil.Local().Format("15:04:05"))
		entry.Err = err.Error()
		c.appendTrace(entry)
		return nil, err
	}
	if wait := time.Until(scheduledAt); wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			entry.Err = ctx.Err().Error()
			entry.Response = "REQUEST NOT SENT: " + entry.Err
			c.appendTrace(entry)
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	// Recheck after pacing: another in-flight request may have exhausted the
	// quota while this request was waiting for its turn.
	c.mu.Lock()
	pauseUntil, pauseReason = c.rateLimitUntil, "GitHub rate limit reached"
	if c.transientCooldownUntil.After(pauseUntil) {
		pauseUntil, pauseReason = c.transientCooldownUntil, c.transientCooldownReason
	}
	c.mu.Unlock()
	if time.Now().Before(pauseUntil) {
		err = fmt.Errorf("%s; requests paused until %s", pauseReason, pauseUntil.Local().Format("15:04:05"))
		entry.Err = err.Error()
		c.appendTrace(entry)
		return nil, err
	}

	c.traceMu.Lock()
	// API TOTAL is scoped to this process. A fresh apiClient starts at zero;
	// do not restore a historical counter from disk.
	c.apiRequests++
	c.apiInFlight++
	c.traceMu.Unlock()

	resp, err := c.http.Do(req)
	c.traceMu.Lock()
	c.apiInFlight--
	c.traceMu.Unlock()
	if err != nil {
		entry.Err = err.Error()
		entry.Response = "TRANSPORT ERROR: " + err.Error()
		c.appendTrace(entry)
		c.mu.Lock()
		delay := 15 * time.Second
		if errors.Is(err, context.DeadlineExceeded) {
			delay = 30 * time.Second
		}
		c.transientCooldownUntil = time.Now().Add(delay)
		c.transientCooldownReason = "GitHub API circuit breaker after transport failure"
		c.mu.Unlock()
		return nil, err
	}

	responseBody, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(responseBody))
	entry.Status = resp.StatusCode
	entry.Response = fmt.Sprintf("HTTP %s\n%s\n\n%s", resp.Status, formatTraceHeaders(resp.Header), formatTraceBody(responseBody))
	if readErr != nil {
		entry.Err = "read response body: " + readErr.Error()
	}
	c.appendTrace(entry)

	now = time.Now()
	var detail struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(responseBody, &detail)
	message := strings.ToLower(detail.Message)

	c.mu.Lock()
	if etagKey != "" && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotModified) && resp.Header.Get("ETag") != "" {
		c.etags[etagKey] = resp.Header.Get("ETag")
	}
	if remaining, parseErr := strconv.Atoi(resp.Header.Get("X-RateLimit-Remaining")); parseErr == nil && remaining <= 100 {
		if reset, resetErr := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); resetErr == nil {
			until := time.Unix(reset, 0)
			if until.After(c.rateLimitUntil) {
				c.rateLimitUntil = until
			}
		} else if until := now.Add(time.Minute); until.After(c.rateLimitUntil) {
			c.rateLimitUntil = until
		}
	}
	retryUntil := parseRetryAfter(resp.Header.Get("Retry-After"), now)
	secondary := strings.Contains(message, "secondary rate limit") ||
		strings.Contains(message, "abuse detection") ||
		strings.Contains(message, "rate limit") && resp.Header.Get("X-RateLimit-Remaining") != "0"
	if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden && secondary) {
		if !retryUntil.After(now) {
			power := min(6, c.secondaryLimitFailures)
			retryUntil = now.Add(time.Minute * time.Duration(1<<power))
		}
		c.secondaryLimitFailures++
		if retryUntil.After(c.rateLimitUntil) {
			c.rateLimitUntil = retryUntil
		}
	}
	if resp.StatusCode >= 500 && resp.StatusCode <= 599 {
		c.transientCooldownUntil = now.Add(20 * time.Second)
		c.transientCooldownReason = "GitHub API circuit breaker after upstream server error"
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		c.secondaryLimitFailures = 0
	}
	c.mu.Unlock()
	if readErr != nil {
		return nil, fmt.Errorf("read GitHub API response: %w", readErr)
	}
	return resp, nil
}

func responseError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var detail struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &detail)
	if resp.StatusCode == http.StatusForbidden && strings.Contains(strings.ToLower(detail.Message), "rate limit") {
		if reset := resp.Header.Get("X-RateLimit-Reset"); reset != "" {
			if sec, err := strconv.ParseInt(reset, 10, 64); err == nil {
				return fmt.Errorf("GitHub API limit reached; resets at %s", time.Unix(sec, 0).Local().Format("15:04:05"))
			}
		}
	}
	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout {
		if detail.Message == "" {
			detail.Message = "upstream gateway timeout"
		}
		return fmt.Errorf("GitHub API %s: %s; if this was a GraphQL request, GitHub may have timed out processing an expensive query (502/504). The repository snapshot now uses smaller bounded pages; inspect the request trace before retrying", resp.Status, detail.Message)
	}
	if detail.Message == "" {
		detail.Message = strings.TrimSpace(string(body))
	}
	return fmt.Errorf("GitHub API %s: %s", resp.Status, detail.Message)
}

const repoQuery = `query($after:String,$baseline:GitTimestamp,$hasBaseline:Boolean!) {
  rateLimit { cost remaining resetAt }
  viewer {
    login
    repositories(first:25, after:$after, affiliations:[OWNER,COLLABORATOR,ORGANIZATION_MEMBER]) {
      nodes {
        id
        nameWithOwner name url isPrivate isFork stargazerCount forkCount pushedAt
        object(expression:"HEAD:.github/workflows") {
          ... on Tree { entries { name type } }
        }
        defaultBranchRef {
          name
          target {
            ... on Commit {
              history(first:1,since:$baseline) @include(if:$hasBaseline) {
                totalCount
                nodes { committedDate }
              }
            }
          }
        }
        pullRequests(states:OPEN, first:10, orderBy:{field:UPDATED_AT,direction:DESC}) {
          totalCount
          nodes {
            number title url isDraft createdAt updatedAt reviewDecision mergeStateStatus headRefName
            author { login }
            reviewRequests(first:5) {
              nodes {
                requestedReviewer {
                  __typename
                  ... on User { login }
                  ... on Bot { login }
                  ... on Mannequin { login }
                  ... on Team { name }
                  ... on EnterpriseTeam { combinedSlug }
                }
              }
              pageInfo { hasNextPage }
            }
          }
          pageInfo { hasNextPage }
        }
        issues(states:OPEN) { totalCount }
        refs(refPrefix:"refs/heads/", first:10) {
          totalCount
          nodes {
            name
            target {
              ... on Commit {
                oid committedDate messageHeadline
                history(first:10,since:$baseline) @include(if:$hasBaseline) {
                  nodes { oid committedDate }
                  pageInfo { hasNextPage }
                }
              }
            }
          }
          pageInfo { hasNextPage endCursor }
        }
      }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

type graphQLError struct {
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

type graphQLCheckSuite struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
	URL        string `json:"url"`
	App        struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	} `json:"app"`
	Creator struct {
		Login string `json:"login"`
	} `json:"creator"`
	WorkflowRun struct {
		DatabaseID   int64  `json:"databaseId"`
		RunNumber    int    `json:"runNumber"`
		Event        string `json:"event"`
		URL          string `json:"url"`
		CreatedAt    string `json:"createdAt"`
		UpdatedAt    string `json:"updatedAt"`
		DisplayTitle string `json:"displayTitle"`
	} `json:"workflowRun"`
}

func repositoryHistoryErrors(items []graphQLError) (map[int]string, error) {
	out := make(map[int]string)
	for _, item := range items {
		isHistory, nodeIndex := false, -1
		for i, part := range item.Path {
			if part == "history" {
				isHistory = true
			}
			if part == "repositories" && i+2 < len(item.Path) && item.Path[i+1] == "nodes" {
				switch value := item.Path[i+2].(type) {
				case float64:
					nodeIndex = int(value)
				case int:
					nodeIndex = value
				}
			}
		}
		if !isHistory || nodeIndex < 0 {
			return nil, fmt.Errorf("GitHub GraphQL: %s", item.Message)
		}
		message := strings.TrimSpace(item.Message)
		if message == "" {
			message = "commit history field unavailable"
		}
		if previous := out[nodeIndex]; previous != "" {
			out[nodeIndex] = previous + "; " + message
		} else {
			out[nodeIndex] = message
		}
	}
	return out, nil
}

type repoResponse struct {
	Data struct {
		RateLimit overviewGraphQLRateLimit `json:"rateLimit"`
		Viewer    struct {
			Login        string `json:"login"`
			Repositories struct {
				Nodes []struct {
					NodeID        string `json:"id"`
					NameWithOwner string `json:"nameWithOwner"`
					Name          string `json:"name"`
					URL           string `json:"url"`
					Private       bool   `json:"isPrivate"`
					Fork          bool   `json:"isFork"`
					Stars         int    `json:"stargazerCount"`
					Forks         int    `json:"forkCount"`
					PushedAt      string `json:"pushedAt"`
					WorkflowFiles struct {
						Entries []struct {
							Name string `json:"name"`
							Type string `json:"type"`
						} `json:"entries"`
					} `json:"object"`
					Default *struct {
						Name   string `json:"name"`
						Target struct {
							CheckSuites struct {
								Total int                 `json:"totalCount"`
								Nodes []graphQLCheckSuite `json:"nodes"`
							} `json:"checkSuites"`
							History *struct {
								Total int `json:"totalCount"`
								Nodes []struct {
									Date string `json:"committedDate"`
								} `json:"nodes"`
							} `json:"history"`
						} `json:"target"`
					} `json:"defaultBranchRef"`
					PRs struct {
						Total int `json:"totalCount"`
						Nodes []struct {
							Number           int    `json:"number"`
							Title            string `json:"title"`
							URL              string `json:"url"`
							IsDraft          bool   `json:"isDraft"`
							CreatedAt        string `json:"createdAt"`
							UpdatedAt        string `json:"updatedAt"`
							ReviewDecision   string `json:"reviewDecision"`
							MergeStateStatus string `json:"mergeStateStatus"`
							HeadRefName      string `json:"headRefName"`
							Author           struct {
								Login string `json:"login"`
							} `json:"author"`
							ReviewRequests struct {
								Nodes []struct {
									RequestedReviewer struct {
										Typename     string `json:"__typename"`
										Login        string `json:"login"`
										Name         string `json:"name"`
										CombinedSlug string `json:"combinedSlug"`
									} `json:"requestedReviewer"`
								} `json:"nodes"`
								Page struct {
									HasNext bool `json:"hasNextPage"`
								} `json:"pageInfo"`
							} `json:"reviewRequests"`
						} `json:"nodes"`
						Page struct {
							HasNext bool `json:"hasNextPage"`
						} `json:"pageInfo"`
					} `json:"pullRequests"`
					Issues struct {
						Total int `json:"totalCount"`
					} `json:"issues"`
					Refs struct {
						Total int `json:"totalCount"`
						Nodes []struct {
							Name   string `json:"name"`
							Target struct {
								OID     string `json:"oid"`
								Date    string `json:"committedDate"`
								Message string `json:"messageHeadline"`
								History struct {
									Nodes []struct {
										OID  string `json:"oid"`
										Date string `json:"committedDate"`
									} `json:"nodes"`
									Page struct {
										More bool `json:"hasNextPage"`
									} `json:"pageInfo"`
								} `json:"history"`
								RecentHistory struct {
									Nodes []struct {
										OID         string `json:"oid"`
										Date        string `json:"committedDate"`
										CheckSuites struct {
											Total int                 `json:"totalCount"`
											Nodes []graphQLCheckSuite `json:"nodes"`
										} `json:"checkSuites"`
									} `json:"nodes"`
									Page struct {
										HasNext bool `json:"hasNextPage"`
									} `json:"pageInfo"`
								} `json:"recentHistory"`
							} `json:"target"`
						} `json:"nodes"`
						Page struct {
							HasNext bool   `json:"hasNextPage"`
							End     string `json:"endCursor"`
						} `json:"pageInfo"`
					} `json:"refs"`
				} `json:"nodes"`
				Page struct {
					HasNext bool   `json:"hasNextPage"`
					End     string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"repositories"`
		} `json:"viewer"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

type repositoryCISnapshot struct {
	NameWithOwner string `json:"nameWithOwner"`
	Default       *struct {
		Name   string `json:"name"`
		Target *struct {
			CheckSuites struct {
				Total int                 `json:"totalCount"`
				Nodes []graphQLCheckSuite `json:"nodes"`
			} `json:"checkSuites"`
		} `json:"target"`
	} `json:"defaultBranchRef"`
	Refs struct {
		Nodes []struct {
			Name   string `json:"name"`
			Target struct {
				RecentHistory struct {
					Nodes []struct {
						CheckSuites struct {
							Total int                 `json:"totalCount"`
							Nodes []graphQLCheckSuite `json:"nodes"`
						} `json:"checkSuites"`
					} `json:"nodes"`
					Page struct {
						HasNext bool `json:"hasNextPage"`
					} `json:"pageInfo"`
				} `json:"recentHistory"`
			} `json:"target"`
		} `json:"nodes"`
		Page struct {
			HasNext bool `json:"hasNextPage"`
		} `json:"pageInfo"`
	} `json:"refs"`
}

type repositoryCISnapshotResponse struct {
	Data   map[string]*repositoryCISnapshot `json:"data"`
	Errors []graphQLError                   `json:"errors"`
}

func buildRepositoryCISnapshotQuery(repos []repository) (string, error) {
	if len(repos) == 0 || len(repos) > 10 {
		return "", fmt.Errorf("repository CI snapshot batch must contain 1..10 repositories")
	}
	var query strings.Builder
	query.WriteString("query { rateLimit { cost remaining resetAt }")
	for i, repo := range repos {
		if repo.NodeID == "" {
			return "", fmt.Errorf("repository %q has no GraphQL node ID", repo.FullName)
		}
		fmt.Fprintf(&query, "\n r%d: node(id:%s) { ... on Repository { nameWithOwner defaultBranchRef { name target { ... on Commit { checkSuites(last:5) { totalCount nodes { id status conclusion createdAt updatedAt url app { name slug } creator { login } workflowRun { databaseId runNumber event url createdAt updatedAt displayTitle } } } } } } refs(refPrefix:\"refs/heads/\", first:10) { nodes { name target { ... on Commit { recentHistory: history(first:2) { nodes { checkSuites(last:2) { totalCount nodes { id status conclusion createdAt updatedAt url app { name slug } creator { login } workflowRun { databaseId runNumber event url createdAt updatedAt displayTitle } } } } pageInfo { hasNextPage } } } } } pageInfo { hasNextPage } } } }", i, strconv.Quote(repo.NodeID))
	}
	query.WriteString("}")
	return query.String(), nil
}

func applyRepositoryCISnapshot(repo repository, snapshot *repositoryCISnapshot, now time.Time) repository {
	repo.Runs = nil
	repo.CIRunsTruncated = false
	seen := make(map[int64]struct{})
	var latestDefault run
	latestDefaultFound := false
	var latestDefaultFinished run
	latestDefaultFinishedFound := false
	appendSuite := func(branchName string, suite graphQLCheckSuite, isDefault bool) {
		if suite.App.Slug != "github-actions" || suite.WorkflowRun.DatabaseID == 0 {
			return
		}
		if _, ok := seen[suite.WorkflowRun.DatabaseID]; ok {
			return
		}
		seen[suite.WorkflowRun.DatabaseID] = struct{}{}
		status := strings.ToLower(suite.Status)
		if status == "queued" || status == "requested" || status == "pending" || status == "waiting" {
			status = "queued"
		}
		createdAt := suite.WorkflowRun.CreatedAt
		if createdAt == "" {
			createdAt = suite.CreatedAt
		}
		updatedAt := suite.WorkflowRun.UpdatedAt
		if updatedAt == "" {
			updatedAt = suite.UpdatedAt
		}
		title := suite.WorkflowRun.DisplayTitle
		if title == "" {
			title = suite.App.Name
		}
		runItem := run{
			ID: suite.WorkflowRun.DatabaseID, CheckSuiteNodeID: suite.ID, Name: suite.App.Name, Title: title,
			Branch: branchName, Event: suite.WorkflowRun.Event, RunNumber: suite.WorkflowRun.RunNumber,
			Status: status, Conclusion: strings.ToLower(suite.Conclusion),
			CreatedAt: createdAt, StartedAt: createdAt, UpdatedAt: updatedAt,
			URL: suite.WorkflowRun.URL, Actor: struct {
				Login string `json:"login"`
			}{Login: suite.Creator.Login},
		}
		if runItem.URL == "" {
			runItem.URL = suite.URL
		}
		repo.Runs = append(repo.Runs, runItem)
		if isDefault && (!latestDefaultFound || runUpdatedAt(runItem).After(runUpdatedAt(latestDefault))) {
			latestDefault, latestDefaultFound = runItem, true
		}
		if isDefault && runItem.Status == "completed" && (!latestDefaultFinishedFound || runUpdatedAt(runItem).After(runUpdatedAt(latestDefaultFinished))) {
			latestDefaultFinished, latestDefaultFinishedFound = runItem, true
		}
	}
	if snapshot.Default != nil && snapshot.Default.Target != nil {
		for _, suite := range snapshot.Default.Target.CheckSuites.Nodes {
			appendSuite(snapshot.Default.Name, suite, true)
		}
		if snapshot.Default.Target.CheckSuites.Total > len(snapshot.Default.Target.CheckSuites.Nodes) {
			repo.CIRunsTruncated = true
		}
		repo.OverviewLatestCheck = latestDefault
		repo.OverviewLatestCheckKnown = true
		repo.OverviewLatestFinished = latestDefaultFinished
		repo.OverviewLatestFinishedKnown = true
		repo.OverviewLatestCheckFetchedAt = now
		repo.OverviewLatestCheckError = ""
	} else {
		repo.OverviewLatestCheckKnown = false
		repo.OverviewLatestFinishedKnown = false
		repo.OverviewLatestCheckError = "default-branch CI snapshot unavailable"
	}
	for _, ref := range snapshot.Refs.Nodes {
		for _, commit := range ref.Target.RecentHistory.Nodes {
			for _, suite := range commit.CheckSuites.Nodes {
				appendSuite(ref.Name, suite, false)
			}
			if commit.CheckSuites.Total > len(commit.CheckSuites.Nodes) {
				repo.CIRunsTruncated = true
			}
		}
		if ref.Target.RecentHistory.Page.HasNext {
			repo.CIRunsTruncated = true
		}
	}
	repo.CIRunsTruncated = repo.CIRunsTruncated || snapshot.Refs.Page.HasNext
	repo.CIFetchedAt = now
	repo.CIKnown = true
	repo.Fetched = now
	return repo
}

func (c *apiClient) fetchLatestCompletedWorkflowRun(ctx context.Context, repo repository) (run, bool, error) {
	if repo.Default == "" || !repo.HasCI {
		return run{}, false, nil
	}
	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return run{}, false, fmt.Errorf("invalid repository name %q", repo.FullName)
	}
	query := url.Values{}
	query.Set("branch", repo.Default)
	query.Set("status", "completed")
	query.Set("per_page", "100")
	query.Set("page", "1")
	endpoint := "https://api.github.com/repos/" + parts[0] + "/" + parts[1] + "/actions/runs?" + query.Encode()
	resp, err := c.request(ctx, http.MethodGet, endpoint, nil, "")
	if err != nil {
		return run{}, false, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err = responseError(resp)
		resp.Body.Close()
		return run{}, false, err
	}
	defer resp.Body.Close()
	var result struct {
		WorkflowRuns []run `json:"workflow_runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return run{}, false, fmt.Errorf("decode completed workflow runs for %s: %w", repo.FullName, err)
	}
	latest, found := latestCompletedWorkflowRun(result.WorkflowRuns, repo.Default)
	return latest, true, nil
}

func latestCompletedWorkflowRun(runs []run, defaultBranch string) (run, bool) {
	var latest run
	found := false
	for _, item := range runs {
		if item.Status != "completed" || (item.Branch != "" && item.Branch != defaultBranch) {
			continue
		}
		if !found || runUpdatedAt(item).After(runUpdatedAt(latest)) {
			latest, found = item, true
		}
	}
	return latest, found
}

func (c *apiClient) fetchRepositoryCISnapshot(ctx context.Context, requested []repository) ([]repository, error) {
	query, err := buildRepositoryCISnapshotQuery(requested)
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
	body, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read repository CI snapshot: %w", readErr)
	}
	var result repositoryCISnapshotResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode repository CI snapshot: %w", err)
	}
	var budget struct {
		Data struct {
			RateLimit overviewGraphQLRateLimit `json:"rateLimit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &budget); err == nil {
		c.observeGraphQLRateLimit(budget.Data.RateLimit)
	}
	var snapshotErr error
	for _, graphErr := range result.Errors {
		c.pauseForGraphQLFailure(graphErr.Message)
		if snapshotErr == nil {
			snapshotErr = fmt.Errorf("repository CI GraphQL: %s", graphErr.Message)
		}
	}
	updated := make([]repository, 0, len(requested))
	for i, repo := range requested {
		snapshot := result.Data[fmt.Sprintf("r%d", i)]
		if snapshot == nil {
			updated = append(updated, repo)
			if snapshotErr == nil {
				snapshotErr = fmt.Errorf("repository CI snapshot missing %s", repo.FullName)
			}
			continue
		}
		enriched := applyRepositoryCISnapshot(repo, snapshot, time.Now())
		if repo.HasCI {
			finished, known, finishedErr := c.fetchLatestCompletedWorkflowRun(ctx, repo)
			if finishedErr != nil {
				enriched.OverviewLatestFinished = repo.OverviewLatestFinished
				enriched.OverviewLatestFinishedKnown = repo.OverviewLatestFinishedKnown
			} else {
				enriched.OverviewLatestFinished = finished
				enriched.OverviewLatestFinishedKnown = known
			}
		}
		running, queued := 0, 0
		for _, item := range enriched.Runs {
			switch strings.ToLower(item.Status) {
			case "in_progress":
				running++
			case "queued", "requested", "pending", "waiting":
				queued++
			}
		}
		now := time.Now()
		enriched = applyOverviewWorkflowCounts(enriched, running, queued, now)
		enriched.ActionsLastProbeAt = now
		enriched.ActionsLastProbePushAt = enriched.PushedAt
		updated = append(updated, enriched)
	}
	return updated, snapshotErr
}

func (c *apiClient) fetchRepositories(ctx context.Context, baseline time.Time, previous []repository) (string, []repository, error) {
	old := make(map[string]repository, len(previous))
	for _, repo := range previous {
		old[repo.FullName] = repo
	}
	var all []repository
	var login, after string
	for {
		var baselineValue any
		if !baseline.IsZero() {
			baselineValue = baseline.UTC().Format(time.RFC3339)
		}
		payload, _ := json.Marshal(map[string]any{"query": repoQuery, "variables": map[string]any{"after": nullable(after), "baseline": baselineValue, "hasBaseline": !baseline.IsZero()}})
		resp, err := c.request(ctx, http.MethodPost, graphQLURL, bytes.NewReader(payload), "")
		if err != nil {
			return login, all, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err = responseError(resp)
			resp.Body.Close()
			return login, all, err
		}
		var result repoResponse
		err = json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()
		if err != nil {
			return login, all, fmt.Errorf("decode repository snapshot: %w", err)
		}
		c.observeGraphQLRateLimit(result.Data.RateLimit)
		for _, graphErr := range result.Errors {
			c.pauseForGraphQLFailure(graphErr.Message)
		}
		historyErrors, historyErr := repositoryHistoryErrors(result.Errors)
		if historyErr != nil {
			return login, all, historyErr
		}
		login = result.Data.Viewer.Login
		for nodeIndex, n := range result.Data.Viewer.Repositories.Nodes {
			now := time.Now()
			r := repository{
				FullName: n.NameWithOwner, NodeID: n.NodeID, Name: n.Name, URL: n.URL,
				Private: n.Private, Fork: n.Fork, Stars: n.Stars, Forks: n.Forks,
				PushedAt: n.PushedAt, PRs: n.PRs.Total, Issues: n.Issues.Total,
				BranchN: n.Refs.Total, BranchesFetched: now, CIKnown: true,
				OverviewCountsKnown: true, OverviewCountsFetchedAt: now,
			}
			for _, entry := range n.WorkflowFiles.Entries {
				name := strings.ToLower(entry.Name)
				if entry.Type == "blob" && (strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml")) {
					r.WorkflowCount++
				}
			}
			r.HasCI = r.WorkflowCount > 0
			if !baseline.IsZero() {
				switch {
				case historyErrors[nodeIndex] != "":
					r.BaselineError = historyErrors[nodeIndex]
				case n.Default == nil:
					r.BaselineError = "no default branch"
				default:
					if len(n.Refs.Nodes) == 0 && n.Default.Target.History != nil {
						r.BaselineCountKnown = true
						r.BaselineCommitCount = n.Default.Target.History.Total
						if len(n.Default.Target.History.Nodes) > 0 {
							r.BaselineLastCommitAt = n.Default.Target.History.Nodes[0].Date
						}
					} else {
						unique := make(map[string]string)
						complete := !n.Refs.Page.HasNext
						for _, ref := range n.Refs.Nodes {
							if ref.Target.History.Page.More {
								complete = false
							}
							for _, commit := range ref.Target.History.Nodes {
								if commit.OID != "" {
									unique[commit.OID] = commit.Date
								}
							}
						}
						if !complete {
							r.BaselineError = "branch commit history truncated"
						} else {
							r.BaselineCountKnown = true
							r.BaselineCommitCount = len(unique)
							for _, date := range unique {
								if parsed := parseTime(date); parsed.After(parseTime(r.BaselineLastCommitAt)) {
									r.BaselineLastCommitAt = date
								}
							}
						}
					}
				}
			}
			if n.Default != nil {
				r.Default = n.Default.Name
			}
			r.PRsTruncated = n.PRs.Page.HasNext
			for _, p := range n.PRs.Nodes {
				pr := pullRequestSummary{
					Number: p.Number, Title: p.Title, URL: p.URL, IsDraft: p.IsDraft,
					CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, ReviewDecision: p.ReviewDecision,
					MergeStateStatus: p.MergeStateStatus, HeadRefName: p.HeadRefName, AuthorLogin: p.Author.Login,
					RequestedReviewersTruncated: p.ReviewRequests.Page.HasNext,
				}
				for _, request := range p.ReviewRequests.Nodes {
					reviewer := request.RequestedReviewer.Login
					if reviewer == "" {
						reviewer = request.RequestedReviewer.Name
					}
					if reviewer == "" {
						reviewer = request.RequestedReviewer.CombinedSlug
					}
					if reviewer == "" {
						reviewer = strings.ToLower(request.RequestedReviewer.Typename)
					}
					if reviewer != "" {
						pr.RequestedReviewers = append(pr.RequestedReviewers, reviewer)
					}
				}
				r.PullRequests = append(r.PullRequests, pr)
			}
			for _, b := range n.Refs.Nodes {
				r.Branches = append(r.Branches, branch{Name: b.Name, SHA: b.Target.OID, Date: b.Target.Date, Msg: b.Target.Message})
			}
			if previousRepo, ok := old[r.FullName]; ok {
				r = mergeRepositorySnapshot(r, previousRepo)
			}
			all = append(all, r)
		}
		page := result.Data.Viewer.Repositories.Page
		if c.requestPaused() {
			return login, all, fmt.Errorf("repository snapshot stopped at GraphQL quota reserve or API cooldown")
		}
		if !page.HasNext {
			break
		}
		if page.End == "" || page.End == after {
			return login, all, fmt.Errorf("repository pagination did not advance")
		}
		after = page.End
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })

	now := time.Now()
	var eligible []repository
	for i := range all {
		if all[i].CIKnown && !all[i].HasCI {
			all[i] = applyOverviewNoCI(all[i], now)
			all[i].CIFetchedAt = now
			all[i].Fetched = now
			all[i].Runs = nil
			continue
		}
		if shouldRefreshOverviewActions(all[i], now) {
			eligible = append(eligible, all[i])
		}
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		active := func(repo repository) bool {
			return (repo.RunningWorkflowCountKnown && repo.RunningWorkflowCount > 0) ||
				(repo.QueuedWorkflowCountKnown && repo.QueuedWorkflowCount > 0) ||
				repo.OverviewLatestCheck.Status == "in_progress" ||
				overviewSuiteStatus(repo.OverviewLatestCheck.Status) == "queued"
		}
		ai, aj := active(eligible[i]), active(eligible[j])
		if ai != aj {
			return ai
		}
		li, lj := eligible[i].ActionsLastProbeAt, eligible[j].ActionsLastProbeAt
		if !li.Equal(lj) {
			if li.IsZero() {
				return true
			}
			if lj.IsZero() {
				return false
			}
			return li.Before(lj)
		}
		pi, pj := parseTime(eligible[i].PushedAt), parseTime(eligible[j].PushedAt)
		return pi.After(pj)
	})
	var candidates []repository
	for _, candidate := range eligible {
		if !c.reserveOverviewActionsProbe() {
			break
		}
		candidate.OverviewActionsProbe = true
		candidates = append(candidates, candidate)
	}
	if len(candidates) > 0 {
		updated, err := c.fetchRepositoryCISnapshot(ctx, candidates)
		for _, item := range updated {
			for i := range all {
				if all[i].FullName == item.FullName {
					all[i] = item
					break
				}
			}
		}
		if err != nil {
			return login, all, err
		}
	}
	return login, all, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (c *apiClient) fetchBranches(ctx context.Context, fullName, after string) ([]branch, string, error) {
	query := `query($owner:String!,$name:String!,$after:String,$since:GitTimestamp!){repository(owner:$owner,name:$name){refs(refPrefix:"refs/heads/",first:100,after:$after){nodes{name target{...on Commit{oid committedDate messageHeadline history(first:20,since:$since){nodes{oid committedDate messageHeadline author{name user{login}}}pageInfo{hasNextPage}}}}}pageInfo{hasNextPage endCursor}}}}`
	parts := strings.SplitN(fullName, "/", 2)
	since := time.Now().Add(-time.Duration(activityHistoryDays) * 24 * time.Hour).UTC().Format(time.RFC3339)
	payload, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]any{"owner": parts[0], "name": parts[1], "after": nullable(after), "since": since}})
	resp, err := c.request(ctx, http.MethodPost, graphQLURL, bytes.NewReader(payload), "")
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err = responseError(resp)
		resp.Body.Close()
		return nil, "", err
	}
	var data struct {
		Data struct {
			Repository struct {
				Refs struct {
					Nodes []struct {
						Name   string `json:"name"`
						Target struct {
							OID     string `json:"oid"`
							Date    string `json:"committedDate"`
							Message string `json:"messageHeadline"`
							History struct {
								Nodes []struct {
									OID     string `json:"oid"`
									Date    string `json:"committedDate"`
									Message string `json:"messageHeadline"`
									Author  struct {
										Name string `json:"name"`
										User struct {
											Login string `json:"login"`
										} `json:"user"`
									} `json:"author"`
								} `json:"nodes"`
								Page struct {
									More bool `json:"hasNextPage"`
								} `json:"pageInfo"`
							} `json:"history"`
						} `json:"target"`
					} `json:"nodes"`
					Page struct {
						More bool   `json:"hasNextPage"`
						End  string `json:"endCursor"`
					} `json:"pageInfo"`
				} `json:"refs"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	err = json.NewDecoder(resp.Body).Decode(&data)
	resp.Body.Close()
	if err != nil {
		return nil, "", err
	}
	if len(data.Errors) > 0 {
		return nil, "", errors.New(data.Errors[0].Message)
	}
	var result []branch
	for _, n := range data.Data.Repository.Refs.Nodes {
		br := branch{Name: n.Name, SHA: n.Target.OID, Date: n.Target.Date, Msg: n.Target.Message, HistoryTruncated: n.Target.History.Page.More}
		for _, c := range n.Target.History.Nodes {
			br.History = append(br.History, commitInfo{SHA: c.OID, Date: c.Date, Msg: c.Message, Author: c.Author.Name, AuthorLogin: c.Author.User.Login})
		}
		result = append(result, br)
	}
	if data.Data.Repository.Refs.Page.More {
		return result, data.Data.Repository.Refs.Page.End, nil
	}
	return result, "", nil
}

func (c *apiClient) fetchCommitHistory(ctx context.Context, repo repository) ([]commitInfo, error) {
	if repo.Default == "" {
		return nil, nil
	}
	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("invalid repository name %q for commit history", repo.FullName)
	}
	since := time.Now().Add(-time.Duration(activityHistoryDays) * 24 * time.Hour).UTC().Format(time.RFC3339)
	const query = `query($owner:String!,$name:String!,$ref:String!,$since:GitTimestamp!) {
		rateLimit { cost remaining resetAt }
		repository(owner:$owner,name:$name) {
			ref(qualifiedName:$ref) {
				target { ... on Commit {
					history(first:100,since:$since) {
						nodes { oid committedDate messageHeadline author { name user { login } } }
					}
				} }
			}
		}
	}`
	payload, _ := json.Marshal(map[string]any{
		"query": query,
		"variables": map[string]any{
			"owner": parts[0], "name": parts[1], "ref": "refs/heads/" + repo.Default, "since": since,
		},
	})
	resp, err := c.request(ctx, http.MethodPost, graphQLURL, bytes.NewReader(payload), "")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err = responseError(resp)
		resp.Body.Close()
		return nil, err
	}
	var result struct {
		Data struct {
			RateLimit  overviewGraphQLRateLimit `json:"rateLimit"`
			Repository *struct {
				Ref *struct {
					Target *struct {
						History struct {
							Nodes []struct {
								OID      string `json:"oid"`
								Date     string `json:"committedDate"`
								Headline string `json:"messageHeadline"`
								Author   struct {
									Name string `json:"name"`
									User struct {
										Login string `json:"login"`
									} `json:"user"`
								} `json:"author"`
							} `json:"nodes"`
						} `json:"history"`
					} `json:"target"`
				} `json:"ref"`
			} `json:"repository"`
		} `json:"data"`
		Errors []graphQLError `json:"errors"`
	}
	err = json.NewDecoder(resp.Body).Decode(&result)
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("decode commit history for %s: %w", repo.FullName, err)
	}
	c.observeGraphQLRateLimit(result.Data.RateLimit)
	if len(result.Errors) > 0 {
		for _, graphErr := range result.Errors {
			c.pauseForGraphQLFailure(graphErr.Message)
		}
		return nil, fmt.Errorf("commit history GraphQL for %s: %s", repo.FullName, result.Errors[0].Message)
	}
	if result.Data.Repository == nil || result.Data.Repository.Ref == nil || result.Data.Repository.Ref.Target == nil {
		return nil, nil
	}
	var commits []commitInfo
	for _, item := range result.Data.Repository.Ref.Target.History.Nodes {
		commits = append(commits, commitInfo{
			SHA: item.OID, Date: item.Date, Msg: item.Headline,
			Author: item.Author.Name, AuthorLogin: item.Author.User.Login,
		})
	}
	return commits, nil
}

type commitHistoryMsg struct {
	commits map[string][]commitInfo
	errors  map[string]string
}

func fetchCommitHistoryCmd(c *apiClient, repos []repository) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
		defer cancel()
		msg := commitHistoryMsg{commits: make(map[string][]commitInfo), errors: make(map[string]string)}
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		var mu sync.Mutex
		cutoff := time.Now().Add(-30 * 24 * time.Hour)
		var activeRepos []repository
		for _, repo := range repos {
			pushedAt := parseTime(repo.PushedAt)
			if !pushedAt.IsZero() && pushedAt.Before(cutoff) {
				msg.commits[repo.FullName] = nil
				continue
			}
			activeRepos = append(activeRepos, repo)
		}
		for _, repo := range activeRepos {
			name := repo.FullName
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					mu.Lock()
					msg.errors[name] = ctx.Err().Error()
					mu.Unlock()
					return
				}
				defer func() { <-sem }()
				items, err := c.fetchCommitHistory(ctx, repo)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					msg.errors[name] = err.Error()
					return
				}
				msg.commits[name] = items
			}()
		}
		wg.Wait()
		return msg
	}
}

func (c *apiClient) fetchCheckSuiteDetails(ctx context.Context, nodeID string) (string, error) {
	if strings.TrimSpace(nodeID) == "" {
		return "", errors.New("CheckSuite GraphQL node ID is unavailable; refresh the CI view")
	}
	const query = `query($id:ID!) {
		rateLimit { cost remaining resetAt }
		node(id:$id) {
			... on CheckSuite {
				checkRuns(first:10) {
					nodes { name status conclusion output { title summary } }
					pageInfo { hasNextPage }
				}
			}
		}
	}`
	payload, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]string{"id": nodeID}})
	resp, err := c.request(ctx, http.MethodPost, graphQLURL, bytes.NewReader(payload), "")
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err = responseError(resp)
		resp.Body.Close()
		return "", err
	}
	body, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		return "", fmt.Errorf("read CheckSuite GraphQL details: %w", readErr)
	}
	var result struct {
		Data struct {
			RateLimit overviewGraphQLRateLimit `json:"rateLimit"`
			Node      *struct {
				CheckRuns struct {
					Nodes []struct {
						Name       string `json:"name"`
						Status     string `json:"status"`
						Conclusion string `json:"conclusion"`
						Output     struct {
							Title   string `json:"title"`
							Summary string `json:"summary"`
						} `json:"output"`
					} `json:"nodes"`
					PageInfo struct {
						HasNextPage bool `json:"hasNextPage"`
					} `json:"pageInfo"`
				} `json:"checkRuns"`
			} `json:"node"`
		} `json:"data"`
		Errors []graphQLError `json:"errors"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("decode CheckSuite GraphQL details: %w", err)
	}
	c.observeGraphQLRateLimit(result.Data.RateLimit)
	for _, graphErr := range result.Errors {
		c.pauseForGraphQLFailure(graphErr.Message)
	}
	if result.Data.Node == nil {
		if len(result.Errors) > 0 {
			return "", fmt.Errorf("CheckSuite GraphQL details: %s", result.Errors[0].Message)
		}
		return "", errors.New("GitHub GraphQL returned no CheckSuite node")
	}
	var output strings.Builder
	for _, check := range result.Data.Node.CheckRuns.Nodes {
		name := strings.TrimSpace(check.Name)
		if name == "" {
			name = "Unnamed CheckRun"
		}
		fmt.Fprintf(&output, "%s\nStatus: %s", name, strings.ToLower(check.Status))
		if check.Conclusion != "" {
			fmt.Fprintf(&output, " · %s", strings.ToLower(check.Conclusion))
		}
		output.WriteString("\n")
		if title := strings.TrimSpace(check.Output.Title); title != "" {
			output.WriteString(title + "\n")
		}
		if summary := strings.TrimSpace(check.Output.Summary); summary != "" {
			output.WriteString(summary + "\n")
		}
		output.WriteString("\n")
		if output.Len() >= maxLogBytes {
			break
		}
	}
	if output.Len() == 0 {
		output.WriteString("No CheckRun output summaries are available for this CheckSuite.")
	}
	if result.Data.Node.CheckRuns.PageInfo.HasNextPage {
		output.WriteString("\nShowing the first 10 CheckRuns; additional checks are available in GitHub.")
	}
	if len(result.Errors) > 0 {
		output.WriteString("\nPartial GraphQL response: some CheckRun details may be unavailable.")
	}
	return truncateCheckRunDetails(output.String()), nil
}

func truncateCheckRunDetails(value string) string {
	const suffix = "\n...[truncated]"
	if len(value) <= maxLogBytes {
		return value
	}
	limit := maxLogBytes - len(suffix)
	for limit > 0 && limit < len(value) && !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit] + suffix
}

type reposMsg struct {
	login string
	repos []repository
	err   error
}
type branchesMsg struct {
	repo     string
	branches []branch
	err      error
}
type branchHistoryMsg struct {
	branches map[string][]branch
	skipped  map[string]bool
	errors   map[string]string
}

type logMsg struct {
	repo string
	id   int64
	text string
	err  error
}
type tickMsg time.Time
type animationTickMsg time.Time
type keyboardSupportTimeoutMsg struct{}

type model struct {
	api                       *apiClient
	agentEventsPath           string
	agentCursor               agentSpoolCursor
	agentTasks                map[string]agentTask
	agentSeenEventIDs         map[string]struct{}
	agentSeenOrder            []string
	lastAgentPoll             time.Time
	agentLastErr              string
	agentRejected             int
	busyAgentPoll             bool
	busyCommitHistory         bool
	lastRepos                 time.Time
	lastCommitHistory         time.Time
	busyBranchHistory         bool
	lastBranchHistory         time.Time
	activityBaseline          time.Time
	busyBaseline              bool
	login                     string
	repos                     []repository
	width, height             int
	cursor, runCursor         int
	copyNotice                string
	copyNoticeAt              time.Time
	keyboardEnhancementsKnown bool
	rightShiftSupported       bool
	altSupported              bool
	clipboardCopy             func(string) error
	copyTemplate              string
	templateEditing           bool
	templateDraft             string
	configPath                string
	attentionCursor           int
	inFlightCursor            int
	prCursor                  int
	commitScroll              int
	workloadScroll            int
	commitPeriod              int
	agentWorkloadMode         bool
	runScroll                 int
	logOffset                 int
	traceScroll               int
	traceSelected             int
	focus                     int // overview, repositories, CI queue, in-flight / waiting
	detail                    bool
	filter                    string
	filtering                 bool
	busyBranches              map[string]bool
	busyRepos                 bool
	overviewPending           []repository
	overviewBatchInFlight     int
	overviewBatchDone         int
	overviewBatchTotal        int
	overviewBatchSize         int
	overviewLoading           bool
	retryAt                   map[string]time.Time
	failures                  map[string]int
	lastErr                   string
	cachePath                 string
	logMode                   bool
	logRepo                   string
	logRun                    int64
	logNodeID                 string
	logURL                    string
	logText, logErr           string
	logUpdated                time.Time
	logBusy                   bool
	showHelp                  bool
	animationFrame            int
	animationEnabled          bool
	animationActive           bool
	overviewSortKey           string
	overviewSortDescending    bool
}

func (m *model) startOverviewBatches() []tea.Cmd {
	var cmds []tea.Cmd
	for m.overviewBatchInFlight < overviewBatchConcurrency && len(m.overviewPending) > 0 {
		n := min(m.overviewBatchSize, len(m.overviewPending))
		batch := append([]repository(nil), m.overviewPending[:n]...)
		m.overviewPending = m.overviewPending[n:]
		m.overviewBatchInFlight++
		cmds = append(cmds, fetchOverviewBatchCmd(m.api, batch))
	}
	return cmds
}

func fetchReposCmd(c *apiClient, baseline time.Time, previous []repository) tea.Cmd {
	snapshot := append([]repository(nil), previous...)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		c.resetOverviewActionsBudget(overviewActionsProbeBudget)
		login, repos, err := c.fetchRepositories(ctx, baseline, snapshot)
		return reposMsg{login, repos, err}
	}
}
func fetchAllBranchesCmd(c *apiClient, repo string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		var all []branch
		after := ""
		for {
			page, next, err := c.fetchBranches(ctx, repo, after)
			if err != nil {
				return branchesMsg{repo: repo, err: err}
			}
			all = append(all, page...)
			if next == "" {
				break
			}
			after = next
		}
		return branchesMsg{repo, all, nil}
	}
}
func fetchBranchHistoryCmd(c *apiClient, repos []repository) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		msg := branchHistoryMsg{branches: make(map[string][]branch), skipped: make(map[string]bool), errors: make(map[string]string)}
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		var mu sync.Mutex
		cutoff := time.Now().Add(-30 * 24 * time.Hour)
		for _, repo := range repos {
			if pushed := parseTime(repo.PushedAt); !pushed.IsZero() && pushed.Before(cutoff) {
				msg.skipped[repo.FullName] = true
				continue
			}
			repo := repo
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					mu.Lock()
					msg.errors[repo.FullName] = ctx.Err().Error()
					mu.Unlock()
					return
				}
				defer func() { <-sem }()
				var all []branch
				after := ""
				for {
					page, next, err := c.fetchBranches(ctx, repo.FullName, after)
					if err != nil {
						mu.Lock()
						msg.errors[repo.FullName] = err.Error()
						mu.Unlock()
						return
					}
					all = append(all, page...)
					if next == "" {
						break
					}
					after = next
				}
				mu.Lock()
				msg.branches[repo.FullName] = all
				mu.Unlock()
			}()
		}
		wg.Wait()
		return msg
	}
}

func fetchCheckSuiteDetailsCmd(c *apiClient, nodeID string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		text, err := c.fetchCheckSuiteDetails(ctx, nodeID)
		return logMsg{text: text, err: err}
	}
}
func (m *model) animationCmdIfNeeded() tea.Cmd {
	if !m.animationEnabled || m.animationActive {
		return nil
	}
	m.animationActive = true
	return animationCmd()
}

func keyboardSupportTimeoutCmd() tea.Cmd {
	return tea.Tick(1200*time.Millisecond, func(time.Time) tea.Msg { return keyboardSupportTimeoutMsg{} })
}

func animationCmd() tea.Cmd {
	return tea.Tick(180*time.Millisecond, func(t time.Time) tea.Msg { return animationTickMsg(t) })
}

func tickCmd(agentTelemetryEnabled bool) tea.Cmd {
	interval := 15 * time.Second
	if agentTelemetryEnabled {
		interval = agentPollInterval
	}
	return tea.Tick(interval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func initialCachePath() string {
	if p := os.Getenv("GH_FLEET_CACHE"); p != "" {
		return p
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cacheDir, "gh-fleet", "cache.json")
}

type userConfig struct {
	CopyTemplate string `json:"copy_template,omitempty"`
}

func initialConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "gh-fleet", "config.json")
}

func loadUserConfig(path string) userConfig {
	var config userConfig
	if path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			_ = json.Unmarshal(data, &config)
		}
	}
	return config
}

func saveUserConfig(path string, config userConfig) error {
	if path == "" {
		return errors.New("user configuration directory is unavailable")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func repositoryCopyText(template, repositoryURL string) string {
	if strings.TrimSpace(template) == "" {
		return repositoryURL
	}
	if strings.Contains(template, "@@@") {
		return strings.ReplaceAll(template, "@@@", repositoryURL)
	}
	return strings.TrimRight(template, "\r\n") + "\n" + repositoryURL
}

func loadCache(path string) diskCache {
	var c diskCache
	data, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(data, &c)
		for i := range c.Repos {
			if c.Repos[i].NodeID == "" {
				c.Repos[i].NodeID = c.Repos[i].LegacyGraphQLID
			}
			c.Repos[i].LegacyGraphQLID = ""
		}
	}
	return c
}
func saveCache(m model) {
	if m.cachePath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(m.cachePath), 0700)
	_ = os.Chmod(filepath.Dir(m.cachePath), 0700)
	c := diskCache{Login: m.login, Repos: m.repos, SavedAt: time.Now(), ActivityBaseline: m.activityBaseline}
	m.api.mu.Lock()
	c.ETags = make(map[string]string, len(m.api.etags))
	for k, v := range m.api.etags {
		c.ETags[k] = v
	}
	m.api.mu.Unlock()
	b, err := json.Marshal(c)
	if err != nil {
		return
	}
	tmp := m.cachePath + ".tmp"
	if os.WriteFile(tmp, b, 0600) == nil && os.Chmod(tmp, 0600) == nil {
		_ = os.Rename(tmp, m.cachePath)
	}
}
func newModel(client *apiClient, cachePath string, _ ...string) model {
	agentEventsPath := ""
	c := loadCache(cachePath)
	configPath := initialConfigPath()
	config := loadUserConfig(configPath)
	client.etags = c.ETags
	if client.etags == nil {
		client.etags = make(map[string]string)
	}
	var refsAt, commitsAt, branchHistoryAt time.Time
	needsActivityHistory := false
	for _, r := range c.Repos {
		if r.CommitHistoryDays < activityHistoryDays {
			needsActivityHistory = true
		}
		if r.CommitsFetched.After(commitsAt) {
			commitsAt = r.CommitsFetched
		}
		if r.BranchesFetched.After(refsAt) {
			refsAt = r.BranchesFetched
		}
		if r.BranchHistoryDays >= activityHistoryDays && r.BranchesFetched.After(branchHistoryAt) {
			branchHistoryAt = r.BranchesFetched
		}
	}
	if needsActivityHistory {
		commitsAt = time.Time{}
	}
	return model{api: client, login: c.Login, repos: c.Repos, cachePath: cachePath, configPath: configPath, copyTemplate: config.CopyTemplate, activityBaseline: c.ActivityBaseline, busyRepos: false,
		animationEnabled: os.Getenv("GH_FLEET_NO_ANIMATION") != "1" && os.Getenv("TERM") != "dumb",
		animationActive:  os.Getenv("GH_FLEET_NO_ANIMATION") != "1" && os.Getenv("TERM") != "dumb",
		agentEventsPath:  agentEventsPath, agentTasks: make(map[string]agentTask),
		agentSeenEventIDs: make(map[string]struct{}), busyAgentPoll: agentEventsPath != "",
		busyBranches: make(map[string]bool), retryAt: make(map[string]time.Time), failures: make(map[string]int), lastRepos: refsAt, lastCommitHistory: commitsAt, lastBranchHistory: branchHistoryAt}
}

func (m model) Init() tea.Cmd {
	// Startup is deliberately GitHub-network-silent. Cached state is rendered
	// as-is; Space is the only GitHub refresh trigger.
	cmds := []tea.Cmd{keyboardSupportTimeoutCmd()}
	if m.animationEnabled {
		m.animationActive = true
		cmds = append(cmds, animationCmd())
	}
	return tea.Batch(cmds...)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			m.handleOverviewHeaderClick(msg.X, msg.Y)
		}
	case keyboardSupportTimeoutMsg:
		if !m.keyboardEnhancementsKnown {
			m.keyboardEnhancementsKnown = true
			m.rightShiftSupported = false
			m.altSupported = false
		}
	case tea.KeyboardEnhancementsMsg:
		m.keyboardEnhancementsKnown = true
		m.rightShiftSupported = msg.SupportsAllKeysAsEscapeCodes()
		m.altSupported = msg.SupportsAllKeysAsEscapeCodes()
	case tea.KeyReleaseMsg:
		return m, nil
	case tea.PasteMsg:
		if m.templateEditing {
			m.templateDraft += msg.Content
			return m, nil
		}
		if m.filtering {
			m.filter += msg.Content
			m.cursor = 0
			return m, nil
		}
	case animationTickMsg:
		m.animationFrame = (m.animationFrame + 1) % 8
		if m.animationEnabled {
			return m, animationCmd()
		}
		m.animationActive = false
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		if m.showHelp {
			if msg.String() == "?" || msg.String() == "esc" || msg.String() == "q" {
				m.showHelp = false
			}
			return m, nil
		}
		if m.templateEditing {
			switch msg.String() {
			case "esc":
				m.templateEditing = false
				m.templateDraft = ""
				m.lastErr = ""
			case "ctrl+s":
				if err := saveUserConfig(m.configPath, userConfig{CopyTemplate: m.templateDraft}); err != nil {
					m.lastErr = "Template: " + err.Error()
				} else {
					m.copyTemplate = m.templateDraft
					m.templateEditing = false
					m.copyNotice, m.copyNoticeAt = "Copy template saved", time.Now()
					m.lastErr = ""
				}
			case "backspace":
				if m.templateDraft != "" {
					_, size := utf8.DecodeLastRuneInString(m.templateDraft)
					m.templateDraft = m.templateDraft[:len(m.templateDraft)-size]
				}
			case "enter":
				m.templateDraft += "\n"
			default:
				value := msg.Text
				if value == "" && msg.Code <= unicode.MaxRune && unicode.IsPrint(msg.Code) {
					value = string(msg.Code)
				}
				m.templateDraft += value
			}
			return m, nil
		}
		if m.filtering {
			switch msg.String() {
			case "esc":
				m.filtering = false
				m.filter = ""
			case "enter":
				m.filtering = false
			case "backspace":
				if m.filter != "" {
					_, size := utf8.DecodeLastRuneInString(m.filter)
					m.filter = m.filter[:len(m.filter)-size]
				}
			default:
				if msg.Text != "" || (msg.Code <= unicode.MaxRune && unicode.IsPrint(msg.Code)) {
					value := msg.Text
					if value == "" {
						value = string(msg.Code)
					}
					m.filter += value
					m.cursor = 0
				}
			}
			return m, nil
		}
		if msg.Code == tea.KeyRightShift && !msg.IsRepeat {
			if m.focus == 0 && m.rightShiftSupported {
				m.copySelectedRepository()
			}
			return m, nil
		}
		if msg.Code == tea.KeySpace {
			if m.logMode {
				if m.logNodeID == "" {
					m.logErr = "CheckSuite GraphQL node ID is unavailable; refresh the CI view."
					return m, nil
				}
				m.logBusy = true
				return m, fetchCheckSuiteDetailsCmd(m.api, m.logNodeID)
			}
			if m.agentWorkloadMode {
				var cmds []tea.Cmd
				if !m.busyCommitHistory && len(m.repos) > 0 {
					m.busyCommitHistory = true
					cmds = append(cmds, fetchCommitHistoryCmd(m.api, m.repos))
				}
				if !m.busyBranchHistory && len(m.repos) > 0 {
					m.busyBranchHistory = true
					cmds = append(cmds, fetchBranchHistoryCmd(m.api, m.repos))
				}
				return m, tea.Batch(cmds...)
			}
			m.focus = 0
			cmds := m.refreshActiveTab(false)
			return m, tea.Batch(cmds...)
		}
		if msg.String() == "R" {
			m.lastErr = "No request sent. Press Space in the active tab to refresh."
			return m, nil
		}
		if msg.String() == "c" && m.focus == 0 {
			m.copySelectedRepository()
			return m, nil
		}
		if msg.String() == "C" {
			if m.cachePath != "" {
				if err := os.Remove(m.cachePath); err != nil && !errors.Is(err, os.ErrNotExist) {
					m.lastErr = "Could not clear cache: " + err.Error()
					return m, nil
				}
			}
			m.api.mu.Lock()
			m.api.etags = make(map[string]string)
			m.api.mu.Unlock()
			m.lastErr = "Local cache cleared. No request sent; press Space to fetch this tab."
			return m, nil
		}
		if m.logMode {
			switch msg.String() {
			case "esc", "backspace", "delete":
				m.logMode = false
			case "o":
				if m.logURL != "" {
					_ = openURL(m.logURL)
				}
			case "u", "w":
				m.lastErr = "Live CheckRun polling is disabled. Press Space to fetch one GraphQL details snapshot."
			case "up", "k":
				m.logScroll(8)
			case "down", "j":
				m.logScroll(-8)
			case "pgup":
				m.logScroll(20)
			case "pgdown":
				m.logScroll(-20)
			}
			return m, nil
		}
		if m.agentWorkloadMode {
			switch msg.String() {
			case "esc", "backspace", "delete", "a":
				m.agentWorkloadMode = false
			case "r":
				m.lastErr = "No request sent. Press Space to refresh this diagnostic view."
			case "up", "k":
				m.workloadScroll = max(0, m.workloadScroll-1)
			case "down", "j":
				m.workloadScroll = min(max(0, len(collectAgentWorkload(m.repos, time.Now()))-1), m.workloadScroll+1)
			case "pgup":
				m.workloadScroll = max(0, m.workloadScroll-3)
			case "pgdown":
				m.workloadScroll = min(max(0, len(collectAgentWorkload(m.repos, time.Now()))-1), m.workloadScroll+3)
			case "home", "g":
				m.workloadScroll = 0
			case "end", "G":
				m.workloadScroll = max(0, len(collectAgentWorkload(m.repos, time.Now()))-1)
			}
			return m, nil
		}
		if msg.String() == "[" {
			m.traceScroll += 5
			return m, nil
		}
		if msg.String() == "]" {
			m.traceScroll = max(0, m.traceScroll-5)
			return m, nil
		}
		if msg.String() == "," {
			m.traceSelected = min(max(0, len(m.api.traceSnapshot())-1), m.traceSelected+1)
			m.traceScroll = 0
			return m, nil
		}
		if msg.String() == "." {
			m.traceSelected = max(0, m.traceSelected-1)
			m.traceScroll = 0
			return m, nil
		}
		if msg.String() == "t" {
			if m.focus == 0 {
				m.templateEditing = true
				m.templateDraft = ""
				m.lastErr = ""
				m.copyNotice = ""
			}
			return m, nil
		}
		if msg.String() == "ctrl+c" || msg.String() == "q" {
			return m, tea.Quit
		}
		switch msg.String() {
		case "?":
			m.showHelp = true
		case "1", "2", "3", "4":
			m.focus = 0
			m.cursor = min(int(msg.String()[0]-'1'), max(0, len(m.visibleRepos())-1))
		case "left", "shift+tab":
			m.focus = 0
			m.move(-1)
		case "right", "tab":
			m.focus = 0
			m.move(1)
		case "esc", "delete":
			if m.filter != "" {
				m.filter = ""
			} else if m.detail {
				m.detail = false
			}
		case "enter", "o", "l":
			if repo := m.selectedRepo(); repo != nil && repo.URL != "" {
				_ = openURL(repo.URL)
			}
		case "r":
			m.lastErr = "No request sent. Press Space in the active tab to refresh."
		case "/":
			m.focus = 0
			m.filtering = true
			m.filter = ""
		case "up", "k":
			m.move(-1)
		case "down", "j":
			m.move(1)
		case "home", "g":
			switch m.focus {
			case 0:
				m.cursor = 0
			case 1:
				if m.detail {
					m.prCursor = 0
				} else {
					m.cursor = 0
				}
			case 2:
				m.runCursor = 0
			case 3:
				m.inFlightCursor = 0
			}
		case "end", "G":
			switch m.focus {
			case 0:
				m.cursor = max(0, len(m.visibleRepos())-1)
			case 1:
				if m.detail {
					if r := m.selectedRepo(); r != nil {
						m.prCursor = max(0, len(r.PullRequests)-1)
					}
				} else {
					m.cursor = max(0, len(m.visibleRepos())-1)
				}
			case 2:
				m.runCursor = max(0, len(m.visibleRuns())-1)
			case 3:
				m.inFlightCursor = max(0, len(m.inFlightItems())-1)
			}
		case "backspace":
			// Search input is handled above while filter mode is active.
		}
	case overviewMsg:
		if msg.err != nil {
			// A failed refresh is not evidence that cached GitHub facts are false.
			// Keep the last good snapshot intact and expose one source-level error.
			m.busyRepos = false
			m.overviewLoading = false
			m.overviewPending = nil
			m.overviewBatchInFlight = 0
			m.lastErr = msg.err.Error()
			m.backoff("repos")
			for i := range m.repos {
				m.repos[i].OverviewPending = false
			}
		} else {
			m.clearBackoff("repos")
			m.repos = msg.repos
			m.login = msg.login
			m.overviewPending = append([]repository(nil), msg.repos...)
			m.overviewBatchInFlight = 0
			m.overviewBatchDone = 0
			m.overviewBatchTotal = len(msg.repos)
			m.overviewBatchSize = overviewGraphQLBatchSize()
			m.overviewLoading = len(msg.repos) > 0
			m.lastErr = ""
			m.cursor = min(m.cursor, max(0, len(m.visibleRepos())-1))
			cmds := m.startOverviewBatches()
			if len(cmds) > 0 {
				return m, tea.Batch(cmds...)
			}
			m.busyRepos = false
			m.overviewLoading = false
			m.lastRepos = time.Now()
		}
	case overviewBatchMsg:
		if m.overviewBatchInFlight > 0 {
			m.overviewBatchInFlight--
		}
		for _, updated := range msg.repos {
			if repo := m.repoByName(updated.FullName); repo != nil {
				*repo = updated
			}
		}
		if msg.err != nil {
			// Keep the per-repository failure visible, but continue scheduling
			// later batches. One repository's Actions permission/API failure
			// must not strand every repository behind it.
			if m.lastErr == "" || m.lastErr == "Refreshing repositories…" {
				m.lastErr = "Some job counts unavailable; last good values retained: " + msg.err.Error()
			}
			m.backoff("repos")
		}
		for i := range m.repos {
			m.repos[i].OverviewPending = false
		}
		m.overviewBatchDone += len(msg.requested)
		cmds := m.startOverviewBatches()
		if len(m.overviewPending) == 0 && m.overviewBatchInFlight == 0 {
			m.overviewLoading = false
			m.busyRepos = false
			m.lastRepos = time.Now()
			m.clearBackoff("repos")
			saveCache(m)
		}
		if len(cmds) > 0 {
			return m, tea.Batch(cmds...)
		}
	case reposMsg:
		m.busyRepos = false
		if msg.err != nil {
			// A later-page or CI enrichment failure must not discard repositories
			// and details already retrieved in this refresh.
			if len(msg.repos) > 0 {
				merged := make(map[string]repository, len(m.repos)+len(msg.repos))
				for _, old := range m.repos {
					merged[old.FullName] = old
				}
				for _, partial := range msg.repos {
					if old, ok := merged[partial.FullName]; ok {
						partial = mergeRepositorySnapshot(partial, old)
					}
					merged[partial.FullName] = partial
				}
				m.repos = m.repos[:0]
				for _, repo := range merged {
					m.repos = append(m.repos, repo)
				}
				sort.Slice(m.repos, func(i, j int) bool { return m.repos[i].Name < m.repos[j].Name })
				if msg.login != "" {
					m.login = msg.login
				}
				saveCache(m)
			}
			m.lastErr = msg.err.Error()
			m.busyBaseline = false
			m.backoff("repos")
		} else {
			m.busyBaseline = false
			m.clearBackoff("repos")
			old := make(map[string]repository, len(m.repos))
			for _, r := range m.repos {
				old[r.FullName] = r
			}
			for i := range msg.repos {
				if v, ok := old[msg.repos[i].FullName]; ok {
					msg.repos[i] = mergeRepositorySnapshot(msg.repos[i], v)
				}
			}
			m.repos = msg.repos
			m.login = msg.login
			m.lastRepos = time.Now()
			m.lastErr = ""
			m.cursor = min(m.cursor, max(0, len(m.visibleRepos())-1))
			saveCache(m)
		}
	case branchesMsg:
		delete(m.busyBranches, msg.repo)
		if msg.err != nil {
			m.lastErr = msg.err.Error()
			m.backoff("branches:" + msg.repo)
		} else if r := m.repoByName(msg.repo); r != nil {
			m.clearBackoff("branches:" + msg.repo)
			r.Branches = msg.branches
			r.BranchN = len(msg.branches)
			r.BranchesFetched = time.Now()
			r.BranchHistoryDays = activityHistoryDays
			saveCache(m)
		}
	case branchHistoryMsg:
		now := time.Now()
		for name, message := range msg.errors {
			m.lastErr = name + ": " + message
		}
		if len(msg.errors) > 0 {
			m.backoff("branch-history")
		} else {
			m.clearBackoff("branch-history")
		}
		for name, items := range msg.branches {
			if r := m.repoByName(name); r != nil {
				r.Branches = items
				r.BranchN = max(r.BranchN, len(items))
				r.BranchesFetched = now
				r.BranchHistoryDays = activityHistoryDays
			}
		}
		for name := range msg.skipped {
			if r := m.repoByName(name); r != nil {
				r.BranchesFetched = now
				r.BranchHistoryDays = activityHistoryDays
			}
		}
		m.lastBranchHistory = now
		m.busyBranchHistory = false
		saveCache(m)
	case commitHistoryMsg:
		for name, message := range msg.errors {
			m.lastErr = name + ": " + message
		}
		for name, items := range msg.commits {
			if r := m.repoByName(name); r != nil {
				r.Commits = items
				r.CommitHistoryDays = activityHistoryDays
				r.CommitsFetched = time.Now()
			}
		}
		m.lastCommitHistory = time.Now()
		if len(msg.commits) > 0 {
			saveCache(m)
		}
		m.busyCommitHistory = false
	case logMsg:
		m.logBusy = false
		m.logUpdated = time.Now()
		if msg.err != nil {
			m.logErr = msg.err.Error()
		} else {
			m.logText = msg.text
			m.logErr = ""
		}
	case agentPollMsg:
		m.busyAgentPoll = false
		m.lastAgentPoll = time.Now()
		if msg.Err != nil {
			m.agentLastErr = msg.Err.Error()
			break
		}
		if msg.Batch.Reset {
			m.agentTasks = make(map[string]agentTask)
			m.agentSeenEventIDs = make(map[string]struct{})
			m.agentSeenOrder = nil
			m.agentRejected = 0
		}
		m.agentCursor = msg.Batch.Cursor
		m.agentRejected += msg.Batch.InvalidLines
		for _, event := range msg.Batch.Events {
			err := applyAgentEvent(m.agentTasks, m.agentSeenEventIDs, &m.agentSeenOrder, event, time.Now())
			if err != nil && err.Error() != "duplicate event_id" {
				m.agentRejected++
			}
		}
		pruneAgentTasks(m.agentTasks, time.Now())
		m.agentLastErr = ""
	case tickMsg:
		var cmds []tea.Cmd
		now := time.Now()
		// Agent telemetry is a local JSONL source, not a GitHub request.
		if m.agentEventsPath != "" && !m.busyAgentPoll &&
			(m.lastAgentPoll.IsZero() || now.Sub(m.lastAgentPoll) >= agentPollInterval) {
			m.busyAgentPoll = true
			cmds = append(cmds, agentPollCmd(m.agentEventsPath, m.agentCursor))
		}
		// Timer messages never refresh GitHub data or workflow logs.
		cmds = append(cmds, tickCmd(m.agentEventsPath != ""))
		if len(cmds) > 1 {
			return m, tea.Batch(cmds...)
		}
	}
	return m, nil
}

// refreshActiveTab bypasses view-level freshness schedules without discarding
// HTTP validators. Conditional GETs remain useful during explicit refreshes.
func (m *model) refreshActiveTab(_ bool) []tea.Cmd {
	if m.busyRepos {
		m.lastErr = "Refresh already in progress"
		return nil
	}
	if m.api == nil {
		m.lastErr = "GitHub client unavailable"
		return nil
	}
	m.focus = 0
	m.busyRepos = true
	m.lastErr = "Refreshing repositories…"
	m.api.resetOverviewActionsBudget(overviewActionsProbeBudget)
	return []tea.Cmd{fetchOverviewCmd(m.api, m.login, append([]repository(nil), m.repos...))}
}
func (m *model) clearCacheAndRefresh() []tea.Cmd {
	if m.cachePath != "" {
		if err := os.Remove(m.cachePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			m.lastErr = "Could not clear cache: " + err.Error()
			return nil
		}
	}
	if m.api != nil {
		m.api.mu.Lock()
		m.api.etags = make(map[string]string)
		m.api.mu.Unlock()
	}
	m.lastErr = "Local cache cleared. No request sent; press Space to fetch this tab."
	return nil
}

func (m *model) logScroll(n int) {
	m.logOffset = max(0, min(m.logOffset+n, max(0, len(strings.Split(m.logText, "\n"))-1)))
}
func (m *model) move(n int) {
	switch m.focus {
	case 0:
		m.cursor = max(0, min(len(m.visibleRepos())-1, m.cursor+n))
	case 1:
		if m.detail {
			if r := m.selectedRepo(); r != nil {
				m.prCursor = max(0, min(len(r.PullRequests)-1, m.prCursor+n))
			}
		} else {
			m.cursor = max(0, min(len(m.visibleRepos())-1, m.cursor+n))
		}
	case 2:
		m.runCursor = max(0, min(len(m.visibleRuns())-1, m.runCursor+n))
	case 3:
		m.inFlightCursor = max(0, min(len(m.inFlightItems())-1, m.inFlightCursor+n))
	}
}

func (m model) inFlightItems() []inFlightItem {
	var agentTasks map[string]agentTask
	if m.agentEventsPath != "" {
		agentTasks = m.agentTasks
	}
	return collectInFlightItems(m.repos, time.Now(), agentTasks)
}

func latestCIActivity(repo repository) time.Time {
	var latest time.Time
	for _, item := range repo.Runs {
		value := item.UpdatedAt
		if value == "" {
			value = item.CreatedAt
		}
		if parsed := parseTime(value); !parsed.IsZero() && parsed.After(latest) {
			latest = parsed
		}
	}
	return latest
}

func isRecentPushCIIdle(repo repository, now time.Time) bool {
	pushed := parseTime(repo.PushedAt)
	if pushed.IsZero() || pushed.After(now) || now.Sub(pushed) > recentPushWindow {
		return false
	}
	for _, item := range repo.Runs {
		if isActive(item) {
			return false
		}
	}
	lastCI := latestCIActivity(repo)
	return lastCI.IsZero() || (!lastCI.After(now) && now.Sub(lastCI) >= idleCIInactivityThreshold)
}

func repositoryIsStale(repo repository, now time.Time) bool {
	pushed := parseTime(repo.PushedAt)
	return !pushed.IsZero() && !pushed.After(now) && now.Sub(pushed) > 14*24*time.Hour
}

func repositoryPushAgeStyle(age time.Duration) lipgloss.Style {
	if age > 7*24*time.Hour {
		return mutedStyle
	}
	if age > 30*time.Minute {
		return badStyle
	}
	return goodStyle
}

func repoNameStyle(repo *repository, now time.Time) lipgloss.Style {
	if repo != nil && repo.Private {
		foreground := cyan
		if repositoryIsStale(*repo, now) {
			foreground = muted
		}
		return lipgloss.NewStyle().Foreground(foreground).Background(lipgloss.Color("#3b3155")).Bold(true)
	}
	if repo != nil && repositoryIsStale(*repo, now) {
		return mutedStyle
	}
	if repo != nil && isRecentPushCIIdle(*repo, now) {
		return activeStyle
	}
	return titleStyle
}

func overviewRepoNameStyle(repo *repository, now time.Time) lipgloss.Style {
	if repo == nil {
		return titleStyle
	}
	if repo.Private {
		return mutedStyle
	}
	pushed := parseTime(repo.PushedAt)
	if !pushed.IsZero() && !pushed.After(now) {
		age := now.Sub(pushed)
		if age > 30*time.Minute && age <= 7*24*time.Hour &&
			repo.RunningWorkflowCountKnown && repo.RunningWorkflowError == "" && repo.RunningWorkflowCount == 0 &&
			repo.QueuedWorkflowCountKnown && repo.QueuedWorkflowError == "" && repo.QueuedWorkflowCount == 0 {
			return lipgloss.NewStyle().Foreground(orange).Bold(true)
		}
	}
	return titleStyle
}

func idleRepositories(repos []repository, now time.Time) []*repository {
	var idle []*repository
	for i := range repos {
		repo := &repos[i]
		if !isRecentPushCIIdle(*repo, now) {
			continue
		}
		idle = append(idle, repo)
	}
	sort.SliceStable(idle, func(i, j int) bool {
		a, b := parseTime(idle[i].PushedAt), parseTime(idle[j].PushedAt)
		if !a.Equal(b) {
			return a.After(b)
		}
		return idle[i].FullName < idle[j].FullName
	})
	return idle
}

func (m *model) copySelectedRepository() {
	repo := m.selectedRepo()
	if repo == nil || repo.URL == "" {
		return
	}
	copyText := repositoryCopyText(m.copyTemplate, repo.URL)
	copyFn := m.clipboardCopy
	if copyFn == nil {
		copyFn = copyToClipboard
	}
	if err := copyFn(copyText); err != nil {
		m.lastErr = "Clipboard: " + err.Error()
		return
	}
	m.copyNotice, m.copyNoticeAt = "Copied "+repo.FullName, time.Now()
}

func (m model) selectedInFlight() *inFlightItem {
	items := m.inFlightItems()
	if len(items) == 0 {
		return nil
	}
	item := items[max(0, min(m.inFlightCursor, len(items)-1))]
	return &item
}

func (m *model) openRunDetails(repo string, item run) {
	m.logMode = true
	m.logRepo = repo
	m.logRun = item.ID
	m.logNodeID = item.CheckSuiteNodeID
	m.logURL = item.URL
	m.logText = "Press Space to fetch CheckRun output summaries through GraphQL.\nFull runner logs remain on GitHub; press o to open this workflow run in your browser."
	if m.logNodeID == "" {
		m.logText = "This cached run has no CheckSuite GraphQL node ID. Refresh the CI view to load the current identity.\nFull runner logs remain on GitHub; press o to open this workflow run in your browser."
	}
	m.logErr = ""
	m.logBusy = false
	m.logOffset = 0
}

func repoHasCI(repo repository) bool {
	if repo.CIKnown {
		return repo.HasCI
	}
	// Backward compatibility for cache files written before CI capability tracking.
	return repo.WorkflowCount > 0 || len(repo.Runs) > 0
}

func (m *model) backoff(key string) {
	m.failures[key]++
	power := min(6, m.failures[key]-1)
	delay := 5 * time.Second * time.Duration(1<<power)
	if delay > 5*time.Minute {
		delay = 5 * time.Minute
	}
	m.retryAt[key] = time.Now().Add(delay)
}
func (m *model) clearBackoff(key string) { delete(m.failures, key); delete(m.retryAt, key) }

func mergeRepositorySnapshot(next, previous repository) repository {
	if next.RunningWorkflowFetchedAt.IsZero() {
		next.RunningWorkflowCount = previous.RunningWorkflowCount
		next.RunningWorkflowCountKnown = previous.RunningWorkflowCountKnown
		next.RunningWorkflowFetchedAt = previous.RunningWorkflowFetchedAt
		// Clear the previous transient error during snapshot merge; the exact
		// status-filtered probe will attach any current failure.
		next.RunningWorkflowError = ""
	}
	if next.QueuedWorkflowFetchedAt.IsZero() {
		next.QueuedWorkflowCount = previous.QueuedWorkflowCount
		next.QueuedWorkflowCountKnown = previous.QueuedWorkflowCountKnown
		next.QueuedWorkflowFetchedAt = previous.QueuedWorkflowFetchedAt
		next.QueuedWorkflowError = ""
	}
	if next.ActionsLastProbeAt.IsZero() {
		next.ActionsLastProbeAt = previous.ActionsLastProbeAt
		next.ActionsLastProbePushAt = previous.ActionsLastProbePushAt
	}
	if next.ActionsCountVersion == 0 {
		next.ActionsCountVersion = previous.ActionsCountVersion
	}
	if next.CIFetchedAt.IsZero() {
		next.Runs = previous.Runs
		next.CIRunsTruncated = previous.CIRunsTruncated
		next.CIFetchedAt = previous.CIFetchedAt
		next.Fetched = previous.Fetched
	}
	if next.OverviewLatestCheckFetchedAt.IsZero() {
		next.OverviewLatestCheck = previous.OverviewLatestCheck
		next.OverviewLatestCheckKnown = previous.OverviewLatestCheckKnown
		next.OverviewLatestFinished = previous.OverviewLatestFinished
		next.OverviewLatestFinishedKnown = previous.OverviewLatestFinishedKnown
		next.OverviewLatestCheckFetchedAt = previous.OverviewLatestCheckFetchedAt
		next.OverviewLatestCheckError = previous.OverviewLatestCheckError
	}
	if next.OverviewCountsFetchedAt.IsZero() {
		next.OverviewCountsKnown = previous.OverviewCountsKnown
		next.OverviewCountsFetchedAt = previous.OverviewCountsFetchedAt
		next.OverviewCountsError = previous.OverviewCountsError
	}
	if previous.BranchesFetched.After(next.BranchesFetched) || len(previous.Branches) > len(next.Branches) {
		next.Branches = previous.Branches
		next.BranchesFetched = previous.BranchesFetched
		next.BranchHistoryDays = previous.BranchHistoryDays
	}
	next.Commits = previous.Commits
	next.CommitHistoryDays = previous.CommitHistoryDays
	next.CommitsFetched = previous.CommitsFetched
	if !next.BaselineCountKnown && next.BaselineError == "" {
		next.BaselineCommitCount = previous.BaselineCommitCount
		next.BaselineLastCommitAt = previous.BaselineLastCommitAt
		next.BaselineCountKnown = previous.BaselineCountKnown
		next.BaselineError = previous.BaselineError
	}
	return next
}

func (m model) repoByName(name string) *repository {
	for i := range m.repos {
		if m.repos[i].FullName == name {
			return &m.repos[i]
		}
	}
	return nil
}
func compareRepositorySort(a, b repository, key string) (int, bool, bool) {
	switch key {
	case "repo":
		return strings.Compare(strings.ToLower(a.FullName), strings.ToLower(b.FullName)), true, true
	case "push":
		at, bt := parseTime(a.PushedAt), parseTime(b.PushedAt)
		return at.Compare(bt), !at.IsZero(), !bt.IsZero()
	case "finished":
		at, bt := parseTime(a.OverviewLatestFinished.UpdatedAt), parseTime(b.OverviewLatestFinished.UpdatedAt)
		ak := a.OverviewLatestFinishedKnown && a.OverviewLatestFinished.Status == "completed" && !at.IsZero()
		bk := b.OverviewLatestFinishedKnown && b.OverviewLatestFinished.Status == "completed" && !bt.IsZero()
		return at.Compare(bt), ak, bk
	case "running":
		ak, bk := a.RunningWorkflowCountKnown && !a.CIRunsTruncated, b.RunningWorkflowCountKnown && !b.CIRunsTruncated
		return compareInt(a.RunningWorkflowCount, b.RunningWorkflowCount), ak, bk
	case "queued":
		ak, bk := a.QueuedWorkflowCountKnown && !a.CIRunsTruncated, b.QueuedWorkflowCountKnown && !b.CIRunsTruncated
		return compareInt(a.QueuedWorkflowCount, b.QueuedWorkflowCount), ak, bk
	case "branches":
		return compareInt(a.BranchN, b.BranchN), !a.BranchesFetched.IsZero(), !b.BranchesFetched.IsZero()
	case "issues":
		knownA, knownB := overviewCountsAvailable(&a), overviewCountsAvailable(&b)
		return compareInt(a.Issues, b.Issues), knownA, knownB
	case "prs":
		knownA, knownB := overviewCountsAvailable(&a), overviewCountsAvailable(&b)
		return compareInt(a.PRs, b.PRs), knownA, knownB
	default:
		return 0, false, false
	}
}

func compareInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func repositorySortLess(a, b repository, key string, descending bool) bool {
	comparison, aKnown, bKnown := compareRepositorySort(a, b, key)
	if aKnown != bKnown {
		return aKnown
	}
	if !aKnown {
		return a.FullName < b.FullName
	}
	if comparison == 0 {
		return a.FullName < b.FullName
	}
	if descending {
		return comparison > 0
	}
	return comparison < 0
}

func (m model) visibleRepos() []*repository {
	out := make([]*repository, 0, len(m.repos))
	for i := range m.repos {
		r := &m.repos[i]
		if m.filter == "" || strings.Contains(strings.ToLower(r.Name), strings.ToLower(m.filter)) || strings.Contains(strings.ToLower(r.FullName), strings.ToLower(m.filter)) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if m.focus == 0 && m.overviewSortKey != "" {
			return repositorySortLess(*out[i], *out[j], m.overviewSortKey, m.overviewSortDescending)
		}
		if m.focus == 0 {
			a, b := parseTime(out[i].PushedAt), parseTime(out[j].PushedAt)
			if !a.Equal(b) {
				if a.IsZero() {
					return false
				}
				if b.IsZero() {
					return true
				}
				return a.After(b)
			}
			return out[i].FullName < out[j].FullName
		}
		a, b := latestRepoDate(*out[i]), latestRepoDate(*out[j])
		if !a.Equal(b) {
			return a.After(b)
		}
		return out[i].FullName < out[j].FullName
	})
	return out
}

func (m *model) sortOverviewColumn(key string) {
	if key == "" {
		return
	}
	selected := ""
	if repo := m.selectedRepo(); repo != nil {
		selected = repo.FullName
	}
	if m.overviewSortKey == key {
		m.overviewSortDescending = !m.overviewSortDescending
	} else {
		m.overviewSortKey = key
		m.overviewSortDescending = key != "repo"
	}
	if selected != "" {
		for i, repo := range m.visibleRepos() {
			if repo.FullName == selected {
				m.cursor = i
				break
			}
		}
	}
}

func (m *model) handleOverviewHeaderClick(x, y int) bool {
	if m.focus != 0 || m.detail || m.filtering || m.showHelp || m.logMode || m.templateEditing {
		return false
	}
	headerY := lipgloss.Height(m.renderHeader(m.width)) + 1
	if y != headerY || x < 1 {
		return false
	}
	w := m.width - 2
	nameW := max(8, w-72)
	widths := []int{nameW, 8, 8, 7, 6, 8, 7, 7}
	keys := []string{"repo", "push", "finished", "running", "queued", "branches", "issues", "prs"}
	columnStart := 1
	for i, columnWidth := range widths {
		if x >= columnStart && x < columnStart+columnWidth {
			m.sortOverviewColumn(keys[i])
			return true
		}
		columnStart += columnWidth + 3
	}
	return false
}

func (m model) overviewVisibleRepos() []*repository {
	rows := m.visibleRepos()
	now := time.Now()
	out := make([]*repository, 0, len(rows))
	for _, repo := range rows {
		pushed := parseTime(repo.PushedAt)
		if pushed.IsZero() || pushed.After(now) || now.Sub(pushed) > 7*24*time.Hour {
			continue
		}
		out = append(out, repo)
	}
	return out
}

func (m model) selectedRepo() *repository {
	rows := m.visibleRepos()
	if len(rows) == 0 {
		return nil
	}
	return rows[max(0, min(m.cursor, len(rows)-1))]
}

func shortName(full string) string {
	parts := strings.SplitN(full, "/", 2)
	if len(parts) == 2 {
		return parts[1]
	}
	return full
}

func (m model) repoLabel(r *repository) string {
	duplicates := 0
	for i := range m.repos {
		if m.repos[i].Name == r.Name {
			duplicates++
		}
	}
	if duplicates > 1 {
		return r.FullName
	}
	return r.Name
}

func (m model) repoLabelByName(full string) string {
	if r := m.repoByName(full); r != nil {
		return m.repoLabel(r)
	}
	return shortName(full)
}

type runRef struct {
	repo  string
	short string
	item  run
}

func (m model) visibleRuns() []runRef {
	var out []runRef
	for _, r := range m.repos {
		if m.detail {
			selected := m.selectedRepo()
			if selected == nil || selected.FullName != r.FullName {
				continue
			}
		}
		for _, v := range r.Runs {
			if (v.Status == "in_progress" && !isCurrentRunning(v, time.Now())) ||
				(!isActive(v) && !(v.Status == "completed" && v.Conclusion == "failure" && time.Since(parseTime(v.UpdatedAt)) <= 24*time.Hour)) {
				continue
			}
			out = append(out, runRef{r.FullName, m.repoLabel(&r), v})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := runPriority(out[i].item), runPriority(out[j].item)
		if pi != pj {
			return pi < pj
		}
		return out[i].item.UpdatedAt > out[j].item.UpdatedAt
	})
	return out
}
func (m model) selectedRun() *runRef {
	rows := m.visibleRuns()
	if len(rows) == 0 {
		return nil
	}
	r := rows[max(0, min(m.runCursor, len(rows)-1))]
	return &r
}
func repoPriority(r *repository) int {
	now := time.Now()
	if len(collectAttentionItems([]repository{*r}, now)) > 0 {
		return 0
	}
	if runningRunsAt(*r, now) > 0 {
		return 1
	}
	if queuedRuns(*r) > 0 {
		return 2
	}
	for _, pr := range r.PullRequests {
		if !pr.IsDraft && pr.ReviewDecision == "REVIEW_REQUIRED" && len(pr.RequestedReviewers) > 0 {
			return 3
		}
	}
	if r.PRs > 0 {
		return 4
	}
	if r.Issues > 0 {
		return 5
	}
	return 6
}
func latestRepoDate(r repository) time.Time {
	return parseTime(r.PushedAt)
}
func runUpdatedAt(item run) time.Time {
	if updated := parseTime(item.UpdatedAt); !updated.IsZero() {
		return updated
	}
	return parseTime(item.CreatedAt)
}

// latestRun selects by timestamps rather than trusting API or cache slice order.
func latestRun(r repository) *run {
	if len(r.Runs) == 0 {
		return nil
	}
	latest := 0
	for i := 1; i < len(r.Runs); i++ {
		candidate, current := runUpdatedAt(r.Runs[i]), runUpdatedAt(r.Runs[latest])
		if candidate.After(current) || (candidate.Equal(current) && r.Runs[i].ID > r.Runs[latest].ID) {
			latest = i
		}
	}
	return &r.Runs[latest]
}

const staleRunningRunAfter = 2 * time.Hour

// isCurrentRunning excludes old in_progress records that can linger in a warm cache
// or remain stuck in GitHub; they must not inflate live running counters.
func isCurrentRunning(item run, now time.Time) bool {
	if item.Status != "in_progress" || item.StartedAt == "" {
		return false
	}
	started := parseTime(item.StartedAt)
	if started.IsZero() || started.After(now) {
		return false
	}
	return now.Sub(started) <= staleRunningRunAfter
}
func runPriority(r run) int {
	if r.Status == "in_progress" {
		return 0
	}
	if queuedRun(r) {
		return 1
	}
	if r.Status == "completed" && r.Conclusion == "failure" {
		return 2
	}
	return 3
}
func isActive(r run) bool { return r.Status != "completed" && r.Status != "" }

func runningRuns(r repository) int {
	return runningRunsAt(r, time.Now())
}

func runningRunsAt(r repository, now time.Time) int {
	n := 0
	for _, item := range r.Runs {
		if isCurrentRunning(item, now) {
			n++
		}
	}
	return n
}
func runState(r run) string {
	if isActive(r) {
		return r.Status
	}
	if r.Conclusion != "" {
		return r.Conclusion
	}
	return r.Status
}
func shortAge(value string) string {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return "—"
	}
	d := time.Since(t)
	if d < time.Minute {
		return "now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

type commitActivity struct {
	Repo   string
	Branch string
	Commit commitInfo
}

func repoCommitActivity(repo repository, now time.Time) []commitActivity {
	var out []commitActivity
	seen := make(map[string]bool)
	add := func(item commitInfo, branchName string) {
		t := parseTime(item.Date)
		if t.IsZero() || t.After(now) || now.Sub(t) > activityHistoryDays*24*time.Hour {
			return
		}
		key := item.SHA
		if key == "" {
			key = item.Date + ":" + item.Msg + ":" + commitActor(item)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, commitActivity{Repo: repo.FullName, Branch: branchName, Commit: item})
	}
	for _, item := range repo.Commits {
		add(item, repo.Default)
	}
	for _, br := range repo.Branches {
		if len(br.History) == 0 {
			add(commitInfo{SHA: br.SHA, Date: br.Date, Msg: br.Msg}, br.Name)
			continue
		}
		for _, item := range br.History {
			add(item, br.Name)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Commit.Date > out[j].Commit.Date })
	return out
}

func commits(repos []repository, scope string) []commitActivity {
	var out []commitActivity
	now := time.Now()
	for _, repo := range repos {
		if scope != "" && repo.FullName != scope {
			continue
		}
		out = append(out, repoCommitActivity(repo, now)...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Commit.Date > out[j].Commit.Date })
	return out
}

var (
	ink               = lipgloss.Color("#e6edf7")
	muted             = lipgloss.Color("#8793a8")
	panelBorder       = lipgloss.Color("#26384f")
	cyan              = lipgloss.Color("#67e8f9")
	green             = lipgloss.Color("#4ade80")
	red               = lipgloss.Color("#fb7185")
	yellow            = lipgloss.Color("#fbbf24")
	orange            = lipgloss.Color("#fb923c")
	purple            = lipgloss.Color("#c4b5fd")
	blue              = lipgloss.Color("#60a5fa")
	magenta           = lipgloss.Color("#f472b6")
	teal              = lipgloss.Color("#2dd4bf")
	selectedBG        = lipgloss.Color("#12364a")
	titleStyle        = lipgloss.NewStyle().Foreground(cyan).Bold(true)
	brandStyle        = lipgloss.NewStyle().Foreground(blue).Bold(true)
	mutedStyle        = lipgloss.NewStyle().Foreground(muted)
	goodStyle         = lipgloss.NewStyle().Foreground(green)
	badStyle          = lipgloss.NewStyle().Foreground(red).Bold(true)
	activeStyle       = lipgloss.NewStyle().Foreground(yellow).Bold(true)
	branchStyle       = lipgloss.NewStyle().Foreground(purple)
	numberStyle       = lipgloss.NewStyle().Foreground(blue)
	runningCountStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#facc15")).Bold(true)
	queuedCountStyle  = lipgloss.NewStyle().Foreground(purple).Bold(true)
	trendStyle        = lipgloss.NewStyle().Foreground(purple)
	peopleStyle       = lipgloss.NewStyle().Foreground(magenta)
	branchDataStyle   = lipgloss.NewStyle().Foreground(teal)
	bodyStyle         = lipgloss.NewStyle().Foreground(ink)
	timeStyle         = lipgloss.NewStyle().Foreground(blue)
	actionStyle       = lipgloss.NewStyle().Foreground(teal).Bold(true)
	selectStyle       = lipgloss.NewStyle().Foreground(ink).Background(selectedBG).Bold(true)
)

func writeOSC52Clipboard(w io.Writer, value string) error {
	encoded := base64.StdEncoding.EncodeToString([]byte(value))
	_, err := fmt.Fprintf(w, "\x1b]52;c;%s\a", encoded)
	return err
}

func copyToClipboard(value string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name = "pbcopy"
	case "windows":
		name = "clip"
	default:
		for _, candidate := range []struct {
			name string
			args []string
		}{{"wl-copy", nil}, {"xclip", []string{"-selection", "clipboard"}}, {"xsel", []string{"--clipboard", "--input"}}} {
			if path, err := exec.LookPath(candidate.name); err == nil {
				name, args = path, candidate.args
				break
			}
		}
	}
	if name == "" {
		// OSC 52 lets supported terminal emulators update the local clipboard
		// even when the remote/container environment has no clipboard utility.
		return writeOSC52Clipboard(os.Stdout, value)
	}
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(value)
	if output, err := cmd.CombinedOutput(); err != nil {
		if fallbackErr := writeOSC52Clipboard(os.Stdout, value); fallbackErr != nil {
			return fmt.Errorf("clipboard utility failed (%s): %w; OSC 52 fallback failed: %v", strings.TrimSpace(string(output)), err, fallbackErr)
		}
	}
	return nil
}

func openURL(raw string) error {
	parsed, err := url.ParseRequestURI(raw)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return fmt.Errorf("invalid browser URL")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", raw)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", raw)
	default:
		cmd = exec.Command("xdg-open", raw)
	}
	return cmd.Start()
}

func width(s string) int { return lipgloss.Width(s) }

// selectedRow paints the full terminal row, including trailing blank cells.
func selectedRow(s string, w int) string {
	// Nested ANSI foreground styles can reset an outer background. Strip them
	// for the selected row so the selection background is continuous edge-to-edge.
	return selectStyle.Width(w).Render(fit(ansi.Strip(s), w))
}

func fit(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if width(s) <= n {
		return s + strings.Repeat(" ", n-width(s))
	}
	truncated := ansi.Truncate(s, n, "…")
	return truncated + strings.Repeat(" ", max(0, n-width(truncated)))
}
func box(title string, content []string, w, h int, active bool) string {
	if w < 8 || h < 3 {
		return strings.Join(content, "\n")
	}
	c := panelBorder
	if active {
		c = cyan
	}
	lineStyle := lipgloss.NewStyle().Foreground(c)
	inner := w - 2
	topTitle := ""
	if title != "" {
		topTitle = "─ " + title + " "
		if width(topTitle) > inner-1 {
			topTitle = fit(topTitle, inner-1)
		}
	}
	rows := []string{lineStyle.Render("┌" + topTitle + strings.Repeat("─", max(0, inner-width(topTitle))) + "┐")}
	for i := 0; i < h-2; i++ {
		s := ""
		if i < len(content) {
			s = content[i]
		}
		s = fit(s, inner)
		rows = append(rows, lineStyle.Render("│")+s+lineStyle.Render("│"))
	}
	rows = append(rows, lineStyle.Render("└"+strings.Repeat("─", inner)+"┘"))
	return strings.Join(rows, "\n")
}

func (m model) View() tea.View {
	view := tea.NewView(m.viewContent())
	view.AltScreen = true
	// Leave mouse reporting disabled so the terminal can perform native text selection.
	view.KeyboardEnhancements.ReportEventTypes = true
	view.KeyboardEnhancements.ReportAllKeysAsEscapeCodes = true
	view.KeyboardEnhancements.ReportAssociatedText = true
	return view
}

func (m model) viewContent() string {
	if m.width == 0 || m.height == 0 {
		return "Starting GitHub monitor…"
	}
	if m.showHelp {
		return m.helpView()
	}
	if m.templateEditing {
		return m.copyTemplateView()
	}
	if m.width < 40 {
		return fit("Widen terminal to at least 40 columns.", m.width)
	}
	if m.height < 6 {
		return fit("Increase terminal height to at least 6 rows.", m.width)
	}
	return m.overviewView()
}
func (m model) copyTemplateView() string {
	lines := []string{
		"Paste your template into this terminal prompt.",
		"Use @@@ wherever the selected repository URL should appear.",
		"Multiple markers are replaced; without a marker, the URL is appended.",
		"",
		"Template content is hidden while editing.",
		"",
		"Ctrl+S  Save template",
		"Esc     Cancel without changing the saved template",
	}
	return box("PASTE REPOSITORY COPY TEMPLATE", lines, m.width-4, m.height-2, true)
}

func (m model) renderTabs(w int) string {
	labels := []string{"Overview", "Repositories", "CI queue", "In Flight / Waiting"}
	var parts []string
	for i, label := range labels {
		label = strconv.Itoa(i+1) + " " + label
		if i == m.focus {
			parts = append(parts, selectStyle.Render(" "+label+" "))
		} else {
			parts = append(parts, mutedStyle.Render(" "+label+" "))
		}
	}
	line := strings.Join(parts, mutedStyle.Render("  │  "))
	return fit(line, w)
}

type attentionItem struct {
	Priority int
	Kind     string
	Repo     string
	Subject  string
	Detail   string
	Next     string
	Age      time.Duration
	URL      string
	RunID    int64
}

func collectAttentionItems(repos []repository, now time.Time) []attentionItem {
	var items []attentionItem
	for _, repo := range repos {
		for _, item := range repo.Runs {
			switch {
			case item.Status == "completed" && item.Conclusion == "failure" && item.UpdatedAt != "":
				age := ageSince(now, item.UpdatedAt)
				if age <= attentionFailureWindow {
					subject := item.Name
					if subject == "" {
						subject = item.Title
					}
					items = append(items, attentionItem{Priority: 0, Kind: "CI FAILED", Repo: repo.FullName, Subject: subject, Detail: "Workflow completed with a failure", Next: "Inspect failed run", Age: age, URL: item.URL, RunID: item.ID})
				}
			case queuedRun(item):
				started := item.CreatedAt
				if started == "" {
					started = item.UpdatedAt
				}
				age := ageSince(now, started)
				if started != "" && age >= queuedFollowUpAfter {
					subject := item.Name
					if subject == "" {
						subject = item.Title
					}
					items = append(items, attentionItem{Priority: 4, Kind: "CI QUEUED", Repo: repo.FullName, Subject: subject, Detail: "Workflow has remained queued", Next: "Check runner queue", Age: age, URL: item.URL, RunID: item.ID})
				}
			case item.Status == "in_progress":
				started := item.StartedAt
				if started == "" {
					started = item.CreatedAt
				}
				age := ageSince(now, started)
				if started != "" && age >= runningFollowUpAfter {
					subject := item.Name
					if subject == "" {
						subject = item.Title
					}
					items = append(items, attentionItem{Priority: 5, Kind: "CI RUNNING", Repo: repo.FullName, Subject: subject, Detail: "Long-running workflow; duration alone does not mean it is stuck", Next: "Inspect run if unexpected", Age: age, URL: item.URL, RunID: item.ID})
				}
			}
		}

		for _, pr := range repo.PullRequests {
			if pr.IsDraft {
				continue
			}
			age := ageSince(now, pr.UpdatedAt)
			subject := fmt.Sprintf("PR #%d · %s", pr.Number, pr.Title)
			switch {
			case pr.ReviewDecision == "CHANGES_REQUESTED":
				items = append(items, attentionItem{Priority: 1, Kind: "CHANGES REQUESTED", Repo: repo.FullName, Subject: subject, Detail: "GitHub reports requested changes", Next: "Review feedback", Age: age, URL: pr.URL})
			case pr.MergeStateStatus == "DIRTY":
				items = append(items, attentionItem{Priority: 2, Kind: "CONFLICTS", Repo: repo.FullName, Subject: subject, Detail: "GitHub reports a dirty merge state", Next: "Inspect branch conflicts", Age: age, URL: pr.URL})
			case pr.ReviewDecision == "REVIEW_REQUIRED" && len(pr.RequestedReviewers) == 0:
				items = append(items, attentionItem{Priority: 3, Kind: "REVIEW NEEDED", Repo: repo.FullName, Subject: subject, Detail: "Review is required and no reviewer is requested", Next: "Choose a reviewer", Age: age, URL: pr.URL})
			case pr.ReviewDecision == "REVIEW_REQUIRED" && len(pr.RequestedReviewers) > 0 && age >= reviewFollowUpAfter:
				items = append(items, attentionItem{Priority: 6, Kind: "REVIEW WAIT", Repo: repo.FullName, Subject: subject, Detail: "Requested review has not been updated for 72h", Next: "Follow up with reviewer", Age: age, URL: pr.URL})
			}
		}
		if repo.PRsTruncated {
			items = append(items, attentionItem{
				Priority: 7, Kind: "PR SAMPLE", Repo: repo.FullName,
				Subject: fmt.Sprintf("%d open PRs · latest 10 inspected", repo.PRs),
				Detail:  "Additional open PR review states were not loaded",
				Next:    "Inspect remaining PRs", URL: repo.URL,
			})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Priority != items[j].Priority {
			return items[i].Priority < items[j].Priority
		}
		return items[i].Age > items[j].Age
	})
	return items
}

func ageSince(now time.Time, value string) time.Duration {
	t := parseTime(value)
	if t.IsZero() || t.After(now) {
		return 0
	}
	return now.Sub(t)
}

func ageLabel(age time.Duration) string {
	if age < time.Minute {
		return "now"
	}
	if age < time.Hour {
		return fmt.Sprintf("%dm", int(age.Minutes()))
	}
	if age < 24*time.Hour {
		return fmt.Sprintf("%dh", int(age.Hours()))
	}
	return fmt.Sprintf("%dd", int(age.Hours()/24))
}

func attentionStyle(kind string) lipgloss.Style {
	switch kind {
	case "CI FAILED", "CHANGES REQUESTED", "CONFLICTS", "AGENT FAILED":
		return badStyle
	case "AGENT BLOCKED", "AGENT STALE":
		return branchStyle
	case "REVIEW NEEDED", "CI QUEUED", "REVIEW WAIT", "CI RUNNING", "PR SAMPLE":
		return activeStyle
	default:
		return mutedStyle
	}
}

func (m model) attentionItems() []attentionItem {
	now := time.Now()
	items := collectAttentionItems(m.repos, now)
	if m.agentEventsPath != "" {
		items = append(items, collectAgentAttentionItems(m.agentTasks, now)...)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Priority != items[j].Priority {
			return items[i].Priority < items[j].Priority
		}
		return items[i].Age > items[j].Age
	})
	return items
}

func (m model) selectedAttention() *attentionItem {
	items := m.attentionItems()
	if len(items) == 0 {
		return nil
	}
	item := items[max(0, min(m.attentionCursor, len(items)-1))]
	return &item
}

func overviewCountsAvailable(repo *repository) bool {
	known := repo.OverviewCountsKnown
	if !known && !repo.OverviewPending && repo.OverviewCountsError == "" {
		known = !repo.Fetched.IsZero()
	}
	fetched := overviewCountsFetchedAt(repo)
	// Issue and PR totals are stable last-known snapshots. Keep them visible
	// while GitHub is unavailable; the global STALE · CACHED DATA status
	// communicates freshness instead of replacing useful counts with "-".
	return known && !fetched.IsZero() && !fetched.After(time.Now().Add(time.Minute))
}

func overviewCountsFetchedAt(repo *repository) time.Time {
	if !repo.OverviewCountsFetchedAt.IsZero() {
		return repo.OverviewCountsFetchedAt
	}
	return repo.Fetched
}

func overviewMetricTotal(repos []repository, metric string, now time.Time) (total, incomplete int) {
	for _, repo := range repos {
		var value int
		var known bool
		var fetched time.Time
		var errText string
		switch metric {
		case "running":
			value, known, fetched, errText = repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown, repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError
		case "queued":
			value, known, fetched, errText = repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError
		case "issues":
			value, known, fetched, errText = repo.Issues, repo.OverviewCountsKnown, overviewCountsFetchedAt(&repo), repo.OverviewCountsError
		case "branches":
			value, known, fetched, errText = repo.BranchN, repo.OverviewCountsKnown, overviewCountsFetchedAt(&repo), repo.OverviewCountsError
		case "prs":
			value, known, fetched, errText = repo.PRs, repo.OverviewCountsKnown, overviewCountsFetchedAt(&repo), repo.OverviewCountsError
		}
		partial := (metric == "running" || metric == "queued") && repo.CIRunsTruncated
		if partial {
			incomplete++
		}
		if !known && !repo.OverviewPending && errText == "" {
			if metric == "issues" || metric == "branches" || metric == "prs" {
				known = !repo.Fetched.IsZero()
				fetched = repo.Fetched
			}
		}
		if !known || fetched.IsZero() || fetched.After(now.Add(time.Minute)) || now.Sub(fetched) > overviewCountDisplayStaleAfter {
			if !partial {
				incomplete++
			}
			continue
		}
		total += value
	}
	return total, incomplete
}
func overviewTotalLabel(total, incomplete int) string {
	if incomplete > 0 {
		return "-"
	}
	return strconv.Itoa(total)
}

func overviewActiveRepoTotal(repos []repository, metric string, now time.Time) (total, incomplete int) {
	for _, repo := range repos {
		var value int
		var known bool
		var fetched time.Time
		switch metric {
		case "running":
			value, known, fetched = repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown, repo.RunningWorkflowFetchedAt
		case "queued":
			value, known, fetched = repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowFetchedAt
		default:
			incomplete++
			continue
		}
		partial := repo.CIRunsTruncated
		if partial {
			incomplete++
		}
		if !known || fetched.IsZero() || fetched.After(now.Add(time.Minute)) || now.Sub(fetched) > allRefreshInterval {
			if !partial {
				incomplete++
			}
			continue
		}
		if value > 0 {
			total++
		}
	}
	return total, incomplete
}
func overviewTotalDisplay(total, incomplete int, style lipgloss.Style) string {
	label := overviewTotalLabel(total, incomplete)
	if label == "-" {
		return mutedStyle.Render(label)
	}
	return style.Render(label)
}

func (m model) renderOverviewSummary() string {
	now := time.Now()
	repos := make([]repository, 0, len(m.repos))
	for _, repo := range m.overviewVisibleRepos() {
		repos = append(repos, *repo)
	}
	runningRepos, runningIncomplete := overviewActiveRepoTotal(repos, "running", now)
	queuedRepos, queuedIncomplete := overviewActiveRepoTotal(repos, "queued", now)
	issues, issuesPartial := overviewMetricTotal(repos, "issues", now)
	branches, branchesPartial := overviewMetricTotal(repos, "branches", now)
	prs, prsPartial := overviewMetricTotal(repos, "prs", now)
	line := strings.Join([]string{
		titleStyle.Render("REPO") + " " + numberStyle.Render(strconv.Itoa(len(repos))),
		runningCountStyle.Render("R-REPOS") + " " + overviewTotalDisplay(runningRepos, runningIncomplete, runningCountStyle) + "   " + queuedCountStyle.Render("Q-REPOS") + " " + overviewTotalDisplay(queuedRepos, queuedIncomplete, queuedCountStyle),
		titleStyle.Render("ISS") + " " + overviewTotalDisplay(issues, issuesPartial, numberStyle),
		titleStyle.Render("BR") + " " + overviewTotalDisplay(branches, branchesPartial, numberStyle),
		titleStyle.Render("PR") + " " + overviewTotalDisplay(prs, prsPartial, numberStyle),
	}, "   ·   ")
	if m.width > 0 && m.width < 70 {
		line = "R" + strconv.Itoa(len(repos)) + " · R-REPO " + overviewTotalDisplay(runningRepos, runningIncomplete, runningCountStyle) + " Q-REPO " + overviewTotalDisplay(queuedRepos, queuedIncomplete, queuedCountStyle) + " · I" + overviewTotalDisplay(issues, issuesPartial, numberStyle) + " B" + overviewTotalDisplay(branches, branchesPartial, numberStyle) + " P" + overviewTotalDisplay(prs, prsPartial, numberStyle)
	}
	if m.overviewLoading {
		line += "   " + mutedStyle.Render("FETCH "+strconv.Itoa(m.overviewBatchDone)+"/"+strconv.Itoa(m.overviewBatchTotal))
	}
	if m.agentEventsPath != "" {
		agentLabel := "AGENTS ?"
		switch {
		case m.busyAgentPoll:
			agentLabel = "AGENTS …"
		case m.agentLastErr != "":
			agentLabel = "AGENTS ?"
		case !m.lastAgentPoll.IsZero():
			count, _ := countAgentTasks(m.agentTasks, now)
			agentLabel = fmt.Sprintf("AGENTS %d", count)
		}
		line += "   ·   " + agentLabel
	}
	return fit(line, m.width)
}

func baselineActivityLabel(repo repository, baseline time.Time, busy bool, now time.Time) string {
	if baseline.IsZero() {
		return "—"
	}
	if busy {
		return "loading…"
	}
	// Repository pushedAt includes pushes to non-default branches. It is not
	// a commit count, but it provides a truthful activity fallback.
	pushed := parseTime(repo.PushedAt)
	pushAfterMark := !pushed.IsZero() && !pushed.Before(baseline)
	if repo.BaselineCountKnown && repo.BaselineCommitCount > 0 && repo.BaselineLastCommitAt != "" {
		last := parseTime(repo.BaselineLastCommitAt)
		if !last.IsZero() && !last.Before(baseline) {
			return ageLabel(now.Sub(last)) + " ago"
		}
	}
	if pushAfterMark {
		return "PUSH " + ageLabel(now.Sub(pushed)) + " ago"
	}
	if !repo.BaselineCountKnown {
		if repo.BaselineError == "no default branch" {
			return "NO DEFAULT BRANCH"
		}
		return "unavailable"
	}
	return "NO ACTIVITY"
}
func baselineCommitCountLabel(repo repository, baseline time.Time, busy bool) string {
	if baseline.IsZero() {
		return "—"
	}
	if busy {
		return "…"
	}
	if !repo.BaselineCountKnown {
		return "n/a"
	}
	return strconv.Itoa(repo.BaselineCommitCount)
}

func overviewColumnWidths(w int) (nameW, pushW, runningW, queuedW, latestW, issuesW, branchesW, prsW int) {
	pushW, runningW, queuedW, latestW, issuesW, branchesW, prsW = 7, 4, 4, 15, 4, 4, 4
	fixed := pushW + runningW + queuedW + latestW + issuesW + branchesW + prsW + 21
	nameW = max(10, w-fixed)
	return
}

// overviewColumnCell pads by terminal display width, not bytes or rune count.
// This keeps Unicode repository names and ANSI-styled values in their columns.
func overviewColumnCell(value string, width int, rightAlign bool) string {
	cell := fit(value, width)
	padding := max(0, width-lipgloss.Width(cell))
	if rightAlign {
		return strings.Repeat(" ", padding) + cell
	}
	return cell + strings.Repeat(" ", padding)
}

func overviewCountLabel(value int, known bool, fetched time.Time, _ string, now time.Time) string {
	if !known || fetched.IsZero() || fetched.After(now.Add(time.Minute)) {
		return "-"
	}
	return strconv.Itoa(value)
}

func overviewWorkflowCountLabel(value int, known bool, fetched time.Time, _ string, now time.Time, lowerBound bool) string {
	if lowerBound || !known || fetched.IsZero() || fetched.After(now.Add(time.Minute)) || now.Sub(fetched) > overviewCountDisplayStaleAfter {
		return "-"
	}
	if value == 0 {
		return "-"
	}
	return strconv.Itoa(value)
}

func overviewWorkflowDisplay(value, label string, style lipgloss.Style) string {
	switch value {
	case "ERR":
		return badStyle.Render(value)
	case "?", "-":
		return mutedStyle.Render(value)
	}
	if overviewIsSpinner(value) {
		return mutedStyle.Render(value)
	}
	return style.Render(value)
}

func overviewWorkflowValueStyle(value string, active lipgloss.Style) lipgloss.Style {
	switch value {
	case "ERR":
		return badStyle
	case "?", "-":
		return mutedStyle
	}
	if overviewIsSpinner(value) {
		return mutedStyle
	}
	return active
}

func overviewWorkflowCompactDisplay(value, prefix string, style lipgloss.Style) string {
	switch value {
	case "ERR":
		return badStyle.Render(prefix + value)
	case "?", "-":
		return mutedStyle.Render(prefix + value)
	}
	if overviewIsSpinner(value) {
		return mutedStyle.Render(prefix + value)
	}
	return style.Render(prefix + value)
}

func overviewSpinner(frame int) string {
	frames := [...]string{"|", "/", "\\", "."}
	return frames[frame%len(frames)]
}

func overviewIsSpinner(value string) bool {
	return value == "|" || value == "/" || value == "\\" || value == "."
}

func overviewRowMetrics(repo *repository, now time.Time, frame int, animate bool) (running, queued, latest, issues, branches, prs string) {
	running = overviewWorkflowCountLabel(repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown, repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError, now, repo.CIRunsTruncated)
	queued = overviewWorkflowCountLabel(repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError, now, repo.CIRunsTruncated)
	latestRepo := repository{LatestWorkflowRun: repo.OverviewLatestCheck, LatestWorkflowRunKnown: repo.OverviewLatestCheckKnown, LatestWorkflowRunError: repo.OverviewLatestCheckError}
	latest = latestWorkflowCompactLabel(&latestRepo, now)
	if repo.OverviewLatestCheckKnown && (repo.OverviewLatestCheckFetchedAt.IsZero() || repo.OverviewLatestCheckFetchedAt.After(now.Add(time.Minute)) || now.Sub(repo.OverviewLatestCheckFetchedAt) > allRefreshInterval) {
		latest = "?"
	}
	issues = overviewCountLabel(repo.Issues, overviewCountsAvailable(repo), overviewCountsFetchedAt(repo), repo.OverviewCountsError, now)
	branches = overviewCountLabel(repo.BranchN, !repo.BranchesFetched.IsZero(), repo.BranchesFetched, "", now)
	prs = overviewCountLabel(repo.PRs, overviewCountsAvailable(repo), overviewCountsFetchedAt(repo), repo.OverviewCountsError, now)
	if repo.OverviewPending {
		loading := "..."
		if animate {
			loading = overviewSpinner(frame)
		}
		return loading, loading, loading, loading, loading, loading
	}
	return
}

func overviewIssueStyle(value int, known bool) lipgloss.Style {
	if known && value == 0 {
		return badStyle
	}
	return bodyStyle
}

func overviewPRStyle(value int, known bool) lipgloss.Style {
	if known && value == 0 {
		return badStyle
	}
	if known && value > 0 {
		return lipgloss.NewStyle().Foreground(orange).Bold(true)
	}
	return bodyStyle
}

func overviewBranchStyle(value int, known bool) lipgloss.Style {
	if known && value == 1 {
		return goodStyle
	}
	if known && value > 1 {
		return badStyle
	}
	return bodyStyle
}

func overviewLatestCheckStyle(repo *repository) lipgloss.Style {
	if !repo.OverviewLatestCheckKnown || repo.OverviewLatestCheckFetchedAt.IsZero() || repo.OverviewLatestCheckFetchedAt.After(time.Now().Add(time.Minute)) || time.Since(repo.OverviewLatestCheckFetchedAt) > allRefreshInterval {
		return mutedStyle
	}
	item := repo.OverviewLatestCheck
	if item.Status == "completed" {
		switch item.Conclusion {
		case "success":
			return goodStyle
		case "failure", "startup_failure", "timed_out", "action_required":
			return badStyle
		case "cancelled":
			return mutedStyle
		}
	}
	if item.Status == "in_progress" {
		return runningCountStyle
	}
	if item.Status == "queued" {
		return queuedCountStyle
	}
	return mutedStyle
}

func latestWorkflowLabel(repo *repository, now time.Time) string {
	if !repo.LatestWorkflowRunKnown {
		if repo.LatestWorkflowRunError != "" {
			return "UNAVAILABLE"
		}
		return "?"
	}
	item := repo.LatestWorkflowRun
	if item.ID == 0 && item.Status == "" {
		return "NO RUN"
	}
	state := strings.ToUpper(item.Status)
	if item.Status == "completed" {
		state = strings.ToUpper(item.Conclusion)
		if state == "" {
			state = "COMPLETED"
		}
	}
	stamp := item.UpdatedAt
	if stamp == "" {
		stamp = item.StartedAt
	}
	if stamp == "" {
		stamp = item.CreatedAt
	}
	age := "?"
	if at := parseTime(stamp); !at.IsZero() {
		age = ageLabel(now.Sub(at))
	}
	label := state + " " + age
	return fit(label, 18)
}

func latestWorkflowCompactLabel(repo *repository, now time.Time) string {
	if !repo.LatestWorkflowRunKnown {
		if repo.LatestWorkflowRunError != "" {
			return "UNKNOWN"
		}
		return "?"
	}
	item := repo.LatestWorkflowRun
	if item.ID == 0 && item.Status == "" {
		return "NONE"
	}
	state := strings.ToUpper(item.Status)
	if item.Status == "completed" {
		switch item.Conclusion {
		case "success":
			state = "OK"
		case "failure":
			state = "FAIL"
		case "cancelled":
			state = "CANCEL"
		case "timed_out":
			state = "TIMEOUT"
		default:
			state = strings.ToUpper(item.Conclusion)
			if state == "" {
				state = "DONE"
			}
		}
	} else {
		switch item.Status {
		case "in_progress":
			state = "RUN"
		case "queued":
			state = "QUEUE"
		case "waiting":
			state = "WAIT"
		}
	}
	stamp := item.UpdatedAt
	if stamp == "" {
		stamp = item.StartedAt
	}
	if stamp == "" {
		stamp = item.CreatedAt
	}
	age := "?"
	if at := parseTime(stamp); !at.IsZero() {
		age = ageLabel(now.Sub(at))
	}
	state = fit(state, 8)
	label := state + " " + age
	return label
}

func overviewFinishedAge(repo *repository, now time.Time) string {
	if !repo.OverviewLatestFinishedKnown {
		return "—"
	}
	item := repo.OverviewLatestFinished
	if item.Status != "completed" {
		return "—"
	}
	at := parseTime(item.UpdatedAt)
	if at.IsZero() || at.After(now) {
		return "—"
	}
	return ageLabel(now.Sub(at)) + " ago"
}

func overviewFinishedStyle(repo *repository, now time.Time) lipgloss.Style {
	if !repo.OverviewLatestFinishedKnown ||
		repo.OverviewLatestCheckFetchedAt.IsZero() ||
		repo.OverviewLatestCheckFetchedAt.After(now.Add(time.Minute)) ||
		now.Sub(repo.OverviewLatestCheckFetchedAt) > allRefreshInterval {
		return mutedStyle
	}
	switch repo.OverviewLatestFinished.Conclusion {
	case "success":
		return goodStyle
	case "failure", "startup_failure", "timed_out", "action_required":
		return badStyle
	case "skipped":
		return mutedStyle
	default:
		return mutedStyle
	}
}

func latestWorkflowStyle(repo *repository) lipgloss.Style {
	if !repo.LatestWorkflowRunKnown || repo.LatestWorkflowRunError != "" {
		return mutedStyle
	}
	switch repo.LatestWorkflowRun.Status {
	case "in_progress":
		return activeStyle
	case "queued", "waiting", "requested", "pending":
		return branchStyle
	case "completed":
		if repo.LatestWorkflowRun.Conclusion == "success" {
			return goodStyle
		}
		if repo.LatestWorkflowRun.Conclusion == "failure" {
			return badStyle
		}
	}
	return numberStyle
}

func (m model) renderAttentionRows(w, h int) []string {
	repos := m.overviewVisibleRepos()
	if w <= 0 || h <= 0 {
		return nil
	}
	// Keep metric columns stable and give the repository name the remaining width.
	nameW := max(8, w-72)
	widths := []int{nameW, 8, 8, 7, 6, 8, 7, 7}
	headers := []string{"REPO", "PUSH AGE", "FINISHED", "RUNNING", "QUEUED", "BRANCHES", "ISSUES", "PRS"}
	cells := make([]string, len(headers))
	keys := []string{"repo", "push", "finished", "running", "queued", "branches", "issues", "prs"}
	for i, header := range headers {
		label := header
		if m.overviewSortKey == keys[i] {
			arrow := "▲"
			if m.overviewSortDescending {
				arrow = "▼"
			}
			label = header + " " + arrow
			if lipgloss.Width(label) > widths[i] {
				short := []string{"REPO", "PUSH", "FIN", "RUN", "QUEUE", "BR", "ISS", "PR"}
				label = short[i] + arrow
			}
			cells[i] = titleStyle.Render(overviewColumnCell(label, widths[i], false))
		} else {
			cells[i] = mutedStyle.Render(overviewColumnCell(label, widths[i], false))
		}
	}
	rows := []string{mutedStyle.Render(strings.Join(cells, " │ "))}
	if len(repos) == 0 {
		message := "Waiting for GitHub snapshot…"
		if len(m.repos) > 0 {
			message = "No repositories match the current filter."
		}
		rows = append(rows, mutedStyle.Render(fit(message, w)))
	}
	room := max(0, h-1)
	start := max(0, min(m.cursor-max(0, room/2), max(0, len(repos)-room)))
	now := time.Now()
	for i := start; i < min(len(repos), start+room); i++ {
		repo := repos[i]
		push := "—"
		if pushed := parseTime(repo.PushedAt); !pushed.IsZero() {
			push = shortAge(repo.PushedAt) + " ago"
		}
		finished := overviewFinishedAge(repo, now)
		running := overviewWorkflowCountLabel(repo.RunningWorkflowCount, repo.RunningWorkflowCountKnown, repo.RunningWorkflowFetchedAt, repo.RunningWorkflowError, now, repo.CIRunsTruncated)
		queued := overviewWorkflowCountLabel(repo.QueuedWorkflowCount, repo.QueuedWorkflowCountKnown, repo.QueuedWorkflowFetchedAt, repo.QueuedWorkflowError, now, repo.CIRunsTruncated)
		branches := overviewCountLabel(repo.BranchN, !repo.BranchesFetched.IsZero(), repo.BranchesFetched, "", now)
		issues := overviewCountLabel(repo.Issues, overviewCountsAvailable(repo), overviewCountsFetchedAt(repo), repo.OverviewCountsError, now)
		prs := overviewCountLabel(repo.PRs, overviewCountsAvailable(repo), overviewCountsFetchedAt(repo), repo.OverviewCountsError, now)
		// Keep the last good snapshot visible while a refresh is in progress;
		// animate each API-backed metric cell instead of replacing it with a placeholder.
		if m.busyRepos {
			loading := overviewSpinner(m.animationFrame)
			running, queued, branches, issues, prs = loading, loading, loading, loading, loading
		}
		values := []string{repo.FullName, push, finished, running, queued, branches, issues, prs}
		lineCells := make([]string, len(values))
		for j, value := range values {
			lineCells[j] = overviewColumnCell(value, widths[j], false)
		}
		branchStyle := numberStyle
		if branches == "ERR" {
			branchStyle = badStyle
		} else if branches == "?" || branches == "-" {
			branchStyle = mutedStyle
		}
		line := overviewRepoNameStyle(repo, now).Render(lineCells[0]) + " " +
			mutedStyle.Render("│") + " " + repositoryPushAgeStyle(now.Sub(parseTime(repo.PushedAt))).Render(lineCells[1]) + " " +
			mutedStyle.Render("│") + " " + overviewFinishedStyle(repo, now).Render(lineCells[2]) + " " +
			mutedStyle.Render("│") + " " + overviewWorkflowValueStyle(running, runningCountStyle).Render(lineCells[3]) + " " +
			mutedStyle.Render("│") + " " + overviewWorkflowValueStyle(queued, queuedCountStyle).Render(lineCells[4]) + " " +
			mutedStyle.Render("│") + " " + branchStyle.Render(lineCells[5]) + " " +
			mutedStyle.Render("│") + " " + numberStyle.Render(lineCells[6]) + " " +
			mutedStyle.Render("│") + " " + numberStyle.Render(lineCells[7])
		if selected := m.selectedRepo(); selected != nil && selected.FullName == repo.FullName {
			line = selectedRow(line, w)
		}
		rows = append(rows, fit(line, w))
	}
	for len(rows) < h {
		rows = append(rows, "")
	}
	return rows[:min(len(rows), h)]
}
func signalsFirst(signals []string) string {
	if len(signals) == 0 {
		return ""
	}
	return signals[0]
}

type inFlightItem struct {
	Priority         int
	Kind             string
	Repo             string
	Subject          string
	Detail           string
	Actor            string
	Event            string
	Age              time.Duration
	URL              string
	RunID            int64
	CheckSuiteNodeID string
}

func collectInFlightItems(repos []repository, now time.Time, agentTaskSets ...map[string]agentTask) []inFlightItem {
	var items []inFlightItem
	for _, repo := range repos {
		for _, item := range repo.Runs {
			if !isActive(item) {
				continue
			}
			started := item.StartedAt
			if started == "" {
				started = item.CreatedAt
			}
			subject := item.Name
			if subject == "" {
				subject = item.Title
			}
			kind, priority := "RUNNING", 0
			if queuedRun(item) {
				kind, priority = "QUEUED", 1
				started = item.CreatedAt
				if started == "" {
					started = item.UpdatedAt
				}
			}
			items = append(items, inFlightItem{Priority: priority, Kind: kind, Repo: repo.FullName, Subject: subject, Detail: item.Branch, Actor: item.Actor.Login, Event: item.Event, Age: ageSince(now, started), URL: item.URL, RunID: item.ID, CheckSuiteNodeID: item.CheckSuiteNodeID})
		}
		for _, pr := range repo.PullRequests {
			if pr.IsDraft || pr.ReviewDecision != "REVIEW_REQUIRED" || len(pr.RequestedReviewers) == 0 {
				continue
			}
			reviewers := strings.Join(pr.RequestedReviewers, ", ")
			if pr.RequestedReviewersTruncated {
				reviewers += ", …"
			}
			items = append(items, inFlightItem{Priority: 2, Kind: "REVIEW", Repo: repo.FullName, Subject: fmt.Sprintf("PR #%d · %s", pr.Number, pr.Title), Detail: "Waiting on " + reviewers, Age: ageSince(now, pr.UpdatedAt), URL: pr.URL})
		}
	}
	if len(agentTaskSets) > 0 {
		items = append(items, collectAgentInFlight(agentTaskSets[0], now)...)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Priority != items[j].Priority {
			return items[i].Priority < items[j].Priority
		}
		return items[i].Age > items[j].Age
	})
	return items
}

func (m model) renderInFlightRows(w, h int) []string {
	items := m.inFlightItems()
	if w <= 0 || h <= 0 {
		return nil
	}
	selected := max(0, min(m.inFlightCursor, len(items)-1))
	if len(items) == 0 {
		rows := []string{mutedStyle.Render(fit("No active workflows or explicitly requested reviews.", w))}
		for len(rows) < h {
			rows = append(rows, "")
		}
		return rows[:h]
	}
	rows := []string{mutedStyle.Render(fit("STATE       REPOSITORY / WORKFLOW                                      ELAPSED", w))}
	room := max(0, h-1)
	capacity := max(1, room/2)
	start := max(0, min(selected-capacity/2, max(0, len(items)-capacity)))
	for i := start; i < min(len(items), start+capacity); i++ {
		item := items[i]
		state := activeStyle
		if item.Kind == "REVIEW" || item.Kind == "QUEUED" || strings.Contains(item.Kind, "WAITING") || strings.Contains(item.Kind, "STALE") {
			state = branchStyle
		}
		if strings.Contains(item.Kind, "BLOCKED") {
			state = badStyle
		}
		primary := state.Render(fit(item.Kind, 12)) + " " +
			titleStyle.Render(fit(shortName(item.Repo), max(10, w/4))) + " " +
			bodyStyle.Render(fit(item.Subject, max(8, w/2))) + " " + timeStyle.Render(ageLabel(item.Age))
		metadata := branchDataStyle.Render("  BRANCH " + fallback(item.Detail, "—"))
		if item.Kind == "REVIEW" {
			metadata = branchDataStyle.Render("  " + fallback(item.Detail, "review requested"))
		} else if item.RunID != 0 || item.Actor != "" || item.Event != "" {
			metadata += mutedStyle.Render("  ·  EVENT ") + numberStyle.Render(fallback(item.Event, "—")) +
				mutedStyle.Render("  ·  TRIGGER ") + peopleStyle.Render(fallback(item.Actor, "unknown")) +
				mutedStyle.Render(fmt.Sprintf("  ·  RUN #%d", item.RunID))
		}
		primary, metadata = fit(primary, w), fit(metadata, w)
		if i == selected && m.focus == 3 {
			primary, metadata = selectedRow(primary, w), selectedRow(metadata, w)
		}
		rows = append(rows, primary, metadata)
	}
	for len(rows) < h {
		rows = append(rows, "")
	}
	return rows[:min(len(rows), h)]
}

func overviewPanelHeights(totalHeight, headerHeight, footerHeight, repositoryCount int) (tableHeight, traceHeight int) {
	// Fit the repository table to its visible rows, then give the remaining
	// terminal height to the trace panel. Keep a small log viewport even when
	// the repository list is longer than the available screen.
	const minTraceHeight = 5
	available := max(8, totalHeight-headerHeight-footerHeight-2)
	tableHeight = min(repositoryCount+3, max(3, available-minTraceHeight))
	traceHeight = max(minTraceHeight, available-tableHeight)
	return tableHeight, traceHeight
}

func (m model) overviewView() string {
	w, h := m.width, m.height
	header, footer := m.renderHeader(w), m.renderFooter(w)
	bodyH, traceHeight := overviewPanelHeights(h, lipgloss.Height(header), lipgloss.Height(footer), len(m.overviewVisibleRepos()))
	trace := m.renderTracePanel(w, traceHeight)
	table := box("REPOSITORY MONITOR", m.renderAttentionRows(w-2, bodyH-2), w, bodyH, true)
	return lipgloss.JoinVertical(lipgloss.Left, header, table, trace, footer)
}
func (m model) inFlightView() string {
	w, h := m.width, m.height
	header, tabs := m.renderHeader(w), m.renderTabs(w)
	trace, footer := m.renderTracePanel(w, min(12, max(5, h/2))), m.renderFooter(w)
	bodyH := max(3, h-lipgloss.Height(header)-lipgloss.Height(tabs)-lipgloss.Height(trace)-lipgloss.Height(footer)-2)
	title := fmt.Sprintf("IN FLIGHT / WAITING · %d RUNNING · %d WAITING", m.runningCI(), m.queuedCI())
	for _, repo := range m.repos {
		if repo.CIRunsTruncated {
			title += " · PARTIAL CI SAMPLE"
			break
		}
	}
	body := box(title, m.renderInFlightRows(w-2, bodyH-2), w, bodyH, true)
	return lipgloss.JoinVertical(lipgloss.Left, header, tabs, body, trace, footer)
}

func repoGroupRank(repo repository, now time.Time) int {
	switch {
	case runningRunsAt(repo, now) > 0:
		return 0
	case queuedRuns(repo) > 0:
		return 1
	}
	pushed := parseTime(repo.PushedAt)
	if pushed.IsZero() {
		return 6
	}
	age := now.Sub(pushed)
	switch {
	case age <= 24*time.Hour:
		return 2
	case age <= 7*24*time.Hour:
		return 3
	case age <= 30*24*time.Hour:
		return 4
	default:
		return 5
	}
}

func repoGroupLabel(rank int) string {
	switch rank {
	case 0:
		return "CI RUNNING"
	case 1:
		return "CI QUEUED"
	case 2:
		return "PUSHED IN THE LAST 24H"
	case 3:
		return "ACTIVE THIS WEEK"
	case 4:
		return "QUIET · 8–30 DAYS"
	case 5:
		return "DORMANT · OVER 30 DAYS"
	default:
		return "NO PUSH DATA"
	}
}

func repoPortfolioState(repo repository, now time.Time) string {
	if len(collectAttentionItems([]repository{repo}, now)) > 0 {
		return "ATTENTION"
	}
	switch repoGroupRank(repo, now) {
	case 0:
		return "CI RUNNING"
	case 1:
		return "CI QUEUED"
	case 2:
		return "ACTIVE <24H"
	case 3:
		return "ACTIVE <7D"
	case 4:
		return "QUIET 8–30D"
	case 5:
		return "DORMANT >30D"
	default:
		return "NO PUSH DATA"
	}
}

func (m model) renderPortfolioRepos(w, h int) []string {
	repos := m.visibleRepos()
	rows := []string{mutedStyle.Render(fit("REPOSITORY                 PUSH AGE       DELIVERY STATE      CI          PRs  ISSUES", w))}
	if len(repos) == 0 {
		message := "No matching repositories. Press / to filter or r to refresh."
		if len(m.repos) == 0 {
			message = "Waiting for GitHub repository snapshot…"
		}
		rows = append(rows, mutedStyle.Render(fit(message, w)))
		return rows[:min(len(rows), h)]
	}
	now := time.Now()
	if w < 70 {
		lastGroup := -1
		selectedLine := 1
		for i, repo := range repos {
			group := repoGroupRank(*repo, now)
			if group != lastGroup {
				count := 0
				for _, candidate := range repos {
					if repoGroupRank(*candidate, now) == group {
						count++
					}
				}
				rows = append(rows, groupStyle(group).Render(fit(fmt.Sprintf("▸ %s · %d", repoGroupLabel(group), count), w)))
				lastGroup = group
			}
			push := "NO PUSH DATA"
			if !parseTime(repo.PushedAt).IsZero() {
				push = shortAge(repo.PushedAt) + " ago"
			}
			state, ci := repoPortfolioState(*repo, now), repoCI(*repo)
			first := titleStyle.Render(m.repoLabel(repo)) + "  " + repoStateStyle(state).Render(state)
			second := timeStyle.Render("PUSH "+push) + mutedStyle.Render("  ·  ") + ciStyle(ci).Render("CI "+ci) +
				mutedStyle.Render("  ·  PR ") + prCountStyle(repo.PRs).Render(strconv.Itoa(repo.PRs)) +
				mutedStyle.Render(" · ISSUES ") + issueCountStyle(repo.Issues).Render(strconv.Itoa(repo.Issues))
			if i == m.cursor {
				first, second = selectedRow(fit(first, w), w), selectedRow(fit(second, w), w)
				selectedLine = len(rows)
				if len(rows) > 0 && strings.Contains(rows[len(rows)-1], "▸ ") {
					selectedLine = len(rows) - 1
				}
			}
			rows = append(rows, fit(first, w), fit(second, w))
		}
		start := max(0, min(selectedLine-max(0, (h-2)/2), max(0, len(rows)-h)))
		visible := rows[start:min(len(rows), start+h)]
		for len(visible) < h {
			visible = append(visible, "")
		}
		return visible[:min(len(visible), h)]
	}
	nameW := max(12, min(28, w/3))
	pushW, stateW, ciW, prW, issueW := 10, 15, 12, 4, 6
	lastGroup := -1
	for i, repo := range repos {
		group := repoGroupRank(*repo, now)
		if group != lastGroup {
			count := 0
			for _, candidate := range repos {
				if repoGroupRank(*candidate, now) == group {
					count++
				}
			}
			rows = append(rows, groupStyle(group).Render(fit(fmt.Sprintf("▸ %s  ·  %d repositories", repoGroupLabel(group), count), w)))
			lastGroup = group
		}
		push := "—"
		if !parseTime(repo.PushedAt).IsZero() {
			push = shortAge(repo.PushedAt)
		}
		state, ci := repoPortfolioState(*repo, now), repoCI(*repo)
		line := titleStyle.Render(fit(m.repoLabel(repo), nameW)) + " " +
			timeStyle.Render(fit(push, pushW)) + " " +
			repoStateStyle(state).Render(fit(state, stateW)) + " " +
			ciStyle(ci).Render(fit(ci, ciW)) + " " +
			prCountStyle(repo.PRs).Render(fit(strconv.Itoa(repo.PRs), prW)) + " " +
			issueCountStyle(repo.Issues).Render(fit(strconv.Itoa(repo.Issues), issueW))
		if i == m.cursor {
			line = selectedRow(line, w)
		}
		rows = append(rows, line)
	}
	// Center the selected repository without splitting its group heading from its row.
	selectedLine := 1
	repoIndex := 0
	for index, line := range rows {
		if index == 0 || strings.Contains(line, "▸ ") {
			continue
		}
		if repoIndex == m.cursor {
			selectedLine = index
			if index > 0 && strings.Contains(rows[index-1], "▸ ") {
				selectedLine = index - 1
			}
			break
		}
		repoIndex++
	}
	start := max(0, min(selectedLine-max(0, (h-2)/2), max(0, len(rows)-h)))
	visible := rows[start:min(len(rows), start+h)]
	for len(visible) < h {
		visible = append(visible, "")
	}
	return visible[:min(len(visible), h)]
}

func prCountStyle(n int) lipgloss.Style {
	switch {
	case n == 0:
		return badStyle
	case n <= 2:
		return activeStyle
	case n <= 5:
		return branchStyle
	default:
		return lipgloss.NewStyle().Foreground(magenta).Bold(true)
	}
}

func issueCountStyle(n int) lipgloss.Style {
	switch {
	case n == 0:
		return goodStyle
	case n <= 2:
		return branchStyle
	case n <= 5:
		return activeStyle
	default:
		return badStyle
	}
}

func groupStyle(group int) lipgloss.Style {
	switch group {
	case 0:
		return activeStyle
	case 1:
		return branchStyle
	case 2:
		return goodStyle
	case 3:
		return titleStyle
	case 4:
		return branchStyle
	case 5:
		return badStyle
	default:
		return mutedStyle
	}
}

func (m model) repositoriesView() string {
	w, h := m.width, m.height
	header, tabs := m.renderHeader(w), m.renderTabs(w)
	traceHeight := min(8, max(4, h/3))
	trace, footer := m.renderTracePanel(w, traceHeight), m.renderFooter(w)
	if m.detail {
		return lipgloss.JoinVertical(lipgloss.Left, m.repoDetailView(), trace)
	}
	bodyH := max(3, h-lipgloss.Height(header)-lipgloss.Height(tabs)-lipgloss.Height(trace)-lipgloss.Height(footer)-2)
	body := box("REPOSITORY PORTFOLIO · GROUPED BY CI + PUSH RECENCY", m.renderPortfolioRepos(w-2, bodyH-2), w, bodyH, true)
	return lipgloss.JoinVertical(lipgloss.Left, header, tabs, body, trace, footer)
}

func pullRequestReviewText(pr pullRequestSummary) string {
	switch {
	case pr.IsDraft:
		return "DRAFT"
	case pr.MergeStateStatus == "DIRTY":
		return "CONFLICTS"
	case pr.ReviewDecision == "CHANGES_REQUESTED":
		return "CHANGES REQUESTED"
	case pr.ReviewDecision == "REVIEW_REQUIRED" && len(pr.RequestedReviewers) == 0:
		return "REVIEWER NOT REQUESTED"
	case pr.ReviewDecision == "REVIEW_REQUIRED":
		label := "AWAITING " + strings.Join(pr.RequestedReviewers, ", ")
		if pr.RequestedReviewersTruncated {
			label += ", …"
		}
		return label
	case pr.ReviewDecision == "APPROVED":
		return "APPROVED"
	default:
		return "REVIEW STATUS UNKNOWN"
	}
}

func prReviewStyle(pr pullRequestSummary) lipgloss.Style {
	switch {
	case pr.MergeStateStatus == "DIRTY", pr.ReviewDecision == "CHANGES_REQUESTED":
		return badStyle
	case pr.ReviewDecision == "APPROVED":
		return goodStyle
	case pr.IsDraft:
		return mutedStyle
	default:
		return activeStyle
	}
}

func (m model) repoDetailView() string {
	w, h := m.width, m.height
	header, tabs := m.renderHeader(w), m.renderTabs(w)
	repo := m.selectedRepo()
	if repo == nil {
		return lipgloss.JoinVertical(lipgloss.Left, header, tabs, mutedStyle.Render("No repository selected."), m.renderFooter(w))
	}
	panelHeight := max(12, h-13)
	innerRows := max(1, panelHeight-2)
	prCapacity := max(2, innerRows-8)
	prStart := max(0, min(m.prCursor-prCapacity/2, max(0, len(repo.PullRequests)-prCapacity)))
	prEnd := min(len(repo.PullRequests), prStart+prCapacity)
	content := []string{
		titleStyle.Render(repo.FullName) + mutedStyle.Render("  ·  default branch ") + branchDataStyle.Render(fallback(repo.Default, "unknown")),
		titleStyle.Render("OPEN PRs ") + prCountStyle(repo.PRs).Render(strconv.Itoa(repo.PRs)) +
			mutedStyle.Render("  ·  OPEN ISSUES ") + issueCountStyle(repo.Issues).Render(strconv.Itoa(repo.Issues)) +
			mutedStyle.Render("  ·  BRANCHES ") + branchDataStyle.Render(strconv.Itoa(repo.BranchN)) +
			mutedStyle.Render("  ·  LAST PUSH ") + timeStyle.Render(fallback(shortAge(repo.PushedAt), "—")),
		"",
		titleStyle.Render("OPEN PULL REQUESTS  ·  ↑↓ SELECT  ·  ENTER / o OPEN"),
	}
	if len(repo.PullRequests) == 0 {
		content = append(content, mutedStyle.Render("No open pull requests in the latest snapshot."))
	}
	for i := prStart; i < prEnd; i++ {
		pr := repo.PullRequests[i]
		line := numberStyle.Render(fmt.Sprintf("#%-5d", pr.Number)) + " " +
			bodyStyle.Render(pr.Title) + "  " +
			prReviewStyle(pr).Render(pullRequestReviewText(pr)) + "  " +
			timeStyle.Render(shortAge(pr.UpdatedAt)+" ago")
		if i == m.prCursor {
			content = append(content, selectStyle.Width(w-2).Render(fit(line, w-2)))
		} else {
			content = append(content, fit(line, w-2))
		}
	}
	if repo.PRsTruncated {
		content = append(content, mutedStyle.Render("Showing the 10 most recently updated PRs; more are available on GitHub."))
	}
	content = append(content, "", titleStyle.Render("RECENT CI"))
	ciShown := 0
	for _, item := range repo.Runs {
		if isActive(item) || (item.Status == "completed" && item.Conclusion == "failure" && ageSince(time.Now(), item.UpdatedAt) <= 24*time.Hour) {
			label := item.Name
			if label == "" {
				label = item.Title
			}
			content = append(content, fit(stateStyle(item).Render(stateText(item))+"  "+bodyStyle.Render(label)+"  "+branchDataStyle.Render(fallback(item.Branch, "branch unknown"))+"  "+timeStyle.Render(shortAge(item.UpdatedAt)+" ago"), w-2))
			ciShown++
			if ciShown >= 2 || len(content) >= innerRows {
				break
			}
		}
	}
	if ciShown == 0 && len(content) < innerRows {
		content = append(content, mutedStyle.Render("No active or recent failed workflows."))
	}
	if len(content) > innerRows {
		content = content[:innerRows]
	}
	panel := box("REPOSITORY DETAIL", content, w, panelHeight, true)
	return lipgloss.JoinVertical(lipgloss.Left, header, tabs, panel, m.renderFooter(w))
}

func (m model) renderCIHealthChart(w int) string {
	var passed, failed, running, waiting int
	now := time.Now()
	for _, repo := range m.repos {
		for _, item := range repo.Runs {
			switch runState(item) {
			case "success":
				passed++
			case "failure", "startup_failure", "action_required":
				failed++
			case "in_progress":
				if isCurrentRunning(item, now) {
					running++
				}
			case "queued", "waiting", "requested", "pending":
				waiting++
			}
		}
	}
	total := passed + failed + running + waiting
	if total == 0 {
		return mutedStyle.Render(fit("CI SIGNAL // waiting for workflow samples", w))
	}
	counts := []int{passed, failed, running, waiting}
	styles := []lipgloss.Style{goodStyle, badStyle, activeStyle, branchStyle}
	if w < 70 {
		label := fmt.Sprintf("CI P%d F%d R%d W%d ", passed, failed, running, waiting)
		barWidth := max(4, min(12, w-width(label)-1))
		var bar strings.Builder
		for i, count := range counts {
			segments := 0
			if count > 0 {
				segments = max(1, count*barWidth/total)
			}
			bar.WriteString(styles[i].Render(strings.Repeat("█", segments)))
		}
		return fit(label+bar.String(), w)
	}
	legend := goodStyle.Render(fmt.Sprintf(" PASS %d ", passed)) +
		badStyle.Render(fmt.Sprintf(" FAIL %d ", failed)) +
		activeStyle.Render(fmt.Sprintf(" RUN %d ", running)) +
		branchStyle.Render(fmt.Sprintf(" WAIT %d ", waiting))
	prefix := mutedStyle.Render("CI SIGNAL // loaded sample  ")
	barWidth := max(4, min(36, w-width(prefix)-width(legend)-2))
	var bar strings.Builder
	for i, count := range counts {
		segments := 0
		if count > 0 {
			segments = max(1, count*barWidth/total)
		}
		bar.WriteString(styles[i].Render(strings.Repeat("█", segments)))
	}
	return fit(prefix+bar.String()+"  "+legend, w)
}

func (m model) ciQueueView() string {
	w, h := m.width, m.height
	header, tabs := m.renderHeader(w), m.renderTabs(w)
	trace, footer, chart := m.renderTracePanel(w, min(8, max(4, h/3))), m.renderFooter(w), m.renderCIHealthChart(w)
	bodyH := max(3, h-lipgloss.Height(header)-lipgloss.Height(tabs)-lipgloss.Height(chart)-lipgloss.Height(trace)-lipgloss.Height(footer)-2)
	body := box(fmt.Sprintf("CI QUEUE · %d RUNNING · %d QUEUED", m.runningCI(), m.queuedCI()), m.renderActions(w-2, bodyH-2), w, bodyH, true)
	return lipgloss.JoinVertical(lipgloss.Left, header, tabs, chart, body, trace, footer)
}

func fallback(value, otherwise string) string {
	if value == "" {
		return otherwise
	}
	return value
}

func (m model) renderHeader(w int) string {
	state := "READY · PRESS SPACE"
	if m.busyRepos && len(m.repos) > 0 {
		state = "CACHE · REFRESHING"
	} else if m.busyRepos {
		state = "FETCHING REPOSITORIES"
	} else if m.lastErr != "" {
		state = "STALE · CACHED DATA"
	} else if !m.lastRepos.IsZero() {
		state = "CONNECTED · " + shortAge(m.lastRepos.Format(time.RFC3339)) + " ago"
	}
	indicator := goodStyle.Render("●")
	if m.busyRepos && m.animationEnabled {
		frames := []string{"◐", "◓", "◑", "◒"}
		indicator = activeStyle.Render(frames[m.animationFrame%len(frames)])
	}
	status := goodStyle.Render(indicator + " " + state)
	if m.lastErr != "" {
		status = badStyle.Render("● " + state)
	}
	brand := brandStyle.Render("GH FLEET") + mutedStyle.Render("  /  ") + titleStyle.Render("REPOSITORY MONITOR")
	login := mutedStyle.Render("  " + m.login)
	runningTotal, queuedTotal := m.visibleCIRunTotals()
	counters := activeStyle.Render(fmt.Sprintf("  RUNNING %d", runningTotal)) + branchStyle.Render(fmt.Sprintf("  QUEUED %d", queuedTotal))
	available := max(1, w-width(status)-1)
	suffix := login + counters
	left := fit(brand, max(1, available-width(suffix))) + fit(suffix, max(0, available-max(1, available-width(suffix))))
	gap := max(1, w-width(left)-width(status))
	return left + strings.Repeat(" ", gap) + status
}
func metric(label, value, detail string, color lipgloss.Color, w int) string {
	cw := max(14, w-2)
	top := lipgloss.NewStyle().Foreground(color).Bold(true).Render(fit(value, cw))
	mid := lipgloss.NewStyle().Foreground(ink).Bold(true).Render(fit(label, cw))
	bot := mutedStyle.Render(fit(detail, cw))
	return box("", []string{top, mid, bot}, w, 5, false)
}
func (m model) renderMetrics(w int) string {
	var active, running, waiting, failed, commits30d int
	contributors := map[string]bool{}
	partialActivity := false
	now := time.Now()
	for _, repo := range m.repos {
		if m.detail {
			selected := m.selectedRepo()
			if selected == nil || selected.FullName != repo.FullName {
				continue
			}
		}
		work := repoWorkload(repo, now)
		commits30d += work.Commits30d
		partialActivity = partialActivity || work.ActivitySampled
		for _, actor := range work.Actors {
			contributors[actor] = true
		}
		if work.Commits7d > 0 || runningRunsAt(repo, now) > 0 || queuedRuns(repo) > 0 {
			active++
		}
		for _, item := range repo.Runs {
			if isCurrentRunning(item, now) {
				running++
			}
			if queuedRun(item) {
				waiting++
			}
			if item.Status == "completed" && item.Conclusion == "failure" && now.Sub(parseTime(item.UpdatedAt)) <= 24*time.Hour {
				failed++
			}
		}
	}
	repoCount := len(m.repos)
	if m.detail {
		repoCount = 0
		if m.selectedRepo() != nil {
			repoCount = 1
		}
	}
	cw := (w - 4) / 5
	ciColor := green
	if failed > 0 {
		ciColor = red
	} else if running > 0 || waiting > 0 {
		ciColor = yellow
	}
	coverage := 0
	for _, repo := range m.repos {
		if repo.CommitHistoryDays >= activityHistoryDays && repo.BranchHistoryDays >= activityHistoryDays {
			coverage++
		}
	}
	if m.detail {
		if selected := m.selectedRepo(); selected != nil {
			coverage = 0
			if selected.CommitHistoryDays >= activityHistoryDays && selected.BranchHistoryDays >= activityHistoryDays {
				coverage = 1
			}
		}
	}
	activityPrefix := ""
	if partialActivity {
		activityPrefix = "~"
	}
	items := []string{
		metric("REPOSITORIES", strconv.Itoa(repoCount), "monitored", cyan, cw),
		metric("ACTIVE REPOS", strconv.Itoa(active), "activity or CI · 7d", purple, cw),
		metric("COMMITS · 30D", activityPrefix+countFmt(commits30d), fmt.Sprintf("%d/%d repos covered", coverage, repoCount), blue, cw),
		metric("CONTRIBUTORS", activityPrefix+countFmt(len(contributors)), "unique commit authors · 30d", cyan, cw),
		metric("CI · RUN / WAIT", fmt.Sprintf("%d / %d", running, waiting), fmt.Sprintf("%d failures · 24h", failed), ciColor, cw),
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, joinWithSpaces(items, 1)...)
}
func joinWithSpaces(items []string, gap int) []string {
	out := make([]string, 0, len(items)*2-1)
	for i, s := range items {
		if i > 0 {
			out = append(out, strings.Repeat(" ", gap))
		}
		out = append(out, s)
	}
	return out
}
func parseTime(s string) time.Time { t, _ := time.Parse(time.RFC3339, s); return t }

func (m model) repoTitle() string {
	if m.filtering {
		return "SEARCH REPOSITORIES · " + m.filter
	}
	if m.detail {
		if r := m.selectedRepo(); r != nil {
			return "REPOSITORY · " + m.repoLabel(r)
		}
	}
	if m.filter != "" {
		return "REPOSITORIES · filter: " + m.filter
	}
	return fmt.Sprintf("REPOSITORY WORKLOAD · %d", len(m.repos))
}
func (m model) activityTitle() string {
	if m.detail {
		if r := m.selectedRepo(); r != nil {
			return "RECENT COMMITS · " + m.repoLabel(r) + " · 30D"
		}
	}
	return "RECENT REPOSITORY ACTIVITY · LAST 30 DAYS"
}
func (m model) actionsTitle() string {
	if m.detail {
		if r := m.selectedRepo(); r != nil {
			return "ACTIONS · " + m.repoLabel(r)
		}
	}
	return fmt.Sprintf("CI QUEUE · %d RUNNING · %d WAITING", m.runningCI(), m.queuedCI())
}
func (m model) activeRuns() int {
	n := 0
	for _, r := range m.repos {
		for _, x := range r.Runs {
			if isActive(x) {
				n++
			}
		}
	}
	return n
}
func queuedRun(r run) bool {
	switch r.Status {
	case "queued", "waiting", "requested", "pending":
		return true
	default:
		return false
	}
}

func isCurrentQueued(r run, now time.Time) bool {
	if !queuedRun(r) {
		return false
	}
	started := r.CreatedAt
	if started == "" {
		started = r.UpdatedAt
	}
	if started == "" {
		// Preserve an undated queued status as waiting; absence of a timestamp
		// is not evidence that the queue entry is stale.
		return true
	}
	age := now.Sub(parseTime(started))
	return age >= 0 && age < queuedFollowUpAfter
}
func repoCIRunCounts(repo repository, now time.Time) (running, queued int) {
	// The exact Actions probe stores job counts in these fields and deliberately
	// clears Runs. Prefer those authoritative values when they are known.
	if repo.RunningWorkflowCountKnown {
		running = repo.RunningWorkflowCount
	}
	if repo.QueuedWorkflowCountKnown {
		queued = repo.QueuedWorkflowCount
	}
	// Older cache snapshots may only contain workflow-run records. Keep them
	// readable until the exact job-count probe refreshes the repository.
	if !repo.RunningWorkflowCountKnown || !repo.QueuedWorkflowCountKnown {
		for _, item := range repo.Runs {
			if !repo.RunningWorkflowCountKnown && isCurrentRunning(item, now) {
				running++
			}
			if !repo.QueuedWorkflowCountKnown && isCurrentQueued(item, now) {
				queued++
			}
		}
	}
	return running, queued
}

func (m model) visibleCIRunTotals() (running, queued int) {
	now := time.Now()
	for _, repo := range m.visibleRepos() {
		repoRunning, repoQueued := repoCIRunCounts(*repo, now)
		running += repoRunning
		queued += repoQueued
	}
	return running, queued
}

func (m model) runningCI() int {
	running, _ := m.allCIRunTotals()
	return running
}

func (m model) queuedCI() int {
	_, queued := m.allCIRunTotals()
	return queued
}

func (m model) allCIRunTotals() (running, queued int) {
	now := time.Now()
	for _, repo := range m.repos {
		repoRunning, repoQueued := repoCIRunCounts(repo, now)
		running += repoRunning
		queued += repoQueued
	}
	return running, queued
}
func countFmt(n int) string {
	if n > 999 {
		return "999+"
	}
	return strconv.Itoa(n)
}
func (m model) renderRepos(w, h int) []string {
	rows := m.visibleRepos()
	content := make([]string, 0, h)
	nameW := max(10, w/5)
	workW, trendW, peopleW, branchW, runningW, queuedW, prW := 14, 7, 5, 3, 8, 7, 3
	header := fmt.Sprintf("%-*s %*s %*s %*s %*s %*s %*s %*s", nameW, "REPOSITORY", workW, "24H/7D/30D", trendW, "TREND", peopleW, "PPL", branchW, "BR", runningW, "RUNNING", queuedW, "QUEUED", prW, "PR")
	content = append(content, mutedStyle.Render(fit(header, w)))
	room := max(0, h-1)
	if len(rows) == 0 {
		message := "No matching repositories"
		if len(m.repos) == 0 {
			message = "Waiting for GitHub repository snapshot…"
		}
		content = append(content, mutedStyle.Render(message))
	}
	start := max(0, min(m.cursor-room/2, max(0, len(rows)-room)))
	for i := start; i < min(len(rows), start+room); i++ {
		r := rows[i]
		work := repoWorkload(*r, time.Now())
		approx := ""
		if work.ActivitySampled {
			approx = "~"
		}
		running, queued := repoCIRunCounts(*r, time.Now())
		line := titleStyle.Render(fit(m.repoLabel(r), nameW)) + " " +
			numberStyle.Render(fit(fmt.Sprintf("%s%d/%d/%d", approx, work.Commits24h, work.Commits7d, work.Commits30d), workW)) + " " +
			trendStyle.Render(fit(sparkline(work.Daily), trendW)) + " " +
			peopleStyle.Render(fit(approx+countFmt(len(work.Actors)), peopleW)) + " " +
			branchDataStyle.Render(fit(countFmt(work.ActiveBranches7d), branchW)) + " " +
			runningCountStyle.Render(fit(countFmt(running), runningW)) + " " +
			queuedCountStyle.Render(fit(countFmt(queued), queuedW)) + " " +
			activeStyle.Render(fit(countFmt(r.PRs), prW))
		if i == m.cursor {
			line = selectedRow(line, w)
		}
		content = append(content, fit(line, w))
	}
	for len(content) < h {
		content = append(content, "")
	}
	return content
}
func ciStyle(state string) lipgloss.Style {
	switch {
	case strings.Contains(state, "RUN"):
		return activeStyle
	case strings.Contains(state, "WAIT"):
		return branchStyle
	case strings.Contains(state, "FAIL"):
		return badStyle
	case strings.Contains(state, "OK"):
		return goodStyle
	default:
		return mutedStyle
	}
}

func repoStateStyle(state string) lipgloss.Style {
	switch {
	case state == "ATTENTION" || strings.HasPrefix(state, "DORMANT"):
		return badStyle
	case state == "CI RUNNING" || strings.HasPrefix(state, "ACTIVE"):
		return activeStyle
	case state == "CI QUEUED" || strings.HasPrefix(state, "QUIET") || state == "IN REVIEW":
		return branchStyle
	case state == "NO PUSH DATA":
		return mutedStyle
	default:
		return mutedStyle
	}
}
func repoCI(repo repository) string {
	if repo.CIKnown && repo.CIFetchedAt.IsZero() {
		return "CI NOT VERIFIED"
	}
	state := repoCIState(repo)
	if !repo.CIKnown || time.Since(repo.CIFetchedAt) <= allRefreshInterval {
		return state
	}
	switch state {
	case "FAILED", "LAST FAIL":
		return "STALE FAIL"
	case "RUNNING", "WAITING":
		return "STALE ACTIVE"
	case "✓ OK":
		return "STALE OK"
	case "NO CI":
		return "STALE NO CI"
	default:
		return "STALE CI"
	}
}

func repoCIState(repo repository) string {
	running, waiting := 0, 0
	for _, item := range repo.Runs {
		if isCurrentRunning(item, time.Now()) {
			running++
		}
		if isCurrentQueued(item, time.Now()) {
			waiting++
		}
	}
	switch {
	case running > 0 && waiting > 0:
		return fmt.Sprintf("%d RUN · %d WAIT", running, waiting)
	case running > 0:
		return fmt.Sprintf("%d RUNNING", running)
	case waiting > 0:
		return fmt.Sprintf("%d WAITING", waiting)
	}
	for _, item := range repo.Runs {
		if queuedRun(item) {
			return "STALE QUEUED"
		}
	}
	if latest := latestRun(repo); latest != nil {
		if latest.Status == "in_progress" && !isCurrentRunning(*latest, time.Now()) {
			return "STALE RUN"
		}
		switch latest.Conclusion {
		case "success":
			return "✓ OK"
		case "failure":
			if time.Since(parseTime(latest.UpdatedAt)) <= 24*time.Hour {
				return "FAILED"
			}
			return "LAST FAIL"
		case "cancelled":
			return "CANCELLED"
		}
	}
	if len(repo.Runs) == 0 {
		if repo.CIKnown && !repo.HasCI {
			return "NO CI"
		}
		return "NO RECENT CI"
	}
	return "NO ACTIVE CI"
}

type repoWork struct {
	Commits24h, Commits7d, Commits30d int
	ActiveBranches7d                  int
	Daily                             []int
	Actors                            []string
	LastCommit                        time.Time
	ActivitySampled                   bool
}

func commitActor(item commitInfo) string {
	if item.AuthorLogin != "" {
		return item.AuthorLogin
	}
	return item.Author
}

func repoWorkload(repo repository, now time.Time) repoWork {
	out := repoWork{Daily: make([]int, 7), ActivitySampled: repo.CommitHistoryDays < activityHistoryDays || repo.BranchHistoryDays < activityHistoryDays}
	actors := map[string]bool{}
	activeBranches := map[string]bool{}
	for _, br := range repo.Branches {
		if br.HistoryTruncated {
			out.ActivitySampled = true
		}
	}
	for _, activity := range repoCommitActivity(repo, now) {
		item := activity.Commit
		t := parseTime(item.Date)
		out.Commits30d++
		age := now.Sub(t)
		if age <= 7*24*time.Hour {
			out.Commits7d++
			activeBranches[activity.Branch] = true
		}
		if age < 24*time.Hour {
			out.Commits24h++
		}
		day := int(now.UTC().Truncate(24*time.Hour).Sub(t.UTC().Truncate(24*time.Hour)) / (24 * time.Hour))
		if day >= 0 && day < 7 {
			out.Daily[6-day]++
		}
		if t.After(out.LastCommit) {
			out.LastCommit = t
		}
		if actor := commitActor(item); actor != "" {
			actors[actor] = true
		}
	}
	out.ActiveBranches7d = len(activeBranches)
	for actor := range actors {
		out.Actors = append(out.Actors, actor)
	}
	sort.Strings(out.Actors)
	return out
}
func queuedRuns(repo repository) int {
	n := 0
	for _, item := range repo.Runs {
		if queuedRun(item) {
			n++
		}
	}
	return n
}

func commitCounts(repos []repository, now time.Time) ([]int, []int) {
	hourly, daily := make([]int, 24), make([]int, 7)
	seen := make(map[string]bool)
	for _, repo := range repos {
		for _, activity := range repoCommitActivity(repo, now) {
			item := activity.Commit
			t, err := time.Parse(time.RFC3339, item.Date)
			if err != nil || t.After(now) || now.Sub(t) >= 7*24*time.Hour {
				continue
			}
			key := repo.FullName + ":" + item.SHA
			if item.SHA == "" {
				key = repo.FullName + ":" + item.Date + ":" + item.Msg
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			day := int(now.Truncate(24*time.Hour).Sub(t.Truncate(24*time.Hour)) / (24 * time.Hour))
			if day >= 0 && day < 7 {
				daily[6-day]++
			}
			if now.Sub(t) < 24*time.Hour {
				hour := int(now.Truncate(time.Hour).Sub(t.Truncate(time.Hour)) / time.Hour)
				if hour >= 0 && hour < 24 {
					hourly[23-hour]++
				}
			}
		}
	}
	return hourly, daily
}

func sparkline(values []int) string {
	levels := []rune("▁▂▃▄▅▆▇█")
	maxValue := 0
	for _, value := range values {
		if value > maxValue {
			maxValue = value
		}
	}
	if maxValue == 0 {
		return strings.Repeat("·", len(values))
	}
	var out strings.Builder
	for _, value := range values {
		if value == 0 {
			out.WriteRune('·')
			continue
		}
		level := value * (len(levels) - 1) / maxValue
		if level == 0 {
			level = 1
		}
		out.WriteRune(levels[level])
	}
	return out.String()
}

func sumInts(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}

func scaledBarUnits(values []int, height, scaleMax int) []int {
	out := make([]int, len(values))
	maximum := max(1, scaleMax)
	if height <= 0 {
		return out
	}
	for i, value := range values {
		if value <= 0 {
			continue
		}
		units := value * height * 8 / maximum
		out[i] = max(1, units)
	}
	return out
}

func renderBarRows(values []int, chartWidth, chartHeight, period, scaleMax int, now time.Time) []string {
	if len(values) == 0 || chartWidth < len(values) || chartHeight < 1 {
		return []string{mutedStyle.Render("No activity in this range")}
	}
	heights := scaledBarUnits(values, chartHeight, scaleMax)
	gap := 1
	if chartWidth < len(values)*2-1 {
		gap = 0
	}
	slot := max(1, (chartWidth-gap*(len(values)-1))/len(values))
	rows := make([]string, 0, chartHeight+2)
	partialBlocks := []rune("▏▎▍▌▋▊▉")
	for level := chartHeight; level >= 1; level-- {
		barColor := blue
		if level == chartHeight {
			barColor = purple
		} else if level == chartHeight-1 {
			barColor = cyan
		}
		barStyle := lipgloss.NewStyle().Foreground(barColor).Bold(true)
		var line strings.Builder
		for i, barUnits := range heights {
			if i > 0 {
				line.WriteString(strings.Repeat(" ", gap))
			}
			remaining := barUnits - (level-1)*8
			switch {
			case remaining >= 8:
				line.WriteString(barStyle.Render(strings.Repeat("█", slot)))
			case remaining > 0:
				glyph := string(partialBlocks[remaining-1])
				line.WriteString(barStyle.Render(strings.Repeat(glyph, slot)))
			case level == 1:
				line.WriteString(mutedStyle.Render(strings.Repeat("·", slot)))
			default:
				line.WriteString(strings.Repeat(" ", slot))
			}
		}
		rows = append(rows, line.String())
	}
	baseline := mutedStyle.Render(strings.Repeat("─", min(chartWidth, slot*len(values)+gap*(len(values)-1))))
	rows = append(rows, baseline)

	var labels strings.Builder
	if period == 7 {
		start := now.UTC().Truncate(24 * time.Hour).Add(-6 * 24 * time.Hour)
		for i := range values {
			if i > 0 {
				labels.WriteString(strings.Repeat(" ", gap))
			}
			label := start.Add(time.Duration(i) * 24 * time.Hour).Format("Mon 02")
			labels.WriteString(fit(label, slot))
		}
	} else {
		axisWidth := slot*len(values) + gap*(len(values)-1)
		axis := []rune(strings.Repeat(" ", axisWidth))
		for _, tick := range []struct {
			index int
			label string
		}{{0, "-24h"}, {6, "-18h"}, {12, "-12h"}, {18, "-6h"}, {23, "now"}} {
			position := tick.index * (slot + gap)
			if position+len(tick.label) > len(axis) {
				position = max(0, len(axis)-len(tick.label))
			}
			for offset, char := range tick.label {
				axis[position+offset] = char
			}
		}
		labels.WriteString(string(axis))
	}
	rows = append(rows, mutedStyle.Render(strings.TrimRight(labels.String(), " ")))
	return rows
}

func (m model) renderCommitChart(w, h int) []string {
	if h <= 0 {
		return nil
	}
	now := time.Now().UTC()
	repos := m.chartRepos()
	if len(repos) == 0 {
		message := "Waiting for repository history…"
		if len(m.repos) == 0 {
			message = "Waiting for GitHub repositories…"
		}
		return []string{mutedStyle.Render(message)}
	}

	// One shared scale makes activity levels comparable across repositories.
	scaleMax := 1
	for _, repo := range repos {
		scaleMax = max(scaleMax, maxInt(repoCommitBuckets(*repo, now, 24)))
	}

	chartHeight := 3
	if h < 12 {
		chartHeight = 2
	}
	cardHeight := chartHeight + 3 // heading, bars, baseline, and time axis
	visible := min(len(repos), max(1, h/cardHeight))
	content := make([]string, 0, h)
	chartWidth := max(24, w-2)

	for _, repo := range repos[:visible] {
		values := repoCommitBuckets(*repo, now, 24)
		total, peak, active := sumInts(values), maxInt(values), 0
		for _, value := range values {
			if value > 0 {
				active++
			}
		}
		name := m.repoLabel(repo)
		meta := fmt.Sprintf("%s  %d commits  ·  peak %d  ·  %d/24 active", name, total, peak, active)
		if repo.CommitsFetched.IsZero() {
			meta = fmt.Sprintf("%s  ·  loading history", name)
		}
		if w >= 65 {
			trend := ntSparkline.New(
				max(12, min(20, w/4)), 1,
				ntSparkline.WithMaxValue(float64(scaleMax)),
				ntSparkline.WithNoAutoMaxValue(),
				ntSparkline.WithStyle(lipgloss.NewStyle().Foreground(purple)),
			)
			trend.PushAll(intsToFloats(values))
			trend.DrawColumnsOnly()
			line := titleStyle.Render(fit(name, max(8, w-62))) +
				mutedStyle.Render(fmt.Sprintf("  %d commits · peak %d · %d/24 active  ", total, peak, active)) +
				strings.TrimSpace(trend.View())
			content = append(content, fit(line, w))
		} else {
			content = append(content, titleStyle.Render(fit(meta, w)))
		}
		content = append(content, renderBarRows(values, chartWidth, chartHeight, 24, scaleMax, now)...)
	}
	for len(content) < h {
		content = append(content, "")
	}
	return content[:min(len(content), h)]
}

func (m model) chartRepos() []*repository {
	var repos []*repository
	for i := range m.repos {
		if m.detail {
			selected := m.selectedRepo()
			if selected == nil || selected.FullName != m.repos[i].FullName {
				continue
			}
		}
		repos = append(repos, &m.repos[i])
	}
	now := time.Now().UTC()
	period := m.commitPeriod
	if period != 7 && period != 365 {
		period = 24
	}
	if period == 365 {
		active := repos[:0]
		for _, repo := range repos {
			if repoYearTotal(*repo, now) > 0 {
				active = append(active, repo)
			}
		}
		repos = active
	}
	sort.SliceStable(repos, func(i, j int) bool {
		a, b := 0, 0
		if period == 365 {
			a = repoYearTotal(*repos[i], now)
			b = repoYearTotal(*repos[j], now)
		} else {
			a = sumInts(repoCommitBuckets(*repos[i], now, period))
			b = sumInts(repoCommitBuckets(*repos[j], now, period))
		}
		if a != b {
			return a > b
		}
		return repos[i].FullName < repos[j].FullName
	})
	return repos
}

func repoCommitBuckets(repo repository, now time.Time, period int) []int {
	if period == 7 {
		values := make([]int, 7)
		start := now.Truncate(24 * time.Hour).Add(-6 * 24 * time.Hour)
		for _, activity := range repoCommitActivity(repo, now) {
			item := activity.Commit
			t, err := time.Parse(time.RFC3339, item.Date)
			if err != nil || t.Before(start) || t.After(now) {
				continue
			}
			index := int(t.UTC().Truncate(24*time.Hour).Sub(start) / (24 * time.Hour))
			if index >= 0 && index < len(values) {
				values[index]++
			}
		}
		return values
	}
	values := make([]int, 24)
	start := now.Add(-24 * time.Hour)
	for _, activity := range repoCommitActivity(repo, now) {
		item := activity.Commit
		t, err := time.Parse(time.RFC3339, item.Date)
		if err != nil || t.Before(start) || t.After(now) {
			continue
		}
		index := int(t.Sub(start) / time.Hour)
		if index >= 0 && index < len(values) {
			values[index]++
		}
	}
	return values
}

func repoYearDailyCounts(repo repository, now time.Time) map[string]int {
	counts := make(map[string]int)
	start := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -364)
	for _, item := range repo.Commits {
		t, err := time.Parse(time.RFC3339, item.Date)
		if err == nil && !t.Before(start) && !t.After(now) {
			counts[t.UTC().Format("2006-01-02")]++
		}
	}
	return counts
}

func repoYearTotal(repo repository, now time.Time) int {
	total := 0
	for _, count := range repoYearDailyCounts(repo, now) {
		total += count
	}
	return total
}

// calendarHeatmapRows renders a Sunday-first, 53-week calendar. Only dates in the trailing year contribute.
func calendarHeatmapRows(repo repository, now time.Time, widthLimit int) []string {
	const weeks = 53
	now = now.UTC()
	counts := repoYearDailyCounts(repo, now)
	maxCount := 0
	for _, count := range counts {
		maxCount = max(maxCount, count)
	}
	colors := []lipgloss.Color{
		lipgloss.Color("#45475a"),
		lipgloss.Color("#315b46"),
		lipgloss.Color("#3d8058"),
		lipgloss.Color("#55a96b"),
		lipgloss.Color("#8bd49c"),
	}
	glyphs := []string{"·", "░", "▒", "▓", "█"}
	gridStart := now.Truncate(24*time.Hour).AddDate(0, 0, -364)
	gridStart = gridStart.Add(-time.Duration(gridStart.Weekday()) * 24 * time.Hour)
	monthLine := []rune(strings.Repeat(" ", weeks))
	for dayOffset := 0; dayOffset < weeks*7; dayOffset++ {
		date := gridStart.Add(time.Duration(dayOffset) * 24 * time.Hour)
		if dayOffset == 0 || date.Day() == 1 {
			week := dayOffset / 7
			for offset, ch := range date.Format("Jan") {
				if week+offset < len(monthLine) {
					monthLine[week+offset] = ch
				}
			}
		}
	}
	rows := []string{mutedStyle.Render(strings.TrimRight(string(monthLine), " "))}
	for weekday := 0; weekday < 7; weekday++ {
		var line strings.Builder
		for week := 0; week < weeks; week++ {
			date := gridStart.Add(time.Duration(week*7+weekday) * 24 * time.Hour)
			count := counts[date.Format("2006-01-02")]
			level := 0
			if count > 0 {
				level = 1
				if maxCount > 1 {
					level = min(4, 1+(count-1)*4/maxCount)
				}
			}
			line.WriteString(lipgloss.NewStyle().Foreground(colors[level]).Render(glyphs[level]))
		}
		rows = append(rows, line.String())
	}
	if widthLimit > 0 && widthLimit < weeks {
		for i := range rows {
			rows[i] = fit(rows[i], widthLimit)
		}
	}
	return rows
}

func calendarLegend() string {
	return mutedStyle.Render("LESS ·") +
		lipgloss.NewStyle().Foreground(lipgloss.Color("#315b46")).Render(" ░") +
		lipgloss.NewStyle().Foreground(lipgloss.Color("#3d8058")).Render(" ▒") +
		lipgloss.NewStyle().Foreground(lipgloss.Color("#55a96b")).Render(" ▓") +
		lipgloss.NewStyle().Foreground(lipgloss.Color("#8bd49c")).Render(" █") +
		mutedStyle.Render(" MORE")
}

func maxInt(values []int) int {
	maximum := 0
	for _, value := range values {
		if value > maximum {
			maximum = value
		}
	}
	return maximum
}

func intsToFloats(values []int) []float64 {
	out := make([]float64, len(values))
	for i, value := range values {
		out[i] = float64(value)
	}
	return out
}

type agentWorkload struct {
	Name                                    string
	Commits24h, Commits7d, Running, Waiting int
	Repos                                   map[string]bool
	Last                                    time.Time
}

func collectAgentWorkload(repos []repository, now time.Time) []agentWorkload {
	byActor := map[string]*agentWorkload{}
	get := func(name string) *agentWorkload {
		if name == "" {
			name = "unknown"
		}
		if byActor[name] == nil {
			byActor[name] = &agentWorkload{Name: name, Repos: map[string]bool{}}
		}
		return byActor[name]
	}
	for _, repo := range repos {
		seen := map[string]bool{}
		for _, activity := range repoCommitActivity(repo, now) {
			item := activity.Commit
			t := parseTime(item.Date)
			if t.IsZero() || now.Sub(t) > 7*24*time.Hour {
				continue
			}
			key := item.SHA
			if key == "" {
				key = item.Date + ":" + item.Msg + ":" + commitActor(item)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			a := get(commitActor(item))
			a.Commits7d++
			if now.Sub(t) <= 24*time.Hour {
				a.Commits24h++
			}
			a.Repos[repo.FullName] = true
			if t.After(a.Last) {
				a.Last = t
			}
		}
		for _, item := range repo.Runs {
			updated := parseTime(item.UpdatedAt)
			if item.Actor.Login == "" || updated.IsZero() || now.Sub(updated) > 7*24*time.Hour {
				continue
			}
			actor := get(item.Actor.Login)
			if item.Status == "in_progress" {
				actor.Running++
			}
			if queuedRun(item) {
				actor.Waiting++
			}
			actor.Repos[repo.FullName] = true
			if updated.After(actor.Last) {
				actor.Last = updated
			}
		}
	}
	out := make([]agentWorkload, 0, len(byActor))
	for _, a := range byActor {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		as := a.Commits7d + a.Running*10 + a.Waiting*5
		bs := b.Commits7d + b.Running*10 + b.Waiting*5
		if as != bs {
			return as > bs
		}
		return a.Name < b.Name
	})
	return out
}
func (m model) agentWorkloadView() string {
	w, h := m.width, m.height
	if w < 70 || h < 12 {
		return "GitHub identity diagnostics need at least 70 columns and 12 rows.\nPress Esc to return."
	}
	head := m.renderHeader(w)
	title := titleStyle.Render("GITHUB IDENTITIES · BY REPOSITORY") + mutedStyle.Render("   Observed commit authors + workflow trigger actors · last 7 days")
	rows := collectAgentWorkload(m.repos, time.Now())
	if m.detail {
		if r := m.selectedRepo(); r != nil {
			filtered := make([]agentWorkload, 0, len(rows))
			for _, a := range rows {
				if a.Repos[r.FullName] {
					filtered = append(filtered, a)
				}
			}
			rows = filtered
		}
	}
	content := []string{mutedStyle.Render(fit("OBSERVED IDENTITY   COMMITS 24H / 7D     CI TRIGGERED RUN / WAIT     REPOSITORIES      LAST SEEN", w))}
	room := max(1, h-7)
	if len(rows) == 0 {
		content = append(content, mutedStyle.Render("No actor activity found in the last 7 days."))
	}
	start := min(m.workloadScroll, max(0, len(rows)-room))
	for i := start; i < min(len(rows), start+room); i++ {
		a := rows[i]
		names := make([]string, 0, len(a.Repos))
		for name := range a.Repos {
			names = append(names, shortName(name))
		}
		sort.Strings(names)
		line := titleStyle.Render(fit(a.Name, 18)) + " " + numberStyle.Render(fmt.Sprintf("%5d / %-5d", a.Commits24h, a.Commits7d)) + " " + activeStyle.Render(fmt.Sprintf("%3d / %-3d", a.Running, a.Waiting)) + " " + branchDataStyle.Render(fit(strings.Join(names, ","), max(12, w-75))) + " " + timeStyle.Render(shortAge(a.Last.Format(time.RFC3339)))
		if i == start {
			line = selectedRow(line, w)
		}
		content = append(content, fit(line, w))
	}
	footer := mutedStyle.Render(fmt.Sprintf("IDENTITIES %d  ·  not verified agent identities  ·  ↑↓ scroll  r refresh  Esc back", len(rows)))
	return lipgloss.JoinVertical(lipgloss.Left, head, title, strings.Join(content, "\n"), footer)
}

func (m model) renderActivity(w, h int) []string {
	var items []commitActivity
	scope := ""
	if m.detail {
		if r := m.selectedRepo(); r != nil {
			scope = r.FullName
		}
	}
	now := time.Now()
	cut := now.Add(-time.Duration(activityHistoryDays) * 24 * time.Hour)
	for _, repo := range m.repos {
		if scope != "" && repo.FullName != scope {
			continue
		}
		for _, item := range repoCommitActivity(repo, now) {
			if parseTime(item.Commit.Date).Before(cut) {
				continue
			}
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Commit.Date > items[j].Commit.Date })
	content := []string{mutedStyle.Render(fit("RECENT COMMITS · REPO / ACTOR", w))}
	room := max(0, (h-1)/2)
	if len(items) == 0 {
		message := "No recent commits in the last 30 days"
		if m.busyCommitHistory {
			message = "Syncing recent commit activity…"
		}
		content = append(content, mutedStyle.Render(message))
	}
	start := max(0, min(m.commitScroll, max(0, len(items)-room)))
	for _, item := range items[start:min(len(items), start+room)] {
		actor := commitActor(item.Commit)
		if actor == "" {
			actor = "unknown"
		}
		first := titleStyle.Render(fit(m.repoLabelByName(item.Repo), max(8, w/4))) + " " + branchStyle.Render(fit(item.Branch, max(8, w/4))) + " " + peopleStyle.Render(fit(actor, max(8, w/4))) + " " + timeStyle.Render(shortAge(item.Commit.Date))
		second := mutedStyle.Render("  " + item.Commit.Msg)
		content = append(content, fit(first, w), fit(second, w))
	}
	for len(content) < h {
		content = append(content, "")
	}
	return content[:min(len(content), h)]
}
func (m model) renderActions(w, h int) []string {
	items := m.visibleRuns()
	content := []string{mutedStyle.Render(fit("STATE   REPOSITORY · WORKFLOW", w))}
	rows := max(0, (h-1)/2)
	if len(items) == 0 {
		message := "No running or queued CI pipelines"
		if len(m.repos) == 0 {
			message = "Waiting for repository snapshot…"
		}
		content = append(content, mutedStyle.Render(message))
	}
	start := max(0, min(m.runCursor-rows/2, max(0, len(items)-rows)))
	for i := start; i < min(len(items), start+rows); i++ {
		ref := items[i]
		workflow := ref.item.Name
		if workflow == "" {
			workflow = ref.item.Title
		}
		actor := ref.item.Actor.Login
		if actor == "" {
			actor = "unknown"
		}
		branch := ref.item.Branch
		if branch == "" {
			branch = "—"
		}
		first := stateStyle(ref.item).Render(fit(stateText(ref.item), 8)) + " " + titleStyle.Render(fit(ref.short, 14)) + " " + bodyStyle.Render(fit(workflow, max(8, w-25)))
		second := branchDataStyle.Render("  "+fit(branch, max(8, w-36))) + " " +
			peopleStyle.Render("· trigger: "+fit(actor, 10)) + " " +
			timeStyle.Render("· "+shortAge(ref.item.UpdatedAt))
		if i == m.runCursor {
			first = selectedRow(first, w)
			second = selectedRow(second, w)
		}
		content = append(content, fit(first, w), fit(second, w))
	}
	for len(content) < h {
		content = append(content, "")
	}
	return content[:min(len(content), h)]
}
func stateText(r run) string {
	switch runState(r) {
	case "success":
		return "✓ pass"
	case "failure", "startup_failure", "action_required":
		return "✗ fail"
	case "in_progress":
		return "● RUNNING"
	case "queued", "waiting", "requested", "pending":
		return "◷ WAITING"
	case "cancelled":
		return "⊘ stop"
	case "skipped":
		return "– skip"
	default:
		return "— n/a"
	}
}
func compactCI(r run) string {
	switch runState(r) {
	case "success":
		return "✓ ok"
	case "failure", "startup_failure", "action_required":
		return "✗ bad"
	case "in_progress", "queued", "waiting", "requested", "pending":
		return "● run"
	case "cancelled":
		return "⊘ stop"
	case "skipped":
		return "– skip"
	default:
		return "—"
	}
}
func stateStyle(r run) lipgloss.Style {
	switch runState(r) {
	case "success":
		return goodStyle
	case "failure", "startup_failure", "action_required":
		return badStyle
	case "in_progress":
		return activeStyle
	case "queued", "waiting", "requested", "pending":
		return branchStyle
	default:
		return mutedStyle
	}
}
func (m model) renderFooter(w int) string {
	left := "↑/↓ j/k select · 1–4 jump · Enter open · Space refresh · / filter · c copy · ? help · q quit"
	right := ""
	if m.lastErr != "" {
		right = badStyle.Render("⚠ " + m.lastErr)
	} else if m.copyNotice != "" && time.Since(m.copyNoticeAt) < 4*time.Second {
		right = goodStyle.Render("✓ " + m.copyNotice)
	} else if !m.lastRepos.IsZero() {
		right = mutedStyle.Render("GitHub " + shortAge(m.lastRepos.Format(time.RFC3339)) + " ago")
	}
	if width(left)+width(right)+1 > w {
		right = ""
	}
	if m.templateEditing {
		left = "COPY TEMPLATE · Ctrl+S save · Enter newline · Esc cancel"
	} else if m.filtering {
		left = "FILTER: " + m.filter + "_   type to search  Enter accept  Esc clear"
	}
	left = fit(left, w)
	if m.copyNotice != "" && time.Since(m.copyNoticeAt) < 4*time.Second && m.lastErr == "" {
		left = fit(goodStyle.Render("✓ "+m.copyNotice), w)
		right = ""
	}
	if right != "" {
		left = fit(left, max(1, w-width(right)-1))
	}
	return left + strings.Repeat(" ", max(0, w-width(left)-width(right))) + right
}
func (m model) renderTracePanel(w, h int) string {
	if w < 32 || h < 4 {
		return ""
	}
	var entries []exchangeLog
	if m.api != nil {
		entries = m.api.traceSnapshot()
	}
	selected := max(0, min(len(entries)-1, len(entries)-1-m.traceSelected))
	leftW := max(20, w*42/100)
	rightW := w - leftW
	if rightW < 16 {
		leftW, rightW = w/2, w-w/2
	}
	leftRows := make([]string, 0, h-2)
	start := max(0, len(entries)-(h-2))
	for i := start; i < len(entries); i++ {
		entry := entries[i]
		stamp := entry.At.Local().Format("15:04:05")
		label := entry.Kind
		if entry.Status != 0 {
			label += " " + strconv.Itoa(entry.Status)
		}
		if entry.Err != "" {
			label += " ERROR"
		}
		line := mutedStyle.Render(fmt.Sprintf("#%04d %s ", entry.Sequence, stamp)) + titleStyle.Render(label) + " " + fit(entry.Title, max(1, leftW-26))
		if i == selected {
			line = selectStyle.Render(ansi.Strip(line))
		}
		leftRows = append(leftRows, fit(line, leftW-2))
	}
	if len(leftRows) == 0 {
		leftRows = append(leftRows, mutedStyle.Render("No requests yet."))
	}
	for len(leftRows) < h-2 {
		leftRows = append(leftRows, "")
	}
	sessionAge := "unknown"
	if m.api != nil && !m.api.startedAt.IsZero() {
		d := time.Since(m.api.startedAt)
		if d < 0 {
			d = 0
		}
		sessionAge = fmt.Sprintf("%02d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
	}
	lastSequence := int64(0)
	if len(entries) > 0 {
		lastSequence = entries[len(entries)-1].Sequence
	}
	apiTotal, apiInFlight := int64(0), int64(0)
	if m.api != nil {
		apiTotal, apiInFlight = m.api.apiRequestStats()
	}
	left := box(fmt.Sprintf("API TOTAL %d · IN FLIGHT %d · SESSION %s · TRACE #%04d", apiTotal, apiInFlight, sessionAge, lastSequence), leftRows, leftW, h, false)

	var detail []string
	if len(entries) == 0 {
		detail = []string{"Waiting for a background operation.", "Press Space in a tab to fetch GitHub data."}
	} else {
		entry := entries[selected]
		detail = append(detail, mutedStyle.Render(entry.At.Local().Format(time.RFC3339Nano)+"  "+entry.Kind))
		detail = append(detail, "REQUEST / COMMAND")
		for _, line := range strings.Split(entry.Request, "\n") {
			detail = append(detail, wrapTraceLine(line, rightW-2)...)
		}
		detail = append(detail, "", "RESPONSE")
		for _, line := range strings.Split(entry.Response, "\n") {
			detail = append(detail, wrapTraceLine(line, rightW-2)...)
		}
		if entry.Err != "" {
			detail = append(detail, "", "ERROR: "+entry.Err)
		}
	}
	visible := h - 2
	scroll := min(m.traceScroll, max(0, len(detail)-visible))
	end := len(detail) - scroll
	startDetail := max(0, end-visible)
	rows := make([]string, 0, visible)
	for _, line := range detail[startDetail:end] {
		rows = append(rows, fit(line, rightW-2))
	}
	for len(rows) < visible {
		rows = append(rows, "")
	}
	right := box("FULL EXCHANGE  ·  , / . SELECT  ·  [ / ] SCROLL", rows, rightW, h, true)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, right)
}

func (m model) logView() string {
	w, h := m.width, m.height
	if w < 30 || h < 8 {
		return "Terminal too small for CheckRun detail view."
	}
	head := titleStyle.Render("CHECK RUN DETAILS") + mutedStyle.Render(fmt.Sprintf("  %s · #%d", shortName(m.logRepo), m.logRun))
	if !m.logUpdated.IsZero() {
		head += mutedStyle.Render("  updated " + shortAge(m.logUpdated.Format(time.RFC3339)) + " ago")
	}
	lines := strings.Split(strings.TrimSuffix(m.logText, "\n"), "\n")
	maxLines := h - 3
	start := max(0, len(lines)-maxLines)
	if m.logOffset > 0 {
		start = max(0, start-m.logOffset)
	}
	body := make([]string, 0, maxLines)
	for _, line := range lines[start:min(len(lines), start+maxLines)] {
		body = append(body, fit(line, w))
	}
	for len(body) < maxLines {
		body = append(body, "")
	}
	footer := "Space fetch GraphQL details  o open run in browser  ↑↓/PgUp/PgDn scroll  Esc back"
	if m.logBusy {
		footer = activeStyle.Render("Fetching CheckRun details…  " + footer)
	} else if m.logErr != "" {
		footer = badStyle.Render(m.logErr + "  ·  " + footer)
	}
	return head + "\n" + strings.Join(body, "\n") + "\n" + footer
}
func (m model) helpView() string {
	lines := []string{
		"One row per repository. Only the requested monitoring data is shown.", "",
		"  REPOSITORY   GitHub repository name",
		"  LAST PUSH    Time since the repository's latest push",
		"  RUNNING      Exact count of GitHub Actions jobs in progress",
		"  QUEUED       Exact count of queued or waiting GitHub Actions jobs",
		"  BRANCHES     Exact count of remote Git branches", "",
		"  TEXT         Drag with the mouse to select; use your terminal copy shortcut.", "",
		"  ↑ / ↓, ← / →, j / k, Tab / Shift+Tab  Previous / next repository",
		"  1 / 2 / 3 / 4    Jump to one of the first four repositories",
		"  Home / End       First / last repository",
		"  Enter / l / o    Open selected repository on GitHub",
		"  Space            Refresh repository and Actions snapshot",
		"  /                Filter repositories",
		"  c                Copy selected repository URL",
		"  ?                Close help",
		"  q                Quit",
		"  C                Clear local cache",
		"",
		"Cached values are retained when GitHub is unavailable. Unknown or",
		"stale workflow samples are not presented as fresh zero counts.",
	}
	return box("HELP", lines, m.width-4, m.height-2, true)
}
func main() {
	cacheFlag := flag.String("cache", "", "cache file path (default: user cache directory)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Printf("gh-fleet %s\n", version)
		return
	}
	client, err := newAPIClient()
	if err != nil {
		fmt.Fprintln(os.Stderr, "GitHub Fleet:", err, "\nRun gh auth login, then start this dashboard again.")
		os.Exit(1)
	}
	cachePath := initialCachePath()
	if *cacheFlag != "" {
		cachePath = *cacheFlag
	}
	if cachePath == "" {
		fmt.Fprintln(os.Stderr, "GitHub Fleet: cache directory is unavailable; cached startup will be disabled")
	}
	program := tea.NewProgram(newModel(client, cachePath))
	if _, err := program.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "GitHub Fleet:", err)
		os.Exit(1)
	}
}
