package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

func newInspectCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "inspect",
		Aliases: []string{"ck", "pry", "info"},
		Usage:   "Show container information",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    flagJSON,
				Aliases: []string{"j"},
				Usage:   flagJSONUsage,
			},
		},
		Action: inspectAction,
	}
}

func inspectAction(ctx context.Context, cmd *cli.Command) error {
	cm, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	args := cmd.Args().Slice()
	if len(args) > 1 {
		return errors.New("too many arguments; expected one container name")
	}
	inspectCmd := commands.NewInspectCommand(cm)
	if err := inspectCmd.Execute(ctx, commands.InspectOptions{
		ContainerName: firstName(args),
		Manager:       cm.Name(),
		JSON:          cmd.Bool(flagJSON),
	}); err != nil {
		return fmt.Errorf("failed to inspect container: %w", err)
	}
	return nil
}
