package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	tea "charm.land/bubbletea/v2"
)

func TestNewModelStartsAPICounterAtZero(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "cache.json")
	if err := os.WriteFile(cachePath+".requests", []byte("15124\n"), 0600); err != nil {
		t.Fatal(err)
	}
	client := &apiClient{startedAt: time.Now(), etags: map[string]string{}}
	_ = newModel(client, cachePath)
	if total, _ := client.apiRequestStats(); total != 0 {
		t.Fatalf("new gh-fleet process restored historical API total %d, want 0", total)
	}
}

func TestLatestRunUsesNewestTimestampNotSliceOrder(t *testing.T) {
	now := time.Now().UTC()
	repo := repository{Runs: []run{
		{ID: 10, Status: "in_progress", StartedAt: now.Add(-48 * time.Hour).Format(time.RFC3339), UpdatedAt: now.Add(-48 * time.Hour).Format(time.RFC3339), CreatedAt: now.Add(-48 * time.Hour).Format(time.RFC3339)},
		{ID: 11, Status: "completed", Conclusion: "success", UpdatedAt: now.Add(-time.Minute).Format(time.RFC3339), CreatedAt: now.Add(-2 * time.Minute).Format(time.RFC3339)},
	}}
	latest := latestRun(repo)
	if latest == nil || latest.ID != 11 {
		t.Fatalf("latest run = %+v, want newest completed run ID 11", latest)
	}
	if got := repoCI(repo); got != "✓ OK" {
		t.Fatalf("repo CI state = %q, want latest successful run", got)
	}
}

func TestStaleInProgressRunsDoNotInflateLiveRunningCounts(t *testing.T) {
	now := time.Now().UTC()
	stale := run{ID: 1, Status: "in_progress", StartedAt: now.Add(-staleRunningRunAfter - time.Minute).Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339)}
	fresh := run{ID: 2, Status: "in_progress", StartedAt: now.Add(-time.Minute).Format(time.RFC3339), UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339)}
	if isCurrentRunning(stale, now) {
		t.Fatal("stale in-progress run was counted as live")
	}
	if !isCurrentRunning(fresh, now) {
		t.Fatal("fresh in-progress run was not counted as live")
	}
	if got := runningRuns(repository{Runs: []run{stale, fresh}}); got != 1 {
		t.Fatalf("running run count = %d, want 1", got)
	}
	if got := repoCI(repository{Runs: []run{stale}}); got != "STALE RUN" {
		t.Fatalf("stale-only repository state = %q, want STALE RUN", got)
	}
}

func TestFilterBackspaceRemovesOneUnicodeRune(t *testing.T) {
	m := model{width: 80, height: 24, focus: 1, filtering: true, filter: "café"}
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	got := updated.(model).filter
	if got != "caf" {
		t.Fatalf("filter after backspace = %q, want %q", got, "caf")
	}
}

func TestRunningRunsCountsOnlyInProgress(t *testing.T) {
	repo := repository{Runs: []run{
		{Status: "in_progress", StartedAt: time.Now().Add(-time.Minute).Format(time.RFC3339)},
		{Status: "queued"},
		{Status: "waiting"},
		{Status: "completed"},
		{Status: "in_progress", StartedAt: time.Now().Add(-2 * time.Minute).Format(time.RFC3339)},
	}}
	if got := runningRuns(repo); got != 2 {
		t.Fatalf("runningRuns() = %d, want 2", got)
	}
}

func TestCommitCountsBucketsAndDeduplicates(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 30, 0, 0, time.UTC)
	repos := []repository{
		{FullName: "acme/one", Commits: []commitInfo{
			{SHA: "today", Date: "2026-11-22T12:05:00Z"},
			{SHA: "today", Date: "2026-11-22T12:05:00Z"},
			{SHA: "hour-ago", Date: "2026-11-22T11:05:00Z"},
			{SHA: "three-days", Date: "2026-11-19T08:00:00Z"},
			{SHA: "old", Date: "2026-11-14T08:00:00Z"},
			{SHA: "future", Date: "2026-11-23T08:00:00Z"},
		}},
		{FullName: "acme/two", Commits: []commitInfo{
			{SHA: "today", Date: "2026-11-22T12:10:00Z"},
		}},
	}
	hourly, daily := commitCounts(repos, now)
	if got := sumInts(hourly); got != 3 {
		t.Fatalf("24h total = %d, want 3", got)
	}
	if hourly[23] != 2 || hourly[22] != 1 {
		t.Fatalf("hourly buckets current/previous = %d/%d, want 2/1", hourly[23], hourly[22])
	}
	if got := sumInts(daily); got != 4 {
		t.Fatalf("7d total = %d, want 4", got)
	}
	if daily[6] != 3 || daily[3] != 1 {
		t.Fatalf("daily buckets today/three-days-ago = %d/%d, want 2/1", daily[6], daily[3])
	}
}

func TestSparklineKeepsZeroBucketsAtBaseline(t *testing.T) {
	if got, want := sparkline([]int{0, 2, 0}), "·█·"; got != want {
		t.Fatalf("sparkline() = %q, want %q", got, want)
	}
}

func TestRepoCommitBucketsAreIndependent(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 30, 0, 0, time.UTC)
	one := repository{FullName: "acme/one", Commits: []commitInfo{
		{SHA: "a", Date: "2026-11-22T12:05:00Z"},
		{SHA: "b", Date: "2026-11-22T11:05:00Z"},
		{SHA: "old", Date: "2026-11-14T08:00:00Z"},
	}}
	two := repository{FullName: "acme/two", Commits: []commitInfo{
		{SHA: "c", Date: "2026-11-22T12:10:00Z"},
	}}
	one24 := repoCommitBuckets(one, now, 24)
	two24 := repoCommitBuckets(two, now, 24)
	if sumInts(one24) != 2 || sumInts(two24) != 1 {
		t.Fatalf("independent 24h totals = %d and %d, want 2 and 1", sumInts(one24), sumInts(two24))
	}
	one7 := repoCommitBuckets(one, now, 7)
	two7 := repoCommitBuckets(two, now, 7)
	if sumInts(one7) != 2 || sumInts(two7) != 1 {
		t.Fatalf("independent 7d totals = %d and %d, want 2 and 1", sumInts(one7), sumInts(two7))
	}
	if one24[23] != 1 || one24[22] != 1 || two24[23] != 1 {
		t.Fatalf("hourly buckets were not kept separate: one=%v two=%v", one24, two24)
	}
}

func TestScaledBarUnitsUseSharedScale(t *testing.T) {
	got := scaledBarUnits([]int{0, 2, 5}, 4, 10)
	want := []int{0, 6, 16}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("scaledBarUnits()[%d] = %d, want %d (all: %v)", i, got[i], want[i], got)
		}
	}
}

func TestScaledBarUnitsPreserveSmallNonZeroActivity(t *testing.T) {
	got := scaledBarUnits([]int{1, 0, 100}, 5, 100)
	if got[0] != 1 || got[1] != 0 || got[2] != 40 {
		t.Fatalf("scaledBarUnits() = %v, want [1 0 40]", got)
	}
}

func TestRepoWorkloadCountsUniqueCommitsAndAttributesActors(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	repo := repository{
		FullName: "acme/ops",
		Commits: []commitInfo{
			{SHA: "a", Date: "2026-11-22T11:00:00Z", AuthorLogin: "agent-a"},
			{SHA: "a", Date: "2026-11-22T11:00:00Z", AuthorLogin: "agent-a"},
			{SHA: "b", Date: "2026-11-20T11:00:00Z", AuthorLogin: "agent-b"},
			{SHA: "old", Date: "2026-11-10T11:00:00Z", AuthorLogin: "old-agent"},
		},
		Runs: []run{{Status: "in_progress", StartedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339), Actor: struct {
			Login string `json:"login"`
		}{Login: "ci-actor"}}},
	}
	got := repoWorkload(repo, now)
	if got.Commits24h != 1 || got.Commits7d != 2 || got.Commits30d != 3 {
		t.Fatalf("commit totals = %d/%d/%d, want 1/2/3", got.Commits24h, got.Commits7d, got.Commits30d)
	}
	if strings.Join(got.Actors, ",") != "agent-a,agent-b,old-agent" {
		t.Fatalf("actors = %v", got.Actors)
	}
}

func TestRepoCISeparatesRunningWaitingAndFailure(t *testing.T) {
	repo := repository{Runs: []run{
		{Status: "in_progress", StartedAt: time.Now().Format(time.RFC3339)},
		{Status: "queued"},
		{Status: "completed", Conclusion: "failure", UpdatedAt: time.Now().Add(-time.Hour).Format(time.RFC3339)},
	}}
	if got := repoCI(repo); got != "1 RUN · 1 WAIT" {
		t.Fatalf("repoCI() = %q, want running and waiting counts", got)
	}
	if !queuedRun(run{Status: "waiting"}) || queuedRun(run{Status: "completed"}) {
		t.Fatal("queuedRun does not distinguish waiting from completed")
	}
}

func TestVisibleRunsShowsOperationalQueueAndRecentFailuresOnly(t *testing.T) {
	now := time.Now()
	m := model{repos: []repository{{FullName: "acme/ops", Name: "ops", Runs: []run{
		{ID: 1, Status: "completed", Conclusion: "success", UpdatedAt: now.Format(time.RFC3339)},
		{ID: 2, Status: "queued", UpdatedAt: now.Format(time.RFC3339)},
		{ID: 3, Status: "in_progress", StartedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339)},
		{ID: 4, Status: "completed", Conclusion: "failure", UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339)},
	}}}}
	got := m.visibleRuns()
	if len(got) != 3 {
		t.Fatalf("visible runs = %d, want 3", len(got))
	}
	if got[0].item.ID != 3 || got[1].item.ID != 2 || got[2].item.ID != 4 {
		t.Fatalf("operational queue order = %d, %d, %d", got[0].item.ID, got[1].item.ID, got[2].item.ID)
	}
}

func TestAgentWorkloadCombinesCommitAndCIAttribution(t *testing.T) {
	now := time.Now()
	repos := []repository{{FullName: "acme/one", Name: "one",
		Commits: []commitInfo{{SHA: "a", Date: now.Add(-time.Hour).Format(time.RFC3339), AuthorLogin: "agent-a"}},
		Runs: []run{{Status: "in_progress", StartedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339), Actor: struct {
			Login string `json:"login"`
		}{Login: "agent-b"}}},
	}}
	got := collectAgentWorkload(repos, now)
	if len(got) != 2 {
		t.Fatalf("actors = %d, want 2", len(got))
	}
	found := map[string]agentWorkload{}
	for _, item := range got {
		found[item.Name] = item
	}
	if found["agent-a"].Commits7d != 1 || found["agent-b"].Running != 1 {
		t.Fatalf("agent workload attribution incorrect: %+v", got)
	}
}

func TestRepoWorkloadIncludesFeatureBranchCommitsAndDeduplicates(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	repo := repository{
		FullName: "acme/ops",
		Default:  "main",
		Commits: []commitInfo{
			{SHA: "shared", Date: "2026-11-22T10:00:00Z", AuthorLogin: "agent-main"},
		},
		Branches: []branch{
			{
				Name: "feature/search",
				History: []commitInfo{
					{SHA: "shared", Date: "2026-11-22T10:00:00Z", AuthorLogin: "agent-main"},
					{SHA: "feature-1", Date: "2026-11-22T11:00:00Z", AuthorLogin: "agent-feature"},
				},
			},
			{
				Name: "agent/worker",
				History: []commitInfo{
					{SHA: "worker-1", Date: "2026-11-21T11:00:00Z", AuthorLogin: "agent-worker"},
				},
			},
		},
	}
	got := repoWorkload(repo, now)
	if got.Commits24h != 2 || got.Commits7d != 3 {
		t.Fatalf("branch-aware commit totals = %d/%d, want 2/3", got.Commits24h, got.Commits7d)
	}
	if strings.Join(got.Actors, ",") != "agent-feature,agent-main,agent-worker" {
		t.Fatalf("branch-aware actors = %v", got.Actors)
	}
	activities := repoCommitActivity(repo, now)
	if len(activities) != 3 {
		t.Fatalf("unique branch commit activities = %d, want 3", len(activities))
	}
	foundFeatureBranch := false
	for _, item := range activities {
		if item.Commit.SHA == "feature-1" && item.Branch == "feature/search" {
			foundFeatureBranch = true
		}
	}
	if !foundFeatureBranch {
		t.Fatal("feature branch commit was not attributed to its branch")
	}
}

func TestRepoWorkloadCountsThirtyDayCommitsAndActiveBranches(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	repo := repository{
		FullName: "acme/ops",
		Commits: []commitInfo{
			{SHA: "today", Date: "2026-11-22T11:00:00Z", AuthorLogin: "human-a"},
		},
		Branches: []branch{
			{Name: "feature/one", History: []commitInfo{
				{SHA: "week", Date: "2026-11-17T11:00:00Z", AuthorLogin: "agent-a"},
				{SHA: "month", Date: "2026-11-01T11:00:00Z", AuthorLogin: "human-b"},
			}},
			{Name: "feature/two", History: []commitInfo{
				{SHA: "week-2", Date: "2026-11-18T11:00:00Z", AuthorLogin: "agent-b"},
			}},
		},
	}
	got := repoWorkload(repo, now)
	if got.Commits24h != 1 || got.Commits7d != 3 || got.Commits30d != 4 {
		t.Fatalf("activity = %d/%d/%d, want 1/3/4", got.Commits24h, got.Commits7d, got.Commits30d)
	}
	if got.ActiveBranches7d != 3 {
		t.Fatalf("active branches = %d, want 3", got.ActiveBranches7d)
	}
	if len(got.Actors) != 4 {
		t.Fatalf("contributors = %v, want four distinct commit authors", got.Actors)
	}
}

func TestRepoWorkloadMarksSampledBranchHistory(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	repo := repository{Branches: []branch{{Name: "busy", HistoryTruncated: true, History: []commitInfo{
		{SHA: "recent", Date: "2026-11-22T11:00:00Z", AuthorLogin: "agent"},
	}}}}
	got := repoWorkload(repo, now)
	if !got.ActivitySampled {
		t.Fatal("expected sampled activity to be marked")
	}
}

func TestAttentionItemsPrioritizeExplicitHumanActions(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	repos := []repository{{
		FullName: "acme/checkout",
		Runs: []run{
			{ID: 1, Name: "test", Status: "completed", Conclusion: "failure", UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339), URL: "https://github.com/acme/checkout/actions/runs/1"},
			{ID: 2, Name: "deploy-preview", Status: "queued", CreatedAt: now.Add(-20 * time.Minute).Format(time.RFC3339)},
			{ID: 3, Name: "integration", Status: "in_progress", StartedAt: now.Add(-90 * time.Minute).Format(time.RFC3339)},
			{ID: 4, Name: "fast", Status: "in_progress", StartedAt: now.Add(-5 * time.Minute).Format(time.RFC3339)},
		},
		PullRequests: []pullRequestSummary{
			{Number: 10, Title: "Adjust checkout flow", ReviewDecision: "CHANGES_REQUESTED", UpdatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339)},
			{Number: 11, Title: "Add payment retry", ReviewDecision: "REVIEW_REQUIRED", UpdatedAt: now.Add(-3 * time.Hour).Format(time.RFC3339)},
			{Number: 12, Title: "Fix migration", MergeStateStatus: "DIRTY", UpdatedAt: now.Add(-4 * time.Hour).Format(time.RFC3339)},
			{Number: 13, Title: "Improve docs", ReviewDecision: "REVIEW_REQUIRED", RequestedReviewers: []string{"reviewer-a"}, UpdatedAt: now.Add(-96 * time.Hour).Format(time.RFC3339)},
			{Number: 14, Title: "Draft change", IsDraft: true, ReviewDecision: "CHANGES_REQUESTED", UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339)},
			{Number: 15, Title: "Approved change", ReviewDecision: "APPROVED", UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339)},
		},
	}}
	got := collectAttentionItems(repos, now)
	wantKinds := []string{"CI FAILED", "CHANGES REQUESTED", "CONFLICTS", "REVIEW NEEDED", "CI QUEUED", "CI RUNNING", "REVIEW WAIT"}
	if len(got) != len(wantKinds) {
		t.Fatalf("attention items = %d, want %d: %+v", len(got), len(wantKinds), got)
	}
	for i, want := range wantKinds {
		if got[i].Kind != want {
			t.Errorf("attention[%d].Kind = %q, want %q", i, got[i].Kind, want)
		}
	}
	if got[0].URL != "https://github.com/acme/checkout/actions/runs/1" || got[0].RunID != 1 {
		t.Fatalf("failed workflow lost its actionable link: %+v", got[0])
	}
}

func TestAttentionThresholdsDoNotLabelRecentWorkAsStuck(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	repo := repository{
		Runs: []run{
			{Status: "queued", CreatedAt: now.Add(-5 * time.Minute).Format(time.RFC3339)},
			{Status: "in_progress", StartedAt: now.Add(-10 * time.Minute).Format(time.RFC3339)},
			{Status: "completed", Conclusion: "failure", UpdatedAt: now.Add(-48 * time.Hour).Format(time.RFC3339)},
		},
		PullRequests: []pullRequestSummary{
			{Number: 4, IsDraft: true, ReviewDecision: "REVIEW_REQUIRED", UpdatedAt: now.Add(-96 * time.Hour).Format(time.RFC3339)},
			{Number: 5, ReviewDecision: "APPROVED", UpdatedAt: now.Add(-96 * time.Hour).Format(time.RFC3339)},
		},
	}
	if got := collectAttentionItems([]repository{repo}, now); len(got) != 0 {
		t.Fatalf("recent, draft, approved, or old events should not create attention: %+v", got)
	}
}

func TestPullRequestReviewTextUsesExplicitReviewEvidence(t *testing.T) {
	cases := []struct {
		name string
		pr   pullRequestSummary
		want string
	}{
		{"draft", pullRequestSummary{IsDraft: true, ReviewDecision: "REVIEW_REQUIRED"}, "DRAFT"},
		{"changes requested", pullRequestSummary{ReviewDecision: "CHANGES_REQUESTED"}, "CHANGES REQUESTED"},
		{"reviewer missing", pullRequestSummary{ReviewDecision: "REVIEW_REQUIRED"}, "REVIEWER NOT REQUESTED"},
		{"waiting", pullRequestSummary{ReviewDecision: "REVIEW_REQUIRED", RequestedReviewers: []string{"alice"}}, "AWAITING alice"},
		{"waiting reviewer list truncated", pullRequestSummary{ReviewDecision: "REVIEW_REQUIRED", RequestedReviewers: []string{"alice"}, RequestedReviewersTruncated: true}, "AWAITING alice, …"},
		{"approved", pullRequestSummary{ReviewDecision: "APPROVED"}, "APPROVED"},
		{"unknown", pullRequestSummary{}, "REVIEW STATUS UNKNOWN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pullRequestReviewText(tc.pr); got != tc.want {
				t.Fatalf("review text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMoveSelectsPullRequestsInRepositoryDetail(t *testing.T) {
	m := model{
		focus: 1, detail: true,
		repos: []repository{{
			FullName: "acme/api",
			PullRequests: []pullRequestSummary{
				{Number: 10, Title: "first"},
				{Number: 11, Title: "second"},
				{Number: 12, Title: "third"},
			},
		}},
	}
	m.move(1)
	if m.prCursor != 1 {
		t.Fatalf("PR cursor = %d, want 1", m.prCursor)
	}
	m.move(1)
	m.move(1)
	if m.prCursor != 2 {
		t.Fatalf("PR cursor = %d, want 2", m.prCursor)
	}
	m.move(1)
	if m.prCursor != 2 {
		t.Fatalf("PR cursor moved past final item: %d", m.prCursor)
	}
	m.move(-10)
	if m.prCursor != 0 {
		t.Fatalf("PR cursor did not clamp to first item: %d", m.prCursor)
	}
}

func TestBusyHeaderUsesMotionOnlyWhenEnabled(t *testing.T) {
	m := model{width: 100, busyRepos: true, animationEnabled: true}
	if got := m.renderHeader(100); !strings.Contains(got, "◐") {
		t.Fatalf("animated busy header missing spinner frame: %q", got)
	}
	m.animationFrame = 1
	if got := m.renderHeader(100); !strings.Contains(got, "◓") {
		t.Fatalf("animation frame did not advance in rendered header: %q", got)
	}
	m.animationEnabled = false
	if got := m.renderHeader(100); strings.Contains(got, "◓") || strings.Contains(got, "◐") {
		t.Fatalf("motion-disabled header still contains spinner: %q", got)
	}
	if cmd := m.animationCmdIfNeeded(); cmd != nil {
		t.Fatal("motion-disabled model scheduled an animation timer")
	}
}

func TestRepoCIExplainsMissingAndInactiveWorkflowState(t *testing.T) {
	if got := repoCI(repository{}); got != "NO RECENT CI" {
		t.Fatalf("empty CI state = %q, want NO RECENT CI", got)
	}
	if got := repoCI(repository{Runs: []run{{Status: "completed", Conclusion: "success"}}}); got != "✓ OK" {
		t.Fatalf("completed CI state = %q, want success", got)
	}
}

func TestOverviewHealthSelectionMovesRepositoryCursor(t *testing.T) {
	m := model{
		focus: 0, cursor: 0,
		repos: []repository{{FullName: "acme/one", Name: "one"}, {FullName: "acme/two", Name: "two"}},
	}
	m.move(1)
	if m.cursor != 1 {
		t.Fatalf("health panel cursor = %d, want repository cursor 1", m.cursor)
	}
	m.focus = 3
	m.inFlightCursor = 0
	m.move(1)
	if m.inFlightCursor != 0 {
		t.Fatalf("in-flight navigation changed the cursor unexpectedly: %d", m.inFlightCursor)
	}
}

func TestKeyboardSpaceRefreshAndDeleteBack(t *testing.T) {
	m := model{focus: 1, detail: true, width: 100, animationEnabled: false}
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if updated.(model).detail != true {
		t.Fatal("space refresh should not leave repository detail")
	}
	updated, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDelete})
	if updated.(model).detail {
		t.Fatal("Delete should navigate back from repository detail")
	}
}

func TestAmbientAnimationContinuesWhileIdle(t *testing.T) {
	m := model{animationEnabled: true, animationFrame: 0}
	updated, cmd := m.Update(animationTickMsg(time.Now()))
	if cmd == nil {
		t.Fatal("ambient animation should schedule its next frame while idle")
	}
	if updated.(model).animationFrame != 1 {
		t.Fatal("ambient animation frame did not advance")
	}
	m.animationEnabled = false
	_, cmd = m.Update(animationTickMsg(time.Now()))
	if cmd != nil {
		t.Fatal("animation should stop when disabled")
	}
}

func TestIdleRepositoriesUseSeparatePushAndCIInactivityWindows(t *testing.T) {
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	push := func(age time.Duration) string { return now.Add(-age).Format(time.RFC3339) }
	ci := func(age time.Duration) string { return now.Add(-age).Format(time.RFC3339) }
	repos := []repository{
		{FullName: "mojtaba-arvin/open-ielts-strategy", PushedAt: push(2 * time.Minute), Runs: []run{{Status: "completed", UpdatedAt: ci(30 * time.Minute)}}},
		{FullName: "mojtaba-arvin/ai-service-marketplace", PushedAt: push(time.Hour), Runs: []run{{Status: "completed", UpdatedAt: ci(11 * time.Minute)}}},
		{FullName: "mojtaba-arvin/voxpipe", PushedAt: push(time.Hour)},
		{FullName: "mojtaba-arvin/gh-fleet", PushedAt: push(time.Hour), Runs: []run{{Status: "completed", UpdatedAt: ci(3 * time.Hour)}}},
		{FullName: "mojtaba-arvin/health-monitoring-helmet", PushedAt: push(time.Hour)},
		{FullName: "mojtaba-arvin/ci-recent", PushedAt: push(time.Hour), Runs: []run{{Status: "completed", UpdatedAt: ci(9 * time.Minute)}}},
		{FullName: "mojtaba-arvin/ci-running", PushedAt: push(time.Hour), Runs: []run{{Status: "in_progress", StartedAt: now.Format(time.RFC3339)}}},
		{FullName: "mojtaba-arvin/ci-queued", PushedAt: push(time.Hour), Runs: []run{{Status: "waiting"}}},
		{FullName: "mojtaba-arvin/too-old", PushedAt: push(4 * 24 * time.Hour)},
		{FullName: "mojtaba-arvin/future", PushedAt: now.Add(time.Minute).Format(time.RFC3339)},
		{FullName: "mojtaba-arvin/unknown"},
	}
	got := idleRepositories(repos, now)
	want := []string{"mojtaba-arvin/open-ielts-strategy", "mojtaba-arvin/ai-service-marketplace", "mojtaba-arvin/gh-fleet", "mojtaba-arvin/health-monitoring-helmet", "mojtaba-arvin/voxpipe"}
	if len(got) != len(want) {
		t.Fatalf("idle repositories = %d, want %d: %+v", len(got), len(want), got)
	}
	for i, repo := range got {
		if repo.FullName != want[i] {
			t.Fatalf("idle repository[%d] = %q, want %q", i, repo.FullName, want[i])
		}
	}
}

func TestIdleCIThresholdIncludesExactlyTenMinutes(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := repository{
		FullName: "acme/ten-minute-boundary",
		PushedAt: now.Add(-time.Hour).Format(time.RFC3339),
		Runs:     []run{{Status: "completed", UpdatedAt: now.Add(-10 * time.Minute).Format(time.RFC3339)}},
	}
	if got := idleRepositories([]repository{repo}, now); len(got) != 1 {
		t.Fatalf("repository idle for exactly ten minutes should be included: %+v", got)
	}
}

func TestIdleRepositoryUsesPushTimestampNotRecentPROrCIUpdate(t *testing.T) {
	now := time.Now().UTC()
	repo := repository{
		FullName: "acme/recent-push", PushedAt: now.Add(-2 * time.Minute).Format(time.RFC3339),
		PullRequests: []pullRequestSummary{{UpdatedAt: now.Add(-time.Minute).Format(time.RFC3339)}},
		Runs:         []run{{Status: "completed", UpdatedAt: now.Add(-20 * time.Minute).Format(time.RFC3339)}},
	}
	got := idleRepositories([]repository{repo}, now)
	if len(got) != 1 || got[0].FullName != "acme/recent-push" {
		t.Fatalf("recently pushed repository with idle CI should be listed: %+v", got)
	}
}

func TestOverviewInventoryShowsRepositoriesRegardlessOfPushAge(t *testing.T) {
	now := time.Now().UTC()
	repos := make([]repository, 5)
	for i := range repos {
		repos[i] = repository{FullName: fmt.Sprintf("acme/repo-%d", i), PushedAt: now.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339)}
	}
	m := model{width: 120, height: 30, repos: repos}
	view := strings.Join(m.renderAttentionRows(118, 10), "\n")
	for i := range repos {
		if !strings.Contains(view, repos[i].FullName) {
			t.Errorf("repository health omitted %s:\n%s", repos[i].FullName, view)
		}
	}
}

func TestRightShiftAloneCopiesSelectedRepositoryURL(t *testing.T) {
	m := model{
		focus: 0, rightShiftSupported: true,
		repos: []repository{{FullName: "acme/active", URL: "https://github.com/acme/active", PushedAt: time.Now().Add(-time.Hour).Format(time.RFC3339)}},
	}
	var copied string
	m.clipboardCopy = func(value string) error { copied = value; return nil }
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyRightShift})
	got := updated.(model)
	if copied != "https://github.com/acme/active" || !strings.Contains(got.copyNotice, "acme/active") {
		t.Fatalf("Right Shift did not copy the selected repository URL: copied=%q notice=%q", copied, got.copyNotice)
	}
}

func TestOnlyRightShiftTriggersRepositoryCopy(t *testing.T) {
	for _, key := range []rune{tea.KeyLeftShift, 'Y'} {
		m := model{
			focus: 0, rightShiftSupported: true,
			repos: []repository{{FullName: "acme/active", URL: "https://github.com/acme/active", PushedAt: time.Now().Add(-time.Hour).Format(time.RFC3339)}},
		}
		copied := false
		m.clipboardCopy = func(string) error { copied = true; return nil }
		updated, _ := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
		if copied || updated.(model).copyNotice != "" {
			t.Fatalf("key %q unexpectedly triggered clipboard copy", key)
		}
	}
}

func TestViewRequestsRightShiftKeyEvents(t *testing.T) {
	view := (model{}).View()
	if !view.AltScreen || !view.KeyboardEnhancements.ReportEventTypes || !view.KeyboardEnhancements.ReportAllKeysAsEscapeCodes || !view.KeyboardEnhancements.ReportAssociatedText {
		t.Fatalf("View did not enable alternate screen and full keyboard events: %+v", view)
	}
}

func TestRightShiftCapabilityIsDetectedOrTimesOutCleanly(t *testing.T) {
	m := model{}
	updated, _ := m.Update(tea.KeyboardEnhancementsMsg{Flags: 8})
	got := updated.(model)
	if !got.keyboardEnhancementsKnown || !got.rightShiftSupported {
		t.Fatalf("terminal all-key support was not recognized: %+v", got)
	}
	updated, _ = (model{}).Update(keyboardSupportTimeoutMsg{})
	got = updated.(model)
	if !got.keyboardEnhancementsKnown || got.rightShiftSupported {
		t.Fatalf("unsupported terminal was not marked unavailable: %+v", got)
	}
}

func TestRepositoryCopyTextUsesTemplateAndFallsBack(t *testing.T) {
	const url = "https://github.com/acme/api"
	cases := []struct{ name, template, want string }{
		{name: "empty", want: url},
		{name: "whitespace", template: "  \n ", want: url},
		{name: "replace marker", template: "Review: @@@", want: "Review: " + url},
		{name: "replace every marker", template: "@@@\n@@@", want: url + "\n" + url},
		{name: "append without marker", template: "Please review", want: "Please review\n" + url},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := repositoryCopyText(tc.template, url); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRightShiftCopiesTemplatedRepositoryURL(t *testing.T) {
	m := model{focus: 0, rightShiftSupported: true, copyTemplate: "Please inspect @@@",
		repos: []repository{{FullName: "acme/active", URL: "https://github.com/acme/active", PushedAt: time.Now().Add(-time.Hour).Format(time.RFC3339)}}}
	var copied string
	m.clipboardCopy = func(value string) error { copied = value; return nil }
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyRightShift})
	got := updated.(model)
	if copied != "Please inspect https://github.com/acme/active" || !strings.Contains(got.copyNotice, "acme/active") {
		t.Fatalf("Right Shift copied %q, notice %q", copied, got.copyNotice)
	}
}

func TestTOpensHiddenCopyTemplatePastePrompt(t *testing.T) {
	m := model{focus: 0, copyTemplate: "Review @@@", width: 100, height: 20}
	updated, _ := m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	got := updated.(model)
	if !got.templateEditing || got.templateDraft != "" {
		t.Fatalf("t did not open an empty paste prompt: %+v", got)
	}
	view := got.viewContent()
	if !strings.Contains(view, "PASTE REPOSITORY COPY TEMPLATE") || strings.Contains(view, "Review @@@") {
		t.Fatalf("template prompt should be visible without revealing the saved template: %s", view)
	}
}

func TestTemplatePromptAcceptsMultilinePasteWithoutDisplayingIt(t *testing.T) {
	m := model{focus: 0, templateEditing: true, configPath: filepath.Join(t.TempDir(), "config.json"), width: 100, height: 20}
	pasted := "Review this repository:\n@@@\nPlease check the deployment notes."
	updated, _ := m.Update(tea.PasteMsg{Content: pasted})
	got := updated.(model)
	if got.templateDraft != pasted {
		t.Fatalf("pasted template = %q, want %q", got.templateDraft, pasted)
	}
	if strings.Contains(got.viewContent(), pasted) {
		t.Fatal("template contents were exposed in the prompt")
	}
	updated, _ = got.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	got = updated.(model)
	if got.templateEditing || got.copyTemplate != pasted || loadUserConfig(got.configPath).CopyTemplate != pasted {
		t.Fatalf("pasted template was not saved: %+v", got)
	}
}

func TestCKeyCopiesSelectedRepositoryAndShowsSuccessNotice(t *testing.T) {
	m := model{focus: 0, repos: []repository{{FullName: "acme/api", URL: "https://github.com/acme/api"}}}
	var copied string
	m.clipboardCopy = func(value string) error { copied = value; return nil }
	updated, _ := m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	got := updated.(model)
	if copied != "https://github.com/acme/api" || !strings.Contains(got.copyNotice, "acme/api") {
		t.Fatalf("c did not copy with confirmation: copied=%q notice=%q", copied, got.copyNotice)
	}
	for _, width := range []int{100, 36} {
		if !strings.Contains(got.renderFooter(width), "✓ Copied acme/api") {
			t.Fatalf("copy confirmation marker not visible at width %d: %s", width, got.renderFooter(width))
		}
	}
}

func TestRepositoryFreshnessThresholds(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		age      time.Duration
		stale    bool
		pushRed  bool
		pushGray bool
	}{
		{name: "exactly thirty minutes", age: 30 * time.Minute, stale: false},
		{name: "over thirty minutes", age: 31 * time.Minute, stale: false, pushRed: true},
		{name: "exactly seven days", age: 7 * 24 * time.Hour, stale: false, pushRed: true},
		{name: "over seven days", age: 7*24*time.Hour + time.Second, stale: false, pushGray: true},
		{name: "exactly fourteen days", age: 14 * 24 * time.Hour, stale: false, pushGray: true},
		{name: "over fourteen days", age: 14*24*time.Hour + time.Second, stale: true, pushGray: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := repository{PushedAt: now.Add(-tc.age).Format(time.RFC3339)}
			if got := repositoryIsStale(repo, now); got != tc.stale {
				t.Fatalf("stale=%v, want %v", got, tc.stale)
			}
			style := repositoryPushAgeStyle(tc.age)
			if got := style.GetForeground() == red; got != tc.pushRed {
				t.Fatalf("push red=%v, want %v", got, tc.pushRed)
			}
			if got := style.GetForeground() == muted; got != tc.pushGray {
				t.Fatalf("push gray=%v, want %v", got, tc.pushGray)
			}
		})
	}
}

func TestUserConfigPersistsCopyTemplate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gh-fleet", "config.json")
	want := userConfig{CopyTemplate: "Review @ @ @: @@@"}
	if err := saveUserConfig(path, want); err != nil {
		t.Fatal(err)
	}
	if got := loadUserConfig(path); got != want {
		t.Fatalf("loaded config = %+v, want %+v", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("config permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestRecentPushCIIdlePredicate(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		repo repository
		want bool
	}{
		{name: "recent push and no CI history", repo: repository{PushedAt: now.Add(-24 * time.Hour).Format(time.RFC3339)}, want: true},
		{name: "push older than three days", repo: repository{PushedAt: now.Add(-4 * 24 * time.Hour).Format(time.RFC3339)}, want: false},
		{name: "active CI", repo: repository{PushedAt: now.Add(-time.Hour).Format(time.RFC3339), Runs: []run{{Status: "in_progress", StartedAt: now.Format(time.RFC3339)}}}, want: false},
		{name: "CI activity less than ten minutes ago", repo: repository{PushedAt: now.Add(-time.Hour).Format(time.RFC3339), Runs: []run{{Status: "completed", UpdatedAt: now.Add(-5 * time.Minute).Format(time.RFC3339)}}}, want: false},
		{name: "CI activity at ten minute boundary", repo: repository{PushedAt: now.Add(-time.Hour).Format(time.RFC3339), Runs: []run{{Status: "completed", UpdatedAt: now.Add(-10 * time.Minute).Format(time.RFC3339)}}}, want: true},
		{name: "missing push date", repo: repository{}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRecentPushCIIdle(tc.repo, now); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCopySelectedRepositoryUsesConfiguredTemplate(t *testing.T) {
	m := model{cursor: 0, copyTemplate: "Review @@@", repos: []repository{{FullName: "acme/api", Name: "api", URL: "https://github.com/acme/api"}}}
	var copied string
	m.clipboardCopy = func(value string) error { copied = value; return nil }
	m.copySelectedRepository()
	if copied != "Review https://github.com/acme/api" {
		t.Fatalf("copied %q", copied)
	}
}

func TestOverviewRepositoriesSortByLatestPush(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	m := model{repos: []repository{
		{FullName: "acme/older-running", Name: "older-running", PushedAt: now.Add(-48 * time.Hour).Format(time.RFC3339), Runs: []run{{Status: "in_progress", StartedAt: now.Format(time.RFC3339)}}},
		{FullName: "acme/newest", Name: "newest", PushedAt: now.Add(-time.Hour).Format(time.RFC3339)},
		{FullName: "acme/unknown", Name: "unknown"},
	}}
	rows := m.visibleRepos()
	if got := rows[0].Name; got != "newest" {
		t.Fatalf("first repository = %q, want newest", got)
	}
	if got := rows[1].Name; got != "older-running" {
		t.Fatalf("second repository = %q, want older-running", got)
	}
	if got := rows[2].Name; got != "unknown" {
		t.Fatalf("last repository = %q, want unknown", got)
	}
}

func TestBaselineActivityLabels(t *testing.T) {
	baseline := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	now := baseline.Add(2*time.Hour + 10*time.Minute)
	repo := repository{BaselineCountKnown: true, BaselineCommitCount: 3, BaselineLastCommitAt: baseline.Add(30 * time.Minute).Format(time.RFC3339)}
	if got := baselineActivityLabel(repo, baseline, false, now); got != "1h ago" {
		t.Fatalf("activity label = %q, want 1h ago", got)
	}
	if got := baselineCommitCountLabel(repo, baseline, false); got != "3" {
		t.Fatalf("commit count = %q, want 3", got)
	}
	repo.BaselineCommitCount, repo.BaselineLastCommitAt = 0, ""
	if got := baselineActivityLabel(repo, baseline, false, now); got != "NO ACTIVITY" {
		t.Fatalf("no-activity label = %q", got)
	}
	if got := baselineActivityLabel(repo, baseline, true, now); got != "loading…" {
		t.Fatalf("busy label = %q", got)
	}
}

func TestRepositorySnapshotDoesNotRestoreCachedCIWhenFreshGraphQLResultIsEmpty(t *testing.T) {
	now := time.Now().UTC()
	previous := repository{FullName: "acme/api", Name: "api", HasCI: true, CIKnown: true, Runs: []run{{ID: 77, Status: "completed", Conclusion: "failure"}}, Branches: []branch{{Name: "main"}}, BranchesFetched: now.Add(-time.Hour), BaselineCommitCount: 4, BaselineCountKnown: true}
	next := repository{FullName: "acme/api", Name: "api", HasCI: true, CIKnown: true, CIFetchedAt: now}
	merged := mergeRepositorySnapshot(next, previous)
	if len(merged.Runs) != 0 {
		t.Fatalf("fresh empty GraphQL CI result retained %d cached runs", len(merged.Runs))
	}
	if merged.CIFetchedAt.IsZero() || !merged.CIFetchedAt.Equal(now) {
		t.Fatalf("CI fetch timestamp = %v, want %v", merged.CIFetchedAt, now)
	}
	if len(merged.Branches) != 1 || !merged.BaselineCountKnown || merged.BaselineCommitCount != 4 {
		t.Fatal("non-CI cached metadata was not preserved")
	}
	freshBaseline := repository{BaselineCountKnown: true, BaselineCommitCount: 0}
	mergedFreshBaseline := mergeRepositorySnapshot(freshBaseline, previous)
	if !mergedFreshBaseline.BaselineCountKnown || mergedFreshBaseline.BaselineCommitCount != 0 {
		t.Fatalf("fresh zero-commit baseline result was overwritten by cache: %+v", mergedFreshBaseline)
	}
}

func TestRepoCIReportsUnknownAndStaleSnapshots(t *testing.T) {
	if got := repoCI(repository{CIKnown: true}); got != "CI NOT VERIFIED" {
		t.Fatalf("unverified CI = %q", got)
	}
	if got := repoCI(repository{CIKnown: true, HasCI: true, CIFetchedAt: time.Now().Add(-allRefreshInterval - time.Minute), Runs: []run{{Status: "completed", Conclusion: "failure"}}}); got != "STALE FAIL" {
		t.Fatalf("stale CI = %q, want STALE FAIL", got)
	}
	if got := repoCI(repository{CIKnown: true, HasCI: false, CIFetchedAt: time.Now()}); got != "NO CI" {
		t.Fatalf("no workflow CI = %q, want NO CI", got)
	}
}

func TestRepositoryMetadataQuerySeparatesBoundedCIAndBaselineData(t *testing.T) {
	for _, want := range []string{"repositories(first:25", "history(first:1,since:$baseline)", "totalCount", "@include(if:$hasBaseline)"} {
		if !strings.Contains(repoQuery, want) {
			t.Fatalf("repository metadata query missing %q", want)
		}
	}
	if strings.Contains(repoQuery, "checkSuites(") || strings.Contains(repoQuery, "workflowRun {") {
		t.Fatal("repository metadata query must not load CI details")
	}
	ciQuery, err := buildRepositoryCISnapshotQuery([]repository{{FullName: "acme/api", NodeID: "gid-api"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"checkSuites(last:5)", "recentHistory: history(first:2)", "checkSuites(last:2)", "workflowRun { databaseId runNumber event url createdAt updatedAt displayTitle }"} {
		if !strings.Contains(ciQuery, want) {
			t.Fatalf("selective CI query missing %q", want)
		}
	}
}

func TestOverviewRefreshStartsOneSnapshotCommand(t *testing.T) {
	m := model{focus: 0, api: &apiClient{}, retryAt: map[string]time.Time{}, failures: map[string]int{}}
	cmds := m.refreshActiveTab(false)
	if len(cmds) != 1 || !m.busyRepos {
		t.Fatalf("Overview refresh must start one snapshot command: cmds=%d busy=%v", len(cmds), m.busyRepos)
	}
}

func TestOverviewRowsSortByLastPushNotCISeverity(t *testing.T) {
	now := time.Now().UTC()
	m := model{focus: 0, repos: []repository{
		{FullName: "acme/older", PushedAt: now.Add(-48 * time.Hour).Format(time.RFC3339), LatestWorkflowRunKnown: true, LatestWorkflowRun: run{Status: "completed", Conclusion: "failure"}},
		{FullName: "acme/newest", PushedAt: now.Add(-time.Hour).Format(time.RFC3339), LatestWorkflowRunKnown: true, LatestWorkflowRun: run{Status: "completed", Conclusion: "success"}},
		{FullName: "acme/unknown"},
	}}
	got := m.visibleRepos()
	if len(got) != 3 || got[0].FullName != "acme/newest" || got[1].FullName != "acme/older" || got[2].FullName != "acme/unknown" {
		gotNames := make([]string, 0, len(got))
		for _, repo := range got {
			gotNames = append(gotNames, repo.FullName)
		}
		t.Fatalf("Overview sort order = %v, want newest push, older push, missing timestamp", gotNames)
	}
}

func TestBaselineActivityUsesExplicitPushFallbackWithoutInventingCommitCounts(t *testing.T) {
	baseline := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	now := baseline.Add(2 * time.Hour)
	pushed := baseline.Add(30 * time.Minute)

	// A repository-level push after the mark is visible even when default-
	// branch history is unavailable; the commit count remains explicitly n/a.
	unavailable := repository{
		PushedAt:      pushed.Format(time.RFC3339),
		BaselineError: "history field unavailable",
	}
	if got := baselineActivityLabel(unavailable, baseline, false, now); got != "PUSH 1h ago" {
		t.Fatalf("push fallback = %q, want PUSH 1h ago", got)
	}
	if got := baselineCommitCountLabel(unavailable, baseline, false); got != "n/a" {
		t.Fatalf("unknown commit count = %q, want n/a", got)
	}

	// A successful zero count remains zero, while a non-default-branch push
	// still appears in the activity column.
	zero := repository{PushedAt: pushed.Format(time.RFC3339), BaselineCountKnown: true}
	if got := baselineActivityLabel(zero, baseline, false, now); got != "PUSH 1h ago" {
		t.Fatalf("zero-count push fallback = %q, want PUSH 1h ago", got)
	}
	if got := baselineCommitCountLabel(zero, baseline, false); got != "0" {
		t.Fatalf("known zero commit count = %q, want 0", got)
	}

	noActivity := repository{BaselineCountKnown: true}
	if got := baselineActivityLabel(noActivity, baseline, false, now); got != "NO ACTIVITY" {
		t.Fatalf("no activity label = %q, want NO ACTIVITY", got)
	}
	noDefault := repository{BaselineError: "no default branch"}
	if got := baselineActivityLabel(noDefault, baseline, false, now); got != "NO DEFAULT BRANCH" {
		t.Fatalf("no default branch label = %q, want NO DEFAULT BRANCH", got)
	}
}

func TestOverviewCountsDistinguishUnknownUnavailableAndStale(t *testing.T) {
	now := time.Now().UTC()
	if got := overviewCountLabel(0, false, time.Time{}, "", now); got != "-" {
		t.Fatalf("never-fetched count = %q, want -", got)
	}
	if got := overviewCountLabel(0, false, time.Time{}, "permission denied", now); got != "-" {
		t.Fatalf("unavailable count = %q, want -", got)
	}
	if got := overviewCountLabel(9, true, now.Add(-time.Hour), "temporary failure", now); got != "9" {
		t.Fatalf("failed refresh = %q, want retained 9", got)
	}
	if got := overviewCountLabel(0, true, now.Add(-time.Hour), "", now); got != "0" {
		t.Fatalf("stale known zero = %q, want retained 0", got)
	}
	if got := overviewCountLabel(9, true, now.Add(-24*time.Hour), "", now); got != "9" {
		t.Fatalf("stale known count = %q, want retained 9", got)
	}
	if got := overviewCountLabel(0, true, now, "", now); got != "0" {
		t.Fatalf("fresh known zero = %q, want 0", got)
	}
	if got := overviewWorkflowCountLabel(0, true, now, "", now, false); got != "-" {
		t.Fatalf("known zero workflow count = %q, want -", got)
	}
	if got := overviewWorkflowCountLabel(9, true, now, "temporary failure", now, false); got != "9" {
		t.Fatalf("failed refresh workflow count = %q, want retained 9", got)
	}
	if got := overviewWorkflowCountLabel(9, true, now, "", now, true); got != "-" {
		t.Fatalf("truncated workflow count = %q, want -", got)
	}
	if got := overviewWorkflowCountLabel(9, true, now.Add(-overviewCountDisplayStaleAfter-time.Minute), "", now, false); got != "-" {
		t.Fatalf("stale workflow count = %q, want -", got)
	}
}

func TestOverviewTotalsHidePartialSums(t *testing.T) {
	if got := overviewTotalLabel(9, 0); got != "9" {
		t.Fatalf("complete total = %q, want 9", got)
	}
	if got := overviewTotalLabel(0, 0); got != "0" {
		t.Fatalf("complete zero total = %q, want 0", got)
	}
	if got := overviewTotalLabel(9, 1); got != "-" {
		t.Fatalf("partial total = %q, want -", got)
	}
	if got := overviewTotalLabel(0, 1); got != "-" {
		t.Fatalf("unknown total = %q, want -", got)
	}
}

func TestOverviewCountsRemainAvailableAfterFailedOrStaleRefresh(t *testing.T) {
	now := time.Now().UTC()
	for _, age := range []time.Duration{time.Minute, 24 * time.Hour, 30 * 24 * time.Hour} {
		repo := repository{
			OverviewCountsKnown:     true,
			OverviewCountsFetchedAt: now.Add(-age),
			OverviewCountsError:     "temporary failure",
			OverviewPending:         true,
		}
		if !overviewCountsAvailable(&repo) {
			t.Fatalf("last successful counts aged %s should remain visible during a failed refresh", age)
		}
	}
	unknown := repository{OverviewPending: true, OverviewCountsError: "temporary failure"}
	if overviewCountsAvailable(&unknown) {
		t.Fatal("pending counts without a successful snapshot must remain unavailable")
	}
}

func TestOverviewSemanticColors(t *testing.T) {
	now := time.Now().UTC()
	colorOf := func(style lipgloss.Style) string { return fmt.Sprint(style.GetForeground()) }
	if got := colorOf(runningCountStyle); got != "#facc15" {
		t.Errorf("RUNNING color = %q, want amber #facc15", got)
	}
	if got := colorOf(queuedCountStyle); got != fmt.Sprint(purple) {
		t.Errorf("QUEUED color = %q, want purple %q", got, purple)
	}
	if got := colorOf(overviewWorkflowValueStyle("ERR", runningCountStyle)); got != fmt.Sprint(red) {
		t.Errorf("workflow error color = %q, want red %q", got, red)
	}
	if got := colorOf(overviewWorkflowValueStyle("?", runningCountStyle)); got != fmt.Sprint(muted) {
		t.Errorf("unknown workflow count color = %q, want muted %q", got, muted)
	}
	for _, tc := range []struct {
		age  time.Duration
		want string
	}{
		{30 * time.Minute, fmt.Sprint(green)},
		{30*time.Minute + time.Second, fmt.Sprint(red)},
		{7 * 24 * time.Hour, fmt.Sprint(red)},
		{7*24*time.Hour + time.Second, fmt.Sprint(muted)},
	} {
		if got := colorOf(repositoryPushAgeStyle(tc.age)); got != tc.want {
			t.Errorf("LAST PUSH age %s color = %q, want %q", tc.age, got, tc.want)
		}
	}
	publicIdle := repository{
		PushedAt:                  now.Add(-time.Hour).Format(time.RFC3339),
		RunningWorkflowCountKnown: true, QueuedWorkflowCountKnown: true,
	}
	if got := colorOf(overviewRepoNameStyle(&publicIdle, now)); got != fmt.Sprint(orange) {
		t.Errorf("stale idle public repository color = %q, want orange %q", got, orange)
	}
	privateIdle := publicIdle
	privateIdle.Private = true
	if got := colorOf(overviewRepoNameStyle(&privateIdle, now)); got != fmt.Sprint(muted) {
		t.Errorf("private repository color = %q, want gray %q", got, muted)
	}
	publicActive := publicIdle
	publicActive.RunningWorkflowCount = 1
	if got := colorOf(overviewRepoNameStyle(&publicActive, now)); got != fmt.Sprint(cyan) {
		t.Errorf("active public repository color = %q, want default %q", got, cyan)
	}
	if colorOf(overviewIssueStyle(0, true)) != fmt.Sprint(red) ||
		colorOf(overviewPRStyle(0, true)) != fmt.Sprint(red) {
		t.Error("zero ISSUES and PR must be red")
	}
	if colorOf(overviewPRStyle(2, true)) != fmt.Sprint(orange) {
		t.Error("positive PR count must be orange")
	}
	if colorOf(overviewBranchStyle(1, true)) != fmt.Sprint(green) ||
		colorOf(overviewBranchStyle(2, true)) != fmt.Sprint(red) {
		t.Error("BRANCH must be green at one and red above one")
	}
}

func TestOverviewRowsDoNotRenderAsteriskMarkers(t *testing.T) {
	now := time.Now().UTC()
	m := model{repos: []repository{{
		FullName: "acme/api", Name: "api", PushedAt: now.Add(-time.Hour).Format(time.RFC3339),
		OverviewCountsKnown: true, OverviewCountsFetchedAt: now.Add(-time.Hour), BranchesFetched: now.Add(-time.Hour),
		Issues: 0, PRs: 0, BranchN: 1,
		RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: now.Add(-time.Hour),
		QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: now.Add(-time.Hour),
		LatestWorkflowRunKnown: true, LatestWorkflowRunFetchedAt: now.Add(-time.Hour),
		LatestWorkflowRun: run{ID: 1, Status: "completed", Conclusion: "success", UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339)},
	}}}
	view := strings.Join(m.renderAttentionRows(120, 4), "\n")
	if strings.Contains(view, "*") {
		t.Fatalf("Overview contains asterisk freshness markers:\n%s", view)
	}
	if strings.Contains(view, "- RUNNING") || strings.Contains(view, "- QUEUED") {
		t.Errorf("zero workflow placeholder must be a gray dash only:\n%s", view)
	}
}

func TestOverviewSortsByLastPushAge(t *testing.T) {
	now := time.Now().UTC()
	m := model{focus: 0, repos: []repository{
		{FullName: "acme/healthy", Name: "healthy", PushedAt: now.Format(time.RFC3339),
			OverviewCountsKnown: true, OverviewCountsFetchedAt: now,
			RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: now,
			QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: now,
			LatestWorkflowRunKnown: true, LatestWorkflowRunFetchedAt: now,
			LatestWorkflowRun: run{ID: 1, Status: "completed", Conclusion: "success"}},
		{FullName: "acme/queued", Name: "queued", PushedAt: now.Add(-time.Hour).Format(time.RFC3339),
			RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: now, QueuedWorkflowCount: 2, QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: now},
		{FullName: "acme/running", Name: "running", PushedAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
			RunningWorkflowCount: 1, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: now, QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: now},
		{FullName: "acme/failed", Name: "failed", PushedAt: now.Add(-24 * time.Hour).Format(time.RFC3339),
			LatestWorkflowRunKnown: true, LatestWorkflowRunFetchedAt: now,
			LatestWorkflowRun: run{ID: 9, Status: "completed", Conclusion: "failure"}},
		{FullName: "acme/unknown", Name: "unknown", PushedAt: now.Add(-30 * time.Hour).Format(time.RFC3339)},
	}}
	rows := m.visibleRepos()
	want := []string{"healthy", "queued", "running", "failed", "unknown"}
	for i, name := range want {
		if rows[i].Name != name {
			t.Fatalf("Overview row %d = %q, want %q", i, rows[i].Name, name)
		}
	}
}

func TestRepositoryMonitorAnimatesMetricCellsDuringRefresh(t *testing.T) {
	now := time.Now()
	m := model{width: 120, height: 24, busyRepos: true, animationFrame: 0, repos: []repository{{
		FullName: "acme/api", Name: "api", PushedAt: now.Format(time.RFC3339),
		BranchN: 5, BranchesFetched: now.Add(-24 * time.Hour),
		OverviewCountsKnown: true, OverviewCountsFetchedAt: now.Add(-24 * time.Hour), Issues: 2, PRs: 3,
		RunningWorkflowCountKnown: true, RunningWorkflowCount: 1, RunningWorkflowFetchedAt: now,
		QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: now,
	}}}
	view := strings.Join(m.renderAttentionRows(120, 4), "\\n")
	for _, column := range []string{"RUNNING", "QUEUED", "BRANCHES", "ISSUES", "PRS"} {
		if !strings.Contains(view, column) {
			t.Fatalf("missing %s column: %s", column, view)
		}
	}
	if strings.Count(view, "|") < 5 {
		t.Fatalf("expected animated placeholders in all five metric columns during refresh: %s", view)
	}
}

func TestRepositoryMonitorOnlyRendersRequestedColumns(t *testing.T) {
	now := time.Now()
	repo := repository{
		FullName: "acme/payments", Name: "payments", URL: "https://github.com/acme/payments",
		PushedAt:             now.Add(-2 * time.Hour).Format(time.RFC3339),
		RunningWorkflowCount: 2, RunningWorkflowCountKnown: true, RunningWorkflowFetchedAt: now,
		QueuedWorkflowCount: 3, QueuedWorkflowCountKnown: true, QueuedWorkflowFetchedAt: now,
	}
	repo.BranchN = 5
	repo.BranchesFetched = now
	m := model{width: 120, height: 24, repos: []repository{repo}}
	view := m.overviewView()
	for _, want := range []string{"REPO", "PUSH AGE", "RUNNING", "QUEUED", "BRANCHES", "ISSUES", "PRS", "acme/payments", "2", "3", "5"} {
		if !strings.Contains(view, want) {
			t.Errorf("repository monitor missing %q: %s", want, view)
		}
	}
	for _, forbidden := range []string{"OPEN ISSUES", "OPEN PRS", "PULL REQUEST", "COMMITS", "CI QUEUE"} {
		if strings.Contains(view, forbidden) {
			t.Errorf("repository monitor still renders %q: %s", forbidden, view)
		}
	}
}

func TestRepositoryMonitorKeepsSingleViewRegardlessOfLegacyFocus(t *testing.T) {
	m := model{width: 120, height: 24, focus: 3, repos: []repository{{FullName: "acme/api"}}}
	view := m.viewContent()
	if !strings.Contains(view, "REPOSITORY MONITOR") || strings.Contains(view, "IN FLIGHT / WAITING") {
		t.Fatalf("legacy focus escaped the single monitor view: %s", view)
	}
}

func TestRepositorySortUsesNumericValuesAndKeepsUnknownLast(t *testing.T) {
	now := time.Now().UTC()
	repos := []repository{
		{FullName: "owner/unknown"},
		{FullName: "owner/three", Issues: 3, OverviewCountsKnown: true, OverviewCountsFetchedAt: now},
		{FullName: "owner/one", Issues: 1, OverviewCountsKnown: true, OverviewCountsFetchedAt: now},
	}
	sort.SliceStable(repos, func(i, j int) bool {
		return repositorySortLess(repos[i], repos[j], "issues", true)
	})
	if repos[0].FullName != "owner/three" || repos[1].FullName != "owner/one" || repos[2].FullName != "owner/unknown" {
		t.Fatalf("descending issue sort = %v, want 3, 1, unknown", []string{repos[0].FullName, repos[1].FullName, repos[2].FullName})
	}
	sort.SliceStable(repos, func(i, j int) bool {
		return repositorySortLess(repos[i], repos[j], "issues", false)
	})
	if repos[0].FullName != "owner/one" || repos[1].FullName != "owner/three" || repos[2].FullName != "owner/unknown" {
		t.Fatalf("ascending issue sort = %v, want 1, 3, unknown", []string{repos[0].FullName, repos[1].FullName, repos[2].FullName})
	}
}

func TestOverviewHeaderClickSortsAndTogglesDirection(t *testing.T) {
	now := time.Now().UTC()
	m := model{
		width: 100, height: 24, focus: 0,
		repos: []repository{
			{FullName: "owner/one", Name: "one", Issues: 1, OverviewCountsKnown: true, OverviewCountsFetchedAt: now},
			{FullName: "owner/three", Name: "three", Issues: 3, OverviewCountsKnown: true, OverviewCountsFetchedAt: now},
		},
		cursor: 0,
	}
	selected := m.selectedRepo().FullName
	headerY := lipgloss.Height(m.renderHeader(m.width)) + 1
	if !m.handleOverviewHeaderClick(1, headerY) {
		t.Fatal("clicking the Repository header was not handled")
	}
	if m.overviewSortKey != "repo" || m.overviewSortDescending {
		t.Fatalf("first Repository sort = %q descending=%v, want ascending", m.overviewSortKey, m.overviewSortDescending)
	}
	if got := m.selectedRepo().FullName; got != selected {
		t.Fatalf("selected repository changed after sorting: got %q, want %q", got, selected)
	}
	if !m.handleOverviewHeaderClick(1, headerY) || !m.overviewSortDescending {
		t.Fatal("second click on the same header did not toggle descending order")
	}
	if m.View().MouseMode != tea.MouseModeNone {
		t.Fatal("mouse reporting must remain disabled so the terminal can handle native text selection")
	}
}

func TestCopyUsesSelectedRepositoryAfterOverviewSort(t *testing.T) {
	now := time.Now().UTC()
	repos := []repository{
		{FullName: "acme/alpha", URL: "https://github.com/acme/alpha", PushedAt: now.Add(-time.Hour).Format(time.RFC3339), Issues: 5},
		{FullName: "acme/bravo", URL: "https://github.com/acme/bravo", PushedAt: now.Add(-2 * time.Hour).Format(time.RFC3339), Issues: 20},
		{FullName: "acme/charlie", URL: "https://github.com/acme/charlie", PushedAt: now.Add(-8 * 24 * time.Hour).Format(time.RFC3339), Issues: 100},
	}
	m := model{focus: 0, cursor: 0, repos: repos}
	if got := m.selectedRepo(); got == nil || got.FullName != "acme/alpha" {
		t.Fatalf("selected repository before sorting = %v, want acme/alpha", got)
	}
	m.sortOverviewColumn("issues")
	if got := m.selectedRepo(); got == nil || got.FullName != "acme/alpha" {
		t.Fatalf("selection changed after sorting: got %v, want acme/alpha", got)
	}
	var copied string
	m.clipboardCopy = func(value string) error { copied = value; return nil }
	m.copySelectedRepository()
	if copied != "https://github.com/acme/alpha" || !strings.Contains(m.copyNotice, "acme/alpha") {
		t.Fatalf("copied wrong repository after sorting: copied=%q notice=%q", copied, m.copyNotice)
	}
}
