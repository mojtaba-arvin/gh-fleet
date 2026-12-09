package main

import (
	"testing"
	"time"
)

func TestVisibleReposShowsOnlyLastSevenDays(t *testing.T) {
	now := time.Now()
	m := model{repos: []repository{
		{FullName: "acme/recent", Name: "recent", PushedAt: now.Add(-6 * 24 * time.Hour).UTC().Format(time.RFC3339)},
		{FullName: "acme/boundary", Name: "boundary", PushedAt: now.Add(-7*24*time.Hour + time.Minute).UTC().Format(time.RFC3339)},
		{FullName: "acme/old", Name: "old", PushedAt: now.Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339)},
		{FullName: "acme/unknown", Name: "unknown"},
	}}
	got := m.overviewVisibleRepos()
	if len(got) != 2 {
		t.Fatalf("visible repositories=%d, want 2 (last seven days only)", len(got))
	}
	for _, repo := range got {
		if repo.Name == "old" || repo.Name == "unknown" {
			t.Fatalf("out-of-window repository %q was visible", repo.FullName)
		}
	}
}

func TestOverviewWorkflowCountRemainsVisibleAcrossAdaptivePolling(t *testing.T) {
	now := time.Now()
	fetched := now.Add(-20 * time.Minute)
	if got := overviewWorkflowCountLabel(4, true, fetched, "", now, false); got != "4" {
		t.Fatalf("cached count within adaptive refresh window = %q, want 4", got)
	}
	stale := now.Add(-3 * time.Hour)
	if got := overviewWorkflowCountLabel(4, true, stale, "", now, false); got != "-" {
		t.Fatalf("count older than display freshness window = %q, want -", got)
	}
}

func TestOverviewActionsSkipsRepositoriesOlderThanSevenDays(t *testing.T) {
	now := time.Now()
	repo := repository{
		FullName: "acme/old", CIKnown: true, HasCI: true, WorkflowCount: 1,
		ActionsCountVersion: 1,
		PushedAt:            now.Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339),
	}
	if shouldRefreshOverviewActions(repo, now) {
		t.Fatal("repository older than seven days must not trigger Actions API requests")
	}
}

func TestOverviewWorkflowCountsUsePlainNumbersOrMutedDash(t *testing.T) {
	now := time.Now()
	fetched := now.Add(-time.Minute)
	cases := []struct {
		name    string
		value   int
		known   bool
		fetched time.Time
		err     string
		lower   bool
		want    string
	}{
		{name: "exact zero", known: true, fetched: fetched, want: "-"},
		{name: "exact positive", value: 3, known: true, fetched: fetched, want: "3"},
		{name: "partial zero", known: true, fetched: fetched, lower: true, want: "-"},
		{name: "partial positive", value: 3, known: true, fetched: fetched, lower: true, want: "3"},
		{name: "unknown", want: "-"},
		{name: "error", known: true, fetched: fetched, err: "forbidden", want: "-"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := overviewWorkflowCountLabel(tc.value, tc.known, tc.fetched, tc.err, now, tc.lower)
			if got != tc.want {
				t.Fatalf("label=%q, want %q", got, tc.want)
			}
		})
	}
}
