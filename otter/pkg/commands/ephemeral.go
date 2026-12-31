package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"time"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/ui"
)

// DipOptions are otter dip's: a throwaway box, made, entered, and removed
// by its policy.
type DipOptions struct {
	// Name is the box's name; empty for a generated one.
	Name string
	// Policy is --rm-policy; empty for the setting, else exit.
	Policy string
	// Create holds create's flags; its home is --home.
	Create CreateOptions
	// Clone names a box to copy instead of creating one.
	Clone              string
	CloneFrom          string
	CloneStop          bool
	CloneDuplicateHome bool
	CloneOverrides     CloneOverrides
	// Command runs instead of a shell.
	Command []string
}

// DipCommand is otter dip.
type DipCommand struct {
	cfg      *config.Values
	cm       containermanager.ContainerManager
	progress *ui.Progress
	// enter runs the session; a probe replaces it.
	enter func(context.Context, EnterOptions) error
	intn  func(int) int
}

// NewDipCommand returns otter dip over cm.
func NewDipCommand(cfg *config.Values, cm containermanager.ContainerManager, progress *ui.Progress) *DipCommand {
	return &DipCommand{
		cfg:      cfg,
		cm:       cm,
		progress: progress,
		enter: func(ctx context.Context, opts EnterOptions) error {
			_, err := NewEnterCommand(cm).Execute(ctx, opts)
			return err
		},
		intn: rand.IntN,
	}
}

// DipPolicy is the policy a dip gets: --rm-policy, else the setting, else
// exit.
func DipPolicy(cfg *config.Values, flag string) (ephemeral.Policy, error) {
	setting := ""
	if cfg != nil {
		setting = cfg.DefaultEphemeralPolicy
	}
	policy, err := ephemeral.ParsePolicy(cmp.Or(flag, setting, ephemeral.DefaultPolicy))
	if err != nil {
		if flag == "" {
			return policy, fmt.Errorf("the ephemeral.default-policy setting: %w", err)
		}
		return policy, fmt.Errorf("--rm-policy: %w", err)
	}
	return policy, nil
}

// Execute makes the box, enters it, and returns the session's exit code.
func (c *DipCommand) Execute(ctx context.Context, opts DipOptions) (int, error) {
	policy, err := DipPolicy(c.cfg, opts.Policy)
	if err != nil {
		return 0, err
	}
	userHome := userenv.LoadTargetUserEnvironment(ctx).Home
	// Without a home of its own, the box gets ephemeral/<name>, which must
	// not be a folder an earlier box left.
	homesRoot := ""
	if opts.Create.ContainerUserCustomHome == "" {
		homesRoot = containermanager.OtterDataDir(userHome)
	}
	name, err := c.name(ctx, opts.Name, homesRoot)
	if err != nil {
		return 0, err
	}
	if err := requireDaemons(ctx, opts.Create.Rootful); err != nil {
		return 0, err
	}
	state := ephemeral.NewState(policy, time.Now(), hoststate.BootID())
	if opts.Clone != "" {
		err = c.clone(ctx, opts, name, userHome, state)
	} else {
		err = c.create(ctx, opts, name, userHome, state)
	}
	if err != nil {
		return 0, err
	}

	err = c.enter(ctx, EnterOptions{ContainerName: name, CustomCommand: opts.Command, Wait: true, JSON: opts.Create.JSON})
	if exitErr, ok := errors.AsType[*EnterCommandExitError](err); ok {
		return exitErr.Code, nil
	}
	if err == nil {
		return 0, nil
	}
	// A box whose setup failed, or that never got its session (interrupted,
	// a stalled setup), is of no use, and no policy would remove it: it
	// goes now, with its home, even if otter was asked to stop.
	_, broken := errors.AsType[*BrokenBoxError](err)
	if broken || !c.sessionRan(ctx, name) {
		homeGone, rmErr := c.remove(context.WithoutCancel(ctx), name, userHome)
		if rmErr != nil {
			// The box is still there, so the error's advice still holds.
			return 0, fmt.Errorf("%w; removing it failed too: %w", err, rmErr)
		}
		if broken {
			// The broken-box message sends you to the box, which is gone.
			err = fmt.Errorf("'%s' failed its first-time setup", name)
		}
		if homeGone {
			return 0, fmt.Errorf("%w; dip removed the box and its home", err)
		}
		return 0, fmt.Errorf("%w; dip removed the box (your home is kept)", err)
	}
	return 0, err
}

// sessionRan reports whether a session in the box has ended or is still
// open; true when that can't be read, so the box is left to its policy.
func (c *DipCommand) sessionRan(ctx context.Context, name string) bool {
	ctx = context.WithoutCancel(ctx)
	inspect, err := c.cm.InspectContainer(ctx, name)
	if err != nil {
		return true
	}
	record, err := readBoxRecord(ctx, c.cm, inspect)
	return err != nil || record.Ephemeral == nil || record.Ephemeral.Runs > 0 || len(record.Sessions) > 0
}

// name is the given name, checked, or a generated unused one. With
// dataDir, a name whose ephemeral home already exists is taken too.
func (c *DipCommand) name(ctx context.Context, name, dataDir string) (string, error) {
	leftover := func(n string) string {
		if dataDir == "" {
			return ""
		}
		home := ephemeral.HomeDir(dataDir, n)
		if _, err := os.Lstat(home); err != nil {
			return ""
		}
		return home
	}
	if name == "" {
		return ephemeral.GenerateName(func(n string) bool { return c.cm.Exists(ctx, n) || leftover(n) != "" }, c.intn), nil
	}
	if !validContainerName(name) {
		return "", fmt.Errorf("invalid --name %q", name)
	}
	if c.cm.Exists(ctx, name) {
		return "", fmt.Errorf("a box named '%s' already exists", name)
	}
	if home := leftover(name); home != "" {
		return "", fmt.Errorf("'%s' would use %s, which an earlier box left; remove that folder, give --home, or pick another --name",
			name, home)
	}
	return name, nil
}

func (c *DipCommand) create(ctx context.Context, opts DipOptions, name, userHome string, state *ephemeral.State) error {
	create := opts.Create
	create.ContainerName = name
	create.GenerateEntry = false
	create.Ephemeral = state
	if create.ContainerUserCustomHome == "" {
		create.ContainerUserCustomHome = ephemeral.HomeDir(containermanager.OtterDataDir(userHome), name)
	}
	result, err := NewCreateCommand(c.cfg, c.cm, c.progress).Execute(ctx, create)
	if err != nil {
		return fmt.Errorf("create '%s': %w", name, err)
	}
	if result.AlreadyExisted {
		return &ContainerAlreadyExistsError{ContainerName: name}
	}
	return nil
}

func (c *DipCommand) clone(ctx context.Context, opts DipOptions, name, userHome string, state *ephemeral.State) error {
	overrides := opts.CloneOverrides
	if overrides.Set == nil {
		overrides.Set = map[string]bool{}
	}
	overrides.Set[flagNoEntry] = true
	overrides.Options.GenerateEntry = false
	home := opts.Create.ContainerUserCustomHome
	if home == "" {
		home = ephemeral.HomeDir(containermanager.OtterDataDir(userHome), name)
	}
	_, err := NewCloneCommand(c.cfg, c.cm, c.progress).Execute(ctx, CloneOptions{
		Source:    opts.Clone,
		As:        name,
		From:      opts.CloneFrom,
		Stop:      opts.CloneStop,
		Rootful:   opts.Create.Rootful,
		JSON:      opts.Create.JSON,
		Home:      CloneHomeChoice{Path: home, Duplicate: opts.CloneDuplicateHome},
		Overrides: overrides,
		Ephemeral: state,
	})
	if err != nil {
		return fmt.Errorf("clone '%s': %w", opts.Clone, err)
	}
	return nil
}

// remove removes a dip that failed its setup, with its home when it is an
// ephemeral one, and reports whether the home went too.
func (c *DipCommand) remove(ctx context.Context, name, userHome string) (bool, error) {
	inspect, err := c.cm.InspectContainer(ctx, name)
	if err != nil {
		return false, fmt.Errorf("inspect '%s': %w", name, err)
	}
	ctx, release := holdOperation(ctx, inspect.Key(c.cm.Name()), containermanager.StateRemoving)
	defer release()
	home := inspect.ContainerCustomHomeSource
	policyHome := home != "" && ephemeral.PolicyHome(containermanager.OtterDataDir(userHome), home)
	return policyHome, NewRmCommand(c.cm).removeContainer(ctx, containermanager.Container{ID: inspect.ContainerID, Name: name},
		RmOptions{Force: true, Prune: true, RemoveHome: policyHome, JSON: true}, userHome)
}

// DipListRow is an ephemeral box in otter dip list.
type DipListRow struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Policy   string `json:"policy"`
	Progress string `json:"progress"`
	Error    string `json:"error,omitempty"`
}

// RunDipList lists the ephemeral boxes and how far each is toward its
// removal.
func RunDipList(ctx context.Context, cm containermanager.ContainerManager, w io.Writer, jsonOutput bool) error {
	rows, err := NewSweeper(cm).All(ctx, false)
	if err != nil {
		return err
	}
	out := make([]DipListRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, DipListRow{Name: r.Name, State: r.State, Policy: r.Policy, Progress: r.Progress, Error: r.Error})
	}
	if jsonOutput {
		return writeIndentedJSON(w, out)
	}
	if len(out) == 0 {
		fmt.Fprintln(w, "No ephemeral containers.")
		return nil
	}
	t := ui.NewTable(w, "NAME", "STATE", "POLICY", "PROGRESS")
	for _, r := range out {
		state, stateColor := formatState(r.State)
		policy, progress := r.Policy, r.Progress
		if r.Error != "" {
			policy, progress = "unreadable", r.Error
		}
		t.AddRow([]string{r.Name, state, policy, progress}, []func(string) string{ui.Teal, stateColor, ui.Dim, ui.Dim})
	}
	t.Render()
	return nil
}

// RunDipSweep has the user daemon apply every ephemeral box's policy now;
// without apply it shows what cm's boxes would lose, itself.
func RunDipSweep(ctx context.Context, cm containermanager.ContainerManager, w io.Writer, apply, jsonOutput bool) error {
	var rows []SweepRow
	if apply {
		reply, err := requestUserPass(ctx)
		if err != nil {
			return withDaemonHint(err)
		}
		rows = reply.Results
		for _, e := range reply.Errors {
			ui.DefaultLogger.Warn("could not apply the policies", "manager", e.Manager, "error", e.Detail)
		}
	} else {
		var err error
		if rows, err = NewSweeper(cm).All(ctx, false); err != nil {
			return err
		}
	}
	if rows == nil {
		rows = []SweepRow{}
	}
	if jsonOutput {
		return writeIndentedJSON(w, rows)
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "No ephemeral containers.")
		return nil
	}
	t := ui.NewTable(w, "NAME", "POLICY", "PROGRESS", "ACTION", "REASON")
	for _, r := range rows {
		reason := cmp.Or(r.Reason, r.Error)
		t.AddRow([]string{r.Name, r.Policy, r.Progress, r.Action, reason},
			[]func(string) string{ui.Teal, ui.Dim, ui.Dim, sweepActionColor(r.Action), ui.Dim})
	}
	t.Render()
	return nil
}

func sweepActionColor(action string) func(string) string {
	switch action {
	case SweepRemoved, SweepWouldRemove:
		return ui.Yellow
	case SweepUnreadable, SweepFailed:
		return ui.Red
	}
	return ui.Green
}

func writeIndentedJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("encode JSON: %w", err)
	}
	return nil
}
