//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

func newGenerateEntryCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "generate-entry",
		Aliases: []string{"pin"},
		Usage:   "Create desktop launchers",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "delete",
				Aliases: []string{"d"},
				Usage:   "Delete the desktop entry",
			},
			&cli.StringFlag{
				Name:    "icon",
				Aliases: []string{"i"},
				Value:   "auto",
				Usage:   "Custom icon path",
			},
			&cli.BoolFlag{
				Name:    "all",
				Aliases: []string{"a"},
				Usage:   "Use all containers",
			},
			&cli.BoolFlag{
				Name:  flagJSON,
				Usage: flagJSONUsage,
			},
		},
		Action: generateEntryAction,
	}
}

func generateEntryAction(ctx context.Context, cmd *cli.Command) error {
	// The current executable is used as otter path
	otterPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get otter executable path: %w", err)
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
	opts := &commands.GenerateEntryOptions{
		Delete:    cmd.Bool("delete"),
		Root:      cmd.Bool("root"),
		JSON:      jsonOutput,
		OtterPath: otterPath,
	}
	if cmd.Bool("all") {
		opts.All = true
	} else {
		names, err := splitNames(cmd.Args().Slice())
		if err != nil {
			return err
		}
		opts.ContainerNames = names
		opts.Icon = cmd.String("icon")
	}

	result, err := commands.NewGenerateEntryCommand(
		commands.NewListCommand(containerManager), containerManager).Execute(ctx, opts)
	if !jsonOutput {
		if err != nil {
			return fmt.Errorf("failed to generate entry: %w", err)
		}
		return nil
	}
	var results []commands.ActionResult
	var scopeErrors []commands.ActionError
	if err != nil {
		scopeErrors = append(scopeErrors, commands.ActionError{
			StatusCode: commands.StatusCodeManagerError,
			Detail:     commands.SanitizeDetail(err.Error()),
		})
	} else if result != nil {
		results = result.Results
	}
	envelope := commands.NewActionEnvelope("generate-entry", false, results, scopeErrors)
	if writeErr := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); writeErr != nil {
		return fmt.Errorf("failed to write generate-entry JSON: %w", writeErr)
	}
	if !envelope.OK {
		return fmt.Errorf("generate-entry failed: %d target(s)", envelope.Summary.Failed)
	}
	return nil
}
