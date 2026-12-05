package gitops

import (
	"errors"
	"strings"
	"testing"
)

// The repository and original process cause remain available when Git itself
// reports an account-bearing endpoint. An ordinary message retains its detail.
func TestProcessFailureAccountDiagnostics(t *testing.T) {
	cause := errors.New("fixture exit")
	for _, c := range []struct{ arg, detail, want string }{
		{"ssh://fixture-label@example.invalid/team/repo", "failure mentioning fixture-label@example.invalid", "example.invalid/team/repo"},
		{"https://example.invalid/team/repo", "fixture connection failed", "fixture connection failed"},
	} {
		err := gitProcessFailure([]string{"clone", c.arg}, cause, c.detail)
		if raw, ok := FailureDetailForClassification(err); !ok || raw != c.detail {
			t.Fatal("classification lost original transport evidence")
		}
		if !errors.Is(err, cause) || strings.Contains(err.Error(), "fixture-label") || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("unexpected safe process diagnostic")
		}
	}
}
