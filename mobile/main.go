package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type repo struct {
	Name     string    `json:"name"`
	FullName string    `json:"full_name"`
	PushedAt time.Time `json:"pushed_at"`
	Archived bool      `json:"archived"`
}
type branch struct {
	Name string `json:"name"`
}
type issue struct {
	PullRequest *json.RawMessage `json:"pull_request"`
}
type run struct {
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	RunAttempt int    `json:"run_attempt"`
}
type job struct {
	Status string `json:"status"`
}
type sample struct {
	At    time.Time `json:"at"`
	Count int       `json:"count"`
}
type state map[string][]sample

func gh(args ...string) ([]byte, error) {
	cmd := exec.Command("gh", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func api(path string, dst any) error {
	b, err := gh("api", "--paginate", path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	switch v := dst.(type) {
	case *[]repo:
		var all []repo
		for {
			var page []repo
			if err := dec.Decode(&page); err != nil {
				if err == io.EOF {
					break
				}
				return err
			}
			all = append(all, page...)
		}
		*v = all
	case *[]branch:
		var all []branch
		for {
			var page []branch
			if err := dec.Decode(&page); err != nil {
				if err == io.EOF {
					break
				}
				return err
			}
			all = append(all, page...)
		}
		*v = all
	case *[]issue:
		var all []issue
		for {
			var page []issue
			if err := dec.Decode(&page); err != nil {
				if err == io.EOF {
					break
				}
				return err
			}
			all = append(all, page...)
		}
		*v = all
	default:
		return json.Unmarshal(b, dst)
	}
	return nil
}

func loadState() state {
	s := state{}
	home, err := os.UserHomeDir()
	if err != nil {
		return s
	}
	b, err := os.ReadFile(filepath.Join(home, ".local/share/ghfleet-mobile/state.json"))
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func saveState(s state) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".local/share/ghfleet-mobile")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "state.tmp")
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "state.json"))
}

func shortAge(t time.Time) string {
	if t.IsZero() {
		return "?"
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

func fit(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

func collect(r repo, old state, now time.Time) (string, error) {
	var branches []branch
	if err := api("repos/"+r.FullName+"/branches?per_page=100", &branches); err != nil {
		return "", err
	}
	count := len(branches)
	samples := old[r.FullName]
	cut := now.Add(-2 * time.Hour)
	var baseline *sample
	for i := range samples {
		if !samples[i].At.After(cut) && (baseline == nil || samples[i].At.After(baseline.At)) {
			baseline = &samples[i]
		}
	}
	change := "—"
	if baseline != nil {
		change = fmt.Sprintf("%+d", count-baseline.Count)
	}
	old[r.FullName] = append(samples, sample{At: now, Count: count})
	if len(old[r.FullName]) > 24 {
		old[r.FullName] = old[r.FullName][len(old[r.FullName])-24:]
	}

	var issues []issue
	if err := api("repos/"+r.FullName+"/issues?state=open&per_page=100", &issues); err != nil {
		return "", err
	}
	issueCount := 0
	for _, item := range issues {
		if item.PullRequest == nil {
			issueCount++
		}
	}
	var prs []issue
	if err := api("repos/"+r.FullName+"/pulls?state=open&per_page=100", &prs); err != nil {
		return "", err
	}

	var runs struct {
		WorkflowRuns []run `json:"workflow_runs"`
	}
	b, err := gh("api", "repos/"+r.FullName+"/actions/runs?per_page=100")
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(b, &runs); err != nil {
		return "", err
	}
	running, queued := 0, 0
	for _, workflow := range runs.WorkflowRuns {
		if workflow.Status != "in_progress" && workflow.Status != "queued" && workflow.Status != "waiting" && workflow.Status != "requested" {
			continue
		}
		var jobs struct {
			Jobs []job `json:"jobs"`
		}
		attempt := workflow.RunAttempt
		if attempt < 1 {
			attempt = 1
		}
		jb, err := gh("api", fmt.Sprintf("repos/%s/actions/runs/%d/attempts/%d/jobs?per_page=100", r.FullName, workflow.ID, attempt))
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(jb, &jobs); err != nil {
			return "", err
		}
		for _, item := range jobs.Jobs {
			if item.Status == "in_progress" {
				running++
			}
			if item.Status == "queued" || item.Status == "waiting" {
				queued++
			}
		}
	}
	return fmt.Sprintf("%s | %s | %d/%d | %d (%s) | %d | %d", fit(r.Name, 22), shortAge(r.PushedAt), running, queued, count, change, issueCount, len(prs)), nil
}

func main() {
	all := flag.Bool("all", false, "include repositories with no recent push")
	flag.Bool("refresh", false, "force live refresh (default)")
	flag.Parse()

	if _, err := exec.LookPath("gh"); err != nil {
		fmt.Fprintln(os.Stderr, "Install GitHub CLI first: pkg install gh")
		os.Exit(1)
	}
	var repos []repo
	if err := api("user/repos?affiliation=owner,collaborator,organization_member&sort=pushed&direction=desc&per_page=100", &repos); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	now := time.Now()
	old := loadState()
	sort.Slice(repos, func(i, j int) bool {
		return repos[i].PushedAt.After(repos[j].PushedAt)
	})
	fmt.Println("Repo | Push | CI R/Q | Br ±2h | I | PR")
	fmt.Println("---------------------------------------")
	for _, r := range repos {
		if r.Archived {
			continue
		}
		if !*all && now.Sub(r.PushedAt) > 7*24*time.Hour {
			continue
		}
		line, err := collect(r, old, now)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", r.FullName, err)
			fmt.Printf("%s | %s | ?/? | ? | ? | ?\n", fit(r.Name, 22), shortAge(r.PushedAt))
			continue
		}
		fmt.Println(line)
	}
	if err := saveState(old); err != nil {
		fmt.Fprintln(os.Stderr, "warning: cannot save branch history:", err)
	}
}
