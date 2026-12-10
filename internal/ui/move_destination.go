package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"farshmac/internal/fsops"
	"farshmac/internal/remotefs"
)

func currentTransferDestination(paths []string) string {
	if len(paths) == 1 {
		return filepath.Base(paths[0])
	}
	return "."
}

func shiftMoveRemotePath(value, base string, opener remotefs.Opener) (string, error) {
	if value == "" {
		return "", fmt.Errorf("enter a destination name or path")
	}
	if err := remotefs.SafePath(value); err != nil {
		return "", err
	}
	dst := expand(value, base)
	var root string
	switch fs := opener.(type) {
	case *containerOpener:
		root = fs.prefix
	case *dockerOpener:
		root = fs.prefix
	case *aiOpener:
		root = fs.prefix
	}
	if root == "" || pathInside(root, dst) {
		return dst, nil
	}
	if filepath.IsAbs(value) {
		return filepath.Join(root, dst), nil
	}
	return "", fmt.Errorf("destination is outside the current filesystem: %s", value)
}

// Check the whole selection before the first rename or directory creation.
// Transfer still checks conflicts and permissions when each item is moved.
func validateShiftMove(f remotefs.FS, sources []string, dst string, intoDir, createDir, explicitDir bool, o *fsops.Operation) error {
	if !intoDir && explicitDir {
		return fmt.Errorf("destination is not a directory: %s", dst)
	}
	if !intoDir && len(sources) > 1 {
		return fmt.Errorf("destination must be a directory for multiple items: %s", dst)
	}
	folder := filepath.Dir(dst)
	if intoDir {
		folder = dst
	}
	parent := folder
	for {
		if err := o.Check(); err != nil {
			return err
		}
		info, err := f.Stat(parent)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("destination parent is not a directory: %s", parent)
			}
			break
		}
		next := filepath.Dir(parent)
		if !createDir || !os.IsNotExist(err) || parent == next {
			return fmt.Errorf("cannot access destination folder %s: %w", parent, err)
		}
		parent = next
	}
	realParent, err := canonicalDirectory(f, parent)
	if err != nil {
		return err
	}
	suffix, err := filepath.Rel(parent, folder)
	if err != nil {
		return err
	}
	realFolder := filepath.Join(realParent, suffix)
	realSourceParent, err := canonicalDirectory(f, filepath.Dir(sources[0]))
	if err != nil {
		return err
	}
	for _, src := range sources {
		if err := o.Check(); err != nil {
			return err
		}
		to, realTo := dst, filepath.Join(realFolder, filepath.Base(dst))
		if intoDir {
			to = filepath.Join(dst, filepath.Base(src))
			realTo = filepath.Join(realFolder, filepath.Base(src))
		}
		realSrc := filepath.Join(realSourceParent, filepath.Base(src))
		if realSrc == realTo || src == to {
			return fmt.Errorf("source and destination are the same: %s", src)
		}
		info, err := f.Lstat(src)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			continue
		}
		if remotefs.DirectoryContains(f, realSrc, realFolder) {
			return fmt.Errorf("destination is inside source folder %s: %s", src, dst)
		}
		// EvalSymlinks can retain the input casing on case-insensitive volumes.
		if _, local := f.(remotefs.Local); local {
			ancestor := realParent
			for ancestor != filepath.Dir(ancestor) && strings.Count(ancestor, "/") > strings.Count(realSrc, "/") {
				ancestor = filepath.Dir(ancestor)
			}
			if parentInfo, err := os.Stat(ancestor); err == nil && os.SameFile(info, parentInfo) {
				return fmt.Errorf("destination is inside source folder %s: %s", src, dst)
			}
		}
		// The final existing target may itself be a symlink into the source.
		if target, err := f.Stat(to); err == nil && !caseRename(src, to) {
			if !target.IsDir() {
				if intoDir {
					continue // The transfer's collision dialog handles this item.
				}
				return fmt.Errorf("cannot move a folder onto a file: %s", to)
			}
			resolved, err := canonicalDirectory(f, to)
			if err != nil {
				return err
			}
			if os.SameFile(info, target) || remotefs.DirectoryContains(f, realSrc, resolved) {
				return fmt.Errorf("destination is inside source folder %s: %s", src, dst)
			}
		}
	}
	return nil
}

func canonicalDirectory(f remotefs.FS, dir string) (string, error) {
	if _, local := f.(remotefs.Local); local {
		return filepath.EvalSymlinks(dir)
	}
	if fs, ok := f.(interface{ Canonical(string) (string, error) }); ok {
		return fs.Canonical(dir)
	}
	return dir, nil
}

func pathInside(root, candidate string) bool {
	return root == candidate || strings.HasPrefix(candidate, strings.TrimSuffix(root, "/")+"/")
}
