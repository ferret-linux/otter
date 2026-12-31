//nolint:goconst,dupl // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

func newStartCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "start",
		Aliases: []string{"run", "up"},
		Usage:   "Start containers",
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
		Action: startAction,
	}
}

func startAction(ctx context.Context, cmd *cli.Command) error {
	return runContainerCommand(ctx, cmd, "failed to start containers", func(cm containermanager.ContainerManager, names []string, rootful, jsonOutput bool) (*commands.BatchResult, error) {
		return commands.NewStartCommand(cm).Execute(ctx, &commands.StartOptions{
			ContainerNames: names,
			All:            cmd.Bool("all"),
			Rootful:        rootful,
			JSON:           jsonOutput,
		})
	})
}
