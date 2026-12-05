package runtimestore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/relux-works/curator/internal/stateread"
)

// Both inventories and direct cleanup refuse unsafe routes. Inventory errors
// retain the requested bin path and the reason its route could not be read.
// All destinations are empty fixture directories; a real missing bin stays harmless.
func TestManagedShimDirectoryRoute(t *testing.T) {
	for _, shape := range []string{"normal", "missing", "internal-link", "external-link", "scope-link", "regular-file", "dangling"} {
		t.Run(shape, func(t *testing.T) {
			base := t.TempDir()
			home := filepath.Join(base, "home")
			scope := filepath.Join(home, "global")
			bin := filepath.Join(scope, "bin")
			if err := os.MkdirAll(home, 0700); err != nil {
				t.Fatal(err)
			}
			link := func(from, to string) {
				t.Helper()
				if err := os.Symlink(from, to); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			target := filepath.Join(base, "empty")
			if shape == "internal-link" {
				target = filepath.Join(home, "empty")
			}
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			if shape == "scope-link" {
				if err := os.Mkdir(filepath.Join(target, "bin"), 0700); err != nil {
					t.Fatal(err)
				}
				link(target, scope)
			} else {
				if err := os.Mkdir(scope, 0700); err != nil {
					t.Fatal(err)
				}
				switch shape {
				case "normal":
					if err := os.Mkdir(bin, 0700); err != nil {
						t.Fatal(err)
					}
				case "internal-link", "external-link":
					link(target, bin)
				case "regular-file":
					if err := os.WriteFile(bin, nil, 0600); err != nil {
						t.Fatal(err)
					}
				case "dangling":
					link(filepath.Join(base, "absent"), bin)
				}
			}
			for _, check := range []struct {
				name      string
				inventory bool
				run       func() error
			}{
				{"ordinary inventory", true, func() error { _, err := ManagedShimsIn(bin, GlobalCanonicalShim, "unix", nil); return err }},
				{"enforced inventory", true, func() error { _, err := ManagedEnforcedShimsIn(bin, GlobalCanonicalShim, "unix"); return err }},
				{"direct cleanup", false, func() error { return RemoveStaleShims(bin, nil, "unix") }},
			} {
				t.Run(check.name, func(t *testing.T) {
					err := check.run()
					if shape == "normal" || shape == "missing" {
						if err != nil {
							t.Fatal(err)
						}
					} else if err == nil || !strings.Contains(err.Error(), "unsafe managed shim directory") {
						t.Fatalf("expected managed directory refusal, got %v", err)
					} else if check.inventory {
						var readErr *stateread.Error
						if !errors.As(err, &readErr) || readErr.Kind != stateread.KindUnreadable ||
							readErr.Path != bin || errors.Unwrap(readErr) == nil {
							t.Fatalf("expected unreadable inventory for %q with route failure, got %v", bin, err)
						}
					}
				})
			}
		})
	}
}
