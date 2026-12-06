package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/backupfmt"
	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

const flagRestoreInspect = "inspect"
const flagRestoreReplace = "replace"

func newRestoreCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "restore",
		Aliases: []string{"rst", "re"},
		Usage:   "Restore container archives",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagRestoreInspect, Aliases: []string{"i"}, Usage: "Inspect backup metadata without restoring"},
			&cli.StringFlag{
				Name:    "name",
				Aliases: []string{"n"},
				Usage:   "Restore under a different name",
			},
			&cli.BoolFlag{
				Name:    flagRestoreReplace,
				Aliases: []string{"e"},
				Usage:   "Replace an existing container",
			},
			&cli.BoolFlag{
				Name:    "replace-home",
				Aliases: []string{"m"},
				Usage:   "Replace a non-empty custom home",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return restoreAction(ctx, cmd, cfg)
		},
	}
}

func withRestoreManager(cfg *config.Values, cmd *cli.Command) *cli.Command {
	cmd = withRootSelection(cfg, cmd, rootUsageRootful)
	selectRoot := cmd.Before
	cmd = withContainerManager(cfg, withRootValidation(cfg, cmd))
	prepareApply := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		switch {
		case c.Bool(flagRestoreInspect):
			return ctx, nil
		case c.Bool(flagNoApply):
			return selectRoot(ctx, c)
		default:
			return prepareApply(ctx, c)
		}
	}
	return cmd
}

//nolint:gocognit // plan and apply dispatch stay explicit for the strict no-apply contract
func restoreAction(ctx context.Context, cmd *cli.Command, cfg *config.Values) error {
	args := cmd.Args().Slice()
	if len(args) != 1 || args[0] == "" {
		return errors.New("restore requires exactly one archive path")
	}

	jsonOutput := cmd.Bool(flagJSON)
	if jsonOutput {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}

	if cmd.Bool(flagRestoreInspect) {
		return restoreInspect(cmd, args[0])
	}

	opts := commands.RestoreOptions{
		Archive:     args[0],
		Name:        cmd.String("name"),
		Manager:     cmd.Root().String("container-manager"),
		Replace:     cmd.Bool(flagRestoreReplace),
		ReplaceHome: cmd.Bool("replace-home"),
		NoApply:     cmd.Bool(flagNoApply),
		JSON:        jsonOutput,
		Rootful:     cmd.Bool(flagRoot),
	}

	//nolint:nestif // plan output and status handling stay explicit
	if opts.NoApply {
		envelope, err := commands.PlanRestore(ctx, opts)
		if err != nil {
			return fmt.Errorf("failed to plan restore: %w", err)
		}
		if jsonOutput {
			if err := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); err != nil {
				return fmt.Errorf("failed to write restore plan: %w", err)
			}
		} else {
			printRestorePlan(cmd, envelope)
		}
		if !envelope.OK {
			return fmt.Errorf("restore plan failed: %d target(s)", envelope.Summary.Failed)
		}
		return nil
	}

	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}
	result, err := commands.NewRestoreCommand(cfg, containerManager).Execute(ctx, opts)
	if !jsonOutput {
		if err != nil {
			return fmt.Errorf("failed to restore archive: %w", err)
		}
		if result != nil && !result.Envelope().OK {
			return fmt.Errorf("restore failed: %d target(s)", result.Envelope().Summary.Failed)
		}
		return nil
	}

	if err := commands.WriteActionEnvelopeResult(
		cmd.Root().Writer,
		result.Envelope(),
		err,
		commands.ActionEnvelopeScope{
			Manager: containerManager.Name(),
			Rootful: opts.Rootful,
		},
		"restore failed",
	); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func printRestorePlan(cmd *cli.Command, envelope commands.ActionEnvelope) {
	for _, result := range envelope.Results {
		switch result.Status {
		case commands.ActionWouldChange:
			fmt.Fprintf(cmd.Root().Writer, "Would restore: %s\n", result.Name)
			if result.TargetName != "" && result.TargetName != result.SourceName {
				fmt.Fprintf(cmd.Root().Writer, "Rename: %s -> %s\n", result.SourceName, result.TargetName)
			}
			if result.HomeIncluded {
				fmt.Fprintln(cmd.Root().Writer, "Would restore custom home")
			}
			if result.Exports > 0 {
				fmt.Fprintf(cmd.Root().Writer, "Would regenerate exports: %d\n", result.Exports)
			}
		case commands.ActionFailed:
			fmt.Fprintf(cmd.Root().Writer, "Failed: %s (%s)\n", result.Name, result.StatusCode)
		}
	}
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
