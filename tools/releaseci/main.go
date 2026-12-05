package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

const repo = "relux-works/curator"
const root = "/repos/" + repo + "/actions/"

type run struct {
	ID                              int64
	Attempt                         int `json:"run_attempt"`
	Path, Event, Status, Conclusion string
	SHA                             string `json:"head_sha"`
	Branch                          string `json:"head_branch"`
}
type result struct {
	Name, Status, Conclusion string
	RunID                    int64  `json:"run_id"`
	SHA                      string `json:"head_sha"`
}
type readAPI func(string, any) error

func readRun(get readAPI, workflow, sha string) (run, error) {
	var data struct {
		Count *int  `json:"total_count"`
		Runs  []run `json:"workflow_runs"`
	}
	path := root + "workflows/" + workflow + "/runs?event=push&branch=main&head_sha=" + sha + "&per_page=2"
	if err := get(path, &data); err != nil {
		return run{}, err
	}
	if data.Count == nil || *data.Count != 1 || len(data.Runs) != 1 {
		return run{}, fmt.Errorf("need one unambiguous main push")
	}
	r := data.Runs[0]
	if r.ID <= 0 || r.Attempt < 1 || r.SHA != sha || r.Branch != "main" || r.Event != "push" || r.Path != ".github/workflows/"+workflow || r.Status != "completed" || r.Conclusion != "success" {
		return run{}, fmt.Errorf("run %d is not a successful exact-commit main push (%s/%s)", r.ID, r.Status, r.Conclusion)
	}
	return r, nil
}

func checkJobs(get readAPI, r run, p policy) error {
	seen := map[string]bool{}
	total := -1
	for page := 1; ; page++ {
		var data struct {
			Count *int `json:"total_count"`
			Jobs  []result
		}
		path := fmt.Sprintf("%sruns/%d/attempts/%d/jobs?per_page=100&page=%d", root, r.ID, r.Attempt, page)
		if err := get(path, &data); err != nil {
			return err
		}
		if data.Count == nil || *data.Count < 1 || (total != -1 && total != *data.Count) || len(data.Jobs) == 0 {
			return fmt.Errorf("incomplete job inventory")
		}
		total = *data.Count
		for _, j := range data.Jobs {
			accepted := j.Conclusion == "success" || (p.optional[j.Name] && j.Conclusion == "skipped")
			if seen[j.Name] || (!p.required[j.Name] && !p.optional[j.Name]) || j.SHA != r.SHA || j.RunID != r.ID || j.Status != "completed" || !accepted {
				return fmt.Errorf("unqualified job %q (%s/%s)", j.Name, j.Status, j.Conclusion)
			}
			seen[j.Name] = true
		}
		if len(seen) == total {
			break
		}
		if len(seen) > total || len(data.Jobs) != 100 {
			return fmt.Errorf("truncated job inventory")
		}
	}
	for name := range p.required {
		if !seen[name] {
			return fmt.Errorf("missing required job %q", name)
		}
	}
	return nil
}

func verify(get readAPI, sha string, policies map[string]policy) error {
	if !regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(sha) {
		return fmt.Errorf("expected a full peeled commit SHA")
	}
	runs := map[string]run{}
	for _, w := range workflows {
		r, err := readRun(get, w, sha)
		if err == nil {
			err = checkJobs(get, r, policies[w])
		}
		if err != nil {
			return fmt.Errorf("%s: %w", w, err)
		}
		runs[w] = r
	}
	// Detect a rerun or changed conclusion while collecting the other lanes.
	for _, w := range workflows {
		current, err := readRun(get, w, sha)
		if err != nil {
			return fmt.Errorf("%s: %w", w, err)
		}
		if current != runs[w] {
			return fmt.Errorf("%s: run changed during qualification", w)
		}
	}
	return nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: releaseci PEELED_COMMIT_SHA")
		os.Exit(2)
	}
	policies, err := readPolicies(".github/workflows", strings.EqualFold(os.Getenv("ROSE_AIR_RUNNER"), "true"))
	if err == nil {
		err = verify(func(path string, value any) error {
			body, err := exec.Command("gh", "api", "--hostname", "github.com", path).Output() // #nosec G204 G702 -- one argv endpoint under the fixed repository, built from validated SHA, workflow allowlist and numeric run/attempt/page; no shell.
			if err != nil {
				return fmt.Errorf("GitHub API read: %w", err)
			}
			return json.Unmarshal(body, value)
		}, os.Args[1], policies)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release CI gate:", err)
		os.Exit(1)
	}
	fmt.Println("All required main-push jobs passed for", os.Args[1])
}
