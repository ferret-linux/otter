package commands

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
)

// LaunchIndexedApp opens the desktop entry for an app recorded in the export index.
func LaunchIndexedApp(ctx context.Context, path string) error {
	paths, err := newExportPaths(ctx)
	if err != nil {
		return err
	}
	launcher, err := paths.safePath(path)
	if err != nil {
		return fmt.Errorf("invalid launcher path: %w", err)
	}
	if filepath.Ext(launcher) != ".desktop" || !pathWithin(paths.appsDir, launcher) {
		return errors.New("expected the desktop entry of an exported app")
	}
	return paths.withExportLock(func() error {
		metadata, err := readExportMetadata(launcher)
		if err != nil {
			return fmt.Errorf("failed to read launcher metadata: %w", err)
		}
		if metadata.Kind != exportKindApp || !slices.ContainsFunc(paths.loadOwnerRecords(metadata.Owner), func(record ExportRecord) bool {
			return record.Path == launcher && metadataMatchesRecord(metadata, record)
		}) {
			return errors.New("launcher is not recorded in the export index with matching ownership")
		}

		gio, err := exec.LookPath("gio")
		if err != nil {
			return errors.New("gio is required to launch desktop entries")
		}
		// An app can inherit gio's output descriptors and keep them open.
		if err := exec.CommandContext(ctx, gio, "launch", launcher).Run(); err != nil {
			return fmt.Errorf("failed to launch %s: %w", filepath.Base(launcher), err)
		}
		return nil
	})
}
