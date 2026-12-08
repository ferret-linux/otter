package insidecontainer

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// HomeMapBinary is the name, in the scripts directory and in a container's
// /usr/lib/otter/scripts, of the copy of the otter binary that otter-init runs
// as `home-map` on rootless docker and nerdctl. A container's /usr/bin/otter
// is the in-container command wrapper, not this binary.
const HomeMapBinary = "otter-home-map"

// ProvisionHomeMapBinary copies the running otter binary into scriptsDir as
// HomeMapBinary, for the engines that mount it (docker and nerdctl), and
// reports whether it wrote.
func ProvisionHomeMapBinary(scriptsDir string) (bool, error) {
	wrote, err := provisionBinary(filepath.Join(scriptsDir, HomeMapBinary))
	if err != nil {
		return false, fmt.Errorf("failed to provision %s: %w", HomeMapBinary, err)
	}
	return wrote, nil
}

// provisionBinary copies the running otter binary to dest, unless dest already
// has its size and modification time, and reports whether it wrote.
func provisionBinary(dest string) (bool, error) {
	self, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("find the otter binary: %w", err)
	}
	src, err := os.Open(self)
	if err != nil {
		return false, fmt.Errorf("open the otter binary: %w", err)
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return false, fmt.Errorf("stat the otter binary: %w", err)
	}
	if binaryUpToDate(dest, info) {
		return false, nil
	}
	if err := copyBinaryAtomic(src, dest, info.ModTime()); err != nil {
		return false, err
	}
	return true, nil
}

// binaryUpToDate reports whether dest is an executable with src's size and
// modification time.
func binaryUpToDate(dest string, src os.FileInfo) bool {
	cur, err := os.Stat(dest)
	return err == nil && cur.Mode().Perm() == 0o755 && cur.Size() == src.Size() && cur.ModTime().Equal(src.ModTime())
}

// copyBinaryAtomic writes src to dest through a temporary file, as an
// executable with the modification time mtime.
func copyBinaryAtomic(src io.Reader, dest string, mtime time.Time) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".otter-binary-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp binary file: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	_, copyErr := io.Copy(tmp, src)
	chmodErr := tmp.Chmod(0o755)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	for _, stepErr := range []error{copyErr, chmodErr, syncErr, closeErr} {
		if stepErr != nil {
			return fmt.Errorf("write temp binary file: %w", stepErr)
		}
	}
	if err := os.Chtimes(tmpName, mtime, mtime); err != nil {
		return fmt.Errorf("set the binary's time: %w", err)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return fmt.Errorf("rename temp binary file: %w", err)
	}
	committed = true
	return nil
}
