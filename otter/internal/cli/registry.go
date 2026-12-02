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
	"github.com/ferret-linux/otter/pkg/ui"
)

func newRegistryCommand(cfg *config.Values) *cli.Command {
	cc := &CommandComposer[config.Values]{cfg: cfg}

	pull := cc.apply(
		newRegistryPullCommand,
		withUsageErrorHandler,
		withRootRootful,
		withContainerManager,
	)

	remove := cc.apply(
		newRegistryRemoveCommand,
		withUsageErrorHandler,
		withRootRootful,
		withContainerManager,
	)

	list := cc.apply(
		newRegistryListCommand,
		withUsageErrorHandler,
		withRootRootful,
		withContainerManager,
	)

	return &cli.Command{
		Name:     "registry",
		Aliases:  []string{"hub", "rg"},
		Usage:    "Browse and manage otter images",
		Commands: []*cli.Command{list, pull, remove},
	}
}

func newRegistryListCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "list",
		Aliases: []string{"lst", "ls"},
		Usage:   "List otter images available in the registry",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "all",
				Aliases: []string{"a"},
				Usage:   "Include disabled images",
			},
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: registryListAction,
	}
}

func registryListAction(ctx context.Context, cmd *cli.Command) error {
	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	if err := commands.NewRegistryListCommand(containerManager).Execute(ctx, commands.RegistryListOptions{
		All:  cmd.Bool("all"),
		JSON: cmd.Bool(flagJSON),
	}); err != nil {
		return fmt.Errorf("failed to list registry: %w", err)
	}
	return nil
}

func newRegistryPullCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "pull",
		Aliases: []string{"get", "pl"},
		Usage:   "Pull otter images from the registry",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "all",
				Aliases: []string{"a"},
				Usage:   "Pull all missing enabled images",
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
		Action: registryPullAction,
	}
}

func registryPullAction(ctx context.Context, cmd *cli.Command) error {
	return runRegistryAction(ctx, cmd, "registry pull", "failed to pull from registry",
		func(ctx context.Context, cm containermanager.ContainerManager, names []string, rootful, jsonOutput bool) (commands.ActionEnvelope, error) {
			result, err := commands.NewRegistryPullCommand(cm).Execute(ctx, commands.RegistryPullOptions{
				Names:   names,
				All:     cmd.Bool("all"),
				Force:   cmd.Bool("force"),
				Rootful: rootful,
				JSON:    jsonOutput,
			})
			return result.Envelope(), err
		})
}

func newRegistryRemoveCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "remove",
		Aliases: []string{"del", "rm"},
		Usage:   "Remove otter images from the local registry cache",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "all",
				Aliases: []string{"a"},
				Usage:   "Remove all cached images",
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
		Action: registryRemoveAction,
	}
}

func registryRemoveAction(ctx context.Context, cmd *cli.Command) error {
	return runRegistryAction(ctx, cmd, "registry remove", "failed to remove from registry",
		func(ctx context.Context, cm containermanager.ContainerManager, names []string, rootful, jsonOutput bool) (commands.ActionEnvelope, error) {
			result, err := commands.NewRegistryRemoveCommand(cm).Execute(ctx, commands.RegistryRemoveOptions{
				Names:   names,
				All:     cmd.Bool("all"),
				Force:   cmd.Bool("force"),
				Rootful: rootful,
				JSON:    jsonOutput,
			})
			return result.Envelope(), err
		})
}

// runRegistryAction owns the wiring shared by registry pull and remove:
// manager lookup, name parsing, logger silencing, and apply-mode envelopes.
func runRegistryAction(
	ctx context.Context,
	cmd *cli.Command,
	command string,
	failMsg string,
	execute func(context.Context, containermanager.ContainerManager, []string, bool, bool) (commands.ActionEnvelope, error),
) error {
	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	names, err := splitNames(cmd.Args().Slice())
	if err != nil {
		return err
	}

	rootful := cmd.Bool("root")
	jsonOutput := cmd.Bool(flagJSON)
	if jsonOutput {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}
	envelope, err := execute(ctx, containerManager, names, rootful, jsonOutput)
	if !jsonOutput {
		if err != nil {
			return fmt.Errorf("%s: %w", failMsg, err)
		}
		return nil
	}
	if err := commands.WriteActionEnvelopeResult(
		cmd.Root().Writer,
		envelope,
		err,
		commands.ActionEnvelopeScope{},
		command+" failed",
	); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
