package skillcheck

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/relux-works/curator/internal/gitops"
	"github.com/relux-works/curator/internal/identity"
	"github.com/relux-works/curator/internal/skillspec"
)

func probeDependencies(ctx context.Context, requirements map[string]skillspec.Requirement, transport http.RoundTripper) []Issue {
	names := make([]string, 0, len(requirements))
	for name := range requirements {
		names = append(names, name)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	var issues []Issue
	for _, name := range names {
		raw := requirements[name].Git
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || seen[raw] {
			continue
		}
		seen[raw] = true
		if issue := probeDependency(ctx, u, transport); issue != nil {
			issue.Path = "dependencies.skills." + name + ".git"
			issues = append(issues, *issue)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return issues
}

func probeDependency(parent context.Context, repository *url.URL, transport http.RoundTripper) *Issue {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	discovery := *repository
	discovery.Path = strings.TrimRight(discovery.Path, "/") + "/info/refs"
	discovery.RawQuery = "service=git-upload-pack"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discovery.String(), nil)
	if err != nil {
		return &Issue{Severity: "error", Code: "skill.dependency_url_invalid", Message: "invalid Git discovery endpoint"}
	}
	// A single HTTP exchange: no redirect, credential lookup, or response-body consumption.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return &Issue{Severity: "warning", Code: "skill.dependency_unreachable", Message: "anonymous Git discovery failed"}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		msg := "Git discovery redirected; check the declared repository URL"
		if target := redirectSpelling(repository, &discovery, resp.Header.Get("Location")); target != "" {
			msg += "; use " + target
		}
		return &Issue{Severity: "error", Code: "skill.dependency_redirect", Message: msg}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &Issue{Severity: "warning", Code: "skill.dependency_unreachable", Message: fmt.Sprintf("anonymous Git discovery returned HTTP %d", resp.StatusCode)}
	}
	return nil
}

// Only suggest a spelling of the original repository. A redirect can contain
// secrets, an unrelated destination, or untrusted text; none belongs in a diagnostic.
func redirectSpelling(repository, discovery *url.URL, location string) string {
	if location == "" {
		return ""
	}
	target, err := discovery.Parse(location)
	if err != nil || target.User != nil || target.Scheme != repository.Scheme || !strings.EqualFold(target.Host, repository.Host) ||
		target.Fragment != "" || target.RawPath != "" || target.RawQuery != "" && target.RawQuery != discovery.RawQuery {
		return ""
	}
	target.Path = strings.TrimSuffix(target.Path, "/info/refs")
	target.RawQuery, target.ForceQuery = "", false
	candidate := target.String()
	if gitops.ValidateFetchEndpoint(candidate) != nil || identity.Canonical(candidate) != identity.Canonical(repository.String()) {
		return ""
	}
	return candidate
}
