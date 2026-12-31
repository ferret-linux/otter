//nolint:goconst // CLI flag names are declarative and repeated with create's
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ui"
)

func newEphemeralCommand(cfg *config.Values) *cli.Command {
	cc := &CommandComposer[config.Values]{cfg: cfg}
	list := cc.apply(newEphemeralListCommand, withUsageErrorHandler)
	sweep := cc.apply(newEphemeralSweepCommand, withUsageErrorHandler)

	// Every create flag but --no-entry: a dip never makes an entry.
	createOnes := slices.DeleteFunc(createFlags(cfg), func(f cli.Flag) bool {
		return slices.Contains(f.Names(), "no-entry")
	})
	return &cli.Command{
		Name:                      "ephemeral",
		Aliases:                   []string{"dip", "dp"},
		Usage:                     "Create throwaway containers",
		DisableSliceFlagSeparator: true,
		Commands:                  []*cli.Command{list, sweep},
		Flags: append([]cli.Flag{
			&cli.StringFlag{Name: flagName, Aliases: []string{"nm"}, Usage: "Name of the box; generated if not given"},
			&cli.StringFlag{Name: "rm-policy", Aliases: []string{"rp"}, Usage: "When to remove it: exit, stop, boot, runs:N, idle:D"},
			&cli.StringFlag{Name: "clone", Aliases: []string{"cl"}, Usage: "Make it a copy of this box"},
			&cli.StringFlag{Name: "from", Aliases: []string{"f"}, Value: "box", Usage: "With --clone: box (copy its files) or image"},
			&cli.BoolFlag{Name: "stop", Aliases: []string{"st"}, Usage: "With --clone: stop a running box, start it after"},
			&cli.BoolFlag{Name: "duplicate-home", Aliases: []string{"dh"}, Usage: "With --clone: copy the box's home"},
		}, createOnes...),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return ephemeralAction(ctx, cmd, cfg)
		},
	}
}

func ephemeralAction(ctx context.Context, cmd *cli.Command, cfg *config.Values) error {
	manager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}
	args := cmd.Args().Slice()
	// Words after the first -- are the command; any word before it is a
	// mistake, and never a name, so names and subcommands can't clash.
	// urfave drops the --, so the command is counted in os.Args.
	command := 0
	if i := slices.Index(os.Args, "--"); i >= 0 {
		command = len(os.Args) - i - 1
	}
	if len(args) > command {
		return fmt.Errorf("unknown word '%s': name the box with --name %s, or run a command after --", args[0], args[0])
	}
	if !cmd.IsSet("clone") {
		for _, flag := range []string{"from", "stop", "duplicate-home"} {
			if cmd.IsSet(flag) {
				return fmt.Errorf("--%s is for --clone", flag)
			}
		}
	}
	create := createOptionsFromCLI(cmd)
	opts := commands.DipOptions{
		Name:               cmd.String(flagName),
		Policy:             cmd.String("rm-policy"),
		Create:             create,
		Clone:              cmd.String("clone"),
		CloneFrom:          cmd.String("from"),
		CloneStop:          cmd.Bool("stop"),
		CloneDuplicateHome: cmd.Bool("duplicate-home"),
		CloneOverrides:     cloneOverridesFromCLI(cmd),
		Command:            args,
	}
	var progress *ui.Progress
	if create.JSON {
		progress = ui.NewJSONProgress()
	}
	code, err := commands.NewDipCommand(cfg, manager, progress).Execute(ctx, opts)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	if code != 0 {
		return &ExitStatusError{Code: code}
	}
	return nil
}

func newEphemeralListCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "list",
		Aliases: []string{"lst", "ls"},
		Usage:   "List ephemeral containers",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			manager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
			if !ok {
				return errors.New("container manager not found in context")
			}
			if cmd.Args().Len() > 0 {
				return errors.New("list takes no arguments")
			}
			return commands.RunDipList(ctx, manager, cmd.Root().Writer, cmd.Bool(flagJSON))
		},
	}
}

func newEphemeralSweepCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "sweep",
		Aliases: []string{"swp", "sw"},
		Usage:   "Apply every removal policy now",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
			&cli.BoolFlag{Name: flagNoApply, Aliases: []string{"na"}, Usage: flagNoApplyUsage},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			manager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
			if !ok {
				return errors.New("container manager not found in context")
			}
			if cmd.Args().Len() > 0 {
				return errors.New("sweep takes no arguments")
			}
			return commands.RunDipSweep(ctx, manager, cmd.Root().Writer, !cmd.Bool(flagNoApply), cmd.Bool(flagJSON))
		},
	}
}
