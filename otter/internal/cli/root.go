package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/containermanager/providers"
	"github.com/ferret-linux/otter/pkg/registry"
	"github.com/ferret-linux/otter/pkg/rootcheck"
	"github.com/ferret-linux/otter/pkg/ui"
)

type contextKey string

// ExitStatusError makes otter exit with Code without reporting an error, for
// a command that has already reported its own failure.
type ExitStatusError struct {
	Code int
}

func (e *ExitStatusError) Error() string {
	return fmt.Sprintf("exit status %d", e.Code)
}

type errorReportedKey struct{}

// WithErrorReportFlag attaches a flag that the root ExitErrHandler sets when
// it has already reported an error. urfave/cli bypasses that handler on some
// paths (notably an unknown command followed by --help), so main uses the flag
// to report those errors once without duplicating the normal diagnostics.
func WithErrorReportFlag(ctx context.Context, reported *bool) context.Context {
	return context.WithValue(ctx, errorReportedKey{}, reported)
}

// withEscalator records the privilege escalator resolved for this command
// invocation so later layers never re-detect or re-interpret the flag.
func withEscalator(ctx context.Context, program string) context.Context {
	return context.WithValue(ctx, escalatorKey, program)
}

func escalatorFromContext(ctx context.Context) string {
	program, _ := ctx.Value(escalatorKey).(string)
	return program
}

const (
	flagNoApply = "no-apply"
	flagRoot    = "root"
)

// withPlanMode records whether the command is in strictly non-mutating plan
// mode. Later composers read this instead of branching on raw flag state, so
// apply-mode wiring remains untouched. Commands that gained apply-mode JSON
// in Phase 4 opt in through withApplyJSONOK.
func withPlanMode(_ *config.Values, cmd *cli.Command) *cli.Command {
	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if prev != nil {
			var err error
			ctx, err = prev(ctx, c)
			if err != nil {
				return nil, err
			}
		}
		if c.Bool(flagJSON) && !c.Bool(flagNoApply) && !applyJSONOKFromContext(ctx) {
			return nil, errors.New("--json requires --no-apply")
		}
		return context.WithValue(ctx, planModeKey, c.Bool(flagNoApply)), nil
	}
	return cmd
}

// withApplyJSONOK marks a command as supporting --json in apply mode. It must
// be applied before withPlanMode so the marker is in context when the guard
// runs.
func withApplyJSONOK(_ *config.Values, cmd *cli.Command) *cli.Command {
	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if prev != nil {
			var err error
			ctx, err = prev(ctx, c)
			if err != nil {
				return nil, err
			}
		}
		return context.WithValue(ctx, applyJSONOKKey, true), nil
	}
	return cmd
}

func applyJSONOKFromContext(ctx context.Context) bool {
	ok, _ := ctx.Value(applyJSONOKKey).(bool)
	return ok
}

func planModeFromContext(ctx context.Context) bool {
	mode, _ := ctx.Value(planModeKey).(bool)
	return mode
}

// withPlanFlags declares the shared non-mutating plan flags.
func withPlanFlags(_ *config.Values, cmd *cli.Command) *cli.Command {
	cmd.Flags = append(cmd.Flags,
		&cli.BoolFlag{
			Name:    flagNoApply,
			Aliases: []string{"p"},
			Usage:   flagNoApplyUsage,
		},
		&cli.BoolFlag{
			Name:    flagJSON,
			Aliases: []string{"j"},
			Usage:   flagJSONUsage,
		},
	)
	return cmd
}

func withPlanEscalator(ctx context.Context, program string) context.Context {
	return context.WithValue(ctx, planEscalatorKey, program)
}

func planEscalatorFromContext(ctx context.Context) string {
	program, _ := ctx.Value(planEscalatorKey).(string)
	return program
}

func withPlanReaderContext(ctx context.Context, reader commands.PlanReader) context.Context {
	return context.WithValue(ctx, planReaderKey, reader)
}

func planReaderFromContext(ctx context.Context) (commands.PlanReader, bool) {
	reader, ok := ctx.Value(planReaderKey).(commands.PlanReader)
	return reader, ok
}

// commit, buildTime and version are injected at build time via -ldflags
// (see Makefile). They stay at these defaults for builds that don't go
// through `make build`.
//
//nolint:gochecknoglobals // required so `-ldflags -X` can inject values at build time
var (
	commit    = "unknown"
	buildTime = "unknown"
	version   = "0.1.0"
)

func NewRootCommand(cfg *config.Values) *cli.Command {
	//nolint:reassign // urfave/cli's documented mechanism for customizing version output
	cli.VersionPrinter = func(cmd *cli.Command) {
		root := cmd.Root()
		fmt.Fprintf(root.Writer, "%s %s\n\nInfo\n", root.Name, root.Version)
		fmt.Fprintf(root.Writer, "  → version    : %s\n", root.Version)
		fmt.Fprintf(root.Writer, "  → platform   : %s\n", runtime.GOARCH)
		fmt.Fprintf(root.Writer, "  → git commit : %s\n", commit)
		fmt.Fprintf(root.Writer, "  → go version : %s\n", runtime.Version())
		fmt.Fprintf(root.Writer, "  → build time : %s\n", buildTime)
	}
	return &cli.Command{
		Name:                  "otter",
		Usage:                 "Create, manage & run every OS from one terminal",
		Version:               version,
		EnableShellCompletion: true,
		ConfigureShellCompletionCommand: func(c *cli.Command) {
			// urfave hides the built-in completion command by default, but otter
			// documents and installs it as a normal command.
			c.Hidden = false
		},
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "sudo-command",
				Aliases: []string{"sc"},
				Hidden:  true,
				Value:   cfg.SudoProgram,
			},
			&cli.StringFlag{
				Name:    "container-manager",
				Aliases: []string{"cm"},
				Hidden:  true,
				Value:   cfg.ContainerManagerType,
			},
		},
		Before: func(ctx context.Context, _ *cli.Command) (context.Context, error) {
			ui.SetNoColor(ui.ShouldDisableColor(os.Stdout))
			if ui.NoColor() {
				// NoTTY, not Ascii: Ascii drops colors but keeps bold and
				// other attributes, so NO_COLOR output still had escapes.
				ui.DefaultLogger.SetColorProfile(colorprofile.NoTTY)
			}
			return ctx, nil
		},
		Commands: subcommands(cfg),
		ExitErrHandler: func(ctx context.Context, _ *cli.Command, err error) {
			if err == nil {
				return
			}
			if reported, ok := ctx.Value(errorReportedKey{}).(*bool); ok && reported != nil {
				*reported = true
			}
			if _, ok := errors.AsType[*ExitStatusError](err); ok {
				return
			}
			if errors.Is(err, registry.ErrUnreliableUnavailable) {
				ui.DefaultLogger.Error(registry.ErrUnreliableUnavailable.Error())
				return
			}
			ui.DefaultLogger.Error(err)
		},
	}
}

func subcommands(cfg *config.Values) []*cli.Command {
	cc := &CommandComposer[config.Values]{cfg: cfg}

	rootPrivilegesOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
		withRoot,
		withContainerManager,
	}
	rootPrivilegesContainerNameOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
		withRoot,
		withContainerManager,
		withContainerNameCompletion,
	}
	allManagersOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
		withAllManagersConflict,
		withRootRootful,
		withContainerManager,
	}
	// These sweep for themselves: backup and modify after validating their
	// inputs, the batch commands each box as they run it.
	namedContainerOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
		withRootRootful,
		withContainerManager,
		withContainerNameCompletion,
	}
	rootfulContainerNameOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
		withRootRootful,
		withContainerManager,
		withSweep,
		withContainerNameCompletion,
	}
	planRootfulContainerNameOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
		withPlanFlags,
		withApplyJSONOK,
		withPlanRootful,
		withContainerManager,
		withContainerNameCompletion,
	}
	// restore takes an archive path rather than a container name, so it has no
	// container-name completion.
	planRestoreOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
		withPlanFlags,
		withRestoreManager,
	}
	// Assemble builds its own manager after resolving the escalator, because
	// its rootful boxes need a concrete escalate program even though the
	// command itself has no --root flag.
	noRootOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
	}
	docsOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
	}

	// Order matches the alphabetical listing urfave/cli renders in --help.
	cleanupOpts := []func(*config.Values, *cli.Command) *cli.Command{
		withUsageErrorHandler,
		func(cfg *config.Values, cmd *cli.Command) *cli.Command {
			return withRootSelection(cfg, cmd, rootUsageCleanup)
		},
	}

	specs := []struct {
		factory func(*config.Values) *cli.Command
		opts    []func(*config.Values, *cli.Command) *cli.Command
	}{
		{newAssembleCommand, noRootOpts},
		{newBackupCommand, namedContainerOpts},
		{newCleanupCommand, cleanupOpts},
		{newCloneCommand, rootPrivilegesOpts},
		{newCreateCommand, rootPrivilegesOpts},
		{newDaemonCommand, nil},
		{newDocsCommand, docsOpts},
		{newEnterCommand, rootPrivilegesContainerNameOpts},
		{newEphemeralCommand, rootPrivilegesOpts},
		{newHomeMapCommand, nil},
		{newIndexCommand, nil},
		{newEntryCommand, rootfulContainerNameOpts},
		{newInspectCommand, rootfulContainerNameOpts},
		{newJournalCommand, rootfulContainerNameOpts},
		{newListCommand, allManagersOpts},
		{newLockCommand, namedContainerOpts},
		{newModifyCommand, namedContainerOpts},
		{newPauseCommand, namedContainerOpts},
		{newRegistryCommand, nil},
		{newRemoveCommand, planRootfulContainerNameOpts},
		{newRestartCommand, namedContainerOpts},
		{newRestoreCommand, planRestoreOpts},
		{newSettingsCommand, docsOpts},
		{newStartCommand, namedContainerOpts},
		{newStopCommand, namedContainerOpts},
		{newUnlockCommand, namedContainerOpts},
		{newUpgradeCommand, namedContainerOpts},
	}

	commands := make([]*cli.Command, len(specs))
	for i, spec := range specs {
		commands[i] = cc.apply(spec.factory, spec.opts...)
	}
	return commands
}

// firstName returns the first positional argument, or empty string if none.
func firstName(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// splitNames accepts variadic positional args and splits each by commas.
// e.g. ["foo,bar", "baz"] -> ["foo", "bar", "baz"]
func splitNames(args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	var names []string
	for _, arg := range args {
		for n := range strings.SplitSeq(arg, ",") {
			n = strings.TrimSpace(n)
			if n != "" {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		return nil, errors.New("no valid names provided")
	}
	return names, nil
}

// runContainerCommand implements the wiring shared by every container batch
// action: pulling the container manager out of ctx (guaranteed present by
// withContainerManager, but checked defensively in case a command is ever
// wired without it), parsing container names from flags and arguments, and
// passing the operation's result to the batch reporter.
func runContainerCommand(
	ctx context.Context,
	cmd *cli.Command,
	failMsg string,
	execute func(cm containermanager.ContainerManager, names []string, rootful, jsonOutput bool) (*commands.BatchResult, error),
) error {
	containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
	if !ok {
		return errors.New("container manager not found in context")
	}

	names, err := splitNames(cmd.Args().Slice())
	if err != nil {
		return err
	}

	rootful := cmd.Bool(flagRoot)
	jsonOutput := cmd.Bool(flagJSON)
	if jsonOutput {
		restoreLogs := ui.SilenceDefaultLogger()
		defer restoreLogs()
	}
	result, err := execute(containerManager, names, rootful, jsonOutput)
	if err := commands.ReportContainerBatch(cmd.Root().Writer, cmd.Name, failMsg, jsonOutput, result, err); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func withUsageErrorHandler(_ *config.Values, cmd *cli.Command) *cli.Command {
	cmd.OnUsageError = func(_ context.Context, _ *cli.Command, err error, _ bool) error {
		// The root ExitErrHandler reports it; returning the error lets main
		// exit 1 without an os.Exit call (and its unreachable return).
		return err
	}
	return cmd
}

// withRootSelection declares the --root flag with the help text used by the
// command's .help file and resolves its effective value against cfg.DefaultRootful.
// It deliberately does not validate an escalator: commands such as cleanup
// --no-apply must be able to plan without running the rootcheck probe or any
// privilege prompt. Mutation-capable commands compose this with withRootValidation
// (or validate in their Action).
func withRootSelection(cfg *config.Values, cmd *cli.Command, usage string) *cli.Command {
	cmd.Flags = append(cmd.Flags, &cli.BoolFlag{
		Name:    flagRoot,
		Aliases: []string{"r"},
		Usage:   usage,
	})

	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if prev != nil {
			var err error
			ctx, err = prev(ctx, c)
			if err != nil {
				return nil, err
			}
		}
		// IsSet distinguishes an explicit --root=false from an omitted flag,
		// so a user can opt out of settings.rootful per invocation.
		if !c.IsSet(flagRoot) && cfg.DefaultRootful {
			if err := c.Set(flagRoot, "true"); err != nil {
				return nil, fmt.Errorf("failed to apply rootful default: %w", err)
			}
		}
		return ctx, nil
	}
	return cmd
}

// withRootValidation validates the configured escalator when --root is in
// effect and stores the resolved program for downstream layers.
func withRootValidation(_ *config.Values, cmd *cli.Command) *cli.Command {
	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if prev != nil {
			var err error
			ctx, err = prev(ctx, c)
			if err != nil {
				return nil, err
			}
		}
		if !c.Bool(flagRoot) {
			return ctx, nil
		}
		if planModeFromContext(ctx) {
			resolved, err := rootcheck.Resolve(c.String("sudo-command"))
			if err != nil {
				return nil, fmt.Errorf("cannot plan rootful operation: %w", err)
			}
			return withPlanEscalator(ctx, resolved), nil
		}
		resolved, err := rootcheck.Validate(ctx, c.String("sudo-command"))
		if err != nil {
			return nil, fmt.Errorf("cannot run in root mode: %w", err)
		}
		if err := c.Root().Set("sudo-command", resolved); err != nil {
			return nil, fmt.Errorf("failed to apply resolved escalator: %w", err)
		}
		return withEscalator(ctx, resolved), nil
	}
	return cmd
}

// withRootUsage returns the full root flag behaviour with the help text used
// by the command's .help file.
func withRootUsage(usage string) func(*config.Values, *cli.Command) *cli.Command {
	return func(cfg *config.Values, cmd *cli.Command) *cli.Command {
		return withRootValidation(cfg, withRootSelection(cfg, cmd, usage))
	}
}

// withRoot is the full root flag behaviour for commands whose help says
// "Use root privileges".
func withRoot(cfg *config.Values, cmd *cli.Command) *cli.Command {
	return withRootUsage(rootUsagePrivileges)(cfg, cmd)
}

// withRootRootful is the full root flag behaviour for commands whose help says
// "Use rootful containers".
func withRootRootful(cfg *config.Values, cmd *cli.Command) *cli.Command {
	return withRootUsage(rootUsageRootful)(cfg, cmd)
}

// withPlanRootful inserts plan-mode detection between root selection and root
// validation so --root plans resolve an escalator without validating it.
func withPlanRootful(cfg *config.Values, cmd *cli.Command) *cli.Command {
	return withRootValidation(cfg, withPlanMode(cfg, withRootSelection(cfg, cmd, rootUsageRootful)))
}

// withContainerManager builds the container manager for a command and stores
// it in the context. It reads --container-manager and --sudo-command from the
// root command, and --root from the current command (zero value if the flag
// is not declared), so commands without withRoot always get a rootless manager.
func withContainerManager(_ *config.Values, cmd *cli.Command) *cli.Command {
	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if prev != nil {
			var err error
			ctx, err = prev(ctx, c)
			if err != nil {
				return nil, err
			}
		}
		if planModeFromContext(ctx) {
			return buildPlanReaderContext(ctx, c)
		}
		if c.Bool(flagAllManagers) {
			// --all-managers builds one manager per installed engine in the
			// action; a single context manager would hide the other scopes.
			return ctx, nil
		}
		sudoCommand := c.Root().String("sudo-command")
		if resolved := escalatorFromContext(ctx); resolved != "" {
			sudoCommand = resolved
		}
		cm, err := buildContainerManager(
			ctx,
			c.Root().String("container-manager"),
			sudoCommand,
			c.Bool(flagRoot),
		)
		if err != nil {
			return nil, err
		}
		return context.WithValue(ctx, containerManagerKey, cm), nil
	}
	return cmd
}

// withSweep applies the named box's ephemeral policy before the command
// runs: a box that is due is removed, and the command says so instead of
// running. enter sweeps itself; remove removes anyway. A --no-apply
// preview changes nothing, so it doesn't sweep.
func withSweep(_ *config.Values, cmd *cli.Command) *cli.Command {
	prev := cmd.Before
	cmd.Before = func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if prev != nil {
			var err error
			if ctx, err = prev(ctx, c); err != nil {
				return nil, err
			}
		}
		cm, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
		name := firstName(c.Args().Slice())
		if !ok || strings.Contains(name, ",") || planModeFromContext(ctx) || c.Bool(flagNoApply) {
			return ctx, nil
		}
		ctx, err := commands.SweepBefore(ctx, cm, name)
		if err != nil {
			return nil, err //nolint:wrapcheck // the sweep's own message
		}
		return ctx, nil
	}
	return cmd
}

// buildPlanReadManager builds the narrow read facade used by --no-apply plans.
// It never returns a mutation-capable manager and uses rootcheck.Resolve, never
// rootcheck.Validate, for rootful reads. Callers pass an already-resolved
// escalator when one is available; otherwise it is resolved here from the
// configured sudo program.
func buildPlanReadManager(
	ctx context.Context,
	c *cli.Command,
	needsRoot bool,
	escalator string,
) (commands.PlanReader, error) {
	managerType := c.Root().String("container-manager")
	sudoCommand := c.Root().String("sudo-command")

	rootless, err := buildContainerManager(ctx, managerType, sudoCommand, false)
	if err != nil {
		return nil, err
	}

	var rootful containermanager.ContainerManager
	if needsRoot {
		resolved := escalator
		if resolved == "" {
			resolved, err = rootcheck.Resolve(sudoCommand)
			if err != nil {
				return nil, fmt.Errorf("cannot plan rootful operation: %w", err)
			}
		}
		rootful, err = buildContainerManager(ctx, managerType, resolved, true)
		if err != nil {
			return nil, err
		}
	}
	return commands.NewPlanReadManager(rootless, rootful), nil
}

// buildPlanReaderContext builds the context-scoped facade for ordinary
// --no-apply commands. It never stores a mutation-capable manager in ctx.
func buildPlanReaderContext(ctx context.Context, c *cli.Command) (context.Context, error) {
	reader, err := buildPlanReadManager(ctx, c, c.Bool(flagRoot), planEscalatorFromContext(ctx))
	if err != nil {
		return nil, err
	}
	return withPlanReaderContext(ctx, reader), nil
}

// buildAssemblePlanReader builds manifest-aware plan readers. Assemble has no
// --root flag, so its root requirement comes from the selected manifest items.
func buildAssemblePlanReader(ctx context.Context, c *cli.Command, needsRoot bool) (commands.PlanReader, error) {
	return buildPlanReadManager(ctx, c, needsRoot, "")
}

func completingFlagValue(c *cli.Command, args []string) bool {
	if len(args) < 2 {
		return false
	}
	previous := args[len(args)-2]
	if !strings.HasPrefix(previous, "-") || strings.Contains(previous, "=") {
		return false
	}
	name := strings.TrimLeft(previous, "-")
	for _, flag := range append(append([]cli.Flag{}, c.Flags...), c.Root().Flags...) {
		if _, isBool := flag.(*cli.BoolFlag); isBool {
			continue
		}
		if slices.Contains(flag.Names(), name) {
			return true
		}
	}
	return false
}

func withContainerNameCompletion(_ *config.Values, cmd *cli.Command) *cli.Command {
	cmd.ShellComplete = func(ctx context.Context, c *cli.Command) {
		args := c.Args().Slice()
		token := ""
		if len(args) > 0 {
			token = args[len(args)-1]
		}
		if strings.HasPrefix(token, "-") || completingFlagValue(c, args) {
			cli.DefaultCompleteWithFlags(ctx, c)
			return
		}

		containerManager, ok := ctx.Value(containerManagerKey).(containermanager.ContainerManager)
		if !ok {
			return
		}
		result, err := commands.NewListCommand(containerManager).Execute(ctx, commands.ListOptions{})
		if err != nil {
			return
		}

		commaIdx := strings.LastIndex(token, ",")
		prefix := token
		if commaIdx >= 0 {
			prefix = token[commaIdx+1:]
		}
		for _, container := range result.Containers {
			if prefix != "" && !strings.HasPrefix(container.Name, prefix) {
				continue
			}
			candidate := container.Name
			if commaIdx >= 0 {
				candidate = token[:commaIdx+1] + container.Name
			}
			fmt.Fprintln(c.Root().Writer, candidate)
		}
	}
	return cmd
}

func buildContainerManager(
	ctx context.Context,
	containerManagerType string,
	sudoCommand string,
	root bool,
) (containermanager.ContainerManager, error) {
	if root && sudoCommand == config.Autodetect {
		resolved, err := rootcheck.Validate(ctx, sudoCommand)
		if err != nil {
			return nil, fmt.Errorf("failed to auto-detect sudo program: %w", err)
		}
		sudoCommand = resolved
	}

	if containerManagerType != config.Autodetect && containerManagerType != "" {
		cm, err := providers.NewByType(containerManagerType, root, sudoCommand)
		if err != nil {
			return nil, fmt.Errorf("invalid input value=%s; available choices: 'autodetect', 'podman', 'nerdctl', 'docker'", containerManagerType)
		}
		return cm, nil
	}
	cm, err := providers.NewAutoDetect(root, sudoCommand)
	if errors.Is(err, providers.ErrNoContainerManager) {
		return nil, errors.New("missing dependency: we need a container manager; install one of podman, nerdctl, or docker (run `otter docs` for details)")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to auto-detect container manager: %w", err)
	}
	return cm, nil
}

// CommandComposer is a helper for building commands with options.
// It holds the config, so that options don't need to receive it as an argument.
type CommandComposer[CFG any] struct {
	cfg *CFG
}

// apply builds a command factory by applying options left-to-right.
// Order matches Before execution: the first option's work runs first.
func (cc *CommandComposer[CFG]) apply(factory func(*CFG) *cli.Command, options ...func(*CFG, *cli.Command) *cli.Command) *cli.Command {
	cmd := factory(cc.cfg)
	for _, option := range options {
		cmd = option(cc.cfg, cmd)
	}
	return cmd
}
