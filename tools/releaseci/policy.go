// Command releaseci verifies main-push evidence for the peeled release tag.
package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

var workflows = []string{"ci.yml", "cold-repository.yml", "linux-build-cache.yml", "post-landing-mutation-tests.yml"}
var matrixVar = regexp.MustCompile(`\$\{\{ matrix\.([A-Za-z0-9_]+) \}\}`)

type job struct {
	If       string
	Name     string
	Strategy struct{ Matrix map[string]yaml.Node }
}

// Expand only the matrix forms present in the protected workflows. New
// expression syntax must be reviewed rather than guessed by the release gate.
func (j job) names() ([]string, error) {
	matrix := j.Strategy.Matrix
	rows := []map[string]string{{}}
	if inc, ok := matrix["include"]; ok {
		if len(matrix) != 1 {
			return nil, fmt.Errorf("unsupported mixed inclusion matrix")
		}
		rows = nil
		if err := inc.Decode(&rows); err != nil {
			return nil, err
		}
	} else {
		for axis, values := range matrix {
			if axis == "exclude" {
				return nil, fmt.Errorf("unsupported exclusion matrix")
			}
			var choices []string
			if err := values.Decode(&choices); err != nil {
				return nil, err
			}
			var next []map[string]string
			for _, row := range rows {
				for _, choice := range choices {
					copyRow := make(map[string]string, len(row)+1)
					for k, v := range row {
						copyRow[k] = v
					}
					copyRow[axis] = choice
					next = append(next, copyRow)
				}
			}
			rows = next
		}
	}
	var names []string
	for _, row := range rows {
		name := matrixVar.ReplaceAllStringFunc(j.Name, func(expr string) string {
			if v, ok := row[matrixVar.FindStringSubmatch(expr)[1]]; ok {
				return v
			}
			return expr
		})
		if name == "" || strings.Contains(name, "${{") || slices.Contains(names, name) {
			return nil, fmt.Errorf("ambiguous job name %q", name)
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("empty job matrix")
	}
	return names, nil
}

type policy struct{ required, optional map[string]bool }

// A familiar ID is not a permanent skip exemption: if its trigger changes,
// require success until the new policy is reviewed.
func optionalOnMain(id, condition string, rose bool) bool {
	actual := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(condition, "${{"), "}}"))
	actual = strings.Join(strings.Fields(actual), " ")
	switch id {
	case "candidate-conformance":
		return actual == "github.event_name == 'workflow_dispatch' && (inputs.candidate_ref != '' || inputs.candidate_root != '')"
	case "snapshot-sharing-comparison", "native-executable-cleanup":
		return actual == "github.event_name == 'workflow_dispatch' && inputs.fixture_isolation_diagnostics"
	case "test-self-hosted":
		return !rose && actual == "vars.ROSE_AIR_RUNNER == 'true' && github.event_name == 'push' && github.ref == 'refs/heads/main'"
	}
	return false
}

func readPolicies(dir string, rose bool) (map[string]policy, error) {
	workflowDir, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = workflowDir.Close() }()
	files, err := fs.ReadDir(workflowDir.FS(), ".")
	if err != nil {
		return nil, err
	}
	out := map[string]policy{}
	for _, f := range files {
		base := f.Name()
		if base == "release.yml" || (filepath.Ext(base) != ".yml" && filepath.Ext(base) != ".yaml") {
			continue
		}
		if !slices.Contains(workflows, base) {
			return nil, fmt.Errorf("unclassified release workflow %s", base)
		}
		if !f.Type().IsRegular() {
			return nil, fmt.Errorf("workflow %s is not a regular file", base)
		}
		data, err := workflowDir.ReadFile(base)
		if err != nil {
			return nil, err
		}
		var wf struct {
			On   map[string]struct{ Branches []string }
			Jobs map[string]job
		}
		if err := yaml.Unmarshal(data, &wf); err != nil {
			return nil, err
		}
		if !slices.Contains(wf.On["push"].Branches, "main") || len(wf.Jobs) == 0 {
			return nil, fmt.Errorf("%s has no main push inventory", base)
		}
		p := policy{map[string]bool{}, map[string]bool{}}
		for id, j := range wf.Jobs {
			if j.Name == "" {
				j.Name = id
			}
			names, err := j.names()
			if err != nil {
				return nil, fmt.Errorf("%s/%s: %w", base, id, err)
			}
			list := p.required
			if base == "ci.yml" && optionalOnMain(id, j.If, rose) {
				list = p.optional
				// Actions may leave an unexpanded or empty matrix label when
				// a job condition prevents matrix expansion.
				list[id], list[j.Name], list[matrixVar.ReplaceAllString(j.Name, "")] = true, true, true
			}
			for _, name := range names {
				if p.required[name] {
					return nil, fmt.Errorf("duplicate job %q", name)
				}
				list[name] = true
			}
		}
		for name := range p.required {
			if p.optional[name] {
				return nil, fmt.Errorf("overlapping optional name %q", name)
			}
		}
		out[base] = p
	}
	if len(out) != len(workflows) {
		return nil, fmt.Errorf("missing required workflow")
	}
	return out, nil
}
