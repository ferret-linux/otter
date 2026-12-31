//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/rootcheck"
	"github.com/reynard-linux/otter/pkg/ui"
)

func newAssembleCommand(cfg *config.Values) *cli.Command {
	cc := &CommandComposer[config.Values]{cfg: cfg}

	planOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withPlanFlags,
		withApplyJSONOK,
		withPlanMode,
		withAssembleRootlessOnly,
	}

	create := cc.apply(newAssembleCreateCommand, planOpts...)
	remove := cc.apply(newAssembleRemoveCommand, planOpts...)

	return &cli.Command{
		Name:     "assemble",
		Aliases:  []string{"dmk", "am"},
		Usage:    "Manage containers by manifest",
		Commands: []*cli.Command{create, remove},
	}
}

func withAssembleRootlessOnly(_ *config.Values, cmd *cli.Command) *cli.Command {
	cmd.Flags = append(cmd.Flags, &cli.BoolFlag{
		Name:  "rootless-only",
		Usage: "Reject selected rootful boxes",
	})
	return cmd
}

func newAssembleCreateCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "create",
		Aliases: []string{"bld", "mk"},
		Usage:   "Create boxes from manifest",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "file",
				Aliases: []string{"f"},
				Usage:   "Manifest path (required)",
			},
			&cli.BoolFlag{
				Name:    "replace",
				Aliases: []string{"e"},
				Usage:   "Replace matching boxes",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return assembleAction(ctx, cmd, cfg, false)
		},
	}
}

func newAssembleRemoveCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "remove",
		Aliases: []string{"del", "rm"},
		Usage:   "Remove boxes from manifest",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "file",
				Aliases: []string{"f"},
				Usage:   "Manifest path (required)",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return assembleAction(ctx, cmd, cfg, true)
		},
	}
}

func assembleAction(ctx context.Context, cmd *cli.Command, cfg *config.Values, deleteFlag bool) error {
	names, err := splitNames(cmd.Args().Slice())
	if err != nil {
		return err
	}

	opts := commands.AssembleOptions{
		ManifestPath: cmd.String("file"),
		BoxNames:     names,
		Delete:       deleteFlag,
		Replace:      cmd.Bool("replace"),
		DryRun:       cmd.Bool(flagNoApply),
		JSON:         cmd.Bool(flagJSON),
	}
	items, needsRoot, err := commands.ReadAssembleManifest(ctx, cfg, opts, cmd.Root().Reader)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	if needsRoot && cmd.Bool("rootless-only") {
		return errors.New("rootful boxes are forbidden by --rootless-only")
	}
	opts.Items = items
	if opts.JSON {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}

	sudoCommand := escalatorFromContext(ctx)
	if sudoCommand == "" {
		sudoCommand = cmd.Root().String("sudo-command")
	}
	opts.SudoCommand = sudoCommand
	if opts.DryRun {
		reader, err := buildAssemblePlanReader(ctx, cmd, needsRoot)
		if err != nil {
			return err
		}
		if err := commands.RunAssemblePlan(ctx, cmd.Root().Writer, cfg, reader, opts); err != nil {
			return fmt.Errorf("%w", err)
		}
		return nil
	}

	if needsRoot && sudoCommand == config.Autodetect {
		// Rootful boxes need a concrete escalate program for the manager
		// clones; resolve it once for both those clones and the options.
		resolved, err := rootcheck.Validate(ctx, sudoCommand)
		if err != nil {
			return fmt.Errorf("failed to resolve privilege escalator: %w", err)
		}
		sudoCommand = resolved
		if err := cmd.Root().Set("sudo-command", resolved); err != nil {
			return fmt.Errorf("failed to apply resolved escalator: %w", err)
		}
		ctx = withEscalator(ctx, resolved)
	}

	opts.SudoCommand = sudoCommand
	containerManager, err := buildContainerManager(
		ctx,
		cmd.Root().String("container-manager"),
		sudoCommand,
		false,
	)
	if err != nil {
		return err
	}

	if err := commands.NewAssembleCommand(cfg, containerManager).Run(ctx, cmd.Root().Writer, opts); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
