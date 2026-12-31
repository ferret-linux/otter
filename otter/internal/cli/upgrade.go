//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

func newUpgradeCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "upgrade",
		Aliases: []string{"ug", "upd"},
		Usage:   "Upgrade packages in containers",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "all",
				Aliases: []string{"a"},
				Usage:   "Use all containers",
			},
			&cli.BoolFlag{
				Name:    "running",
				Aliases: []string{"g"},
				Usage:   "Only running containers",
			},
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return upgradeAction(ctx, cmd, cfg)
		},
	}
}

func upgradeAction(ctx context.Context, cmd *cli.Command, cfg *config.Values) error {
	return runContainerCommand(ctx, cmd, "failed to upgrade containers", func(cm containermanager.ContainerManager, names []string, rootful, jsonOutput bool) (*commands.BatchResult, error) {
		return commands.NewUpgradeCommand(cfg, cm).Execute(ctx, &commands.UpgradeOptions{
			ContainerNames: names,
			All:            cmd.Bool("all"),
			Running:        cmd.Bool("running"),
			Rootful:        rootful,
			JSON:           jsonOutput,
		})
	})
}
