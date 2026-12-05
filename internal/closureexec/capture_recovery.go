package closureexec

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
)

// Recover only the state left by a successful no-replace rename of our
// private, thawed staging root. Compare against a freshly captured source, not
// a receipt from the mutable destination. Nothing is deleted or overwritten.
func recoverCaptureSeal(stage, target string, observed fs.FileInfo, reseal func(*os.Root) error) error {
	if observed.Mode() != fs.ModeDir|0700 {
		return fmt.Errorf("root does not have the publisher's temporary mode")
	}
	candidate, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer func() { _ = candidate.Close() }()
	pinned, err := candidate.Stat(".")
	if err != nil || !os.SameFile(observed, pinned) {
		return fmt.Errorf("root changed during recovery")
	}

	trusted, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer func() { _ = trusted.Close() }()
	if err := compareCaptureEntries(trusted.FS(), candidate.FS(), "."); err != nil {
		return err
	}
	still, err := os.Lstat(target)
	if err != nil || !os.SameFile(pinned, still) {
		return fmt.Errorf("root moved during recovery")
	}
	if err := reseal(candidate); err != nil {
		return err
	}
	// The mutable root could have changed since our first comparison. Do
	// not return a handle based on that earlier observation alone.
	if err := compareCaptureEntries(trusted.FS(), candidate.FS(), "."); err != nil {
		// Restore its interrupted, non-admissible state on the same inode.
		// A later ordinary VerifyAtUse must not bless an extra empty dir.
		return errors.Join(err, candidate.Chmod(".", 0700)) // #nosec G302 -- restore the private interrupted state.
	}
	return nil
}

func sealPinnedCapture(root *os.Root) error {
	// Chmod acts on the pinned inode, not a replacement at the digest path.
	return root.Chmod(".", 0500) // #nosec G302 -- restore the owner-only capture-directory seal.
}

func compareCaptureEntries(trusted, candidate fs.FS, dir string) error {
	want, err := fs.ReadDir(trusted, dir)
	if err != nil {
		return err
	}
	have, err := fs.ReadDir(candidate, dir)
	if err != nil {
		return err
	}
	if len(want) != len(have) {
		return fmt.Errorf("unexpected directory inventory at %q", dir)
	}
	// ReadDir sorts names. Match directories as well: the content digest
	// alone does not distinguish an added empty directory.
	for i, w := range want {
		if w.Name() != have[i].Name() {
			return fmt.Errorf("unexpected directory inventory at %q", dir)
		}
		n := path.Join(dir, w.Name())
		wi, err := w.Info()
		if err != nil {
			return err
		}
		hi, err := have[i].Info()
		if err != nil {
			return err
		}
		if wi.Mode() != hi.Mode() {
			return fmt.Errorf("entry mode changed at %q", n)
		}
		if wi.IsDir() {
			if err := compareCaptureEntries(trusted, candidate, n); err != nil {
				return err
			}
			continue
		}
		if !wi.Mode().IsRegular() || wi.Size() != hi.Size() || !captureLeafHasSingleLink(hi) {
			return fmt.Errorf("entry shape changed at %q", n)
		}
		// Both FS views are rooted: reading a changed route cannot escape them.
		a, err := fs.ReadFile(trusted, n)
		if err != nil {
			return err
		}
		b, err := fs.ReadFile(candidate, n)
		if err != nil {
			return err
		}
		if !bytes.Equal(a, b) {
			return fmt.Errorf("entry bytes changed at %q", n)
		}
	}
	return nil
}
