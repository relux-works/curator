package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

type fixture map[string]string

func goodFixture(t *testing.T, rose bool) (fixture, map[string]policy) {
	t.Helper()
	p, err := readPolicies("../../.github/workflows", rose)
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{}
	for i, w := range workflows {
		id := i + 1
		run := map[string]any{"id": id, "run_attempt": 2, "path": ".github/workflows/" + w, "event": "push", "head_sha": sha, "head_branch": "main", "status": "completed", "conclusion": "success"}
		f.put(runPath(w), map[string]any{"total_count": 1, "workflow_runs": []any{run}})
		var jobs []map[string]any
		for name := range p[w].required {
			jobs = append(jobs, map[string]any{"run_id": id, "head_sha": sha, "name": name, "status": "completed", "conclusion": "success"})
		}
		if w == "ci.yml" {
			for _, name := range []string{"candidate-conformance", "Windows snapshot sharing comparison", "Executable cleanup controls ()"} {
				jobs = append(jobs, map[string]any{"run_id": id, "head_sha": sha, "name": name, "status": "completed", "conclusion": "skipped"})
			}
			if !rose {
				jobs = append(jobs, map[string]any{"run_id": id, "head_sha": sha, "name": "Test (rose-air)", "status": "completed", "conclusion": "skipped"})
			}
		}
		f.put(jobPath(id), map[string]any{"total_count": len(jobs), "jobs": jobs})
	}
	return f, p
}
func runPath(w string) string {
	return root + "workflows/" + w + "/runs?event=push&branch=main&head_sha=" + sha + "&per_page=2"
}
func jobPath(id int) string {
	return fmt.Sprintf("%sruns/%d/attempts/2/jobs?per_page=100&page=1", root, id)
}
func (f fixture) put(path string, value any) {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	f[path] = string(b)
}
func (f fixture) get(path string, dst any) error {
	s, ok := f[path]
	if !ok {
		return fmt.Errorf("unavailable endpoint: %s", path)
	}
	return json.Unmarshal([]byte(s), dst)
}

// Derive the full workflow inventory from source, then check independent
// representatives of each matrix shape and each mandatory workflow.
func TestTaggedWorkflowInventory(t *testing.T) {
	f, p := goodFixture(t, true)
	for w, names := range map[string][]string{
		"ci.yml":                          {"Go 1.27.1 driver (windows-latest)", "Envprofile race (macos-latest, shard 8)", "Unix tests (macos-latest, shard 4)", "Test (rose-air)", "Race (ubuntu-latest)", "Lint"},
		"cold-repository.yml":             {"Cold repository install (hosted)", "Cold repository install (target-linux)"},
		"linux-build-cache.yml":           {"Linux unprivileged process sweep"},
		"post-landing-mutation-tests.yml": {"macOS cmd/curator deferred race tests"},
	} {
		for _, name := range names {
			if !p[w].required[name] {
				t.Errorf("%s missing %s", w, name)
			}
		}
	}
	if err := verify(f.get, sha, p); err != nil {
		t.Fatal(err)
	}
}

// The release decision refuses incomplete or mixed evidence even under a
// green workflow summary; only explicitly disabled diagnostics may skip.
func TestReleaseDecision(t *testing.T) {
	w := "post-landing-mutation-tests.yml"
	for _, tc := range []struct{ name, path, from, to, want string }{
		{"green", "", "", "", ""},
		{"red", runPath(w), `"success"`, `"failure"`, "successful exact-commit"},
		{"yellow", runPath(w), `"completed"`, `"queued"`, "successful exact-commit"},
		{"wrong-sha", runPath(w), sha, strings.Repeat("b", 40), "successful exact-commit"},
		{"wrong-event", runPath(w), `"push"`, `"pull_request"`, "successful exact-commit"},
		{"wrong-branch", runPath(w), `"main"`, `"gate/snapshot"`, "successful exact-commit"},
		{"wrong-workflow", runPath(w), w, "ci.yml", "successful exact-commit"},
		{"duplicate-runs", runPath(w), `"total_count":1`, `"total_count":2`, "one unambiguous"},
		{"missing-run", runPath(w), "", "", "unavailable endpoint"},
		{"unknown-result", jobPath(4), `"success"`, `"neutral"`, "unqualified job"},
		{"required-skip", jobPath(4), `"success"`, `"skipped"`, "unqualified job"},
		{"partial-job", jobPath(4), `"completed"`, `"in_progress"`, "unqualified job"},
		{"missing-json-field", jobPath(4), `"status"`, `"other"`, "unqualified job"},
		{"wrong-job-sha", jobPath(4), sha, strings.Repeat("b", 40), "unqualified job"},
		{"wrong-job-run", jobPath(4), `"run_id":4`, `"run_id":99`, "unqualified job"},
		{"short-page", jobPath(4), `"total_count":1`, `"total_count":2`, "truncated job inventory"},
		{"duplicate-matrix", jobPath(2), "target-linux", "hosted", "unqualified job"},
		{"unknown-job", jobPath(4), "macOS cmd/curator deferred race tests", "another job", "unqualified job"},
		{"malformed", jobPath(4), "{", "!", "invalid character"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, p := goodFixture(t, false)
			if tc.path != "" {
				if tc.from == "" {
					delete(f, tc.path)
				} else {
					orig := f[tc.path]
					f[tc.path] = strings.Replace(orig, tc.from, tc.to, 1)
					if orig == f[tc.path] {
						t.Fatal("fixture plant did not apply")
					}
				}
			}
			err := verify(f.get, sha, p)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// Even internally consistent counts cannot conceal a missing matrix shard;
// a later attempt also cannot inherit an old attempt's green snapshot.
func TestMissingShardAndChangedAttempt(t *testing.T) {
	f, p := goodFixture(t, false)
	if err := verify(f.get, sha, p); err != nil {
		t.Fatal(err)
	}
	var page struct {
		Count int `json:"total_count"`
		Jobs  []result
	}
	if err := f.get(jobPath(2), &page); err != nil {
		t.Fatal(err)
	}
	page.Jobs = page.Jobs[:1]
	page.Count = 1
	f.put(jobPath(2), page)
	if err := verify(f.get, sha, p); err == nil || !strings.Contains(err.Error(), "missing required job") {
		t.Fatalf("missing shard: %v", err)
	}
	f, p = goodFixture(t, false)
	reads := 0
	get := func(path string, dst any) error {
		if path == runPath(workflows[0]) {
			reads++
			if reads == 2 {
				f[path] = strings.Replace(f[path], `"run_attempt":2`, `"run_attempt":3`, 1)
			}
		}
		return f.get(path, dst)
	}
	if err := verify(get, sha, p); err == nil || !strings.Contains(err.Error(), "changed during qualification") {
		t.Fatalf("changed attempt: %v", err)
	}
}

// An optional lane that becomes a main-push lane cannot retain a skip exemption.
func TestOptionalJobRequiresMatchingCondition(t *testing.T) {
	for _, id := range []string{"candidate-conformance", "snapshot-sharing-comparison", "native-executable-cleanup", "test-self-hosted"} {
		if optionalOnMain(id, "", false) || optionalOnMain(id, "github.event_name == 'push'", false) {
			t.Fatalf("main job %s still optional", id)
		}
	}
}

// A recognized workflow name must identify source bytes within the tagged
// directory. Even a link to otherwise valid source cannot define its jobs.
func TestReleasePolicyRequiresRegularWorkflow(t *testing.T) {
	fixture := t.TempDir()
	body := []byte("on: {push: {branches: [main]}}\njobs: {check: {name: Check}}\n")
	for _, name := range workflows {
		if err := os.WriteFile(filepath.Join(fixture, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := readPolicies(fixture, false); err != nil {
		t.Fatalf("regular workflow control: %v", err)
	}
	path := filepath.Join(fixture, "ci.yml")
	source := filepath.Join(t.TempDir(), "otherwise-valid.yml")
	if err := os.WriteFile(source, body, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, path); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// Native test users without link privileges still cover non-regular input.
		if err = os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := readPolicies(fixture, false); err == nil || !strings.Contains(err.Error(), "ci.yml is not a regular file") {
		t.Fatalf("unconfined policy input: %v", err)
	}
}
