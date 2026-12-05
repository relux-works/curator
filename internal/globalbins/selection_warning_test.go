package globalbins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A rejected user-bin link names the path and reason once, while canonical
// shims are still published through the safe fallback. A safe link stays quiet.
func TestSkippedUserBinLinkWarning(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		offPath      bool
	}{
		{"outside", "outside the user home", false}, {"protected", "protected", false}, {"safe", "", false}, {"outside-off-PATH", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			user := filepath.Join(root, "user")
			manager := filepath.Join(root, "manager")
			preferred := filepath.Join(user, ".local", "bin")
			fallback := filepath.Join(user, "bin")
			target := filepath.Join(root, "empty")
			switch tc.name {
			case "protected":
				target = filepath.Join(user, ".venv", "bin")
			case "safe":
				target = filepath.Join(user, "approved")
			}
			for _, dir := range []string{target, filepath.Dir(preferred), fallback, manager} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, preferred); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			path := strings.Join([]string{preferred, preferred, fallback}, string(os.PathListSeparator))
			if tc.offPath {
				path = fallback
			}
			env := map[string]string{"PATH": path}
			want := fallback
			if tc.name == "safe" {
				want = preferred
			}
			choice := Select(manager, "unix", env, user)
			if choice.Path != want {
				t.Fatalf("selected %s, want %s", choice.Path, want)
			}
			expected := map[string]bool{"tool": true}
			// The production global install reports the staged plan's messages.
			staged, err := StageForwarding(t.TempDir(), manager, expected, "unix", env, user)
			if err != nil {
				t.Fatal(err)
			}
			for _, notices := range [][]string{choice.Skipped, staged.Messages, Refresh(manager, expected, "unix", env, user)} {
				messages := strings.Join(notices, "\n")
				if tc.reason != "" {
					if strings.Count(messages, preferred) != 1 || !strings.Contains(messages, tc.reason) {
						t.Fatalf("warning missing/duplicated in %q", messages)
					}
				} else if strings.Contains(messages, "skipped") {
					t.Fatalf("unexpected warning in %q", messages)
				}
			}
			if _, err := os.Lstat(filepath.Join(want, "tool")); err != nil {
				t.Fatalf("forwarder not published in selected bin: %v", err)
			}
		})
	}
}
