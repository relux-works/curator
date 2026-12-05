package skillcheck

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func dependencySkill(t *testing.T, urls map[string]string) string {
	t.Helper()
	root := t.TempDir()
	writeSkillFile(t, root, "SKILL.md", "---\nname: consumer\ndescription: test\n---\n")
	skills := map[string]any{}
	for name, raw := range urls {
		skills[name] = map[string]any{"git": raw, "mode": "context", "ref": map[string]string{"kind": "tag", "value": "v1"}}
	}
	writeSkillFile(t, root, "agent-skill.json", marshal(t, map[string]any{"schema_version": 4,
		"capabilities": map[string]any{}, "dependencies": map[string]any{"skills": skills}}))
	return root
}

// The author checker agrees with dependency fetch admission; local sources and SSH labels remain valid.
func TestDependencySourceAdmission(t *testing.T) {
	for _, tc := range []struct {
		url    string
		reject bool
	}{
		{"https://example.test/team/kit", false}, {"ssh://git@example.test/team/kit.git", false},
		{"git@example.test:team/kit.git", false}, {"../kit", false}, {"file:///tmp/kit", false},
		{"https://example.test:443/team/kit", true}, {"https://example.test/team/kit?q", true},
		{"https://example.test/team/kit#fragment", true}, {"https://example.test/team/kit?", true},
		{"https://example.test/team/kit#", true}, {"https://label:fixture-pass@example.test/team/kit", true},
	} {
		t.Run(tc.url, func(t *testing.T) {
			issues := Validate(dependencySkill(t, map[string]string{"part": tc.url}), "")
			if HasErrors(issues) != tc.reject {
				t.Fatalf("issues = %v, want reject %v", issues, tc.reject)
			}
			if tc.reject {
				if len(issues) == 0 || !strings.Contains(issues[0].Path+issues[0].Message, "dependencies.skills.part.git") || strings.Contains(issues[0].Message, "fixture-pass") {
					t.Fatalf("want safe dependency diagnostic, got %v", issues)
				}
			}
		})
	}
}

// The declared host and path go through normal validation. Only the socket
// destination is replaced with this local server's listener address.
func TestAnonymousDependencyDiscovery(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.Host != "fixture.test" || r.URL.RawQuery != "service=git-upload-pack" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Errorf("unexpected discovery request: method=%s host=%s query=%s", r.Method, r.Host, r.URL.RawQuery)
		}
		switch r.URL.Path {
		case "/kit/info/refs":
			w.Header().Set("Location", "/kit.git/info/refs?service=git-upload-pack")
			w.WriteHeader(http.StatusMovedPermanently)
		case "/private/info/refs":
			w.Header().Set("Location", "https://other.invalid/private?fixture-secret")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/absent/info/refs":
			w.WriteHeader(http.StatusNotFound)
		case "/ok/info/refs":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("followed redirect or contacted undeclared endpoint: %s", r.URL)
		}
	}))
	defer server.Close()
	t.Setenv("HTTP_PROXY", "http://proxy.fixture.test:3128")
	transport := discoveryTransport()
	if transport.Proxy != nil {
		t.Fatal("production discovery transport enables a proxy")
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "fixture.test:80" {
			return nil, fmt.Errorf("unexpected dial destination %q", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	defer transport.CloseIdleConnections()
	root := dependencySkill(t, map[string]string{
		"a": "http://fixture.test/absent", "b": "http://fixture.test/kit", "c": "http://fixture.test/ok",
		"d": "http://fixture.test/private", "e": "http://fixture.test/kit", "ssh": "git@fixture.test:team/pkg",
	})
	// Public offline entry point leaves a valid manifest clean.
	if issues := Validate(root, ""); len(issues) != 0 {
		t.Fatalf("offline issues = %+v", issues)
	}
	issues := validate(context.Background(), root, "", transport)
	if requests.Load() != 4 || len(issues) != 3 ||
		issues[0].Path != "dependencies.skills.a.git" || issues[0].Severity != "warning" || issues[0].Code != "skill.dependency_unreachable" ||
		issues[1].Path != "dependencies.skills.b.git" || issues[1].Code != "skill.dependency_redirect" || issues[1].Severity != "error" ||
		!strings.Contains(issues[1].Message, "http://fixture.test/kit.git") ||
		issues[2].Path != "dependencies.skills.d.git" || issues[2].Code != "skill.dependency_redirect" ||
		strings.Contains(issues[2].Message, "other.invalid") || strings.Contains(issues[2].Message, "fixture-secret") {
		t.Fatalf("requests=%d issues=%+v", requests.Load(), issues)
	}
	before := requests.Load()
	invalid := dependencySkill(t, map[string]string{"a": "http://fixture.test/ok", "b": "http://fixture.test:443/invalid"})
	if issues := validate(context.Background(), invalid, "", transport); !HasErrors(issues) || requests.Load() != before {
		t.Fatalf("invalid declaration should prevent every request: issues=%+v requests=%d", issues, requests.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	unreachable := validate(ctx, dependencySkill(t, map[string]string{"a": "http://fixture.test/ok"}), "", transport)
	if len(unreachable) != 1 || unreachable[0].Code != "skill.dependency_unreachable" || unreachable[0].Severity != "warning" {
		t.Fatalf("unreachable endpoint = %+v", unreachable)
	}
}
