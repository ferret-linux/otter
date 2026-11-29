//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/containermanager/providers"
)

func newListCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "list",
		Aliases: []string{"ls"},
		Usage:   "List all containers",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
			&cli.BoolFlag{
				Name:  flagAllManagers,
				Usage: "List containers from all installed managers",
			},
		},
		Action: listAction,
	}
}

// withAllManagersConflict rejects the one global override that cannot apply
// when every installed engine is queried. IsSet checks explicit input only, so
// the configured default is not mistaken for a conflict.
func withAllManagersConflict(_ *config.Values, cmd *cli.Command) *cli.Command {
	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if c.Bool(flagAllManagers) && c.IsSet("container-manager") {
			return nil, errors.New("--all-managers cannot be combined with --container-manager")
		}
		if prev != nil {
			var err error
			ctx, err = prev(ctx, c)
			if err != nil {
				return nil, err
			}
		}
		return ctx, nil
	}
	return cmd
}

func listAction(ctx context.Context, cmd *cli.Command) error {
	if cmd.Bool(flagAllManagers) {
		return listAllManagersAction(ctx, cmd)
	}

	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	result, err := commands.NewListCommand(containerManager).Execute(ctx, commands.ListOptions{})
	if err != nil {
		return fmt.Errorf("failed to execute list command: %w", err)
	}

	if cmd.Bool(flagJSON) {
		if err := commands.PrintListJSON(result); err != nil {
			return fmt.Errorf("failed to print list as JSON: %w", err)
		}
		return nil
	}

	commands.PrintList(result)
	return nil
}

func listAllManagersAction(ctx context.Context, cmd *cli.Command) error {
	opts := commands.ListAllManagersOptions{
		Root:      cmd.Bool("root"),
		Escalator: escalatorFromContext(ctx),
	}
	envelope := commands.ListAllManagers(ctx, opts, installedManagerTypes(), providers.NewByType)

	if cmd.Bool(flagJSON) {
		if err := commands.WriteAllManagersListJSON(os.Stdout, envelope); err != nil {
			return fmt.Errorf("failed to write all-managers list JSON: %w", err)
		}
	} else {
		commands.PrintAllManagersList(envelope)
	}

	if len(envelope.Errors) > 0 {
		return commands.ErrAllManagersScopeFailures
	}
	return nil
}

// installedManagerTypes follows cleanup's engine order so repeated runs emit
// the same manager sequence. Managers that are not installed are skipped.
func installedManagerTypes() []string {
	var installed []string
	for _, managerType := range []string{"podman", "nerdctl", "docker"} {
		if _, err := exec.LookPath(managerType); err == nil {
			installed = append(installed, managerType)
		}
	}
	return installed
}
