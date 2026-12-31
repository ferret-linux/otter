//nolint:goconst,dupl // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

func newUnlockCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "unlock",
		Aliases: []string{"ulk", "ul"},
		Usage:   "Unlock a locked container",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "all",
				Aliases: []string{"a"},
				Usage:   "Use all containers",
			},
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: unlockAction,
	}
}

func unlockAction(ctx context.Context, cmd *cli.Command) error {
	return runContainerCommand(ctx, cmd, "failed to unlock container", func(cm containermanager.ContainerManager, names []string, rootful, jsonOutput bool) (*commands.BatchResult, error) {
		return commands.NewUnlockCommand(cm).Execute(ctx, commands.UnlockOptions{
			ContainerNames: names,
			All:            cmd.Bool("all"),
			Rootful:        rootful,
			JSON:           jsonOutput,
		})
	})
}
