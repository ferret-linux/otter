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
	"github.com/reynard-linux/otter/pkg/containermanager/providers"
)

func newListCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "list",
		Aliases: []string{"lst", "ls"},
		Usage:   "List all containers",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
			&cli.BoolFlag{
				Name:    flagAllManagers,
				Aliases: []string{"a"},
				Usage:   flagAllManagersUsageList,
			},
		},
		Action: listAction,
	}
}

// withAllManagersConflict rejects the one global override that cannot apply
// when every installed engine is queried. IsSet checks explicit input only, so
// the configured default is not mistaken for a conflict.
func withAllManagersConflict(_ *config.Values, cmd *cli.Command) *cli.Command {
	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if c.Bool(flagAllManagers) && c.IsSet("container-manager") {
			return nil, errors.New("--all-managers cannot be combined with --container-manager")
		}
		if prev != nil {
			var err error
			ctx, err = prev(ctx, c)
			if err != nil {
				return nil, err
			}
		}
		return ctx, nil
	}
	return cmd
}

func listAction(ctx context.Context, cmd *cli.Command) error {
	if cmd.Bool(flagAllManagers) {
		return listAllManagersAction(ctx, cmd)
	}

	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	if err := commands.NewListCommand(containerManager).Run(ctx, cmd.Bool(flagJSON)); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func listAllManagersAction(ctx context.Context, cmd *cli.Command) error {
	opts := commands.ListAllManagersOptions{
		Root:      cmd.Bool("root"),
		Escalator: escalatorFromContext(ctx),
	}
	if err := commands.RunListAllManagers(ctx, cmd.Root().Writer, opts, providers.InstalledTypes(), providers.NewByType, cmd.Bool(flagJSON)); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
