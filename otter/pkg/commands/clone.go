package commands

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/ui"
)

// cloneFromImage starts a clone from its source's registry image.
const cloneFromImage = "image"

// CloneOptions is what otter clone was asked for.
type CloneOptions struct {
	Source string
	As     string
	// From is "box" (copy the source's filesystem, the default) or
	// "image" (start fresh from the source's registry image).
	From           string
	Stop           bool
	NoApply        bool
	IncludeExports bool
	Rootful        bool
	JSON           bool
	Home           CloneHomeChoice
	Overrides      CloneOverrides
	// Ephemeral is the ephemeral state the clone starts with (otter dip
	// --clone); a clone is otherwise never ephemeral.
	Ephemeral *ephemeral.State
}

// CloneResult is the clone otter made.
type CloneResult struct {
	Name            string   `json:"name"`
	Source          string   `json:"source"`
	From            string   `json:"from"`
	Image           string   `json:"image"`
	Home            string   `json:"home"`
	HomeAction      string   `json:"home_action"`
	Entry           bool     `json:"entry"`
	Exports         []string `json:"exports"`
	RestartedSource bool     `json:"restarted_source"`
}

// ClonePlan is the clone otter would make, and what it would change.
type ClonePlan struct {
	Name           string            `json:"name"`
	Source         string            `json:"source"`
	From           string            `json:"from"`
	SourceRunning  bool              `json:"source_running"`
	WouldStop      bool              `json:"would_stop"`
	ChangedOptions map[string]string `json:"changed_options"`
	Home           string            `json:"home"`
	HomeAction     string            `json:"home_action"`
	Image          string            `json:"image"`
	Exports        []string          `json:"exports"`

	sourceID string
	// sourcePaused: the source is started, then paused again, after.
	sourcePaused bool
	// replacedImage is the ID of an unused image the clone's image name
	// held: put back on rollback, freed once the clone is made.
	replacedImage string
	create        CreateOptions
	home          cloneHomePlan
	exports       []ExportRecord
}

// CloneCommand makes a new box from an existing one.
type CloneCommand struct {
	cfg      *config.Values
	cm       containermanager.ContainerManager
	progress *ui.Progress
}

// NewCloneCommand returns a clone command on cm.
func NewCloneCommand(cfg *config.Values, cm containermanager.ContainerManager, progress *ui.Progress) *CloneCommand {
	if progress == nil {
		progress = ui.NewProgress(os.Stderr)
	}
	return &CloneCommand{cfg: cfg, cm: cm, progress: progress}
}

// Plan works out the clone without changing anything. Every refusal
// happens here.
//
//nolint:gocognit,funlen // one pass over the checks keeps the refusals in one place
func (c *CloneCommand) Plan(ctx context.Context, opts CloneOptions) (*ClonePlan, error) {
	from := opts.From
	if from == "" {
		from = cloneFromBox
	}
	if from != cloneFromBox && from != cloneFromImage {
		return nil, fmt.Errorf("--from must be %s or %s, not %q", cloneFromBox, cloneFromImage, from)
	}
	if opts.Stop && from == cloneFromImage {
		return nil, errors.New("--stop only applies to --from box; an image clone leaves the source running")
	}
	inspect, err := c.cm.InspectContainer(ctx, opts.Source)
	if errors.Is(err, containermanager.ErrContainerNotFound) {
		return nil, fmt.Errorf("no box named '%s'", opts.Source)
	}
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", opts.Source, err)
	}
	if isBroken(ctx, c.cm, opts.Source, inspect) {
		return nil, BrokenError(opts.Source)
	}

	name, err := c.cloneName(ctx, opts)
	if err != nil {
		return nil, err
	}

	running := inspect.ContainerStatus == containermanager.StateRunning || inspect.ContainerStatus == containermanager.StatePaused
	if from == cloneFromBox && running && !opts.Stop {
		return nil, fmt.Errorf("'%s' is running; stop it first (otter clone --stop stops it, and starts it again after)", opts.Source)
	}

	userHome := userenv.LoadTargetUserEnvironment(ctx).Home
	record, _, err := readCreateRecord(ctx, c.cm, inspect, c.cm.Name(), opts.Source, opts.Rootful,
		userenv.LoadTargetUserEnvironment(ctx).DesktopEntryBaseDir)
	if err != nil {
		return nil, err
	}
	recorded := createOptionsFromRecord(record)
	create, err := applyCloneOverrides(recorded, opts.Overrides, from)
	if err != nil {
		return nil, err
	}

	if !opts.Overrides.Set["hostname"] {
		sourceDefault, err := defaultHostname(c.cfg, opts.Source, record.Unshare.Netns)
		if err != nil {
			return nil, err
		}
		create.ContainerHostname = cloneHostname(record.Hostname, sourceDefault)
	}

	choice := opts.Home
	if choice.Path == "" && opts.Overrides.Set["home"] {
		choice.Path = opts.Overrides.Options.ContainerUserCustomHome
	}
	sourceHome := strings.TrimRight(inspect.ContainerCustomHomeSource, "/")
	if sourceHome == strings.TrimRight(userHome, "/") {
		sourceHome = ""
	}
	home, err := planCloneHome(sourceHome, name, choice)
	if err != nil {
		return nil, err
	}
	create.ContainerUserCustomHome = home.Path
	create.ContainerName = name
	create.Rootful = opts.Rootful
	create.JSON = opts.JSON
	create.ClonedFrom = containermanager.CloneOrigin{Source: opts.Source, From: from}
	create.Ephemeral = opts.Ephemeral
	// Every value create would refuse is refused here, before the source
	// is stopped or copied.
	if err := NewCreateCommand(c.cfg, c.cm, c.progress).validate(create); err != nil {
		return nil, err
	}

	replacedImage := ""
	if from == cloneFromBox {
		ref, err := containermanager.PrivateImageRef(containermanager.ContainerKey(c.cm.Name(), opts.Rootful, name))
		if err != nil {
			return nil, fmt.Errorf("name the clone's image: %w", err)
		}
		if replacedImage, err = c.leftoverImage(ctx, ref); err != nil {
			return nil, err
		}
		create.ContainerImage = ref
		create.PrivateImage = ref
		create.OCIImage = record.Image
		create.NoFetch = true
	} else {
		create.OCIImage = ""
		create.PrivateImage = ""
	}

	var exports []ExportRecord
	if opts.IncludeExports {
		if exports, err = c.sourceExports(ctx, opts); err != nil {
			return nil, err
		}
	}

	changed := changedOverrides(opts.Overrides, recorded)
	return &ClonePlan{
		Name:           name,
		Source:         opts.Source,
		From:           from,
		SourceRunning:  running,
		WouldStop:      from == cloneFromBox && running,
		sourcePaused:   inspect.ContainerStatus == containermanager.StatePaused,
		replacedImage:  replacedImage,
		ChangedOptions: changed,
		Home:           home.Path,
		HomeAction:     home.Action,
		Image:          create.ContainerImage,
		Exports:        cloneExportPaths(exports, name),
		sourceID:       inspect.ContainerID,
		create:         create,
		home:           home,
		exports:        exports,
	}, nil
}

// cloneName is --as, else the next free "<source>-clone" name. A name in
// use or one create would refuse is refused.
func (c *CloneCommand) cloneName(ctx context.Context, opts CloneOptions) (string, error) {
	name := opts.As
	if name == "" {
		name = nextCloneName(opts.Source, func(n string) bool { return c.cm.Exists(ctx, n) })
	} else if c.cm.Exists(ctx, name) {
		return "", fmt.Errorf("a box named '%s' already exists", name)
	}
	if !validContainerName(name) {
		return "", fmt.Errorf("invalid name %q: use letters, digits, '_', '.' or '-', starting with a letter or digit", name)
	}
	return name, nil
}

// sourceExports are the export records the source owns.
func (c *CloneCommand) sourceExports(ctx context.Context, opts CloneOptions) ([]ExportRecord, error) {
	records, err := auditExportIndex(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the export index: %w", err)
	}
	owner := ExportOwner{Container: opts.Source, Manager: c.cm.Name(), Rootful: opts.Rootful}
	var owned []ExportRecord
	for _, record := range records {
		if sameExportOwner(record.Owner, owner) {
			owned = append(owned, record)
		}
	}
	return owned, nil
}

// changedOverrides are the flags given whose values differ from the box's:
// a flag given with the value it already has changes nothing.
func changedOverrides(over CloneOverrides, recorded CreateOptions) map[string]string {
	changed := map[string]string{}
	for key, set := range over.Set {
		if value := cloneOverrideValue(key, over.Options); set && value != cloneOverrideValue(key, recorded) {
			changed[key] = value
		}
	}
	return changed
}

// leftoverImage returns the ID of an image left under the clone's image
// name, which is taken over, as restore does, when no box uses it.
func (c *CloneCommand) leftoverImage(ctx context.Context, ref string) (string, error) {
	id, taken := c.cm.ImageID(ctx, ref)
	if !taken {
		return "", nil
	}
	used, err := privateImageInUse(ctx, c.cm, ref)
	if err != nil {
		return "", fmt.Errorf("check the image %s: %w", ref, err)
	}
	if used {
		return "", fmt.Errorf("an image named %s is used by another box; pick another name with --as", ref)
	}
	return id, nil
}

// cloneRun is one clone in progress: the undos of the steps done so far,
// and whether the source was stopped.
type cloneRun struct {
	c        *CloneCommand
	opts     CloneOptions
	plan     *ClonePlan
	undos    []func(context.Context)
	stopped  bool
	userHome string
}

// Execute makes the clone. A failure, or a cancel, undoes every step done
// and starts the source again if clone stopped it.
func (c *CloneCommand) Execute(ctx context.Context, opts CloneOptions) (*CloneResult, error) {
	if inspect, err := c.cm.InspectContainer(ctx, opts.Source); err == nil {
		var release func()
		ctx, release = holdOperation(ctx, inspect.Key(c.cm.Name()), containermanager.StateCopying)
		defer release()
	}
	plan, err := c.Plan(ctx, opts)
	if err != nil {
		return nil, err
	}
	run := &cloneRun{c: c, opts: opts, plan: plan, userHome: userenv.LoadTargetUserEnvironment(ctx).Home}
	result, err := run.steps(ctx)
	if err != nil && result == nil {
		run.rollback(context.WithoutCancel(ctx))
		return nil, err
	}
	// A made clone is kept even when the source can't start again.
	return result, err
}

func (r *cloneRun) steps(ctx context.Context) (*CloneResult, error) {
	cm, plan := r.c.cm, r.plan
	if plan.WouldStop {
		r.c.progress.Next("stopping '%s'", plan.Source)
		// Set first: a stop that fails may still have stopped it (an
		// engine call killed as it finished), and rollback checks.
		r.stopped = true
		if err := cm.Stop(ctx, []string{plan.Source}, false); err != nil {
			return nil, fmt.Errorf("failed to stop '%s': %w", plan.Source, err)
		}
	}
	if err := r.prepareHome(ctx); err != nil {
		return nil, err
	}
	if err := r.commit(ctx); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("clone cancelled: %w", err)
	}
	created, err := r.create(ctx)
	if err != nil {
		return nil, err
	}
	exports, err := r.exports(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("clone cancelled: %w", err)
	}
	// The image the name held before is freed once nothing uses it.
	removePrivateImage(ctx, cm, plan.replacedImage, r.opts.JSON)
	result := &CloneResult{
		Name: plan.Name, Source: plan.Source, From: plan.From, Image: created.ContainerImage,
		Home: plan.Home, HomeAction: plan.HomeAction, Entry: plan.create.GenerateEntry, Exports: exports,
	}
	if r.stopped {
		r.stopped = false
		if err := r.startSource(ctx); err != nil {
			return result, fmt.Errorf("cloned '%s', but could not start '%s' again: %w", plan.Name, plan.Source, err)
		}
		result.RestartedSource = true
	}
	r.c.progress.Finalize("cloned '%s' as '%s'", plan.Source, plan.Name)
	return result, nil
}

// create makes the clone's container. Its undo is in place before the
// engine call, since create can fail after making the container; a box
// someone else made under the name meanwhile is never touched.
func (r *cloneRun) create(ctx context.Context) (*CreateResult, error) {
	cm, name := r.c.cm, r.plan.Name
	if cm.Exists(ctx, name) {
		return nil, fmt.Errorf("a box named '%s' already exists", name)
	}
	r.plan.create.creationToken = rand.Text()
	r.undo(func(ctx context.Context) {
		inspect, err := cm.InspectContainer(ctx, name)
		if err != nil || inspect.CreationToken != r.plan.create.creationToken {
			return
		}
		err = NewRmCommand(cm).removeContainer(ctx, containermanager.Container{Name: name},
			RmOptions{Force: true, Prune: true, JSON: true, expectedID: inspect.ContainerID}, r.userHome)
		if err != nil {
			ui.DefaultLogger.Warn("could not remove the clone", "name", name, "error", err)
		}
	})
	created, err := NewCreateCommand(r.c.cfg, cm, r.c.progress).Execute(ctx, r.plan.create)
	if err != nil {
		return nil, err
	}
	if created.AlreadyExisted {
		r.undos = r.undos[:len(r.undos)-1]
		return nil, fmt.Errorf("a box named '%s' already exists", name)
	}
	return created, nil
}

// commit copies a box source's filesystem to the clone's private image.
func (r *cloneRun) commit(ctx context.Context) error {
	cm, plan := r.c.cm, r.plan
	if plan.From != cloneFromBox {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("clone cancelled: %w", err)
	}
	r.c.progress.Next("copying '%s'", plan.Source)
	ref := plan.create.PrivateImage
	if err := cm.Commit(ctx, plan.sourceID, ref); err != nil {
		return fmt.Errorf("failed to copy '%s': %w", plan.Source, err)
	}
	r.undo(func(ctx context.Context) {
		id, ok := cm.ImageID(ctx, ref)
		if !ok {
			return
		}
		copied := ref
		if plan.replacedImage != "" {
			// The name goes back to the image it held; the copy goes by ID.
			if err := cm.TagImage(ctx, plan.replacedImage, ref); err != nil {
				ui.DefaultLogger.Warn("could not put the image name back", "image", ref, "error", err)
				return
			}
			copied = id
		}
		if err := cm.RemoveImage(ctx, copied, false); err != nil {
			ui.DefaultLogger.Warn("could not remove the clone's image", "image", copied, "error", err)
		}
	})
	return nil
}

func (r *cloneRun) undo(step func(context.Context)) { r.undos = append(r.undos, step) }

// rollback undoes the steps done, newest first, then starts the source
// again if clone stopped it.
func (r *cloneRun) rollback(ctx context.Context) {
	for _, step := range slices.Backward(r.undos) {
		step(ctx)
	}
	if r.stopped && !r.sourceUp(ctx) {
		if err := r.startSource(ctx); err != nil {
			ui.DefaultLogger.Warn("could not start the source again", "name", r.plan.Source, "error", err)
		}
	}
}

// startSource starts the source again, and pauses it if it was paused.
func (r *cloneRun) startSource(ctx context.Context) error {
	if err := startContainer(ctx, r.c.cm, r.plan.Source, nil); err != nil {
		return err
	}
	if r.plan.sourcePaused {
		if err := r.c.cm.Pause(ctx, r.plan.Source); err != nil {
			return fmt.Errorf("started it, but could not pause it again: %w", err)
		}
	}
	return nil
}

// sourceUp reports whether the source still runs or is paused, as after a
// stop that failed before it stopped.
func (r *cloneRun) sourceUp(ctx context.Context) bool {
	inspect, err := r.c.cm.InspectContainer(ctx, r.plan.Source)
	if err != nil {
		return false
	}
	state, _ := containermanager.ParseEngineStatus(inspect.ContainerStatus)
	return state == containermanager.StateRunning || state == containermanager.StatePaused
}

// prepareHome makes the clone's home folder and copies the source's home
// into it, as planned.
func (r *cloneRun) prepareHome(ctx context.Context) error {
	home := r.plan.home
	if home.Create {
		//nolint:gosec // 0755: a home folder
		if err := os.MkdirAll(filepath.Dir(home.Path), 0o755); err != nil {
			return fmt.Errorf("failed to make the parent of the clone's home: %w", err)
		}
		//nolint:gosec // 0755: a home folder
		if err := os.Mkdir(home.Path, 0o755); err != nil {
			return fmt.Errorf("failed to make the clone's home: %w", err)
		}
		r.undo(func(context.Context) {
			if err := os.RemoveAll(home.Path); err != nil {
				ui.DefaultLogger.Warn("could not remove the clone's home", "path", home.Path, "error", err)
			}
		})
	}
	if home.CopyFrom == "" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("clone cancelled: %w", err)
	}
	image := homeCleanupImage(ctx, r.c.cm, r.plan.Source)
	// The copy keeps owners you can't delete as yourself, so its undo has
	// the copy's reach. The folder's own undo above removes it after.
	r.undo(func(ctx context.Context) {
		err := r.c.cm.RemoveHomeCopy(ctx, containermanager.RemoveHomeCopyOptions{Path: home.Path, Image: image, Keep: true})
		if err != nil {
			ui.DefaultLogger.Warn("could not empty the clone's home", "path", home.Path, "error", err)
		}
	})
	r.c.progress.Next("copying the home of '%s'", r.plan.Source)
	err := r.c.cm.CopyHome(ctx, containermanager.CopyHomeOptions{
		From:  home.CopyFrom,
		To:    home.Path,
		Image: image,
	})
	if err != nil {
		return fmt.Errorf("failed to copy the home of '%s': %w", r.plan.Source, err)
	}
	return nil
}

// cloneExportPaths are where the clone's copies of records go.
func cloneExportPaths(records []ExportRecord, cloneName string) []string {
	paths := make([]string, 0, len(records))
	for _, record := range records {
		paths = append(paths, cloneExportDest(record, cloneName))
	}
	return paths
}

// exports makes the source's exports again from the clone, and returns
// their paths.
func (r *cloneRun) exports(ctx context.Context) ([]string, error) {
	if len(r.plan.exports) == 0 {
		return []string{}, nil
	}
	cm, name := r.c.cm, r.plan.Name
	if err := startContainer(ctx, cm, name, nil); err != nil {
		return nil, err
	}
	enter := NewEnterCommand(cm)
	for _, record := range r.plan.exports {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("clone cancelled: %w", err)
		}
		command, err := exportCommand(toBackupExportRecord(record), cloneExportDest(record, name))
		if err != nil {
			return nil, err
		}
		if _, err := enter.Execute(ctx, EnterOptions{ContainerName: name, CustomCommand: command, Wait: true, JSON: true}); err != nil {
			return nil, fmt.Errorf("failed to export %s from '%s': %w", record.Source, name, err)
		}
	}
	return r.plan.Exports, nil
}

// Run plans or makes the clone and reports it to w: as text, or with
// --json as one JSON line after the progress lines.
func (c *CloneCommand) Run(ctx context.Context, w io.Writer, opts CloneOptions) error {
	if opts.NoApply {
		plan, err := c.Plan(ctx, opts)
		if err != nil {
			return writeCloneJSONError(w, opts.JSON, err)
		}
		if opts.JSON {
			return writeCloneJSON(w, plan)
		}
		printClonePlan(w, plan)
		return nil
	}
	result, err := c.Execute(ctx, opts)
	if err != nil {
		return writeCloneJSONError(w, opts.JSON, err)
	}
	if opts.JSON {
		return writeCloneJSON(w, result)
	}
	for _, path := range result.Exports {
		fmt.Fprintf(w, "Exported again: %s\n", path)
	}
	return nil
}

func writeCloneJSON(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("failed to marshal the clone: %w", err)
	}
	if _, err := fmt.Fprintf(w, "%s\n", data); err != nil {
		return fmt.Errorf("failed to write the clone: %w", err)
	}
	return nil
}

// writeCloneJSONError reports err as a JSON error line with --json, and
// returns it either way.
func writeCloneJSONError(w io.Writer, jsonOutput bool, err error) error {
	if jsonOutput {
		if writeErr := writeCloneJSON(w, struct {
			Error string `json:"error"`
		}{SanitizeDetail(err.Error())}); writeErr != nil {
			return errors.Join(err, writeErr)
		}
	}
	return fmt.Errorf("clone failed: %w", err)
}

func printClonePlan(w io.Writer, plan *ClonePlan) {
	fmt.Fprintf(w, "Would clone: %s -> %s (from %s)\n", plan.Source, plan.Name, plan.From)
	switch {
	case plan.WouldStop && plan.sourcePaused:
		fmt.Fprintf(w, "Would stop %s, and start it and pause it again after\n", plan.Source)
	case plan.WouldStop:
		fmt.Fprintf(w, "Would stop %s, and start it again after\n", plan.Source)
	}
	fmt.Fprintf(w, "Image: %s\n", plan.Image)
	if plan.Home == "" {
		fmt.Fprintf(w, "Home: your home (%s)\n", plan.HomeAction)
	} else {
		fmt.Fprintf(w, "Home: %s (%s)\n", plan.Home, plan.HomeAction)
	}
	keys := make([]string, 0, len(plan.ChangedOptions))
	for key := range plan.ChangedOptions {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		fmt.Fprintf(w, "Changed: --%s %s\n", key, plan.ChangedOptions[key])
	}
	for _, path := range plan.Exports {
		fmt.Fprintf(w, "Would export again: %s\n", path)
	}
}
