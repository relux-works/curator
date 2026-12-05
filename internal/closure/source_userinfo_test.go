package closure

import (
	"strings"
	"testing"

	"github.com/relux-works/curator/internal/gitops"
)

// A rejected URL must not disclose userinfo in legacy diagnostics; ordinary
// endpoints and SSH connection labels retain their canonical repository identity.
func TestLegacyDeclaredSourceUserinfo(t *testing.T) {
	const label = "fixture-account"
	const host = "example.invalid/team/repo"
	for _, tc := range []struct {
		name, raw string
		allowed   bool
	}{
		{"username", "https://" + label + "@" + host, false},
		{"password", "https://:" + label + "@" + host, false},
		{"both", "https://" + label + ":" + label + "@" + host, false},
		{"malformed", "https://" + label + "@bad host/repo", false},
		{"https", "https://" + host, true},
		{"ssh", "ssh://" + label + "@" + host, true},
		{"scp", label + "@example.invalid:team/repo", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := gateSource(Options{}, "app", tc.raw, "parent -> app")
			if tc.allowed {
				if err != nil {
					t.Fatalf("valid declaration: %v", err)
				}
				err = gateSource(Options{AllowedSources: []string{"other.invalid/team"}}, "app", tc.raw, "parent -> app")
			}
			if err == nil || !strings.Contains(err.Error(), "app") || strings.Contains(err.Error(), label) {
				t.Fatalf("missing safe refusal for %s", tc.name)
			}
		})
	}
	// A stored origin and server-provided redirect target are secondary inputs
	// to these messages. Checking only the declaration would miss both sinks.
	for _, err := range []error{
		originMismatch("app", "https://"+host, host, "https://"+label+"@"+host, "", nil, "checkout", "parent"),
		redirectDiagnostic("app", "parent", "checkout", &gitops.RedirectError{Endpoint: "https://" + host, Target: "https://" + label + "@" + host}, true),
	} {
		if err == nil || strings.Contains(err.Error(), label) || !strings.Contains(err.Error(), "app") {
			t.Error("unsafe redirected or stored-origin diagnostic")
		}
	}
}
