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

func newExportsCommand(cfg *config.Values) *cli.Command {
	cc := &CommandComposer[config.Values]{cfg: cfg}

	list := cc.apply(newExportsListCommand, withUsageErrorHandler)
	rebuild := cc.apply(newExportsRebuildCommand, withUsageErrorHandler)
	prune := cc.apply(newExportsPruneCommand, withUsageErrorHandler)
	deleteCmd := cc.apply(newExportsDeleteCommand, withUsageErrorHandler)

	return &cli.Command{
		Name:     "exports",
		Aliases:  []string{"exp"},
		Usage:    "Manage host export index",
		Commands: []*cli.Command{list, rebuild, prune, deleteCmd},
	}
}

func newExportsListCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "list",
		Aliases: []string{"ls"},
		Usage:   "List all recorded exports",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  flagJSON,
				Usage: flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			result, err := commands.NewExportsListCommand().Execute(ctx, commands.ExportsListOptions{
				JSON: cmd.Bool(flagJSON),
			})
			if err != nil {
				return fmt.Errorf("failed to list exports: %w", err)
			}
			if cmd.Bool(flagJSON) {
				if err := commands.WriteExportsListJSON(cmd.Root().Writer, result.Exports); err != nil {
					return fmt.Errorf("failed to write exports list JSON: %w", err)
				}
			}
			return nil
		},
	}
}

func newExportsRebuildCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:  "rebuild",
		Usage: "Rebuild index from markers",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{
				Name:  flagScanPath,
				Usage: "Extra export path to scan",
			},
			&cli.BoolFlag{
				Name:  flagJSON,
				Usage: flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			jsonOutput := cmd.Bool(flagJSON)
			result, err := commands.NewExportsRebuildCommand().Execute(ctx, commands.ExportsRebuildOptions{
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
				"exports rebuild failed",
			); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
}

func newExportsPruneCommand(cfg *config.Values) *cli.Command {
	prune := &cli.Command{
		Name:  "prune",
		Usage: "Drop stale records and orphans",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{
				Name:  flagScanPath,
				Usage: "Extra export path to scan",
			},
			&cli.BoolFlag{
				Name:    "root",
				Aliases: []string{"r"},
				Usage:   "Include rootful owners",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			opts := commands.ExportsPruneOptions{
				ScanPaths: cmd.StringSlice(flagScanPath),
				Root:      cmd.Bool("root"),
				JSON:      cmd.Bool(flagJSON),
			}
			if cmd.Bool("no-apply") {
				return runExportsPrunePlan(ctx, cmd, opts)
			}
			result, err := commands.NewExportsPruneCommand().Execute(ctx, opts)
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
				"exports prune failed",
			); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
	return withPlanMode(cfg, withPlanFlags(cfg, withApplyJSONOK(cfg, prune)))
}

func runExportsPrunePlan(ctx context.Context, cmd *cli.Command, opts commands.ExportsPruneOptions) error {
	envelope, err := commands.PlanExportsPrune(ctx, opts)
	if err != nil {
		return fmt.Errorf("failed to plan exports prune: %w", err)
	}
	if cmd.Bool(flagJSON) {
		if err := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); err != nil {
			return fmt.Errorf("failed to write exports prune plan: %w", err)
		}
	} else {
		result := envelope.Results[0]
		fmt.Fprintf(cmd.Root().Writer, "Would prune exports: %s\n", result.Detail)
	}
	if !envelope.OK {
		return fmt.Errorf("exports prune plan failed: %d target(s)", envelope.Summary.Failed)
	}
	return nil
}

func newExportsDeleteCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:      "delete",
		Aliases:   []string{"rm"},
		Usage:     "Delete one export by path",
		ArgsUsage: "<path>",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  flagJSON,
				Usage: flagJSONUsage,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 1 {
				return errors.New("expected exactly one export path")
			}
			result, err := commands.NewExportsDeleteCommand().Execute(ctx, commands.ExportsDeleteOptions{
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
				"exports delete failed",
			); err != nil {
				return fmt.Errorf("%w", err)
			}
			return nil
		},
	}
}
