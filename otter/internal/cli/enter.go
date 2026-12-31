package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

func newEnterCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:                      "enter",
		Aliases:                   []string{"tty", "sh"},
		Usage:                     "Enter running containers",
		DisableSliceFlagSeparator: true,
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  "no-tty",
				Usage: "Run without a pseudo-TTY",
			},
			&cli.BoolFlag{
				Name:    "clean-path",
				Aliases: []string{"c"},
				Usage:   "Keep the container's native PATH",
				Value:   cfg.DefaultCleanPath,
			},
			&cli.StringSliceFlag{
				Name:    "additional-flags",
				Aliases: []string{"a"},
				Usage:   "Extra flags for manager",
			},
			&cli.BoolFlag{
				Name:    "background",
				Aliases: []string{"b"},
				Usage:   "Run in background without tty",
			},
			&cli.BoolFlag{
				Name:    "no-workdir",
				Aliases: []string{"n"},
				Usage:   "Start from container home",
				Value:   cfg.DefaultNoWorkDir,
			},
			&cli.StringSliceFlag{
				Name:    "add-env",
				Aliases: []string{"e"},
				Usage:   "Copy NAME or set NAME=value",
			},
			&cli.BoolFlag{
				Name:    "empty-env",
				Aliases: []string{"s"},
				Usage:   "Do not copy host environment",
			},
			&cli.BoolFlag{
				Name:    "wait",
				Aliases: []string{"w"},
				Usage:   "Wait for setup to finish",
			},
		},
		Action: enterAction,
	}
}

func enterAction(ctx context.Context, cmd *cli.Command) error {
	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	args := cmd.Args().Slice()
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return errors.New("container name is required")
	}
	options := commands.EnterOptions{
		ContainerName:   args[0],
		AdditionalFlags: cmd.StringSlice("additional-flags"),
		CustomCommand:   cmd.Args().Tail(),
		AddEnv:          cmd.StringSlice("add-env"),
		Background:      cmd.Bool("background"),
		NoTTY:           cmd.Bool("no-tty"),
		CleanPath:       cmd.Bool("clean-path"),
		EmptyEnv:        cmd.Bool("empty-env"),
		NoWorkDir:       cmd.Bool("no-workdir"),
		Wait:            cmd.Bool("wait"),
	}

	_, err := commands.NewEnterCommand(containerManager).Execute(ctx, options)
	if enterExit, ok := errors.AsType[*commands.EnterCommandExitError](err); ok {
		// Exit like the command itself, as a local command would.
		return &ExitStatusError{Code: enterExit.Code}
	}
	if err != nil {
		return fmt.Errorf("failed to execute enter command: %w", err)
	}
	return nil
}
