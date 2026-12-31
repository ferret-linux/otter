//nolint:goconst,dupl // CLI flag/command names are declarative; restart/stop intentionally mirror each other
package cli

import (
	"context"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

func newStopCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "stop",
		Aliases: []string{"end", "ko"},
		Usage:   "Stop running containers",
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
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: stopAction,
	}
}

func stopAction(ctx context.Context, cmd *cli.Command) error {
	return runContainerCommand(ctx, cmd, "failed to stop containers", func(cm containermanager.ContainerManager, names []string, rootful, jsonOutput bool) (*commands.BatchResult, error) {
		return commands.NewStopCommand(cm).Execute(ctx, &commands.StopOptions{
			ContainerNames: names,
			All:            cmd.Bool("all"),
			Force:          cmd.Bool("force"),
			Rootful:        rootful,
			JSON:           jsonOutput,
		})
	})
}
