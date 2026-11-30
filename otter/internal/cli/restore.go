//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their usage strings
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

func newRestoreCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:  "restore",
		Usage: "Restore a portable container archive",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:  "name",
				Usage: "Restore under a different name",
			},
			&cli.BoolFlag{
				Name:  "replace",
				Usage: "Replace an existing stopped container",
			},
			&cli.BoolFlag{
				Name:  "replace-home",
				Usage: "Replace a non-empty custom home",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return restoreAction(ctx, cmd, cfg)
		},
	}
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

	opts := commands.RestoreOptions{
		Archive:     args[0],
		Name:        cmd.String("name"),
		Manager:     cmd.Root().String("container-manager"),
		Replace:     cmd.Bool("replace"),
		ReplaceHome: cmd.Bool("replace-home"),
		NoApply:     cmd.Bool("no-apply"),
		JSON:        jsonOutput,
		Rootful:     cmd.Bool("root"),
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
	envelope := commands.NewActionEnvelope("restore", false, results, scopeErrors)
	if err := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); err != nil {
		return fmt.Errorf("failed to write restore JSON: %w", err)
	}
	if !envelope.OK {
		return fmt.Errorf("restore failed: %d target(s)", envelope.Summary.Failed)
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
