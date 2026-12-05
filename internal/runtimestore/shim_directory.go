package runtimestore

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/relux-works/curator/internal/stateread"
)

// openShimDirectory opens the manager's <root>/<scope>/<bin> route one
// component at a time. An absent suffix is normal on first install.
// Use the pinned bin handle for enumeration/removal, even if a pathname moves.
func openShimDirectory(binDir string) (*os.Root, error) {
	bin, err := cleanAbsolute(binDir)
	if err != nil {
		return nil, err
	}
	scope := filepath.Dir(bin)
	base := filepath.Dir(scope)
	if bin == scope || scope == base {
		return nil, fmt.Errorf("unsafe managed shim directory %s: no enclosing scope", bin)
	}
	state, err := stateread.Lstat(base)
	if err != nil || state.Kind == stateread.KindAbsent {
		return nil, err
	}
	open := func(path string, info fs.FileInfo, openRoot func() (*os.Root, error)) (*os.Root, error) {
		if info.Mode().Type() != os.ModeDir {
			return nil, fmt.Errorf("unsafe managed shim directory %s: expected a real directory", path)
		}
		dir, err := openRoot()
		if err != nil {
			return nil, err
		}
		actual, err := dir.Stat(".")
		if err != nil || !os.SameFile(info, actual) {
			_ = dir.Close()
			return nil, fmt.Errorf("unsafe managed shim directory %s: directory changed while opening", path)
		}
		return dir, nil
	}
	dir, err := open(base, state.Info, func() (*os.Root, error) { return os.OpenRoot(base) })
	if err != nil {
		return nil, err
	}
	for _, path := range []string{scope, bin} {
		name := filepath.Base(path)
		child, err := stateread.RootLstat(dir, name)
		if err != nil || child.Kind == stateread.KindAbsent {
			_ = dir.Close()
			return nil, err
		}
		next, err := open(path, child.Info, func() (*os.Root, error) { return dir.OpenRoot(name) })
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

// CheckShimDirectory verifies the live route without creating a missing directory.
func CheckShimDirectory(binDir string) error {
	dir, err := openShimDirectory(binDir)
	if err != nil || dir == nil {
		return err
	}
	return dir.Close()
}

// shimDirectoryEntries reports failures against the requested inventory. Its
// cause retains the component or enumeration error from the pinned route.
func shimDirectoryEntries(binDir string) ([]fs.DirEntry, error) {
	dir, err := openShimDirectory(binDir)
	if err != nil {
		return nil, stateread.UnusableError(binDir, err)
	}
	if dir == nil {
		return nil, nil
	}
	defer func() { _ = dir.Close() }()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, stateread.UnusableError(binDir, err)
	}
	return entries, nil
}
