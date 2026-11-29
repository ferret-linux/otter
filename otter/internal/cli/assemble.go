//nolint:goconst // CLI flag/command names are declarative and intentionally repeated with their aliases/usage
package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/manifest"
	"github.com/ferret-linux/otter/pkg/rootcheck"
)

func newAssembleCommand(cfg *config.Values) *cli.Command {
	create := &cli.Command{
		Name:    "create",
		Aliases: []string{"mk"},
		Usage:   "Create boxes from manifest",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "file",
				Aliases: []string{"f"},
				Usage:   "Manifest path (required)",
			},
			&cli.BoolFlag{
				Name:    "replace",
				Aliases: []string{"R"},
				Usage:   "Replace matching boxes",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return assembleAction(ctx, cmd, cfg, false)
		},
	}
	create = withPlanMode(cfg, withPlanFlags(cfg, withApplyJSONOK(cfg, create)))

	remove := &cli.Command{
		Name:    "remove",
		Aliases: []string{"rm"},
		Usage:   "Remove boxes from manifest",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "file",
				Aliases: []string{"f"},
				Usage:   "Manifest path (required)",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return assembleAction(ctx, cmd, cfg, true)
		},
	}
	remove = withPlanMode(cfg, withPlanFlags(cfg, withApplyJSONOK(cfg, remove)))

	return &cli.Command{
		Name:     "assemble",
		Aliases:  []string{"dmf"},
		Usage:    "Manage containers by manifest",
		Commands: []*cli.Command{create, remove},
	}
}

//nolint:gocognit,funlen // apply and plan branches stay explicit for auditability
func assembleAction(ctx context.Context, cmd *cli.Command, cfg *config.Values, deleteFlag bool) error {
	names, err := splitNames(cmd.Args().Slice())
	if err != nil {
		return err
	}

	if cmd.String("file") == "" {
		return errors.New("manifest path is required, use --file to specify it")
	}

	// Peek at the manifest before resolving an escalator: assemble has no
	// --root flag, but an all-rootless manifest must still work on hosts with
	// no privilege escalation program installed.
	items, err := manifest.Parse(ctx, cmd.String("file"))
	if err != nil {
		return fmt.Errorf("failed to parse manifest file: %w", err)
	}
	needsRoot, err := manifest.RequiresRoot(items, names, cfg.DefaultRootful)
	if err != nil {
		return fmt.Errorf("invalid box selection: %w", err)
	}

	dryRun := cmd.Bool("no-apply")
	sudoCommand := escalatorFromContext(ctx)
	if sudoCommand == "" {
		sudoCommand = cmd.Root().String("sudo-command")
	}
	if dryRun {
		reader, err := buildAssemblePlanReader(ctx, cmd, needsRoot)
		if err != nil {
			return err
		}
		opts := commands.AssembleOptions{
			ManifestPath: cmd.String("file"),
			Items:        items,
			SudoCommand:  sudoCommand,
			BoxNames:     names,
			Delete:       deleteFlag,
			Replace:      cmd.Bool("replace"),
			DryRun:       true,
			JSON:         cmd.Bool(flagJSON),
		}
		return runAssemblePlan(ctx, cmd, cfg, reader, opts)
	}
	if needsRoot && sudoCommand == autodetectEscalator {
		// Rootful boxes need a concrete escalate program for the manager
		// clones; resolve it once for both those clones and the options.
		resolved, err := rootcheck.Validate(ctx, sudoCommand)
		if err != nil {
			return fmt.Errorf("failed to resolve privilege escalator: %w", err)
		}
		sudoCommand = resolved
		if err := cmd.Root().Set("sudo-command", resolved); err != nil {
			return fmt.Errorf("failed to apply resolved escalator: %w", err)
		}
		ctx = withEscalator(ctx, resolved)
	}

	opts := commands.AssembleOptions{
		ManifestPath: cmd.String("file"),
		Items:        items,
		SudoCommand:  sudoCommand,
		BoxNames:     names,
		JSON:         cmd.Bool(flagJSON),
	}
	if deleteFlag {
		opts.Delete = true
	} else {
		opts.Replace = cmd.Bool("replace")
	}

	containerManager, err := buildContainerManager(
		ctx,
		cmd.Root().String("container-manager"),
		sudoCommand,
		false,
	)
	if err != nil {
		return err
	}

	assembleCmd := commands.NewAssembleCommand(cfg, containerManager)

	result, err := assembleCmd.Execute(ctx, opts)
	if !cmd.Bool(flagJSON) {
		if err != nil {
			return fmt.Errorf("failed to execute assemble command: %w", err)
		}
		return nil
	}
	command := "assemble create"
	if deleteFlag {
		command = "assemble remove"
	}
	var results []commands.ActionResult
	var scopeErrors []commands.ActionError
	if result != nil {
		results = result.Results
	}
	if err != nil {
		scopeErrors = append(scopeErrors, commands.ActionError{
			StatusCode: commands.StatusCodeManagerError,
			Detail:     commands.SanitizeDetail(err.Error()),
		})
	}
	envelope := commands.NewActionEnvelope(command, false, results, scopeErrors)
	if err := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); err != nil {
		return fmt.Errorf("failed to write assemble JSON: %w", err)
	}
	if !envelope.OK {
		return fmt.Errorf("assemble failed: %d target(s)", envelope.Summary.Failed)
	}
	return nil
}

func runAssemblePlan(ctx context.Context, cmd *cli.Command, cfg *config.Values, reader commands.PlanReader, opts commands.AssembleOptions) error {
	envelope, err := commands.PlanAssemble(ctx, cfg, reader, opts)
	if err != nil {
		return fmt.Errorf("failed to plan assemble: %w", err)
	}
	if cmd.Bool(flagJSON) {
		if err := commands.WriteActionEnvelope(cmd.Root().Writer, envelope); err != nil {
			return fmt.Errorf("failed to write assemble plan: %w", err)
		}
	} else {
		printAssemblePlan(cmd, envelope)
	}
	if !envelope.OK {
		return fmt.Errorf("assemble plan failed: %d target(s)", envelope.Summary.Failed)
	}
	return nil
}

func printAssemblePlan(cmd *cli.Command, envelope commands.ActionEnvelope) {
	for _, result := range envelope.Results {
		switch result.Status {
		case commands.ActionWouldChange:
			verb := "create"
			if result.Replaced {
				verb = "replace"
			} else if result.Action == "remove" {
				verb = "remove"
			}
			fmt.Fprintf(cmd.Root().Writer, "Would %s: %s\n", verb, result.Name)
			if result.Home != "" {
				fmt.Fprintf(cmd.Root().Writer, "Home: %s\n", result.Home)
			}
			if result.Exports > 0 {
				fmt.Fprintf(cmd.Root().Writer, "Would touch exports: %d records\n", result.Exports)
			}
		case commands.ActionSkipped:
			fmt.Fprintf(cmd.Root().Writer, "Would skip: %s (%s)\n", result.Name, result.StatusCode)
		case commands.ActionFailed:
			fmt.Fprintf(cmd.Root().Writer, "Failed: %s (%s)\n", result.Name, result.StatusCode)
		}
	}
}
