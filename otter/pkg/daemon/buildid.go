package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"time"
)

// BuildID is the sha256 of the running executable: a client and a daemon
// built from different binaries can't trust each other's messages.
func BuildID() (string, error) {
	file, err := os.Open("/proc/self/exe")
	if err != nil {
		return "", fmt.Errorf("read otter's executable: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("read otter's executable: %w", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// WatchExecutable returns a channel closed once the file at path, the
// daemon's executable, changes or goes: an upgrade replaced it. It checks
// once per interval.
func WatchExecutable(ctx context.Context, path string, interval time.Duration) (<-chan struct{}, error) {
	running, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read otter's executable: %w", err)
	}
	replaced := make(chan struct{})
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if current, err := os.Stat(path); err != nil || !os.SameFile(running, current) ||
				!current.ModTime().Equal(running.ModTime()) || current.Size() != running.Size() {
				close(replaced)
				return
			}
		}
	}()
	return replaced, nil
}
