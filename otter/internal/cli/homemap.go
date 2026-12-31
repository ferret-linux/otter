package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/homemap"
)

// HomeMapCommand is the hidden command otter-init runs, as container root
// inside a rootless docker or nerdctl container, to share the home with
// the container user.
const HomeMapCommand = "home-map"

// homeMapUnsupported is home-map acl's exit status when the home's
// filesystem has no POSIX ACLs, so otter-init tries the next mode.
const homeMapUnsupported = 3

func homeMapIDFlags() []cli.Flag {
	return []cli.Flag{
		&cli.Uint32Flag{Name: "uid", Usage: "The container user's UID", Required: true},
		&cli.Uint32Flag{Name: "gid", Usage: "The container user's GID", Required: true},
	}
}

func newHomeMapCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:     HomeMapCommand,
		Usage:    "Share a home with the container user (run by otter-init)",
		Hidden:   true,
		Commands: []*cli.Command{newHomeMapACLCommand(), newHomeMapServeCommand()},
	}
}

func newHomeMapACLCommand() *cli.Command {
	return &cli.Command{
		Name:      "acl",
		Usage:     "Give the container user ACL entries on a home",
		ArgsUsage: "<dir>",
		Flags: append(homeMapIDFlags(), &cli.BoolFlag{
			Name:  "recursive",
			Usage: "Also grant entries to everything already in the home",
		}),
		Action: func(_ context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 1 {
				return errors.New("home-map acl takes one folder")
			}
			skipped, err := homemap.GrantACL(cmd.Args().First(), cmd.Uint32("uid"), cmd.Uint32("gid"), cmd.Bool("recursive"))
			if errors.Is(err, homemap.ErrUnsupported) {
				fmt.Fprintln(os.Stderr, "unsupported")
				return &ExitStatusError{Code: homeMapUnsupported}
			}
			if err != nil {
				return fmt.Errorf("home-map acl: %w", err)
			}
			if skipped > 0 {
				fmt.Fprintf(os.Stdout, "skipped %d\n", skipped)
			}
			return nil
		},
	}
}

func newHomeMapServeCommand() *cli.Command {
	return &cli.Command{
		Name:      "serve",
		Usage:     "Serve a home layer that shows your files as the container user's",
		ArgsUsage: "<raw> <mountpoint>",
		Flags:     homeMapIDFlags(),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 2 {
				return errors.New("home-map serve takes the raw home and the mountpoint")
			}
			if err := homemap.Serve(ctx, cmd.Args().Get(0), cmd.Args().Get(1), cmd.Uint32("uid"), cmd.Uint32("gid")); err != nil {
				return fmt.Errorf("home-map serve: %w", err)
			}
			return nil
		},
	}
}
