//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

func newRemoveCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "remove",
		Aliases: []string{"del", "rm"},
		Usage:   "Remove containers",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "all",
				Aliases: []string{"a"},
				Usage:   "Use all containers",
			},
			&cli.BoolFlag{
				Name:    "force",
				Aliases: []string{"f"},
				Usage:   "Force the operation",
			},
			&cli.BoolFlag{
				Name:    "rm-home",
				Aliases: []string{"m"},
				Usage:   "Remove custom home directory",
				Value:   cfg.DefaultRemoveHome,
			},
			&cli.BoolFlag{
				Name:    "bypass-lock",
				Aliases: []string{"b"},
				Usage:   "Remove even when locked",
			},
			&cli.BoolFlag{
				Name:    "prune",
				Aliases: []string{"c"},
				Usage:   "Remove exports and leftovers",
			},
		},

		Action: removeAction,
	}
}

func removeAction(ctx context.Context, cmd *cli.Command) error {
	names, err := splitNames(cmd.Args().Slice())
	if err != nil {
		return err
	}
	options := commands.RmOptions{
		Force:          cmd.Bool("force"),
		BypassLock:     cmd.Bool("bypass-lock"),
		All:            cmd.Bool("all"),
		RemoveHome:     cmd.Bool("rm-home"),
		Prune:          cmd.Bool("prune"),
		Root:           cmd.Bool("root"),
		JSON:           cmd.Bool(flagJSON),
		ContainerNames: names,
	}

	if cmd.Bool("no-apply") {
		return runRemovePlan(ctx, cmd, options)
	}

	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}
	if err := commands.NewRmCommand(containerManager).Run(ctx, cmd.Root().Writer, options); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func runRemovePlan(ctx context.Context, cmd *cli.Command, opts commands.RmOptions) error {
	reader, ok := planReaderFromContext(ctx)
	if !ok {
		return errors.New("plan reader not found in context")
	}
	if err := commands.RunRemovePlan(ctx, cmd.Root().Writer, reader, opts); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
