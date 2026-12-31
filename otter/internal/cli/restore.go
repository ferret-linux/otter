package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ui"
)

const flagRestoreInspect = "inspect"

// flagReplace replaces what an earlier run made.
const flagReplace = "replace"

func newRestoreCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "restore",
		Aliases: []string{"rst", "re"},
		Usage:   "Restore container archives",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagRestoreInspect, Aliases: []string{"i"}, Usage: "Inspect backup metadata without restoring"},
			&cli.StringFlag{
				Name:    flagName,
				Aliases: []string{"n"},
				Usage:   "Restore under a different name",
			},
			&cli.BoolFlag{
				Name:    flagReplace,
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
		Name:        cmd.String(flagName),
		Manager:     cmd.Root().String("container-manager"),
		Replace:     cmd.Bool(flagReplace),
		ReplaceHome: cmd.Bool("replace-home"),
		NoApply:     cmd.Bool(flagNoApply),
		JSON:        jsonOutput,
		Rootful:     cmd.Bool(flagRoot),
	}

	manager, _ := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !opts.NoApply && manager == nil {
		return errors.New("container manager not found in context")
	}
	if err := commands.NewRestoreCommand(cfg, manager).Run(ctx, cmd.Root().Writer, opts); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func restoreInspect(cmd *cli.Command, path string) error {
	for _, flag := range []string{flagName, flagReplace, "replace-home", flagNoApply, flagRoot} {
		if cmd.IsSet(flag) {
			return fmt.Errorf("--inspect cannot be combined with --%s", flag)
		}
	}

	if err := commands.InspectRestoreArchive(path, cmd.Root().Writer, cmd.Bool(flagJSON)); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
