package main

import (
	"strings"
	"testing"
	"time"
)

func TestOverviewCountsRecentQueuedRunsButNotStaleCheckSuites(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 0, 0, 0, time.FixedZone("UTC+4", 4*60*60))
	recent := run{Status: "queued", CreatedAt: now.Add(-3 * time.Minute).Format(time.RFC3339)}
	stale := run{Status: "queued", CreatedAt: now.Add(-45 * time.Minute).Format(time.RFC3339)}

	if !isCurrentQueued(recent, now) {
		t.Fatal("recent queued workflow should count as waiting")
	}
	if isCurrentQueued(stale, now) {
		t.Fatal("stale queued check suite must not count as current waiting")
	}
	staleForState := run{Status: "queued", CreatedAt: time.Now().Add(-45 * time.Minute).Format(time.RFC3339)}
	recentForState := run{Status: "queued", CreatedAt: time.Now().Add(-3 * time.Minute).Format(time.RFC3339)}
	if got := repoCIState(repository{CIKnown: true, Runs: []run{staleForState}}); got != "STALE QUEUED" {
		t.Fatalf("stale queue state = %q, want STALE QUEUED", got)
	}
	if got := repoCIState(repository{CIKnown: true, Runs: []run{recentForState}}); got != "1 WAITING" {
		t.Fatalf("current queue state = %q, want 1 WAITING", got)
	}
	model := model{repos: []repository{{Runs: []run{recentForState, staleForState}}}}
	if got := model.queuedCI(); got != 1 {
		t.Fatalf("Overview queued total = %d, want 1 current queued workflow", got)
	}
}

func TestOverviewGraphQLUsesBoundedAllBranchHistoryAndRealWorkflowRuns(t *testing.T) {
	for _, want := range []string{
		`refs(refPrefix:"refs/heads/", first:20)`,
		"history(first:50,since:$baseline)",
		"workflowRun { databaseId runNumber event url }",
		"app { name slug }",
	} {
		if !strings.Contains(repoQuery, want) {
			t.Errorf("repository GraphQL query missing %q", want)
		}
	}
	if !strings.Contains(repoQuery, "refs(refPrefix:\"refs/heads/\", first:20)") {
		t.Fatal("repository GraphQL query does not load branch refs for commit counting")
	}
}
