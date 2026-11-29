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
		Aliases:  []string{"reg"},
		Usage:    "Browse and manage otter images",
		Commands: []*cli.Command{list, pull, remove},
	}
}

func newRegistryListCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "list",
		Aliases: []string{"ls"},
		Usage:   "List otter images available in the registry",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "all",
				Aliases: []string{"a"},
				Usage:   "Include disabled images",
			},
			&cli.BoolFlag{
				Name:    "json",
				Aliases: []string{"j"},
				Usage:   "Output as JSON",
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
		JSON: cmd.Bool("json"),
	}); err != nil {
		return fmt.Errorf("failed to list registry: %w", err)
	}
	return nil
}

func newRegistryPullCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "pull",
		Aliases: []string{"pl"},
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
				Name:  flagJSON,
				Usage: flagJSONUsage,
			},
		},
		Action: registryPullAction,
	}
}

//nolint:dupl // pull and remove share the same apply-envelope plumbing
func registryPullAction(ctx context.Context, cmd *cli.Command) error {
	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	names, err := splitNames(cmd.Args().Slice())
	if err != nil {
		return err
	}

	opts := commands.RegistryPullOptions{
		Names:   names,
		All:     cmd.Bool("all"),
		Force:   cmd.Bool("force"),
		Rootful: cmd.Bool("root"),
		JSON:    cmd.Bool(flagJSON),
	}
	if opts.JSON {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}
	result, err := commands.NewRegistryPullCommand(containerManager).Execute(ctx, opts)
	if !opts.JSON {
		if err != nil {
			return fmt.Errorf("failed to pull from registry: %w", err)
		}
		return nil
	}
	var results []commands.ActionResult
	if err == nil && result != nil {
		results = result.Results
	}
	return writeRegistryEnvelope(cmd, "registry pull", results, err)
}

func newRegistryRemoveCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "remove",
		Aliases: []string{"rm"},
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
				Name:  flagJSON,
				Usage: flagJSONUsage,
			},
		},
		Action: registryRemoveAction,
	}
}

//nolint:dupl // pull and remove share the same apply-envelope plumbing
func registryRemoveAction(ctx context.Context, cmd *cli.Command) error {
	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	names, err := splitNames(cmd.Args().Slice())
	if err != nil {
		return err
	}

	opts := commands.RegistryRemoveOptions{
		Names:   names,
		All:     cmd.Bool("all"),
		Force:   cmd.Bool("force"),
		Rootful: cmd.Bool("root"),
		JSON:    cmd.Bool(flagJSON),
	}
	if opts.JSON {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}
	result, err := commands.NewRegistryRemoveCommand(containerManager).Execute(ctx, opts)
	if !opts.JSON {
		if err != nil {
			return fmt.Errorf("failed to remove from registry: %w", err)
		}
		return nil
	}
	var results []commands.ActionResult
	if err == nil && result != nil {
		results = result.Results
	}
	return writeRegistryEnvelope(cmd, "registry remove", results, err)
}

func writeRegistryEnvelope(
	cmd *cli.Command,
	command string,
	results []commands.ActionResult,
	err error,
) error {
	var scopeErrors []commands.ActionError
	if err != nil {
		scopeErrors = append(scopeErrors, commands.ActionError{
			StatusCode: commands.StatusCodeManagerError,
			Detail:     commands.SanitizeDetail(err.Error()),
		})
	}
	envelope := commands.NewActionEnvelope(command, false, results, scopeErrors)
	if writeErr := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); writeErr != nil {
		return fmt.Errorf("failed to write %s JSON: %w", command, writeErr)
	}
	if !envelope.OK {
		return fmt.Errorf("%s failed: %d target(s)", command, envelope.Summary.Failed)
	}
	return nil
}
