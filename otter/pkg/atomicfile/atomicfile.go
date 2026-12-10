// Package atomicfile replaces files so a reader sees either the old content
// or the new, never a partial write.
package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
)

// Write replaces path with data and mode, creating its folders (0o750). It
// writes a temporary file beside path, syncs it and renames it over path.
func Write(path string, data []byte, mode os.FileMode) error {
	return write(path, data, mode, func(tmp string) error {
		if err := os.Rename(tmp, path); err != nil {
			return fmt.Errorf("replace file: %w", err)
		}
		return nil
	})
}

// Create is Write for a path that must not exist yet: of two callers, only
// one creates it, and the other gets an error matching fs.ErrExist.
func Create(path string, data []byte, mode os.FileMode) error {
	return write(path, data, mode, func(tmp string) error {
		// A hard link, unlike a rename, never replaces its target.
		if err := os.Link(tmp, path); err != nil {
			return fmt.Errorf("create file: %w", err)
		}
		return nil
	})
}

// write writes data to a synced temporary file beside path, then has place
// put it at path.
func write(path string, data []byte, mode os.FileMode, place func(tmp string) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create folder: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".otter.write.*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return fmt.Errorf("set file permissions: %w", err)
	}
	return place(tmpPath)
}
