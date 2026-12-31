package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/oplock"
)

// ModifyOptions are the changes modify makes to one box. An empty or zero
// field is left as it is.
type ModifyOptions struct {
	Name        string
	Memory      string
	Swap        string
	Cpuset      string
	Home        string
	HomeMapping string
	// Ephemeral makes the box ephemeral with this policy, or changes its
	// policy; NoEphemeral makes it normal.
	Ephemeral   string
	NoEphemeral bool
	CPUThreads  int
	PidsLimit   int
	SharedHome  bool
	Restart     bool
	NoApply     bool
	Rootful     bool
	JSON        bool
}

// When a change applies: limits at once, the home and home mapping when the
// box starts again.
const (
	modifyNow       = "now"
	modifyNextStart = "next_start"
)

// The options a change names that apply at the next start, and the value
// shown for a limit or home that isn't set.
const (
	modifyOptionHome        = "home"
	modifyOptionHomeMapping = "home-mapping"
	modifyOptionEphemeral   = "ephemeral"
	modifyUnset             = "none"
)

// ModifyChange is one change, from what to what, and when it applies.
type ModifyChange struct {
	Option  string `json:"option"`
	From    string `json:"from"`
	To      string `json:"to"`
	Applies string `json:"applies"`
}

// ModifyResult is what modify changed, or with --no-apply would change.
type ModifyResult struct {
	Name      string         `json:"name"`
	DryRun    bool           `json:"dry_run"`
	Changes   []ModifyChange `json:"changes"`
	Restarted bool           `json:"restarted"`
	// Notes say what a change leaves for you to do.
	Notes []string `json:"notes,omitempty"`
	// running is true for a running box left running with a change that
	// waits for its next start; paused says it is paused.
	running bool
	paused  bool
}

// ModifyCommand changes a box without recreating it.
type ModifyCommand struct {
	cfg *config.Values
	cm  containermanager.ContainerManager
}

// NewModifyCommand returns a modify command for cm.
func NewModifyCommand(cfg *config.Values, cm containermanager.ContainerManager) *ModifyCommand {
	return &ModifyCommand{cfg: cfg, cm: cm}
}

// modifyPlan is a checked modify: every change and the steps that make it.
type modifyPlan struct {
	changes []ModifyChange
	// update holds the limits; nil when none change.
	update *containermanager.UpdateOptions
	// home is the anchor's new target, empty when the home stays.
	home       string
	customHome bool
	anchor     string
	userHome   string
	// mapping is the new home mapping, empty when it stays.
	mapping string
	// ephemeral is the new ephemeral policy (nil for a normal box);
	// setEphemeral says it changes.
	ephemeral    *ephemeral.Policy
	setEphemeral bool
	// boxHome is the box's custom home, empty for a shared one.
	boxHome string
	notes   []string
	restart bool
	running bool
	paused  bool
	// inspect is the box as the plan found it.
	inspect *containermanager.InspectResult
}

// plan checks opts against the box and works out every change. All
// refusals happen here, before anything is changed.
func (c *ModifyCommand) plan(ctx context.Context, opts ModifyOptions) (*modifyPlan, error) {
	inspect, err := c.cm.InspectContainer(ctx, opts.Name)
	if errors.Is(err, containermanager.ErrContainerNotFound) {
		return nil, fmt.Errorf("no box named '%s'", opts.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", opts.Name, err)
	}
	if isBroken(ctx, c.cm, opts.Name, inspect) {
		return nil, BrokenError(opts.Name)
	}
	if op, held := oplock.Current(inspect.Key(c.cm.Name())); held {
		return nil, fmt.Errorf("'%s' is %s; try again when that is done", opts.Name, op)
	}

	plan := &modifyPlan{
		running: inspect.ContainerStatus == containermanager.StateRunning ||
			inspect.ContainerStatus == containermanager.StatePaused,
		paused:   inspect.ContainerStatus == containermanager.StatePaused,
		userHome: userenv.LoadTargetUserEnvironment(ctx).Home,
		inspect:  inspect,
		boxHome:  inspect.ContainerCustomHomeSource,
	}
	if err := plan.limits(inspect, opts); err != nil {
		return nil, err
	}
	plan.homeChange(inspect, opts, c.cm.Name())
	if err := c.planMarkers(ctx, plan, opts); err != nil {
		return nil, err
	}
	if len(plan.changes) == 0 {
		return nil, fmt.Errorf("nothing to change: '%s' already has those settings", opts.Name)
	}

	waits := plan.home != "" || plan.mapping != ""
	if opts.Restart && !waits {
		return nil, errors.New("--restart is for a home or home mapping change, which waits for the next start; limits change at once")
	}
	plan.restart = opts.Restart && plan.running
	if plan.restart {
		for i := range plan.changes {
			plan.changes[i].Applies = modifyNow
		}
	}
	return plan, nil
}

// validateModifyOptions checks the values themselves, as create does,
// before the box is looked at.
func validateModifyOptions(opts ModifyOptions) error {
	// --restart, --no-apply, --root and --json alone change nothing.
	if opts == (ModifyOptions{Name: opts.Name, Restart: opts.Restart, NoApply: opts.NoApply, Rootful: opts.Rootful, JSON: opts.JSON}) {
		return errors.New("nothing to change: give a limit, a home, a home mapping or an ephemeral policy (see otter modify --help)")
	}
	if err := validateModifyEphemeral(opts); err != nil {
		return err
	}
	if err := validateMemory(opts.Memory); err != nil {
		return fmt.Errorf("invalid --memory: %w", err)
	}
	if opts.Swap != "" && opts.Swap != "0" {
		if _, ok := limitMB(opts.Swap); !ok {
			return fmt.Errorf("invalid --swap %q, use 0 or an m or g suffix (e.g. 512m, 2g)", opts.Swap)
		}
	}
	if err := validateCPUThreads(opts.CPUThreads); err != nil {
		return fmt.Errorf("invalid --cpu-threads: %w", err)
	}
	if err := validateCpuset(opts.Cpuset); err != nil {
		return err
	}
	if opts.PidsLimit < 0 {
		return fmt.Errorf("invalid --pids-limit %d, must be 1 or more", opts.PidsLimit)
	}
	if err := checkDelegatedLimits(limitControllers{
		Memory: opts.Memory, Swap: opts.Swap, Cpuset: opts.Cpuset,
		CPUThreads: opts.CPUThreads, PidsLimit: opts.PidsLimit,
	}, opts.Rootful); err != nil {
		return err
	}
	if opts.Home != "" && opts.SharedHome {
		return errors.New("use --home or --shared-home, not both")
	}
	if opts.Home != "" {
		if err := containermanager.CheckHomeDirectory(opts.Home); err != nil {
			return fmt.Errorf("--home: %w", err)
		}
	}
	if opts.HomeMapping != "" {
		if err := containermanager.ValidHomeMapping(opts.HomeMapping); err != nil {
			return fmt.Errorf("--home-mapping: %w", err)
		}
	}
	return nil
}

// validateModifyEphemeral checks the ephemeral options.
func validateModifyEphemeral(opts ModifyOptions) error {
	if opts.Ephemeral != "" && opts.NoEphemeral {
		return errors.New("use --ephemeral or --no-ephemeral, not both")
	}
	if opts.Ephemeral != "" {
		if _, err := ephemeral.ParsePolicy(opts.Ephemeral); err != nil {
			return fmt.Errorf("--ephemeral: %w", err)
		}
	}
	return nil
}

// limits plans the limit changes, all sent in one engine update.
func (p *modifyPlan) limits(inspect *containermanager.InspectResult, opts ModifyOptions) error {
	update := containermanager.UpdateOptions{}
	changed, err := p.memorySwap(inspect, opts, &update)
	if err != nil {
		return err
	}
	if opts.CPUThreads > 0 && opts.CPUThreads != inspect.CPUThreads {
		update.CPUThreads = opts.CPUThreads
		p.add("cpu-threads", formatCount(inspect.CPUThreads), strconv.Itoa(opts.CPUThreads), modifyNow)
		changed = true
	}
	if opts.Cpuset != "" && opts.Cpuset != inspect.Cpuset {
		update.Cpuset = opts.Cpuset
		p.add("cpuset", cmpOrNone(inspect.Cpuset), opts.Cpuset, modifyNow)
		changed = true
	}
	if opts.PidsLimit > 0 && opts.PidsLimit != inspect.PidsLimit {
		update.PidsLimit = opts.PidsLimit
		p.add("pids-limit", formatCount(inspect.PidsLimit), strconv.Itoa(opts.PidsLimit), modifyNow)
		changed = true
	}
	if changed {
		p.update = &update
	}
	return nil
}

// memorySwap plans the memory and swap changes. The engine takes memory
// plus swap, so a change to either sends both, keeping the box's value for
// the other.
func (p *modifyPlan) memorySwap(
	inspect *containermanager.InspectResult,
	opts ModifyOptions,
	update *containermanager.UpdateOptions,
) (bool, error) {
	curMemory, hasMemory := limitMB(inspect.Memory)
	curSwap, hasSwap := limitMB(inspect.Swap)
	newMemory, _ := limitMB(opts.Memory)
	newSwap, _ := limitMB(opts.Swap)
	memoryChanged := opts.Memory != "" && (!hasMemory || newMemory != curMemory)
	swapChanged := opts.Swap != "" && (!hasSwap || newSwap != curSwap)
	if !memoryChanged && !swapChanged {
		return false, nil
	}
	update.Memory = cmp.Or(opts.Memory, megabytes(curMemory, hasMemory))
	update.Swap = cmp.Or(opts.Swap, megabytes(curSwap, hasSwap))
	if update.Memory == "" {
		return false, errors.New("--swap needs a memory limit; give --memory too")
	}
	if _, err := containermanager.SwapLimit(update.Memory, update.Swap); err != nil {
		return false, fmt.Errorf("invalid --swap: %w", err)
	}
	if memoryChanged {
		p.add("memory", formatMB(curMemory, hasMemory), formatMB(newMemory, true), modifyNow)
	}
	if swapChanged {
		p.add("swap", formatMB(curSwap, hasSwap), formatMB(newSwap, true), modifyNow)
	}
	return true, nil
}

// megabytes is a limit in create's format, or empty when it isn't set.
func megabytes(mb uint64, set bool) string {
	if !set {
		return ""
	}
	return strconv.FormatUint(mb, 10) + "m"
}

// homeChange plans re-pointing the home anchor at a new custom home, or at
// the user's home for --shared-home. The home the box has already is no
// change.
func (p *modifyPlan) homeChange(inspect *containermanager.InspectResult, opts ModifyOptions, manager string) {
	if opts.Home == "" && !opts.SharedHome {
		return
	}
	target := p.userHome
	if opts.Home != "" {
		target = filepath.Clean(opts.Home)
	}
	if sameDir(target, inspect.HomeTarget) {
		return
	}
	p.home = target
	p.customHome = !opts.SharedHome
	p.anchor = inspect.HomeAnchor
	if p.anchor == "" {
		p.anchor = containermanager.HomeAnchorPath(p.userHome,
			containermanager.ContainerKey(manager, opts.Rootful, opts.Name))
	}
	p.add(modifyOptionHome, cmpOrNone(inspect.HomeTarget), target, modifyNextStart)
}

// planHomeMapping plans the home mapping change, which only exists where
// the engine can't map the box user to you itself.
func (c *ModifyCommand) planHomeMapping(ctx context.Context, plan *modifyPlan, opts ModifyOptions) error {
	needs, err := c.cm.NeedsHomeMapping(ctx)
	if err != nil {
		return fmt.Errorf("check the home mapping: %w", err)
	}
	if !needs {
		return fmt.Errorf("--home-mapping does nothing with %s: it maps the box user to you itself", c.cm.Name())
	}
	files, err := c.cm.ReadMarkers(ctx, opts.Name)
	if err != nil {
		return fmt.Errorf("read the home mapping of '%s': %w", opts.Name, err)
	}
	current := strings.TrimSpace(string(files[containermanager.MarkerHomeMapping]))
	if current == "" {
		current = containermanager.HomeMappingAuto
	}
	if current != opts.HomeMapping {
		plan.mapping = opts.HomeMapping
		plan.add(modifyOptionHomeMapping, current, opts.HomeMapping, modifyNextStart)
	}
	return nil
}

// planMarkers plans the changes kept in the box's markers: the home
// mapping and the ephemeral policy.
func (c *ModifyCommand) planMarkers(ctx context.Context, plan *modifyPlan, opts ModifyOptions) error {
	if opts.HomeMapping != "" {
		if err := c.planHomeMapping(ctx, plan, opts); err != nil {
			return err
		}
	}
	if opts.Ephemeral != "" || opts.NoEphemeral {
		return c.planEphemeral(ctx, plan, opts)
	}
	return nil
}

// planEphemeral plans an ephemeral change: a policy for a normal box, a
// new policy with the counters kept, or none.
func (c *ModifyCommand) planEphemeral(ctx context.Context, plan *modifyPlan, opts ModifyOptions) error {
	record, err := readBoxRecord(ctx, c.cm, plan.inspect)
	if err != nil {
		return fmt.Errorf("read the ephemeral state of '%s': %w", opts.Name, err)
	}
	from := modifyUnset
	if record.Ephemeral != nil {
		from = record.Ephemeral.Policy.String()
	}
	if opts.NoEphemeral {
		if from != modifyUnset {
			plan.setEphemeral = true
			plan.add(modifyOptionEphemeral, from, modifyUnset, modifyNow)
			if plan.boxHome != "" && ephemeral.PolicyHome(containermanager.OtterDataDir(plan.userHome), plan.boxHome) {
				plan.notes = append(plan.notes, fmt.Sprintf(
					"its home stays at %s, where otter cleanup deletes a home once its box is gone; "+
						"to keep it, move it with --home", plan.boxHome))
			}
		}
		return nil
	}
	policy, _ := ephemeral.ParsePolicy(opts.Ephemeral)
	if record.Ephemeral != nil && record.Ephemeral.Policy == policy {
		return nil
	}
	plan.ephemeral, plan.setEphemeral = &policy, true
	plan.add(modifyOptionEphemeral, from, policy.String(), modifyNow)
	return nil
}

// setEphemeralState gives the box's host record the plan's policy, keeping the
// generation and counters of a box that stays ephemeral.
func (p *modifyPlan) setEphemeralState(r *hoststate.Record) bool {
	switch {
	case p.ephemeral == nil:
		r.Ephemeral = nil
	case r.Ephemeral != nil:
		r.Ephemeral.Policy = *p.ephemeral
	default:
		r.Ephemeral = ephemeral.NewState(*p.ephemeral, time.Now(), hoststate.BootID())
	}
	return true
}

func (p *modifyPlan) add(option, from, to, applies string) {
	p.changes = append(p.changes, ModifyChange{Option: option, From: from, To: to, Applies: applies})
}

// Execute makes the changes: limits through the engine, then the home and
// home mapping, then the restart if asked. A failure says which changes
// were already made.
func (c *ModifyCommand) Execute(ctx context.Context, opts ModifyOptions) (*ModifyResult, error) {
	if err := validateModifyOptions(opts); err != nil {
		return nil, err
	}
	if opts.Ephemeral != "" && !opts.NoApply {
		if err := requireDaemons(ctx, opts.Rootful); err != nil {
			return nil, err
		}
	}
	plan, err := c.plan(ctx, opts)
	if err != nil {
		return nil, err
	}
	result := &ModifyResult{Name: opts.Name, DryRun: opts.NoApply, Changes: plan.changes, Notes: plan.notes}
	result.running = plan.running && !plan.restart && (plan.home != "" || plan.mapping != "")
	result.paused = plan.paused
	if opts.NoApply {
		return result, nil
	}

	run := &modifyRun{c: c, opts: opts, plan: plan}
	if err := run.apply(ctx); err != nil {
		return nil, err
	}
	result.Restarted = plan.restart
	return result, nil
}

// modifyRun is one modify being made, and the changes made so far.
type modifyRun struct {
	c    *ModifyCommand
	opts ModifyOptions
	plan *modifyPlan
	done []string
}

// partial adds the changes already made to err.
func (r *modifyRun) partial(err error) error {
	if len(r.done) == 0 {
		return err
	}
	return fmt.Errorf("%w (already changed: %s)", err, strings.Join(r.done, ", "))
}

func (r *modifyRun) apply(ctx context.Context) error {
	name, plan := r.opts.Name, r.plan
	if plan.update != nil {
		if err := r.updateLimits(ctx); err != nil {
			return err
		}
		for _, change := range plan.changes {
			if change.Option != modifyOptionHome && change.Option != modifyOptionHomeMapping &&
				change.Option != modifyOptionEphemeral {
				r.done = append(r.done, change.Option)
			}
		}
	}
	if err := r.home(); err != nil {
		return r.partial(err)
	}
	if plan.mapping != "" {
		files := map[string][]byte{containermanager.MarkerHomeMapping: []byte(plan.mapping + "\n")}
		if err := r.c.cm.WriteMarkers(ctx, name, files); err != nil {
			return r.partial(fmt.Errorf("write the home mapping: %w", err))
		}
		r.done = append(r.done, modifyOptionHomeMapping)
	}
	if plan.setEphemeral {
		if err := updateBoxRecord(ctx, r.c.cm, plan.inspect, plan.setEphemeralState); err != nil {
			return r.partial(fmt.Errorf("change the ephemeral policy: %w", err))
		}
		r.done = append(r.done, modifyOptionEphemeral)
	}
	if !plan.restart {
		return nil
	}
	ctx, release := holdOperation(ctx, plan.inspect.Key(r.c.cm.Name()), containermanager.StateRestarting)
	defer release()
	if err := r.c.cm.Stop(ctx, []string{name}, false); err != nil {
		return r.partial(fmt.Errorf("restart '%s': %w", name, err))
	}
	if err := startContainer(ctx, r.c.cm, name, nil); err != nil {
		return r.partial(fmt.Errorf("start '%s' again: %w", name, err))
	}
	return nil
}

// updateLimits changes the box's limits at once.
func (r *modifyRun) updateLimits(ctx context.Context) error {
	name := r.opts.Name
	err := r.c.cm.Update(ctx, name, *r.plan.update)
	switch {
	case err == nil:
		return nil
	case r.c.cm.Name() == managerPodman:
		// podman can store a limit whose update it refused.
		return fmt.Errorf("change the limits of '%s': %w; podman may have kept the new values anyway, "+
			"so check them with 'otter inspect %s' before it starts again", name, err, name)
	default:
		return fmt.Errorf("change the limits of '%s': %w", name, err)
	}
}

// home re-points the anchor, marking a custom home as this box's first.
func (r *modifyRun) home() error {
	plan := r.plan
	if plan.home == "" {
		return nil
	}
	if plan.customHome {
		if err := containermanager.EnsureCustomHome(plan.home, r.opts.Name, plan.userHome); err != nil {
			return fmt.Errorf("prepare the home: %w", err)
		}
	}
	if err := containermanager.EnsureHomeAnchor(plan.anchor, plan.home); err != nil {
		return fmt.Errorf("point the home: %w", err)
	}
	r.done = append(r.done, modifyOptionHome)
	return nil
}

// Run modifies the box and prints the changes, as one JSON line with
// --json.
func (c *ModifyCommand) Run(ctx context.Context, w io.Writer, opts ModifyOptions) error {
	result, err := c.Execute(ctx, opts)
	if err != nil {
		if opts.JSON {
			if writeErr := writeCloneJSON(w, struct {
				Error string `json:"error"`
			}{SanitizeDetail(err.Error())}); writeErr != nil {
				return errors.Join(err, writeErr)
			}
		}
		return fmt.Errorf("modify failed: %w", err)
	}
	if opts.JSON {
		return writeCloneJSON(w, result)
	}
	for _, change := range result.Changes {
		when := "now"
		if change.Applies == modifyNextStart {
			when = "next start"
		}
		fmt.Fprintf(w, "%s: %s → %s (%s)\n", change.Option, change.From, change.To, when)
	}
	for _, note := range result.Notes {
		fmt.Fprintf(w, "Note: %s.\n", note)
	}
	switch {
	case result.DryRun:
		fmt.Fprintln(w, "Nothing changed (--no-apply).")
	case result.Restarted:
		fmt.Fprintf(w, "Restarted '%s'.\n", result.Name)
	case result.running:
		state := containermanager.StateRunning
		if result.paused {
			state = containermanager.StatePaused
		}
		fmt.Fprintf(w, "'%s' is %s: the next-start changes apply when it starts again (--restart restarts it now).\n",
			result.Name, state)
	}
	return nil
}

// limitMB parses a limit as create takes it ("512m", "2g") or as inspect
// reports it ("512mb"), in megabytes. "0" is zero.
func limitMB(value string) (uint64, bool) {
	value = strings.TrimSuffix(value, "b")
	if value == "0" {
		return 0, true
	}
	if len(value) < 2 {
		return 0, false
	}
	n, err := strconv.ParseUint(value[:len(value)-1], 10, 64)
	if err != nil {
		return 0, false
	}
	switch value[len(value)-1] {
	case 'm':
		return n, true
	case 'g':
		if n > math.MaxUint64/1024 {
			return 0, false
		}
		return n * 1024, true
	}
	return 0, false
}

// formatMB shows a limit as create takes it: whole gigabytes as "<n>g".
func formatMB(mb uint64, set bool) string {
	switch {
	case !set:
		return modifyUnset
	case mb != 0 && mb%1024 == 0:
		return strconv.FormatUint(mb/1024, 10) + "g"
	default:
		return strconv.FormatUint(mb, 10) + "m"
	}
}

func formatCount(n int) string {
	if n <= 0 {
		return modifyUnset
	}
	return strconv.Itoa(n)
}

func cmpOrNone(value string) string {
	if value == "" {
		return modifyUnset
	}
	return value
}

// sameDir reports whether two paths name the same directory, through links.
func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(a); err == nil {
		a = resolved
	}
	if resolved, err := filepath.EvalSymlinks(b); err == nil {
		b = resolved
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
