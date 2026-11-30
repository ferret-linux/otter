package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

func newBackupCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:  "backup",
		Usage: "Write a portable container archive",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:  "output",
				Usage: "Archive output path",
			},
			&cli.BoolFlag{
				Name:  "no-home",
				Usage: "Omit custom home payload",
			},
			&cli.BoolFlag{
				Name:  flagJSON,
				Usage: flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return backupAction(ctx, cmd, cfg)
		},
	}
}

func backupAction(ctx context.Context, cmd *cli.Command, cfg *config.Values) error {
	args := cmd.Args().Slice()
	if len(args) != 1 || args[0] == "" {
		return errors.New("backup requires exactly one container name")
	}

	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	jsonOutput := cmd.Bool(flagJSON)
	if jsonOutput {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}

	opts := commands.BackupOptions{
		Name:    args[0],
		Output:  cmd.String("output"),
		NoHome:  cmd.Bool("no-home"),
		JSON:    jsonOutput,
		Rootful: cmd.Bool("root"),
	}
	result, err := commands.NewBackupCommand(cfg, containerManager).Execute(ctx, opts)
	if !jsonOutput {
		if err != nil {
			return fmt.Errorf("failed to back up container: %w", err)
		}
		if result != nil && !result.Envelope().OK {
			return fmt.Errorf("backup failed: %d target(s)", result.Envelope().Summary.Failed)
		}
		return nil
	}

	var results []commands.ActionResult
	if result != nil {
		results = result.Results
	}
	var scopeErrors []commands.ActionError
	if err != nil && len(results) == 0 {
		scopeErrors = append(scopeErrors, commands.ActionError{
			Manager:    containerManager.Name(),
			Rootful:    opts.Rootful,
			StatusCode: commands.StatusCodeManagerError,
			Detail:     commands.SanitizeDetail(err.Error()),
		})
	}
	envelope := commands.NewActionEnvelope("backup", false, results, scopeErrors)
	if err := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); err != nil {
		return fmt.Errorf("failed to write backup JSON: %w", err)
	}
	if !envelope.OK {
		return fmt.Errorf("backup failed: %d target(s)", envelope.Summary.Failed)
	}
	return nil
}
