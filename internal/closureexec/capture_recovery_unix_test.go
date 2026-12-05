//go:build unix

package closureexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A fresh store instance may close the rename/reseal gap only for the exact
// capture. A changed file, empty directory or member mode must stay untouched.
func TestCaptureTreeRecoversOnlyMatchingThawedRoot(t *testing.T) {
	for _, change := range []string{"unchanged", "changed-bytes", "extra-directory", "wrong-mode", "wrong-root-mode", "linked-file", "second-file-name"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "source")
			if err := os.Mkdir(src, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "leaf"), []byte("same"), 0600); err != nil {
				t.Fatal(err)
			}
			location := filepath.Join(dir, "captures")
			store, err := NewCaptureStore(location)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = removeOwnedTree(location) })
			first, err := store.CaptureTree("fixture://recovery", src)
			if err != nil {
				t.Fatal(err)
			}
			if err := restoreTreeDirMutable(first.path); err != nil {
				t.Fatal(err)
			}
			if err := first.VerifyAtUse(); err == nil {
				t.Fatal("ordinary use admitted a mutable root")
			}
			leaf := filepath.Join(first.path, "leaf")
			switch change {
			case "changed-bytes":
				if err := os.Remove(leaf); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(leaf, []byte("diff"), 0400); err != nil {
					t.Fatal(err)
				}
			case "extra-directory":
				if err := os.Mkdir(filepath.Join(first.path, "extra"), 0500); err != nil {
					t.Fatal(err)
				}
			case "second-file-name":
				// Both names are inert local fixture files in the same private sandbox.
				if err := os.Link(leaf, filepath.Join(dir, "other-name")); err != nil {
					t.Fatal(err)
				}

			case "linked-file":
				if err := os.Remove(leaf); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(src, "leaf"), leaf); err != nil {
					t.Fatal(err)
				}

			case "wrong-mode":
				if err := os.Chmod(leaf, 0600); err != nil {
					t.Fatal(err)
				}
			case "wrong-root-mode":
				if err := os.Chmod(first.path, 0750); err != nil {
					t.Fatal(err)
				}
			}
			store, err = NewCaptureStore(location)
			if err != nil {
				t.Fatal(err)
			}
			next, err := store.CaptureTree("fixture://recovery", src)
			info, statErr := os.Lstat(first.path)
			if statErr != nil {
				t.Fatal(statErr)
			}
			if change == "unchanged" {
				if err != nil || next == nil || next.path != first.path || info.Mode().Perm() != 0500 {
					t.Fatalf("intact retry: handle=%v mode=%o err=%v", next, info.Mode().Perm(), err)
				}
				if err := next.VerifyAtUse(); err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || next != nil || !strings.Contains(err.Error(), "quarantine") || treeDirIsImmutable(info) {
				t.Fatalf("unsafe recovery: handle=%v mode=%o err=%v", next, info.Mode().Perm(), err)
			}
			if change == "second-file-name" {
				a, err := os.Lstat(leaf)
				if err != nil {
					t.Fatal(err)
				}
				b, err := os.Lstat(filepath.Join(dir, "other-name"))
				if err != nil || !os.SameFile(a, b) {
					t.Fatalf("fixture names changed: %v", err)
				}
				content, err := os.ReadFile(leaf)
				if err != nil || string(content) != "same" {
					t.Fatalf("fixture bytes changed: %q, %v", content, err)
				}
			}

			if change == "changed-bytes" {
				b, e := os.ReadFile(leaf)
				if e != nil || string(b) != "diff" {
					t.Fatalf("modified evidence: %q, %v", b, e)
				}
			}
		})
	}
}

// Exit a child process immediately after each real publication primitive;
// deferred cleanup cannot run. A new process opening the same store can always
// capture the same source. Only the post-rename/pre-seal state needs recovery.
func TestCaptureTreePublicationCrashBoundaries(t *testing.T) {
	const crash = 73
	if phase := os.Getenv("CURATOR_TEST_CAPTURE_EXIT_AFTER"); phase != "" {
		dir := os.Getenv("CURATOR_TEST_CAPTURE_FIXTURE")
		store, err := NewCaptureStore(filepath.Join(dir, "captures"))
		if err != nil {
			t.Fatal(err)
		}
		stop := func(label string, err error) error {
			if err == nil && label == phase {
				os.Exit(crash)
			}
			return err
		}
		_, err = store.captureTree("fixture://crash", filepath.Join(dir, "source"), treePublication{
			reseal: sealPinnedCapture,
			thaw: func(name string) error {
				if phase == "before-thaw" {
					os.Exit(crash)
				}
				return stop("thaw", restoreTreeDirMutable(name))
			},
			rename: func(a, b string) error { return stop("rename", renameTreeNoReplace(a, b)) },
			seal:   func(name string) error { return stop("seal", markTreeDirImmutable(name)) },
		})
		t.Fatalf("fault did not stop at %s: %v", phase, err)
	}
	for _, phase := range []string{"before-thaw", "thaw", "rename", "seal"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "source")
			if err := os.Mkdir(src, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "input"), []byte("captured bytes"), 0600); err != nil {
				t.Fatal(err)
			}
			location := filepath.Join(dir, "captures")
			t.Cleanup(func() { _ = removeOwnedTree(location) })
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCaptureTreePublicationCrashBoundaries$")
			cmd.Env = append(os.Environ(), "CURATOR_TEST_CAPTURE_EXIT_AFTER="+phase, "CURATOR_TEST_CAPTURE_FIXTURE="+dir)
			out, err := cmd.CombinedOutput()
			var code *exec.ExitError
			if !errors.As(err, &code) || code.ExitCode() != crash {
				t.Fatalf("fault %s: %v: %s", phase, err, out)
			}
			store, err := NewCaptureStore(location)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(store.trees)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("crash inventory: %v", entries)
			}
			isStage := strings.HasPrefix(entries[0].Name(), ".tree-")
			info, err := entries[0].Info()
			if err != nil {
				t.Fatal(err)
			}
			if isStage != (phase == "before-thaw" || phase == "thaw") || treeDirIsImmutable(info) != (phase == "before-thaw" || phase == "seal") {
				t.Fatalf("wrong failure state %s: %s mode %o", phase, entries[0].Name(), info.Mode().Perm())
			}
			h, err := store.CaptureTree("fixture://crash", src)
			if err != nil {
				t.Fatal(err)
			}
			if err = h.VerifyAtUse(); err != nil {
				t.Fatal(err)
			}
			if !isStage && filepath.Base(h.path) != entries[0].Name() {
				t.Fatal("did not recover the same publication")
			}
		})
	}
}

// A changed directory inventory between the preflight and seal must refuse
// the handle; the retained root remains unsealed and refuses on the next retry.
func TestCaptureRecoveryRechecksSealedInventory(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := NewCaptureStore(filepath.Join(dir, "captures"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = removeOwnedTree(store.root) })
	first, err := store.CaptureTree("fixture://late-entry", src)
	if err != nil {
		t.Fatal(err)
	}
	if err = restoreTreeDirMutable(first.path); err != nil {
		t.Fatal(err)
	}
	observed := false
	h, err := store.captureTree("fixture://late-entry", src, treePublication{
		thaw: restoreTreeDirMutable, rename: renameTreeNoReplace, seal: markTreeDirImmutable,
		reseal: func(root *os.Root) error {
			if err := root.Mkdir("late-empty", 0500); err != nil {
				t.Fatal(err)
			}
			observed = true
			return sealPinnedCapture(root)
		},
	})
	if !observed || h != nil || err == nil || !strings.Contains(err.Error(), "quarantine") {
		t.Fatalf("post-seal change was not refused: handle=%v err=%v", h, err)
	}
	if err = first.VerifyAtUse(); err == nil {
		t.Fatal("failed recovery left an admissible root")
	}
	if h, err = store.CaptureTree("fixture://late-entry", src); h != nil || err == nil || !strings.Contains(err.Error(), "quarantine") {
		t.Fatalf("retry admitted changed inventory: handle=%v err=%v", h, err)
	}
}
