//nolint:goconst // CLI flag names are declarative and repeated with create's
package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ui"
)

func newModifyCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "modify",
		Aliases: []string{"mod", "md"},
		Usage:   "Change a box without recreating it",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "home", Aliases: []string{"o"}, Usage: "Use this folder as the box's home"},
			&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
			&cli.StringFlag{Name: "swap", Aliases: []string{"w"}, Usage: "Swap on top of memory (e.g. 0, 512m, 2g)"},
			&cli.StringFlag{Name: "cpuset", Aliases: []string{"cs"}, Usage: "CPUs the box may run on (e.g. 0-3, 0,2)"},
			&cli.StringFlag{Name: "memory", Aliases: []string{"m"}, Usage: "Memory limit (e.g. 512m, 2g)"},
			&cli.BoolFlag{Name: "restart", Aliases: []string{"rs"}, Usage: "Restart a running box so a home change applies now"},
			&cli.BoolFlag{Name: flagNoApply, Aliases: []string{"na"}, Usage: flagNoApplyUsage},
			&cli.StringFlag{Name: "ephemeral", Aliases: []string{"ep"}, Usage: "Make it ephemeral with this removal policy"},
			&cli.IntFlag{Name: "pids-limit", Aliases: []string{"pl"}, Usage: "Maximum number of processes"},
			&cli.IntFlag{Name: "cpu-threads", Aliases: []string{"t"}, Usage: "Number of CPU threads"},
			&cli.BoolFlag{Name: "shared-home", Aliases: []string{"sh"}, Usage: "Use your real home"},
			&cli.BoolFlag{Name: "no-ephemeral", Aliases: []string{"ne"}, Usage: "Make it a normal box again"},
			&cli.StringFlag{
				Name: "home-mapping", Aliases: []string{"hm"},
				Usage: "How the home is shared on rootless docker/nerdctl: auto, acl, fuse or chown",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return modifyAction(ctx, cmd, cfg)
		},
	}
}

func modifyAction(ctx context.Context, cmd *cli.Command, cfg *config.Values) error {
	args := cmd.Args().Slice()
	if len(args) != 1 || args[0] == "" {
		return errors.New("modify takes exactly one box name")
	}
	manager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}
	// A relative --home is taken from where you are.
	home := cmd.String("home")
	if home != "" {
		abs, err := filepath.Abs(home)
		if err != nil {
			return fmt.Errorf("--home %q: %w", home, err)
		}
		home = abs
	}
	opts := commands.ModifyOptions{
		Name:        args[0],
		Memory:      cmd.String("memory"),
		Swap:        cmd.String("swap"),
		Cpuset:      cmd.String("cpuset"),
		Home:        home,
		HomeMapping: cmd.String("home-mapping"),
		Ephemeral:   cmd.String("ephemeral"),
		NoEphemeral: cmd.Bool("no-ephemeral"),
		CPUThreads:  cmd.Int("cpu-threads"),
		PidsLimit:   cmd.Int("pids-limit"),
		SharedHome:  cmd.Bool("shared-home"),
		Restart:     cmd.Bool("restart"),
		NoApply:     cmd.Bool(flagNoApply),
		Rootful:     cmd.Bool(flagRoot),
		JSON:        cmd.Bool(flagJSON),
	}
	if opts.JSON {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}
	if err := commands.NewModifyCommand(cfg, manager).Run(ctx, cmd.Root().Writer, opts); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
