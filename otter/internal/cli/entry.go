//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ui"
)

func newEntryCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "entry",
		Aliases: []string{"pin", "pn"},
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
				Name:    "list",
				Aliases: []string{"l"},
				Usage:   "List desktop entries",
			},
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: entryAction,
	}
}

func entryAction(ctx context.Context, cmd *cli.Command) error {
	// The current executable is used as otter path
	otterPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get otter executable path: %w", err)
	}

	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	if cmd.Bool("list") {
		for _, flag := range []string{"delete", "icon"} {
			if cmd.IsSet(flag) {
				return fmt.Errorf("--list cannot be combined with --%s", flag)
			}
		}
	}

	jsonOutput := cmd.Bool(flagJSON)
	if jsonOutput {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}
	opts := &commands.EntryOptions{
		Delete:    cmd.Bool("delete"),
		List:      cmd.Bool("list"),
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

	if err := commands.NewEntryCommand(commands.NewListCommand(containerManager), containerManager).Run(ctx, cmd.Root().Writer, opts); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
