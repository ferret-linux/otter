package cli

import (
	"context"
	"errors"
	"os"
	"slices"

	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager/providers"
	"github.com/ferret-linux/otter/pkg/daemon"
)

// daemonNames are otter daemon's name and aliases.
func daemonNames() []string { return []string{"daemon", "dmn", "dn"} }

// IsDaemonCommand reports whether name is otter daemon or an alias.
func IsDaemonCommand(name string) bool { return slices.Contains(daemonNames(), name) }

func newDaemonCommand(cfg *config.Values) *cli.Command {
	cc := &CommandComposer[config.Values]{cfg: cfg}
	return &cli.Command{
		Name:    daemonNames()[0],
		Aliases: daemonNames()[1:],
		Usage:   "Run and query the otter daemons",
		Commands: []*cli.Command{
			cc.apply(newDaemonRunCommand, withUsageErrorHandler, withEveryEngine),
			cc.apply(newDaemonStatusCommand, withUsageErrorHandler, withEveryEngine),
			cc.apply(newDaemonWatchCommand, withUsageErrorHandler, withEveryEngine),
		},
	}
}

// withEveryEngine refuses --container-manager: the daemons cover every
// installed engine.
func withEveryEngine(_ *config.Values, cmd *cli.Command) *cli.Command {
	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if c.Root().IsSet("container-manager") {
			return nil, errors.New("the daemons cover every installed engine: drop --container-manager")
		}
		if c.Args().Len() > 0 {
			return nil, errors.New(c.Name + " takes no arguments")
		}
		if prev != nil {
			return prev(ctx, c)
		}
		return ctx, nil
	}
	return cmd
}

func newDaemonRunCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "run",
		Aliases: []string{"srv", "sv"},
		Usage:   "Run a daemon in the foreground",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "system", Aliases: []string{"s"}, Usage: "Run the system daemon, as root"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Bool("system") {
				return commands.RunSystemDaemon(ctx, commands.SystemDaemonOptions{
					Dir:       daemon.SystemDir,
					Installed: providers.InstalledTypes(),
					Build:     providers.NewByType,
					Log:       cmd.Root().ErrWriter,
				})
			}
			return commands.RunUserDaemon(ctx, commands.UserDaemonOptions{
				Installed: providers.InstalledTypes(),
				Build:     providers.NewByType,
				SystemDir: daemon.SystemDir,
				Log:       cmd.Root().ErrWriter,
			})
		},
	}
}

func newDaemonStatusCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "status",
		Aliases: []string{"sts", "st"},
		Usage:   "Show the daemons' health",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return commands.RunDaemonStatus(ctx, cmd.Root().Writer, cmd.Bool(flagJSON))
		},
	}
}

func newDaemonWatchCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "watch",
		Aliases: []string{"wch", "wt"},
		Usage:   "Stream your boxes and each change",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			redraw := cmd.Root().Writer == os.Stdout && term.IsTerminal(int(os.Stdout.Fd()))
			return commands.RunDaemonWatch(ctx, cmd.Root().Writer, cmd.Bool(flagJSON), redraw)
		},
	}
}
