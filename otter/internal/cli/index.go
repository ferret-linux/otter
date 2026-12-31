//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
)

func newIndexCommand(cfg *config.Values) *cli.Command {
	cc := &CommandComposer[config.Values]{cfg: cfg}

	list := cc.apply(newIndexListCommand, withUsageErrorHandler)
	launch := cc.apply(newIndexLaunchCommand, withUsageErrorHandler)
	rebuild := cc.apply(newIndexRebuildCommand, withUsageErrorHandler)
	prune := cc.apply(
		newIndexPruneCommand,
		withUsageErrorHandler,
		withPlanFlags,
		withApplyJSONOK,
		withPlanMode,
	)
	deleteCmd := cc.apply(newIndexDeleteCommand, withUsageErrorHandler)

	return &cli.Command{
		Name:     "index",
		Aliases:  []string{"idx", "ix"},
		Usage:    "Manage host export index",
		Commands: []*cli.Command{list, launch, rebuild, prune, deleteCmd},
	}
}

func newIndexLaunchCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:      "launch",
		Usage:     "Launch an exported app",
		ArgsUsage: "<path>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 1 {
				return errors.New("expected exactly one exported desktop entry path")
			}
			if err := commands.LaunchIndexedApp(ctx, cmd.Args().First()); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
}

func newIndexListCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "list",
		Aliases: []string{"ls", "lst"},
		Usage:   "List all recorded exports",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			opts := commands.IndexListOptions{JSON: cmd.Bool(flagJSON)}
			if err := commands.NewIndexListCommand().Run(ctx, cmd.Root().Writer, opts); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
}

func newIndexRebuildCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "rebuild",
		Aliases: []string{"mk", "bld"},
		Usage:   "Rebuild index from markers",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{
				Name:    flagScanPath,
				Aliases: []string{"s"},
				Usage:   "Extra export path to scan",
			},
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			opts := commands.IndexRebuildOptions{ScanPaths: cmd.StringSlice(flagScanPath), JSON: cmd.Bool(flagJSON)}
			if err := commands.NewIndexRebuildCommand().Run(ctx, cmd.Root().Writer, opts); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
}

func newIndexPruneCommand(_ *config.Values) *cli.Command {
	prune := &cli.Command{
		Name:    "prune",
		Aliases: []string{"pn", "prn"},
		Usage:   "Drop stale records and orphans",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{
				Name:    flagScanPath,
				Aliases: []string{"s"},
				Usage:   "Extra export path to scan",
			},
			&cli.BoolFlag{
				Name:    "root",
				Aliases: []string{"r"},
				Usage:   "Include rootful owners",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			opts := commands.IndexPruneOptions{
				ScanPaths: cmd.StringSlice(flagScanPath),
				Root:      cmd.Bool(flagRoot),
				JSON:      cmd.Bool(flagJSON),
			}
			if cmd.Bool(flagNoApply) {
				if err := commands.RunIndexPrunePlan(ctx, cmd.Root().Writer, opts); err != nil {
					return fmt.Errorf("%w", err)
				}
				return nil
			}
			if err := commands.NewIndexPruneCommand().Run(ctx, cmd.Root().Writer, opts); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
	return prune
}

func newIndexDeleteCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:      "delete",
		Aliases:   []string{"rm", "del"},
		Usage:     "Delete one export by path",
		ArgsUsage: "<path>",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 1 {
				return errors.New("expected exactly one export path")
			}
			opts := commands.IndexDeleteOptions{Path: cmd.Args().First()}
			if err := commands.NewIndexDeleteCommand().Run(ctx, cmd.Root().Writer, opts, cmd.Bool(flagJSON)); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
}
