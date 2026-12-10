package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager/providers"
	"github.com/ferret-linux/otter/pkg/daemon"
	"github.com/ferret-linux/otter/pkg/rootcheck"
	"github.com/ferret-linux/otter/pkg/services"
	"github.com/ferret-linux/otter/pkg/ttyutil"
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
			cc.apply(newDaemonInstallCommand, withUsageErrorHandler, withEveryEngine),
			cc.apply(newDaemonUninstallCommand, withUsageErrorHandler, withEveryEngine),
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
			redraw := cmd.Root().Writer == os.Stdout && ttyutil.IsTerminal(os.Stdout)
			return commands.RunDaemonWatch(ctx, cmd.Root().Writer, cmd.Bool(flagJSON), redraw)
		},
	}
}

// The daemon service flags.
const (
	flagAccount   = "account"
	flagInit      = "init"
	flagRunitDir  = "runit-dir"
	flagEnableNow = "enable-now"
	// flagEnginePath carries the user daemon's PATH, found by the account
	// that asked, to the install run again as root.
	flagEnginePath = "engine-path"
	// flagEscalated marks a run through the escalator, which must not run
	// itself again.
	flagEscalated = "escalated"
)

func daemonAccountFlag(verb string) cli.Flag {
	return &cli.StringFlag{Name: flagAccount, Aliases: []string{"a"},
		Usage: "The account whose user daemon to " + verb}
}

func newDaemonInstallCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "install",
		Aliases: []string{"ins", "in"},
		Usage:   "Install the daemons as system services",
		Flags: []cli.Flag{
			daemonAccountFlag("install"),
			&cli.StringFlag{Name: flagInit, Aliases: []string{"i"}, Value: services.Auto,
				Usage: "The init: auto, systemd, openrc, runit or dinit"},
			&cli.StringFlag{Name: flagRunitDir, Aliases: []string{"rd"}, Usage: "The folder runit's runsvdir supervises"},
			&cli.BoolFlag{Name: flagReplace, Aliases: []string{"e"}, Usage: "Update services an earlier install wrote"},
			&cli.BoolFlag{Name: flagEnableNow, Aliases: []string{"en"}, Usage: "Register and start the services"},
			&cli.BoolFlag{Name: flagNoApply, Aliases: []string{"na"}, Usage: flagNoApplyUsage},
			&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
			&cli.StringFlag{Name: flagEnginePath, Hidden: true},
			&cli.BoolFlag{Name: flagEscalated, Hidden: true},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			opts := daemonServiceOptions(cmd)
			opts.Init, opts.RunitDir = cmd.String(flagInit), cmd.String(flagRunitDir)
			opts.Replace, opts.EnableNow = cmd.Bool(flagReplace), cmd.Bool(flagEnableNow)
			if !opts.NoApply && os.Geteuid() != 0 {
				return runDaemonServiceAsRoot(ctx, cmd, opts)
			}
			return commands.RunDaemonInstall(ctx, cmd.Root().Writer, opts)
		},
	}
}

func newDaemonUninstallCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "uninstall",
		Aliases: []string{"uns", "un"},
		Usage:   "Remove an account's user daemon service",
		Flags: []cli.Flag{
			daemonAccountFlag("remove"),
			&cli.BoolFlag{Name: flagNoApply, Aliases: []string{"na"}, Usage: flagNoApplyUsage},
			&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
			&cli.BoolFlag{Name: flagEscalated, Hidden: true},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			opts := daemonServiceOptions(cmd)
			if !opts.NoApply && os.Geteuid() != 0 {
				return runDaemonServiceAsRoot(ctx, cmd, opts)
			}
			return commands.RunDaemonUninstall(ctx, cmd.Root().Writer, opts)
		},
	}
}

func daemonServiceOptions(cmd *cli.Command) commands.DaemonServiceOptions {
	return commands.DaemonServiceOptions{
		Account: cmd.String(flagAccount), Path: cmd.String(flagEnginePath),
		NoApply: cmd.Bool(flagNoApply), JSON: cmd.Bool(flagJSON),
	}
}

// runDaemonServiceAsRoot runs the install or uninstall again as root
// through the escalator, for the account that asked and with the engine
// folders it finds, and exits as it does: one prompt covers every root
// write.
func runDaemonServiceAsRoot(ctx context.Context, cmd *cli.Command, opts commands.DaemonServiceOptions) error {
	if cmd.Bool(flagEscalated) {
		return errors.New("the escalator didn't run otter as root: set a working one with --sudo-command")
	}
	account, err := commands.ServiceAccount(ctx, opts.Account)
	if err != nil {
		return err //nolint:wrapcheck // worded by commands
	}
	escalator, err := rootcheck.Validate(ctx, cmd.Root().String("sudo-command"))
	if err != nil {
		return fmt.Errorf("cannot run as root: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find otter's executable: %w", err)
	}
	args := []string{exe, "daemon", cmd.Name, "--" + flagEscalated, "--" + flagAccount, account}
	if cmd.Name == "install" {
		args = append(args, "--"+flagEnginePath, commands.EnginePath(), "--"+flagInit, opts.Init)
		if opts.RunitDir != "" {
			args = append(args, "--"+flagRunitDir, opts.RunitDir)
		}
		for flag, set := range map[string]bool{flagReplace: opts.Replace, flagEnableNow: opts.EnableNow} {
			if set {
				args = append(args, "--"+flag)
			}
		}
	}
	if opts.JSON {
		args = append(args, "--"+flagJSON)
	}
	root := exec.CommandContext(ctx, escalator, args...)
	root.Stdin, root.Stdout, root.Stderr = os.Stdin, cmd.Root().Writer, cmd.Root().ErrWriter
	if err := root.Run(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return &ExitStatusError{Code: exit.ExitCode()}
		}
		return fmt.Errorf("run %s: %w", escalator, err)
	}
	return nil
}
