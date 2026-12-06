package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/backupfmt"
	"github.com/ferret-linux/otter/pkg/config"
)

func withRestoreManager(cfg *config.Values, cmd *cli.Command) *cli.Command {
	cmd = withContainerManager(cfg, cmd)
	prepareRestore := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if c.Bool(flagRestoreInspect) {
			return ctx, nil
		}
		return prepareRestore(ctx, c)
	}
	return cmd
}

type restoreInspection struct {
	Archive       string `json:"archive"`
	Format        string `json:"format"`
	Version       int    `json:"archive_version"`
	CreatedAt     string `json:"created_at"`
	Container     string `json:"container"`
	Image         string `json:"image"`
	Manager       string `json:"manager"`
	Rootful       bool   `json:"rootful"`
	Locked        bool   `json:"locked"`
	Home          string `json:"custom_home"`
	HomeIncluded  bool   `json:"home_included"`
	AppExports    int    `json:"app_exports"`
	BinaryExports int    `json:"binary_exports"`
	ArchiveBytes  int64  `json:"archive_bytes"`
	ImageTarBytes int64  `json:"decoded_image_tar_bytes"`
	HomeFileBytes int64  `json:"custom_home_file_bytes"`
	StagingBytes  int64  `json:"restore_staging_bytes"`
}

func restoreInspect(cmd *cli.Command, path string) error {
	for _, flag := range []string{"name", flagRestoreReplace, "replace-home", flagNoApply, flagRoot} {
		if cmd.IsSet(flag) {
			return fmt.Errorf("--inspect cannot be combined with --%s", flag)
		}
	}

	archive, err := backupfmt.Open(path)
	if err != nil {
		return fmt.Errorf("failed to inspect restore archive: %w", err)
	}
	defer func() { _ = archive.Close() }()
	manifest, err := archive.Manifest()
	if err != nil {
		return fmt.Errorf("failed to read restore manifest: %w", err)
	}
	sizes := archive.RestoreStagingSizes()
	info := restoreInspection{
		Archive: path, Format: archive.Profile(), Version: manifest.Version, CreatedAt: manifest.CreatedAt,
		Container: manifest.Source.Name, Image: manifest.Source.Image,
		Manager: manifest.Source.Manager, Rootful: manifest.Source.Rootful, Locked: manifest.Locked,
		Home: manifest.Source.Home, HomeIncluded: manifest.Source.HomeIncluded,
		ArchiveBytes: sizes.ArchiveBytes, ImageTarBytes: sizes.ImageTarBytes, HomeFileBytes: sizes.HomeFileBytes,
		StagingBytes: sizes.ImageTarBytes + sizes.HomeFileBytes,
	}
	for _, record := range manifest.Exports {
		switch record.Kind {
		case "app":
			info.AppExports++
		case "binary":
			info.BinaryExports++
		}
	}
	if cmd.Bool(flagJSON) {
		encoder := json.NewEncoder(cmd.Root().Writer)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(info); err != nil {
			return fmt.Errorf("failed to write restore inspection: %w", err)
		}
		return nil
	}
	return printRestoreInspection(cmd, info)
}

func printRestoreInspection(cmd *cli.Command, info restoreInspection) error {
	encoding := map[string]string{backupfmt.ProfileOCL: "raw tar", backupfmt.ProfileOCB: "gzip", backupfmt.ProfileOCX: "Zstandard"}
	mode := "rootless"
	if info.Rootful {
		mode = "rootful"
	}
	locked := "No"
	if info.Locked {
		locked = "Yes"
	}
	home := "None"
	switch {
	case info.HomeIncluded:
		home = info.Home
	case info.Home != "":
		home = info.Home + " (omitted)"
	}
	_, err := fmt.Fprintf(cmd.Root().Writer, `Archive
  File               %s
  Format             %s (%s)
  Archive version    %d
  Created            %s
  Archive size       %s

Source container
  Name               %s
  Image              %s
  Runtime            %s (%s)
  Locked             %s
  Custom home        %s
  Exports            %d apps, %d binaries

Restore staging
  Decoded image tar  %s
  Custom-home files  %s
  Total              %s
`, info.Archive, info.Format, encoding[info.Format], info.Version, info.CreatedAt, archiveByteSize(info.ArchiveBytes),
		info.Container, info.Image, info.Manager, mode, locked, home, info.AppExports, info.BinaryExports,
		archiveByteSize(info.ImageTarBytes), archiveByteSize(info.HomeFileBytes), archiveByteSize(info.StagingBytes))
	if err != nil {
		return fmt.Errorf("failed to write restore inspection: %w", err)
	}
	return nil
}

func archiveByteSize(size int64) string {
	const kibibyte = 1024
	value := float64(size)
	for _, unit := range []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		if value < kibibyte {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
		value /= kibibyte
	}
	return fmt.Sprintf("%d B", size)
}
