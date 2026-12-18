package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "github.com/charmbracelet/lipgloss"
)

func TestOverviewRowsDisplayExactRemoteBranchCount(t *testing.T) {
	now := time.Now()
	repo := repository{}
	repo.FullName = "acme/api"
	repo.Name = "api"
	repo.PushedAt = now.Add(-time.Hour).UTC().Format(time.RFC3339)
	repo.BranchN = 12
	repo.BranchesFetched = now
	m := model{width: 100, repos: []repository{repo}}
	rows := strings.Join(m.renderAttentionRows(98, 3), "\n")
	for _, want := range []string{"BRANCHES", "acme/api", "12"} {
		if !strings.Contains(rows, want) {
			t.Errorf("overview rows missing %q: %q", want, rows)
		}
	}
}

func TestOverviewFinishedColumnShowsLatestCompletedCICompletionAge(t *testing.T) {
	now := time.Now().UTC()
	repo := repository{
		FullName:                     "acme/api",
		Name:                         "api",
		PushedAt:                     now.Add(-2 * time.Hour).Format(time.RFC3339),
		OverviewLatestCheckKnown:     true,
		OverviewLatestCheckFetchedAt: now,
		OverviewLatestFinishedKnown:  true,
		OverviewLatestFinished: run{
			Status:     "completed",
			Conclusion: "success",
			UpdatedAt:  now.Add(-90 * time.Minute).Format(time.RFC3339),
		},
	}
	m := model{width: 120, repos: []repository{repo}}
	rows := strings.Join(m.renderAttentionRows(118, 3), "\n")
	for _, want := range []string{"PUSH AGE", "FINISHED", "RUNNING", "1h ago", "acme/api"} {
		if !strings.Contains(rows, want) {
			t.Errorf("overview rows missing %q: %q", want, rows)
		}
	}
	if got := overviewFinishedAge(&repo, now); got != "1h ago" {
		t.Fatalf("finished age = %q, want %q", got, "1h ago")
	}
}

func TestOverviewFinishedColumnDoesNotUseAnActiveRunAsCompletion(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	repo := repository{
		OverviewLatestCheckKnown:     true,
		OverviewLatestCheckFetchedAt: now,
		OverviewLatestFinishedKnown:  true,
		OverviewLatestFinished:       run{Status: "in_progress", UpdatedAt: now.Format(time.RFC3339)},
	}
	if got := overviewFinishedAge(&repo, now); got != "—" {
		t.Fatalf("finished age for non-completed run = %q, want em dash", got)
	}
}

func TestOverviewViewIncludesRequestTraceBelowRepositoryTable(t *testing.T) {
	client := &apiClient{startedAt: time.Now()}
	m := model{width: 100, height: 24, api: client}
	view := m.overviewView()
	for _, want := range []string{"API TOTAL 0", "FULL EXCHANGE", "No requests yet.", "Press Space in a tab"} {
		if !strings.Contains(view, want) {
			t.Errorf("repository monitor trace panel missing %q: %s", want, view)
		}
	}
}

func TestSelectedRowFillsEntireTerminalWidth(t *testing.T) {
	const width = 96
	got := selectedRow("CI FAILED  api  unit-tests", width)
	if actual := lipglossWidth(got); actual != width {
		t.Fatalf("selected row width = %d, want %d", actual, width)
	}
}

func lipglossWidth(value string) int {
	return width(value)
}

func TestCIHealthChartShowsCopyableStatusBreakdown(t *testing.T) {
	m := model{width: 100, repos: []repository{{Runs: []run{
		{Status: "completed", Conclusion: "success"},
		{Status: "completed", Conclusion: "failure"},
		{Status: "in_progress", StartedAt: time.Now().Format(time.RFC3339)},
		{Status: "queued"},
	}}}}
	chart := m.renderCIHealthChart(100)
	for _, want := range []string{"CI SIGNAL", "PASS 1", "FAIL 1", "RUN 1", "WAIT 1"} {
		if !strings.Contains(chart, want) {
			t.Errorf("CI chart missing %q: %q", want, chart)
		}
	}
}

func TestRefreshKeysNeverStartNetworkRequests(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "cache.json")
	if err := os.WriteFile(cachePath, []byte("cached"), 0600); err != nil {
		t.Fatal(err)
	}
	client := &apiClient{
		etags: map[string]string{"repos": "etag-1"},
	}
	m := model{
		api: client, cachePath: cachePath,
		busyBranches: map[string]bool{}, retryAt: map[string]time.Time{},
		failures: map[string]int{}, animationEnabled: false,
	}
	updated, cmd := m.Update(tea.KeyPressMsg{Code: 'R', Text: "R"})
	got := updated.(model)
	if cmd != nil || got.busyRepos {
		t.Fatal("R must not start a network refresh")
	}
	if len(client.etags) != 1 {
		t.Fatalf("R unexpectedly mutated ETags: etags=%v", client.etags)
	}

	updated, cmd = got.Update(tea.KeyPressMsg{Code: 'C', Text: "C"})
	got = updated.(model)
	if cmd != nil || got.busyRepos {
		t.Fatal("C must clear local cache without starting a network request")
	}
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("cache file still exists after C: err=%v", err)
	}
	if len(client.etags) != 0 {
		t.Fatalf("C did not clear local ETags: etags=%v", client.etags)
	}
}

func TestSelectedRowStripsNestedANSIAndFillsFullWidth(t *testing.T) {
	const width = 96
	colored := titleStyle.Render("repo") + " " + badStyle.Render("FAILED")
	got := selectedRow(colored, width)
	if actual := lipglossWidth(got); actual != width {
		t.Fatalf("selected row width = %d, want %d", actual, width)
	}
	if strings.Contains(got, "\x1b[") {
		t.Fatal("selected row retained nested ANSI styles that can interrupt its full-width background")
	}
}

func TestAPITotalIsRenderedFromLatestRequestCounter(t *testing.T) {
	client := &apiClient{startedAt: time.Now()}
	m := model{width: 100, height: 24, api: client}
	client.traceMu.Lock()
	client.apiRequests = 12
	client.apiInFlight = 1
	client.traceMu.Unlock()
	if view := m.renderTracePanel(100, 8); !strings.Contains(view, "API TOTAL 12") || !strings.Contains(view, "IN FLIGHT 1") {
		t.Fatalf("trace panel did not render current request counters: %s", view)
	}
	client.traceMu.Lock()
	client.apiRequests = 17
	client.apiInFlight = 0
	client.traceMu.Unlock()
	if view := m.renderTracePanel(100, 8); !strings.Contains(view, "API TOTAL 17") || !strings.Contains(view, "IN FLIGHT 0") {
		t.Fatalf("trace panel did not recalculate request counters after refresh: %s", view)
	}
}

func TestOverviewTracePanelUsesRemainingTerminalHeight(t *testing.T) {
	tableHeight, traceHeight := overviewPanelHeights(32, 3, 2, 2)
	if tableHeight != 5 || traceHeight != 20 {
		t.Fatalf("short repository list layout = table %d, trace %d; want 5 and 20", tableHeight, traceHeight)
	}

	tableHeight, traceHeight = overviewPanelHeights(32, 3, 2, 40)
	if tableHeight != 20 || traceHeight != 5 {
		t.Fatalf("long repository list layout = table %d, trace %d; want 20 and 5", tableHeight, traceHeight)
	}
}

func TestViewLeavesMouseReportingDisabledForNativeTextSelection(t *testing.T) {
	m := model{width: 100, height: 24}
	if got := m.View().MouseMode; got != tea.MouseModeNone {
		t.Fatalf("mouse mode = %v, want mouse reporting disabled so the terminal can select text", got)
	}
}

func TestClickingOverviewHeaderSortsSelectedColumn(t *testing.T) {
	now := time.Now()
	m := model{
		width: 100, height: 24, repos: []repository{
			{FullName: "acme/alpha", Name: "alpha", Issues: 2, PushedAt: now.Add(-time.Hour).UTC().Format(time.RFC3339)},
			{FullName: "acme/bravo", Name: "bravo", Issues: 9, PushedAt: now.Add(-2 * time.Hour).UTC().Format(time.RFC3339)},
		},
	}
	headerY := lipgloss.Height(m.renderHeader(m.width)) + 1
	updated, cmd := m.Update(tea.MouseClickMsg{X: 84, Y: headerY, Button: tea.MouseLeft})
	got := updated.(model)
	if cmd != nil {
		t.Fatal("sorting a column must not start a command")
	}
	if got.overviewSortKey != "issues" || !got.overviewSortDescending {
		t.Fatalf("header click sort = %q descending=%v, want issues descending", got.overviewSortKey, got.overviewSortDescending)
	}
	if selected := got.selectedRepo(); selected == nil || selected.FullName != "acme/alpha" {
		t.Fatalf("header click changed selected repository: %+v", selected)
	}
}

func TestCIRunCountsUseExactJobCountSnapshot(t *testing.T) {
	now := time.Now()
	repo := repository{
		RunningWorkflowCount: 3, RunningWorkflowCountKnown: true,
		QueuedWorkflowCount: 5, QueuedWorkflowCountKnown: true,
		Runs: []run{
			{Status: "in_progress", StartedAt: now.Format(time.RFC3339)},
			{Status: "queued", CreatedAt: now.Format(time.RFC3339)},
		},
	}
	running, queued := repoCIRunCounts(repo, now)
	if running != 3 || queued != 5 {
		t.Fatalf("exact job counts = running %d queued %d, want 3 and 5", running, queued)
	}
}

func TestOSC52ClipboardEncodesCopyableText(t *testing.T) {
	const want = "https://github.com/acme/api"
	var output bytes.Buffer
	if err := writeOSC52Clipboard(&output, want); err != nil {
		t.Fatal(err)
	}
	sequence := output.String()
	const prefix = "\x1b]52;c;"
	if !strings.HasPrefix(sequence, prefix) || !strings.HasSuffix(sequence, "\a") {
		t.Fatalf("invalid OSC 52 clipboard sequence: %q", sequence)
	}
	encoded := strings.TrimSuffix(strings.TrimPrefix(sequence, prefix), "\a")
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode OSC 52 payload: %v", err)
	}
	if string(decoded) != want {
		t.Fatalf("clipboard payload = %q, want %q", decoded, want)
	}
}

func TestHeaderTotalsMatchVisibleRunningAndQueuedColumns(t *testing.T) {
	now := time.Now()
	m := model{width: 160, login: "mojtaba-arvin", repos: []repository{
		{FullName: "acme/alpha", Name: "alpha", Runs: []run{
			{Status: "in_progress", StartedAt: now.Add(-time.Minute).Format(time.RFC3339)},
			{Status: "queued", CreatedAt: now.Add(-time.Minute).Format(time.RFC3339)},
			{Status: "queued", CreatedAt: now.Add(-2 * time.Minute).Format(time.RFC3339)},
		}},
		{FullName: "acme/bravo", Name: "bravo", Runs: []run{
			{Status: "in_progress", StartedAt: now.Add(-2 * time.Minute).Format(time.RFC3339)},
		}},
		{FullName: "other/hidden", Name: "hidden", Runs: []run{
			{Status: "in_progress", StartedAt: now.Add(-time.Minute).Format(time.RFC3339)},
			{Status: "queued", CreatedAt: now.Add(-time.Minute).Format(time.RFC3339)},
		}},
	}, filter: "a"}
	header := m.renderHeader(160)
	for _, want := range []string{"mojtaba-arvin", "RUNNING 2", "QUEUED 2"} {
		if !strings.Contains(header, want) {
			t.Errorf("header missing %q: %s", want, header)
		}
	}
	if running, queued := m.visibleCIRunTotals(); running != 2 || queued != 2 {
		t.Fatalf("visible totals = running %d queued %d, want 2 and 2", running, queued)
	}
}

func TestLatestCompletedWorkflowRunUsesDefaultBranchAndCompletionTime(t *testing.T) {
	runs := []run{
		{ID: 1, Branch: "main", Status: "completed", Conclusion: "success", UpdatedAt: "2026-12-18T02:00:00Z"},
		{ID: 2, Branch: "feature", Status: "completed", Conclusion: "failure", UpdatedAt: "2026-12-18T04:00:00Z"},
		{ID: 3, Branch: "main", Status: "in_progress", UpdatedAt: "2026-12-18T05:00:00Z"},
		{ID: 4, Branch: "main", Status: "completed", Conclusion: "failure", UpdatedAt: "2026-12-18T03:30:00Z"},
	}
	got, ok := latestCompletedWorkflowRun(runs, "main")
	if !ok || got.ID != 4 || got.Conclusion != "failure" {
		t.Fatalf("latest completed default-branch run = %+v, found=%v; want run 4", got, ok)
	}
}

func TestLatestCompletedWorkflowRunReportsNoCompletedRun(t *testing.T) {
	runs := []run{{ID: 1, Branch: "main", Status: "in_progress"}}
	if got, ok := latestCompletedWorkflowRun(runs, "main"); ok || got.ID != 0 {
		t.Fatalf("latest completed run = %+v, found=%v; want no run", got, ok)
	}
}
