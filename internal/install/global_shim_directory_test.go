package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A global operation rejects an unsafe bin even if there is no manifest
// or stale launcher: refusal must not depend on enumerating its target.
func TestGlobalRefusesLinkedBinBeforeCleanup(t *testing.T) {
	e := newEnv(t)
	scope := GlobalRoot(e.home)
	if err := os.MkdirAll(scope, 0700); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(scope, "bin")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	out := Global(e.cfg, t.TempDir(), Options{Platform: installPlatform()})
	if out.Status != "failed" || !strings.Contains(strings.Join(out.Errors, "\n"), "unsafe managed shim directory") {
		t.Fatalf("global operation did not refuse the unsafe directory: %+v", out)
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatalf("empty target changed: %d entries, err %v", len(entries), err)
	}
}
