//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
)

func newIndexCommand(cfg *config.Values) *cli.Command {
	cc := &CommandComposer[config.Values]{cfg: cfg}

	list := cc.apply(newIndexListCommand, withUsageErrorHandler)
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
		Commands: []*cli.Command{list, rebuild, prune, deleteCmd},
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
			result, err := commands.NewIndexListCommand().Execute(ctx, commands.IndexListOptions{
				JSON: cmd.Bool(flagJSON),
			})
			if err != nil {
				return fmt.Errorf("failed to list exports: %w", err)
			}
			if cmd.Bool(flagJSON) {
				if err := commands.WriteIndexListJSON(cmd.Root().Writer, result.Exports); err != nil {
					return fmt.Errorf("failed to write index list JSON: %w", err)
				}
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
			jsonOutput := cmd.Bool(flagJSON)
			result, err := commands.NewIndexRebuildCommand().Execute(ctx, commands.IndexRebuildOptions{
				ScanPaths: cmd.StringSlice(flagScanPath),
				JSON:      jsonOutput,
			})
			if err != nil {
				return fmt.Errorf("failed to rebuild export index: %w", err)
			}
			if !jsonOutput {
				return nil
			}
			if err := commands.WriteActionEnvelopeResult(
				cmd.Root().Writer,
				result.Envelope(),
				nil,
				commands.ActionEnvelopeScope{},
				"index rebuild failed",
			); err != nil {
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
				Root:      cmd.Bool("root"),
				JSON:      cmd.Bool(flagJSON),
			}
			if cmd.Bool("no-apply") {
				return runIndexPrunePlan(ctx, cmd, opts)
			}
			result, err := commands.NewIndexPruneCommand().Execute(ctx, opts)
			if err != nil {
				return fmt.Errorf("failed to prune exports: %w", err)
			}
			if !cmd.Bool(flagJSON) {
				return nil
			}
			if err := commands.WriteActionEnvelopeResult(
				cmd.Root().Writer,
				result.Envelope(),
				nil,
				commands.ActionEnvelopeScope{},
				"index prune failed",
			); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
	return prune
}

func runIndexPrunePlan(ctx context.Context, cmd *cli.Command, opts commands.IndexPruneOptions) error {
	envelope, err := commands.PlanIndexPrune(ctx, opts)
	if err != nil {
		return fmt.Errorf("failed to plan index prune: %w", err)
	}
	if cmd.Bool(flagJSON) {
		if err := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); err != nil {
			return fmt.Errorf("failed to write index prune plan: %w", err)
		}
	} else {
		result := envelope.Results[0]
		fmt.Fprintf(cmd.Root().Writer, "Would prune exports: %s\n", result.Detail)
	}
	if !envelope.OK {
		return fmt.Errorf("index prune plan failed: %d target(s)", envelope.Summary.Failed)
	}
	return nil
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
			result, err := commands.NewIndexDeleteCommand().Execute(ctx, commands.IndexDeleteOptions{
				Path: cmd.Args().First(),
			})
			if err != nil {
				return fmt.Errorf("failed to delete export: %w", err)
			}
			if !cmd.Bool(flagJSON) {
				return nil
			}
			if err := commands.WriteActionEnvelopeResult(
				cmd.Root().Writer,
				result.Envelope(),
				nil,
				commands.ActionEnvelopeScope{},
				"index delete failed",
			); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
}
