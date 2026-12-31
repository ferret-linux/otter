package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"github.com/reynard-linux/otter/internal/cli"
	"github.com/reynard-linux/otter/internal/insidecontainer"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ui"
)

func main() {
	if err := run(); err != nil {
		if exitStatus, ok := errors.AsType[*cli.ExitStatusError](err); ok {
			os.Exit(exitStatus.Code)
		}
		os.Exit(1)
	}
}

func run() error {
	// A session's helper inside a box runs before anything otter's own
	// commands need: it must start the session's command at once, often as
	// container root.
	if len(os.Args) > 1 && os.Args[1] == containermanager.SessionCommand {
		return &cli.ExitStatusError{Code: insidecontainer.RunSession(os.Args[2:])}
	}
	// home-map is run by otter-init as container root, and the system
	// daemon runs as root: that is their job.
	if os.Getuid() == 0 && (len(os.Args) < 2 || (os.Args[1] != cli.HomeMapCommand && !cli.IsDaemonCommand(os.Args[1]))) {
		ui.DefaultLogger.Error("running as root is highly unsupported; use the per-command --root flag on supported commands")
	}

	cfg, err := config.LoadValues()
	if err != nil {
		// The CLI's exit handler is not installed yet at this point, so
		// report the failure here or it would be completely silent.
		ui.DefaultLogger.Error("failed to load configuration", "error", err)
		//nolint:wrapcheck // main reports errors as-is
		return err
	}

	// SIGINT register
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := cli.NewRootCommand(cfg)

	// Some urfave/cli paths (for example an unknown command with --help)
	// return an error without calling the root ExitErrHandler. Report those
	// errors here so they are never completely silent.
	reported := false
	ctx = cli.WithErrorReportFlag(ctx, &reported)
	err = cmd.Run(ctx, os.Args)
	if err != nil && !reported {
		ui.DefaultLogger.Error(err)
	}

	//nolint:wrapcheck // main reports errors as-is
	return err
}
