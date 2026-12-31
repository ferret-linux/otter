//nolint:goconst // CLI flag names are declarative and repeated with create's
package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ui"
)

// Flags of create that imply others: create expands them, and so does a
// clone's list of the flags it was given.
//
//nolint:gochecknoglobals // immutable flag table
var cloneImpliedFlags = map[string][]string{
	"unshare-all": {
		"unshare-devsys", "unshare-groups", "unshare-ipc",
		"unshare-netns", "unshare-process", "unshare-host-fs", "unshare-tmpfs",
	},
	"initsystem": {"unshare-groups", "unshare-process", "unshare-tmpfs"},
}

func newCloneCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:                      "clone",
		Aliases:                   []string{"pup", "pp"},
		Usage:                     "Make a new box from an existing one",
		DisableSliceFlagSeparator: true,
		Flags: append([]cli.Flag{
			&cli.StringFlag{Name: "as", Usage: "Name of the new box"},
			&cli.StringFlag{Name: "from", Aliases: []string{"f"}, Value: "box", Usage: "box (copy its files) or image (start fresh)"},
			&cli.BoolFlag{Name: "stop", Aliases: []string{"st"}, Usage: "Stop a running box, and start it again after"},
			&cli.BoolFlag{Name: flagNoApply, Aliases: []string{"na"}, Usage: flagNoApplyUsage},
			&cli.BoolFlag{Name: "reuse-home", Aliases: []string{"rh"}, Usage: "Use the box's own home folder"},
			&cli.BoolFlag{Name: "shared-home", Aliases: []string{"sh"}, Usage: "Use your real home"},
			&cli.BoolFlag{Name: "duplicate-home", Aliases: []string{"dh"}, Usage: "Copy the box's home into the new one"},
			&cli.BoolFlag{Name: "include-exports", Aliases: []string{"ie"}, Usage: "Export the box's apps and binaries again"},
		}, createFlags(cfg)...),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return cloneAction(ctx, cmd, cfg)
		},
	}
}

func cloneAction(ctx context.Context, cmd *cli.Command, cfg *config.Values) error {
	args := cmd.Args().Slice()
	if len(args) != 1 || args[0] == "" {
		return errors.New("clone takes exactly one box name")
	}
	manager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}
	opts := commands.CloneOptions{
		Source:         args[0],
		As:             cmd.String("as"),
		From:           cmd.String("from"),
		Stop:           cmd.Bool("stop"),
		NoApply:        cmd.Bool(flagNoApply),
		IncludeExports: cmd.Bool("include-exports"),
		Rootful:        cmd.Bool(flagRoot),
		JSON:           cmd.Bool(flagJSON),
		Home: commands.CloneHomeChoice{
			Path:      cmd.String("home"),
			Reuse:     cmd.Bool("reuse-home"),
			Shared:    cmd.Bool("shared-home"),
			Duplicate: cmd.Bool("duplicate-home"),
		},
		Overrides: cloneOverridesFromCLI(cmd),
	}
	var progress *ui.Progress
	if opts.JSON {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
		progress = ui.NewJSONProgress()
	}
	if err := commands.NewCloneCommand(cfg, manager, progress).Run(ctx, cmd.Root().Writer, opts); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

// cloneOverridesFromCLI reads the create flags given to clone. --home is
// the clone's home choice, not an override.
func cloneOverridesFromCLI(cmd *cli.Command) commands.CloneOverrides {
	set := map[string]bool{}
	for _, flag := range commands.CloneOverrideFlags() {
		if flag != "home" && cmd.IsSet(flag) {
			set[flag] = true
		}
	}
	for flag, implied := range cloneImpliedFlags {
		if !cmd.IsSet(flag) {
			continue
		}
		if slices.Contains(commands.CloneOverrideFlags(), flag) {
			set[flag] = true
		}
		// Off, it implies nothing: the box keeps what it had on its own.
		if cmd.Bool(flag) {
			for _, name := range implied {
				set[name] = true
			}
		}
	}
	return commands.CloneOverrides{Options: createOptionsFromCLI(cmd), Set: set}
}
