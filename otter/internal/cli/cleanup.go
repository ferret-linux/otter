//nolint:goconst // CLI flag usages are declarative and intentionally repeated with their help entries
package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/rootcheck"
)

func newCleanupCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "cleanup",
		Aliases: []string{"gc", "mop"},
		Usage:   "Clean up host leftovers",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "no-apply",
				Aliases: []string{"p"},
				Usage:   "Plan only; make no changes",
			},
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
			&cli.BoolFlag{
				Name:    flagAllManagers,
				Aliases: []string{"a"},
				Usage:   "Include all installed managers",
			},
			&cli.BoolFlag{
				Name:    "images",
				Aliases: []string{"i"},
				Usage:   "Allow image deletion",
			},
			&cli.StringSliceFlag{
				Name:    flagScanPath,
				Aliases: []string{"s"},
				Usage:   "Extra export path to scan",
			},
		},
		Action: cleanupAction,
	}
}

func cleanupAction(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() > 0 {
		return fmt.Errorf("unexpected argument %q", cmd.Args().First())
	}

	opts := commands.CleanupOptions{
		Apply:       !cmd.Bool("no-apply"),
		JSON:        cmd.Bool(flagJSON),
		AllManagers: cmd.Bool(flagAllManagers),
		Images:      cmd.Bool("images"),
		Root:        cmd.Bool("root"),
		ScanPaths:   cmd.StringSlice(flagScanPath),
		ManagerType: cmd.Root().String("container-manager"),
		SudoCommand: cmd.Root().String("sudo-command"),
	}

	//nolint:nestif // escalation branches are intentionally explicit for plan vs apply
	if opts.Root {
		if opts.Apply {
			resolved, err := rootcheck.Validate(ctx, opts.SudoCommand)
			if err != nil {
				return fmt.Errorf("cannot run in root mode: %w", err)
			}
			if err := cmd.Root().Set("sudo-command", resolved); err != nil {
				return fmt.Errorf("failed to apply resolved escalator: %w", err)
			}
			ctx = withEscalator(ctx, resolved)
			opts.SudoCommand = resolved
		} else {
			resolved, err := rootcheck.Resolve(opts.SudoCommand)
			if err != nil {
				return fmt.Errorf("cannot plan rootful cleanup: %w", err)
			}
			opts.SudoCommand = resolved
		}
	}

	result, err := commands.NewCleanupCommand().Execute(ctx, opts)
	if err != nil {
		return fmt.Errorf("failed to execute cleanup: %w", err)
	}
	if err := commands.PrintCleanupResult(result, opts.JSON); err != nil {
		return fmt.Errorf("failed to print cleanup report: %w", err)
	}
	if result.HasHardProblems() {
		return errors.New("cleanup finished with problems")
	}
	return nil
}
