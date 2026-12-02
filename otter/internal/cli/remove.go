//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
)

func newRemoveCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "remove",
		Aliases: []string{"del", "rm"},
		Usage:   "Remove containers",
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
				Name:    "rm-home",
				Aliases: []string{"m"},
				Usage:   "Remove custom home directory",
			},
			&cli.BoolFlag{
				Name:    "bypass-lock",
				Aliases: []string{"b"},
				Usage:   "Remove even when locked",
			},
			&cli.BoolFlag{
				Name:    "prune",
				Aliases: []string{"c"},
				Usage:   "Remove exports and leftovers",
			},
		},

		Action: removeAction,
	}
}

func removeAction(ctx context.Context, cmd *cli.Command) error {
	names, err := splitNames(cmd.Args().Slice())
	if err != nil {
		return err
	}
	options := commands.RmOptions{
		Force:          cmd.Bool("force"),
		BypassLock:     cmd.Bool("bypass-lock"),
		All:            cmd.Bool("all"),
		RemoveHome:     cmd.Bool("rm-home"),
		Prune:          cmd.Bool("prune"),
		Root:           cmd.Bool("root"),
		JSON:           cmd.Bool(flagJSON),
		ContainerNames: names,
	}

	if cmd.Bool("no-apply") {
		return runRemovePlan(ctx, cmd, options)
	}

	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}
	rmCommand := commands.NewRmCommand(containerManager)
	if !cmd.Bool(flagJSON) {
		_, err := rmCommand.Execute(ctx, options)
		if err != nil {
			return fmt.Errorf("failed to execute rm command: %w", err)
		}
		return nil
	}
	result, err := rmCommand.ExecuteReportOnly(ctx, options)
	if err := commands.WriteActionEnvelopeResult(
		cmd.Root().Writer,
		result.Envelope("remove"),
		err,
		commands.ActionEnvelopeScope{
			Manager: containerManager.Name(),
			Rootful: options.Root,
		},
		"remove failed",
	); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func runRemovePlan(ctx context.Context, cmd *cli.Command, options commands.RmOptions) error {
	reader, ok := planReaderFromContext(ctx)
	if !ok {
		return errors.New("plan reader not found in context")
	}
	envelope, err := commands.PlanRemove(ctx, reader, options)
	if err != nil {
		return fmt.Errorf("failed to plan remove: %w", err)
	}
	if cmd.Bool(flagJSON) {
		if err := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); err != nil {
			return fmt.Errorf("failed to write remove plan: %w", err)
		}
	} else {
		printRemovePlan(cmd, envelope)
	}
	if !envelope.OK {
		return fmt.Errorf("remove plan failed: %d target(s)", envelope.Summary.Failed)
	}
	return nil
}

func printRemovePlan(cmd *cli.Command, envelope commands.ActionEnvelope) {
	for _, result := range envelope.Results {
		switch result.Status {
		case commands.ActionWouldChange:
			fmt.Fprintf(cmd.Root().Writer, "Would remove: %s\n", result.Name)
			if result.RemoveHome {
				fmt.Fprintf(cmd.Root().Writer, "Would delete home: %s\n", result.Home)
			}
			if result.PruneExports && result.Exports > 0 {
				fmt.Fprintf(cmd.Root().Writer, "Would prune exports: %d records\n", result.Exports)
			}
		case commands.ActionSkipped:
			fmt.Fprintf(cmd.Root().Writer, "Would skip: %s (%s)\n", result.Name, result.StatusCode)
		case commands.ActionFailed:
			fmt.Fprintf(cmd.Root().Writer, "Failed: %s (%s)\n", result.Name, result.StatusCode)
		}
	}
}
