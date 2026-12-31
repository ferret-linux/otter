//nolint:goconst,dupl // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

func newPauseCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "pause",
		Aliases: []string{"hlt", "zz"},
		Usage:   "Pause running containers",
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
		Action: pauseAction,
	}
}

func pauseAction(ctx context.Context, cmd *cli.Command) error {
	return runContainerCommand(ctx, cmd, "failed to pause container", func(cm containermanager.ContainerManager, names []string, rootful, jsonOutput bool) (*commands.BatchResult, error) {
		return commands.NewPauseCommand(cm).Execute(ctx, &commands.PauseOptions{
			ContainerNames: names,
			All:            cmd.Bool("all"),
			Rootful:        rootful,
			JSON:           jsonOutput,
		})
	})
}
