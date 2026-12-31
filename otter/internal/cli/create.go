//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ui"
)

func newCreateCommand(cfg *config.Values) *cli.Command {
	return &cli.Command{
		Name:                      "create",
		Aliases:                   []string{"bld", "mk"},
		Usage:                     "Create new containers",
		DisableSliceFlagSeparator: true,
		Flags:                     createFlags(cfg),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return createAction(ctx, cmd, cfg)
		},
	}
}

func createAction(ctx context.Context, cmd *cli.Command, cfg *config.Values) error {
	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	args := cmd.Args().Slice()
	if len(args) > 1 {
		return errors.New("too many arguments; expected one container name")
	}
	opts := createOptionsFromCLI(cmd)
	opts.ContainerName = firstName(args)
	if !cmd.IsSet("home") {
		opts.ContainerHomePrefix = cfg.DefaultHomePrefix
	}
	if !cmd.IsSet("always-pull") {
		opts.ContainerAlwaysPull = cfg.DefaultAlwaysPull
	}

	var progress *ui.Progress
	if opts.JSON {
		progress = ui.NewJSONProgress()
	}
	createCmd := commands.NewCreateCommand(cfg, containerManager, progress)
	if _, err := createCmd.Execute(ctx, opts); err != nil {
		return fmt.Errorf("create command failed: %w", err)
	}

	return nil
}

// createFlags are create's flags; clone takes them too, to change what its
// copy gets.
//
//nolint:funlen // function length is acceptable for CLI flag definitions
func createFlags(cfg *config.Values) []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{
			Name:    "image",
			Aliases: []string{"i"},
			Usage:   "Image to use for the container",
		},
		&cli.StringFlag{
			Name:    "hostname",
			Aliases: []string{"n"},
			Usage:   "Hostname for the container",
		},
		&cli.StringFlag{
			Name:    "shell",
			Aliases: []string{"s"},
			Usage:   "Shell to use inside the container",
		},
		&cli.BoolFlag{
			Name:    "always-pull",
			Aliases: []string{"q"},
			Usage:   "Pull image even if it exists locally",
		},
		&cli.StringFlag{
			Name:    "home",
			Aliases: []string{"o"},
			Usage:   "Custom HOME directory for the container",
		},
		&cli.StringFlag{
			Name:    "home-mapping",
			Aliases: []string{"hm"},
			Usage:   "How the home is shared on rootless docker/nerdctl: auto, acl, fuse or chown",
		},
		&cli.StringSliceFlag{
			Name:    "volume",
			Aliases: []string{"v"},
			Usage:   "Additional volumes to add to the container",
		},
		&cli.StringSliceFlag{
			Name:    "additional-flags",
			Aliases: []string{"a"},
			Usage:   "Extra flags for manager",
		},
		&cli.StringSliceFlag{
			Name:    "additional-packages",
			Aliases: []string{"ap"},
			Usage:   "Additional packages to install during container setup",
		},
		&cli.StringFlag{
			Name:    "post-init-hooks",
			Aliases: []string{"ip"},
			Usage:   "Commands to run at end of container initialization",
		},
		&cli.StringFlag{
			Name:    "pre-init-hooks",
			Aliases: []string{"ih"},
			Usage:   "Commands to run at start of container initialization",
		},
		&cli.BoolFlag{
			Name:    "initsystem",
			Aliases: []string{"is"},
			Usage:   "Setup & start an initsystem during container setup",
			Value:   cfg.DefaultInitSystem,
		},
		&cli.StringFlag{
			Name:    "memory",
			Aliases: []string{"m"},
			Usage:   "Memory limit for the container (e.g. 512m, 2g)",
		},
		&cli.StringFlag{
			Name:    "swap",
			Aliases: []string{"w"},
			Usage:   "Swap on top of --memory (e.g. 0, 512m, 2g)",
		},
		&cli.StringFlag{
			Name:    "cpuset",
			Aliases: []string{"cs"},
			Usage:   "CPUs the container may run on (e.g. 0-3, 0,2)",
		},
		&cli.IntFlag{
			Name:    "pids-limit",
			Aliases: []string{"pl"},
			Usage:   "Maximum number of processes in the container",
		},
		&cli.IntFlag{
			Name:    "cpu-threads",
			Aliases: []string{"t"},
			Usage:   "Number of CPU threads the container can use",
		},
		&cli.StringFlag{
			Name:    "gpu",
			Aliases: []string{"g"},
			Usage:   "GPU mode: mesa, nvidia, or nvidia-toolkit",
		},
		&cli.BoolFlag{
			Name:    "no-userns-limit",
			Aliases: []string{"l"},
			Usage:   "Skip the size-capped userns range for podman",
			// settings.userns-nolimit is the default; an explicit
			// --no-userns-limit=false still restores the limit.
			Value: cfg.DefaultUsernsNoLimit,
		},
		&cli.StringFlag{
			Name:    "platform",
			Aliases: []string{"p"},
			Usage:   "Specify the target platform, e.g. linux/arm64",
		},
		&cli.BoolFlag{
			Name:    "unshare-devsys",
			Aliases: []string{"ud"},
			Usage:   "Do not share host devices and sysfs dirs",
		},
		&cli.BoolFlag{
			Name:    "unshare-groups",
			Aliases: []string{"ug"},
			Usage:   "Do not forward user's additional groups into container",
		},
		&cli.BoolFlag{
			Name:    "unshare-ipc",
			Aliases: []string{"ui"},
			Usage:   "Do not share IPC namespace with host",
		},
		&cli.BoolFlag{
			Name:    "unshare-netns",
			Aliases: []string{"un"},
			Usage:   "Do not share net namespace with host",
		},
		&cli.BoolFlag{
			Name:    "unshare-process",
			Aliases: []string{"up"},
			Usage:   "Do not share process namespace with host",
		},
		&cli.BoolFlag{
			Name:    "unshare-host-fs",
			Aliases: []string{"uh"},
			Usage:   "Do not share the host root filesystem at /run/host",
		},
		&cli.BoolFlag{
			Name:    "unshare-tmpfs",
			Aliases: []string{"ut"},
			Usage:   "Do not share the host's /tmp",
		},
		&cli.BoolFlag{
			Name:    "unshare-all",
			Aliases: []string{"ua"},
			Usage:   "Activate all unshare flags",
		},
		&cli.BoolFlag{
			Name:    "no-entry",
			Aliases: []string{"e"},
			Usage:   "Skip host container entry",
			// preferences.no-entry is the default; an explicit
			// --no-entry=false still generates the entry.
			Value: cfg.DefaultNoEntry,
		},
		&cli.BoolFlag{
			Name:    flagJSON,
			Aliases: []string{"j"},
			Usage:   flagJSONUsage,
		},
		&cli.BoolFlag{
			Name:  "disable-root-password-i-fully-understand-the-risks-and-accept-the-responsibilities",
			Usage: "Disable root password; throwaway boxes only.",
		},
	}
}

// createOptionsFromCLI reads create's flags into create options.
func createOptionsFromCLI(cmd *cli.Command) commands.CreateOptions {
	initSystem := cmd.Bool("initsystem")
	return commands.CreateOptions{
		ContainerImage:          cmd.String("image"),
		ContainerHostname:       cmd.String("hostname"),
		UnshareNetNs:            cmd.Bool("unshare-netns") || cmd.Bool("unshare-all"),
		UnshareDevsys:           cmd.Bool("unshare-devsys") || cmd.Bool("unshare-all"),
		UnshareGroups:           cmd.Bool("unshare-groups") || cmd.Bool("unshare-all") || initSystem,
		UnshareIpc:              cmd.Bool("unshare-ipc") || cmd.Bool("unshare-all"),
		UnshareProcess:          cmd.Bool("unshare-process") || cmd.Bool("unshare-all") || initSystem,
		UnshareHostFs:           cmd.Bool("unshare-host-fs") || cmd.Bool("unshare-all"),
		UnshareTmpfs:            cmd.Bool("unshare-tmpfs") || cmd.Bool("unshare-all") || initSystem,
		AdditionalFlags:         cmd.StringSlice("additional-flags"),
		AdditionalVolumes:       cmd.StringSlice("volume"),
		AdditionalPackages:      cmd.StringSlice("additional-packages"),
		Nopasswd:                cmd.Bool("disable-root-password-i-fully-understand-the-risks-and-accept-the-responsibilities"),
		ContainerUserCustomHome: cmd.String("home"),
		Init:                    initSystem,
		GPU:                     cmd.String("gpu"),
		NoUsernsLimit:           cmd.Bool("no-userns-limit"),
		Memory:                  cmd.String("memory"),
		CPUThreads:              cmd.Int("cpu-threads"),
		Swap:                    cmd.String("swap"),
		Cpuset:                  cmd.String("cpuset"),
		PidsLimit:               cmd.Int("pids-limit"),
		HomeMapping:             cmd.String("home-mapping"),
		ContainerInitHook:       cmd.String("post-init-hooks"),
		ContainerPreInitHook:    cmd.String("pre-init-hooks"),
		ContainerShell:          cmd.String("shell"),
		ContainerPlatform:       cmd.String("platform"),
		GenerateEntry:           !cmd.Bool("no-entry"),
		Rootful:                 cmd.Bool("root"),
		ContainerAlwaysPull:     cmd.Bool("always-pull"),
		JSON:                    cmd.Bool(flagJSON),
	}
}
