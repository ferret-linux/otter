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

func newBackupCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "backup",
		Aliases: []string{"bak", "bk"},
		Usage:   "Write backup archives",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "output",
				Aliases: []string{"o"},
				Usage:   "Archive output path",
			},
			&cli.StringFlag{
				Name:    "format",
				Aliases: []string{"f"},
				Usage:   "Archive format: ocl, ocb, or ocx",
			},
			&cli.BoolFlag{
				Name:    "no-home",
				Aliases: []string{"n"},
				Usage:   "Omit custom home payload",
			},
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return backupAction(ctx, cmd, cfg)
		},
	}
}

func backupAction(ctx context.Context, cmd *cli.Command, cfg *config.Values) error {
	args := cmd.Args().Slice()
	if len(args) != 1 || args[0] == "" {
		return errors.New("backup requires exactly one container name")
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

	opts := commands.BackupOptions{
		Name:    args[0],
		Output:  cmd.String("output"),
		Format:  cmd.String("format"),
		NoHome:  cmd.Bool("no-home"),
		JSON:    jsonOutput,
		Rootful: cmd.Bool("root"),
	}
	if err := commands.NewBackupCommand(cfg, containerManager).Run(ctx, cmd.Root().Writer, opts); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
