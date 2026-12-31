package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/manifest"
	"github.com/reynard-linux/otter/pkg/rootcheck"
	"github.com/reynard-linux/otter/pkg/ui"
)

type AssembleOptions struct {
	// ManifestPath is the path to the manifest file (from --file flag). Required.
	ManifestPath string
	// Items is the already parsed manifest, when the caller needed to inspect
	// it first (for example to decide whether an escalator is required).
	// When nil, Execute parses ManifestPath itself.
	Items []manifest.Item
	// SudoCommand is the sudo program to use for root validation.
	SudoCommand string
	// BoxNames are the names of the boxes to assemble.
	// If specified, the Assemble command will only assemble the given boxes.
	// If empty, the command will assemble all boxes defined in the manifest.
	BoxNames []string
	// Delete indicates whether to delete the named boxes.
	// Replace permits replacing boxes that already exist; without it, create
	// leaves existing boxes untouched by failing before setup or locking.
	Delete  bool
	Replace bool
	// DryRun skips privilege validation; planners use rootcheck.Resolve in the
	// CLI instead and never perform mutating validation or state changes.
	DryRun bool
	// JSON suppresses human progress/log output and enables result collection
	// for callers that emit one apply envelope.
	JSON bool
}

// AssembleResult carries the per-box outcome of an apply-mode assemble run.
type AssembleResult struct {
	Results []ActionResult
}

// Envelope returns the apply-mode envelope for this result and command label.
func (r *AssembleResult) Envelope(command string) ActionEnvelope {
	if r == nil {
		return NewActionEnvelope(command, false, nil, nil)
	}
	return NewActionEnvelope(command, false, r.Results, nil)
}

type AssembleCommand struct {
	createCmd            *CreateCommand
	rmCmd                *RmCommand
	lockCmd              *LockCommand
	containerManager     containermanager.ContainerManager
	enterCmd             *EnterCommand
	createCmdRoot        *CreateCommand
	rmCmdRoot            *RmCommand
	lockCmdRoot          *LockCommand
	containerManagerRoot containermanager.ContainerManager
	enterCmdRoot         *EnterCommand
	progress             *ui.Progress
	cfg                  *config.Values
}

func NewAssembleCommand(
	cfg *config.Values,
	cm containermanager.ContainerManager,
) *AssembleCommand {
	cmRoot := cm.CloneAsRoot()
	return &AssembleCommand{
		createCmd:            NewCreateCommand(cfg, cm, ui.NewDevNullProgress()),
		rmCmd:                NewRmCommand(cm),
		lockCmd:              NewLockCommand(cm),
		containerManager:     cm,
		enterCmd:             NewEnterCommand(cm),
		createCmdRoot:        NewCreateCommand(cfg, cmRoot, ui.NewDevNullProgress()),
		rmCmdRoot:            NewRmCommand(cmRoot),
		lockCmdRoot:          NewLockCommand(cmRoot),
		containerManagerRoot: cmRoot,
		enterCmdRoot:         NewEnterCommand(cmRoot),
		progress:             ui.NewProgress(os.Stderr),
		cfg:                  cfg,
	}
}

// ReadAssembleManifest loads the requested manifest and determines whether its
// selected boxes require a rootful manager.
func ReadAssembleManifest(
	ctx context.Context, cfg *config.Values, opts AssembleOptions, input io.Reader,
) ([]manifest.Item, bool, error) {
	if opts.ManifestPath == "" {
		return nil, false, errors.New("manifest path is required, use --file to specify it")
	}
	var items []manifest.Item
	var err error
	if opts.ManifestPath == "-" {
		items, err = manifest.ParseReader(ctx, input)
	} else {
		items, err = manifest.Parse(ctx, opts.ManifestPath)
	}
	if err != nil {
		return nil, false, fmt.Errorf("failed to parse manifest file: %w", err)
	}
	needsRoot, err := manifest.RequiresRoot(items, opts.BoxNames, cfg.DefaultRootful)
	if err != nil {
		return nil, false, fmt.Errorf("invalid box selection: %w", err)
	}
	return items, needsRoot, nil
}

// RunAssemblePlan prints the manifest plan without creating or removing containers.
func RunAssemblePlan(ctx context.Context, w io.Writer, cfg *config.Values, reader PlanReader, opts AssembleOptions) error {
	envelope, err := PlanAssemble(ctx, cfg, reader, opts)
	return writePlanResult(w, envelope, err, opts.JSON, "assemble", printAssemblePlan)
}

// Run applies the manifest and writes the result for JSON callers.
func (ac *AssembleCommand) Run(ctx context.Context, w io.Writer, opts AssembleOptions) error {
	result, err := ac.Execute(ctx, opts)
	if opts.JSON {
		command := "assemble create"
		if opts.Delete {
			command = "assemble remove"
		}
		return WriteActionEnvelopeResult(w, result.Envelope(command), err, ActionEnvelopeScope{}, "assemble failed")
	}
	if err != nil {
		return fmt.Errorf("failed to execute assemble command: %w", err)
	}
	return nil
}

func printAssemblePlan(w io.Writer, envelope ActionEnvelope) {
	for _, result := range envelope.Results {
		switch result.Status {
		case ActionWouldChange:
			verb := "create"
			if result.Replaced {
				verb = "replace"
			} else if result.Action == "remove" {
				verb = "remove"
			}
			fmt.Fprintf(w, "Would %s: %s\n", verb, result.Name)
			if result.Home != "" {
				fmt.Fprintf(w, "Home: %s\n", result.Home)
			}
			if result.Exports > 0 {
				fmt.Fprintf(w, "Would touch exports: %d records\n", result.Exports)
			}
		case ActionSkipped:
			fmt.Fprintf(w, "Would skip: %s (%s)\n", result.Name, result.StatusCode)
		case ActionFailed:
			fmt.Fprintf(w, "Failed: %s (%s)\n", result.Name, result.StatusCode)
		}
	}
}

// requireDaemons fails unless the daemons that remove the selected
// ephemeral items are running.
func (ac *AssembleCommand) requireDaemons(ctx context.Context, items []manifest.Item, boxNames []string,
	itemsByName map[string]manifest.Item) error {
	var ephemeralItems []string
	for _, name := range boxNames {
		if itemsByName[name].Ephemeral != "" {
			ephemeralItems = append(ephemeralItems, name)
		}
	}
	if len(ephemeralItems) == 0 {
		return nil
	}
	// The selection was already checked, so this can't fail.
	rootful, _ := manifest.RequiresRoot(items, ephemeralItems, ac.cfg.DefaultRootful)
	return requireDaemons(ctx, rootful)
}

//nolint:gocognit,funlen // manifest apply flow: explicit per-box branches are clearer than helpers
func (ac *AssembleCommand) Execute(ctx context.Context, opts AssembleOptions) (*AssembleResult, error) {
	if opts.ManifestPath == "" {
		return nil, errors.New("manifest path is required, use --file to specify it")
	}

	items := opts.Items
	if items == nil {
		var err error
		items, err = manifest.Parse(ctx, opts.ManifestPath)
		if err != nil {
			return nil, fmt.Errorf("failed to parse manifest file: %w", err)
		}
	}

	itemsByName := make(map[string]manifest.Item, len(items))
	for _, item := range items {
		itemsByName[item.Name] = item
	}

	boxNames := opts.BoxNames
	if len(boxNames) == 0 {
		boxNames = make([]string, len(items))
		for i, item := range items {
			boxNames[i] = item.Name
		}
	}

	needsRoot, err := manifest.RequiresRoot(items, boxNames, ac.cfg.DefaultRootful)
	if err != nil {
		return nil, fmt.Errorf("invalid box selection: %w", err)
	}
	if needsRoot && !opts.DryRun {
		if _, err := rootcheck.Validate(ctx, opts.SudoCommand); err != nil {
			return nil, fmt.Errorf("cannot run in root mode: %w", err)
		}
	}
	if !opts.DryRun {
		if err := ac.requireDaemons(ctx, items, boxNames, itemsByName); err != nil {
			return nil, err
		}
	}

	if opts.JSON {
		ac.progress = ui.NewDevNullProgress()
	} else {
		ac.progress = ui.NewProgress(os.Stderr)
	}

	pastVerb, baseVerb := "created", actionCreate
	switch {
	case opts.Delete:
		pastVerb, baseVerb = verbRemoved, actionRemove
	case opts.Replace:
		pastVerb, baseVerb = "replaced", actionReplace
	}

	results := make([]ActionResult, 0, len(boxNames))
	outcome := runBatch(ctx, boxNames, func(ctx context.Context, name string) (bool, error) {
		item := itemsByName[name]
		rootful := assembleItemRootful(item, ac.cfg.DefaultRootful)
		manager := ac.containerManager.Name()
		if rootful {
			manager = ac.containerManagerRoot.Name()
		}
		action := actionCreate
		detail := "created"
		switch {
		case opts.Delete:
			action, detail = actionRemove, verbRemoved
		case opts.Replace:
			action, detail = actionReplace, "replaced"
		}
		result := ActionResult{
			Name:    name,
			Manager: manager,
			Rootful: rootful,
			Action:  action,
		}

		var itemErr error
		switch {
		case opts.Delete:
			itemErr = ac.deleteItem(ctx, item, opts.JSON)
		case opts.Replace:
			itemErr = ac.replaceItem(ctx, item, opts.JSON)
		default:
			itemErr = ac.createItem(ctx, item, opts.JSON)
		}
		if itemErr != nil {
			result.Status = ActionFailed
			result.StatusCode = assembleStatusCode(itemErr)
			result.Detail = SanitizeDetail(itemErr.Error())
			results = append(results, result)
			if !opts.JSON {
				ui.DefaultLogger.Error(fmt.Sprintf("failed to %s item", baseVerb), "name", name, "err", itemErr)
			}
			return false, itemErr
		}

		result.Status = ActionChanged
		result.Detail = detail
		if !opts.Delete {
			result.Image = item.Image
			if item.Home != "" {
				result.Home = item.Home
			}
		}
		if opts.Replace {
			result.Replaced = true
		}
		results = append(results, result)
		return false, nil
	})

	var summaryErr error
	if !opts.JSON {
		summaryErr = summarizeBatch(outcome, batchSummaryConfig{
			PastVerb: pastVerb,
			BaseVerb: baseVerb,
		})
	}
	return &AssembleResult{Results: results}, summaryErr
}

func assembleItemRootful(item manifest.Item, defaultRootful bool) bool {
	if item.Settings.Rootful != nil {
		return *item.Settings.Rootful
	}
	return defaultRootful
}

func assembleStatusCode(err error) string {
	detail := err.Error()
	switch {
	case strings.Contains(detail, "already exists"):
		return StatusCodeInvalidState
	case strings.Contains(detail, "not found"):
		return StatusCodeNotFound
	default:
		return StatusCodeManagerError
	}
}

func (ac *AssembleCommand) deleteItem(ctx context.Context, item manifest.Item, jsonOutput bool) error {
	ac.progress.Next("deleting %s...", item.Name)
	rootful := assembleItemRootful(item, ac.cfg.DefaultRootful)
	opts := RmOptions{
		Force:          true,
		All:            false,
		Root:           rootful,
		JSON:           jsonOutput,
		ContainerNames: []string{item.Name},
	}

	rmCmd := ac.rmCmd
	if rootful {
		rmCmd = ac.rmCmdRoot
	}

	var err error
	if jsonOutput {
		_, err = rmCmd.ExecuteReportOnly(ctx, opts)
	} else {
		_, err = rmCmd.Execute(ctx, opts)
	}
	if err != nil {
		ac.progress.Fail()
		return fmt.Errorf("failed to execute delete item '%s': %w", item.Name, err)
	}
	ac.progress.Done()
	return nil
}

func (ac *AssembleCommand) replaceItem(ctx context.Context, item manifest.Item, jsonOutput bool) error {
	previousHome := ""
	if item.Ephemeral != "" {
		cm := ac.containerManager
		if assembleItemRootful(item, ac.cfg.DefaultRootful) {
			cm = ac.containerManagerRoot
		}
		inspect, err := cm.InspectContainer(ctx, item.Name)
		switch {
		case err == nil:
			previousHome = inspect.ContainerCustomHomeSource
		case !errors.Is(err, containermanager.ErrContainerNotFound):
			return fmt.Errorf("inspect '%s' before replacing it: %w", item.Name, err)
		}
		if _, _, err := assembleEphemeral(item, userenv.LoadTargetUserEnvironment(ctx).Home, previousHome); err != nil {
			return err
		}
	}
	if err := ac.deleteItem(ctx, item, jsonOutput); err != nil {
		return err
	}
	return ac.makeAndFinish(ctx, item, previousHome, jsonOutput)
}

func (ac *AssembleCommand) createItem(ctx context.Context, item manifest.Item, jsonOutput bool) error {
	return ac.makeAndFinish(ctx, item, "", jsonOutput)
}

// makeAndFinish makes an item's box and sets it up; replacing, it may use
// the home the replaced box kept.
func (ac *AssembleCommand) makeAndFinish(ctx context.Context, item manifest.Item, previousHome string, jsonOutput bool) error {
	ac.progress.Next("creating %s...", item.Name)
	rootful := assembleItemRootful(item, ac.cfg.DefaultRootful)
	cm := ac.containerManager
	if rootful {
		cm = ac.containerManagerRoot
	}
	if err := ac.makeItem(ctx, cm, item, previousHome, rootful, jsonOutput); err != nil {
		ac.progress.Fail()
		return err
	}
	return ac.finishItem(ctx, item, rootful, jsonOutput)
}

// makeItem makes an item's box, by create or clone.
func (ac *AssembleCommand) makeItem(
	ctx context.Context, cm containermanager.ContainerManager, item manifest.Item, previousHome string, rootful, jsonOutput bool,
) error {
	if cm.Exists(ctx, item.Name) {
		return fmt.Errorf("box %q already exists; use --replace to replace it", item.Name)
	}
	userHome := userenv.LoadTargetUserEnvironment(ctx).Home
	state, home, err := assembleEphemeral(item, userHome, previousHome)
	if err != nil {
		return err
	}
	if item.Clone != "" {
		return ac.cloneItem(ctx, cm, item, home, state, rootful, jsonOutput)
	}

	opts := ac.itemCreateOptions(item, rootful, jsonOutput)
	opts.ContainerUserCustomHome = home
	if state != nil {
		opts.Ephemeral, opts.GenerateEntry = state, false
	}
	createCmd := ac.createCmd
	if rootful {
		createCmd = ac.createCmdRoot
	}
	result, err := createCmd.Execute(ctx, opts)
	if err == nil && result.AlreadyExisted {
		return &ContainerAlreadyExistsError{ContainerName: item.Name}
	}
	return err
}

// manifestBoolOrDefault returns *value when explicitly set in the manifest,
// falling back to defaultVal when the manifest left the field unset.
func manifestBoolOrDefault(value *bool, defaultVal bool) bool {
	if value != nil {
		return *value
	}
	return defaultVal
}

// itemCreateOptions is create's options for a manifest item, with the
// user's defaults for what the item leaves out.
func (ac *AssembleCommand) itemCreateOptions(item manifest.Item, rootful, jsonOutput bool) CreateOptions {
	generateEntry := manifestBoolOrDefault(item.Settings.Entry, !ac.cfg.DefaultNoEntry)
	initSystem := manifestBoolOrDefault(item.Settings.InitSystem, ac.cfg.DefaultInitSystem)
	noUsernsLimit := manifestBoolOrDefault(item.Isolation.UsernsNoLimit, ac.cfg.DefaultUsernsNoLimit)
	return CreateOptions{
		ContainerName:           item.Name,
		ContainerImage:          item.Image,
		ContainerHostname:       item.Settings.Hostname,
		UnshareNetNs:            *item.Isolation.Netns || *item.Isolation.All,
		UnshareDevsys:           *item.Isolation.Devsys || *item.Isolation.All,
		UnshareGroups:           *item.Isolation.Groups || *item.Isolation.All || initSystem,
		UnshareIpc:              *item.Isolation.IPC || *item.Isolation.All,
		UnshareProcess:          *item.Isolation.Process || *item.Isolation.All || initSystem,
		UnshareHostFs:           *item.Isolation.HostFs || *item.Isolation.All,
		UnshareTmpfs:            *item.Isolation.Tmpfs || *item.Isolation.All || initSystem,
		AdditionalFlags:         item.Additional.Flags,
		AdditionalVolumes:       item.Additional.Volumes,
		AdditionalPackages:      item.Additional.Packages,
		ContainerPreInitHook:    joinHooks(item.Hooks.PreInit),
		ContainerInitHook:       joinHooks(item.Hooks.PostInit),
		ContainerUserCustomHome: item.Home,
		HomeMapping:             item.HomeMapping,
		Init:                    initSystem,
		GPU:                     *item.Hardware.GPU,
		NoUsernsLimit:           noUsernsLimit,
		Memory:                  item.Hardware.Memory,
		Swap:                    item.Hardware.Swap,
		Cpuset:                  item.Hardware.Cpuset,
		CPUThreads:              item.Hardware.CPU,
		PidsLimit:               item.Hardware.PidsLimit,
		GenerateEntry:           generateEntry,
		Rootful:                 rootful,
		ContainerAlwaysPull:     *item.ForcePull,
		ContainerShell:          item.Settings.Shell,
		JSON:                    jsonOutput,
	}
}

// finishItem sets up a box assemble just made: its exports, start-now and
// lock. A failure removes the box.
func (ac *AssembleCommand) finishItem(ctx context.Context, item manifest.Item, rootful, jsonOutput bool) error {
	success := false
	defer func() {
		if success {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), assembleCleanupTimeout)
		defer cancel()
		rmCmd := ac.rmCmd
		if rootful {
			rmCmd = ac.rmCmdRoot
		}
		cleanupOpts := RmOptions{
			Force:          true,
			Root:           rootful,
			JSON:           jsonOutput,
			ContainerNames: []string{item.Name},
		}
		var rmErr error
		if jsonOutput {
			_, rmErr = rmCmd.ExecuteReportOnly(cleanupCtx, cleanupOpts)
		} else {
			_, rmErr = rmCmd.Execute(cleanupCtx, cleanupOpts)
		}
		if rmErr != nil && !jsonOutput {
			ui.DefaultLogger.Warn("failed to remove item", "name", item.Name, "err", rmErr)
		}
	}()

	err := ac.setupBox(ctx, item, jsonOutput)
	if err != nil {
		ac.progress.Fail()
		return err
	}

	if *item.Settings.Lock {
		lockCmd := ac.lockCmd
		if rootful {
			lockCmd = ac.lockCmdRoot
		}
		if _, err := lockCmd.Execute(ctx, LockOptions{
			ContainerNames: []string{item.Name},
			Rootful:        rootful,
			JSON:           jsonOutput,
		}); err != nil {
			ac.progress.Fail()
			return err
		}
	}

	ac.progress.Done()
	success = true
	return nil
}

// assembleEphemeral is an ephemeral item's state and home, as otter dip
// makes them: its own home under ephemeral/ unless the item names one or,
// as a clone, reuses or shares one. A normal item gets no state and the
// home it names. An existing implicit home must be the replaced box's
// own previous home.
func assembleEphemeral(item manifest.Item, userHome, previousHome string) (*ephemeral.State, string, error) {
	if item.Ephemeral == "" {
		return nil, item.Home, nil
	}
	policy, err := ephemeral.ParsePolicy(item.Ephemeral)
	if err != nil {
		return nil, "", fmt.Errorf("container '%s': ephemeral: %w", item.Name, err)
	}
	state := ephemeral.NewState(policy, time.Now(), hoststate.BootID())
	reuse := item.ReuseHome != nil && *item.ReuseHome
	shared := item.SharedHome != nil && *item.SharedHome
	if item.Home != "" || (item.Clone != "" && (reuse || shared)) {
		return state, item.Home, nil
	}
	data := containermanager.OtterDataDir(userHome)
	home := ephemeral.HomeDir(data, item.Name)
	if _, err := os.Lstat(home); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, "", fmt.Errorf("check the home of '%s': %w", item.Name, err)
		}
		owner, _ := containermanager.CustomHomeOwner(home)
		if previousHome == "" || owner != item.Name || !ephemeral.PolicyHome(data, home) || !sameDir(home, previousHome) {
			return nil, "", fmt.Errorf("container '%s' would use %s, which an earlier box left; remove that folder or set home",
				item.Name, home)
		}
	}
	return state, home, nil
}

// cloneItem makes a manifest's clone item with otter clone.
func (ac *AssembleCommand) cloneItem(
	ctx context.Context,
	cm containermanager.ContainerManager,
	item manifest.Item,
	home string,
	state *ephemeral.State,
	rootful, jsonOutput bool,
) error {
	_, err := NewCloneCommand(ac.cfg, cm, ac.progress).Execute(ctx, CloneOptions{
		Source:         item.Clone,
		As:             item.Name,
		From:           item.CloneFrom,
		IncludeExports: item.IncludeExports != nil && *item.IncludeExports,
		Rootful:        rootful,
		JSON:           jsonOutput,
		Ephemeral:      state,
		Home: CloneHomeChoice{
			Path:      home,
			Reuse:     item.ReuseHome != nil && *item.ReuseHome,
			Shared:    item.SharedHome != nil && *item.SharedHome,
			Duplicate: item.DuplicateHome != nil && *item.DuplicateHome,
		},
		Overrides: cloneOverridesFromItem(item),
	})
	if err != nil {
		return fmt.Errorf("failed to clone '%s' as '%s': %w", item.Clone, item.Name, err)
	}
	return nil
}

// cloneOverridesFromItem reads the create options a clone item sets, by
// the create flag each one is. --home is the clone's home choice instead.
//
//nolint:funlen // one branch per manifest field
func cloneOverridesFromItem(item manifest.Item) CloneOverrides {
	var opts CreateOptions
	set := map[string]bool{}
	text := func(flag, value string, field *string) {
		if value != "" {
			set[flag], *field = true, value
		}
	}
	number := func(flag string, value int, field *int) {
		if value != 0 {
			set[flag], *field = true, value
		}
	}
	list := func(flag string, value []string, field *[]string) {
		if len(value) > 0 {
			set[flag], *field = true, slices.Clone(value)
		}
	}
	flag := func(name string, value *bool, field *bool) {
		if value != nil {
			set[name], *field = true, *value
		}
	}
	text(flagImage, item.Image, &opts.ContainerImage)
	text("home-mapping", item.HomeMapping, &opts.HomeMapping)
	text("shell", item.Settings.Shell, &opts.ContainerShell)
	text("hostname", item.Settings.Hostname, &opts.ContainerHostname)
	text("memory", item.Hardware.Memory, &opts.Memory)
	text("swap", item.Hardware.Swap, &opts.Swap)
	text("cpuset", item.Hardware.Cpuset, &opts.Cpuset)
	if item.Hardware.GPU != nil {
		text("gpu", *item.Hardware.GPU, &opts.GPU)
	}
	number("cpu-threads", item.Hardware.CPU, &opts.CPUThreads)
	number("pids-limit", item.Hardware.PidsLimit, &opts.PidsLimit)
	list("additional-packages", item.Additional.Packages, &opts.AdditionalPackages)
	list("volume", item.Additional.Volumes, &opts.AdditionalVolumes)
	list("additional-flags", item.Additional.Flags, &opts.AdditionalFlags)
	text("pre-init-hooks", joinHooks(item.Hooks.PreInit), &opts.ContainerPreInitHook)
	text("post-init-hooks", joinHooks(item.Hooks.PostInit), &opts.ContainerInitHook)
	entry := item.Settings.Entry
	if item.Ephemeral != "" {
		// A throwaway box gets no desktop entry, as with otter dip.
		entry = new(bool)
	}
	flag(flagNoEntry, entry, &opts.GenerateEntry)
	flag(flagAlwaysPull, item.ForcePull, &opts.ContainerAlwaysPull)
	flag("initsystem", item.Settings.InitSystem, &opts.Init)
	iso := item.Isolation
	flag("unshare-netns", iso.Netns, &opts.UnshareNetNs)
	flag("unshare-ipc", iso.IPC, &opts.UnshareIpc)
	flag("unshare-process", iso.Process, &opts.UnshareProcess)
	flag("unshare-devsys", iso.Devsys, &opts.UnshareDevsys)
	flag("unshare-groups", iso.Groups, &opts.UnshareGroups)
	flag("unshare-host-fs", iso.HostFs, &opts.UnshareHostFs)
	flag("unshare-tmpfs", iso.Tmpfs, &opts.UnshareTmpfs)
	flag("no-userns-limit", iso.UsernsNoLimit, &opts.NoUsernsLimit)
	on := true
	if iso.All != nil && *iso.All {
		for name, field := range map[string]*bool{
			"unshare-netns": &opts.UnshareNetNs, "unshare-ipc": &opts.UnshareIpc,
			"unshare-process": &opts.UnshareProcess, "unshare-devsys": &opts.UnshareDevsys,
			"unshare-groups": &opts.UnshareGroups, "unshare-host-fs": &opts.UnshareHostFs,
			"unshare-tmpfs": &opts.UnshareTmpfs,
		} {
			flag(name, &on, field)
		}
	}
	if opts.Init {
		flag("unshare-groups", &on, &opts.UnshareGroups)
		flag("unshare-process", &on, &opts.UnshareProcess)
		flag("unshare-tmpfs", &on, &opts.UnshareTmpfs)
	}
	return CloneOverrides{Options: opts, Set: set}
}

// joinHooks joins a manifest's hook list into one shell command.
func joinHooks(hooks []string) string {
	// A hook that already ends in its own terminator (`;` or `&&`) keeps
	// it; otherwise insert ` && ` so consecutive hooks don't run together.
	selfTerminated := regexp.MustCompile(`(;|&&)\s*$`)

	sb := strings.Builder{}

	for i, hook := range hooks {
		hook = strings.TrimRight(hook, " \t")
		sb.WriteString(hook)
		if i == len(hooks)-1 {
			continue
		}
		if selfTerminated.MatchString(hook) {
			sb.WriteString(" ")
		} else {
			sb.WriteString(" && ")
		}
	}
	return sb.String()
}

func (ac *AssembleCommand) setupBox(ctx context.Context, item manifest.Item, jsonOutput bool) error {
	if err := validateExports(item); err != nil {
		return err
	}

	rootful := manifestBoolOrDefault(item.Settings.Rootful, ac.cfg.DefaultRootful)
	startNow := item.StartNow != nil && *item.StartNow
	cm := ac.containerManager
	enterCmd := ac.enterCmd
	if rootful {
		cm = ac.containerManagerRoot
		enterCmd = ac.enterCmdRoot
	}

	hasExports := len(item.Exported.Apps) > 0 || len(item.Exported.Bins) > 0

	if startNow || hasExports {
		if err := cm.Start(ctx, item.Name); err != nil {
			return fmt.Errorf("failed to start container '%s': %w", item.Name, err)
		}
	}
	if startNow {
		_, err := enterCmd.Execute(ctx, EnterOptions{
			ContainerName: item.Name,
			Background:    true,
			CustomCommand: []string{"true"}, // we just want to run the init hooks, so we can skip the shell
			JSON:          jsonOutput,
		})
		if err != nil {
			return fmt.Errorf("failed to execute init hooks for item '%s': %w", item.Name, err)
		}
	}

	if err := ac.exportApps(ctx, enterCmd, item); err != nil {
		return err
	}

	if err := ac.exportBins(ctx, enterCmd, item); err != nil {
		return err
	}

	if hasExports && !startNow {
		if err := cm.Stop(ctx, []string{item.Name}, false); err != nil {
			return fmt.Errorf("failed to stop container '%s' after exporting: %w", item.Name, err)
		}
	}

	return nil
}

var (
	// Export names and paths are inserted into custom commands, so they must
	// stay within a strict alphanumeric/punctuation allowlist.
	validAppName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+\-]*$`)
	validBinPath = regexp.MustCompile(`^/[a-zA-Z0-9._+\-/]+$`)
)

// validateExports checks every exported app and bin before the container is
// started, so a bad manifest cannot leave a running container behind.
func validateExports(item manifest.Item) error {
	for _, app := range item.Exported.Apps {
		if !validAppName.MatchString(app) {
			return fmt.Errorf("invalid app name '%s' for item '%s': must be alphanumeric (with dots, underscores, hyphens, plus signs)", app, item.Name)
		}
	}
	if len(item.Exported.Bins) > 0 && !validBinPath.MatchString(item.Exported.Path) {
		return fmt.Errorf("invalid exported bins path '%s' for item '%s': must be an absolute path with alphanumeric characters, dots, underscores, hyphens, or plus signs", item.Exported.Path, item.Name)
	}
	for _, bin := range item.Exported.Bins {
		if !validBinPath.MatchString(bin) {
			return fmt.Errorf("invalid bin path '%s' for item '%s': must be an absolute path with alphanumeric characters, dots, underscores, hyphens, or plus signs", bin, item.Name)
		}
	}
	return nil
}

type preparedAssembleItem struct {
	name    string
	item    manifest.Item
	rootful bool
	manager string
	owner   ExportOwner
}

// PlanAssemble computes manifest create/remove decisions without running
// create, remove, rollback, hooks, exports, locks, or config writes.
func PlanAssemble(
	ctx context.Context,
	cfg *config.Values,
	reader PlanReader,
	opts AssembleOptions,
) (ActionEnvelope, error) {
	if opts.ManifestPath == "" {
		return ActionEnvelope{}, errors.New("manifest path is required, use --file to specify it")
	}

	items := opts.Items
	if items == nil {
		var err error
		items, err = manifest.Parse(ctx, opts.ManifestPath)
		if err != nil {
			return ActionEnvelope{}, fmt.Errorf("failed to parse manifest file: %w", err)
		}
	}
	boxNames := opts.BoxNames
	if len(boxNames) == 0 {
		boxNames = make([]string, len(items))
		for i, item := range items {
			boxNames[i] = item.Name
		}
	}
	if _, err := manifest.RequiresRoot(items, boxNames, cfg.DefaultRootful); err != nil {
		return ActionEnvelope{}, fmt.Errorf("invalid box selection: %w", err)
	}

	paths, err := newExportPaths(ctx)
	if err != nil {
		return ActionEnvelope{}, err
	}
	userEnv := userenv.LoadTargetUserEnvironment(ctx)
	desktopDir := filepath.Join(userEnv.DesktopEntryBaseDir, "applications")

	prepared, err := prepareAssemblePlan(reader, paths, items, boxNames, cfg.DefaultRootful)
	if err != nil {
		return ActionEnvelope{}, err
	}

	results := make([]ActionResult, 0, len(prepared))
	for _, candidate := range prepared {
		results = append(results, planAssembleItem(ctx, reader, paths, desktopDir, candidate, opts))
	}

	command := "assemble create"
	if opts.Delete {
		command = "assemble remove"
	}
	return NewActionEnvelope(command, true, results, nil), nil
}

func prepareAssemblePlan(
	reader PlanReader,
	paths *exportPaths,
	items []manifest.Item,
	boxNames []string,
	defaultRootful bool,
) ([]preparedAssembleItem, error) {
	itemsByName := make(map[string]manifest.Item, len(items))
	for _, item := range items {
		itemsByName[item.Name] = item
	}

	prepared := make([]preparedAssembleItem, 0, len(boxNames))
	for _, name := range boxNames {
		item, ok := itemsByName[name]
		if !ok {
			return nil, fmt.Errorf("box '%s' not found in manifest", name)
		}
		if err := validateExports(item); err != nil {
			return nil, err
		}
		rootful := defaultRootful
		if item.Settings.Rootful != nil {
			rootful = *item.Settings.Rootful
		}
		manager := reader.Name(rootful)
		if manager == "" {
			return nil, fmt.Errorf("container manager is not available for rootful=%t", rootful)
		}
		owner := ExportOwner{Container: name, Manager: manager, Rootful: rootful}
		if !owner.valid() {
			return nil, fmt.Errorf("invalid export owner for box '%s'", name)
		}
		if item.Exported.Path != "" {
			if _, err := paths.safePath(item.Exported.Path); err != nil {
				return nil, fmt.Errorf("unsafe export path for box '%s': %w", name, err)
			}
		}
		prepared = append(prepared, preparedAssembleItem{
			name:    name,
			item:    item,
			rootful: rootful,
			manager: manager,
			owner:   owner,
		})
	}
	return prepared, nil
}

func planAssembleItem(
	ctx context.Context,
	reader PlanReader,
	paths *exportPaths,
	desktopDir string,
	candidate preparedAssembleItem,
	opts AssembleOptions,
) ActionResult {
	action := actionCreate
	if opts.Delete {
		action = actionRemove
	}
	result := ActionResult{
		Name:    candidate.name,
		Manager: candidate.manager,
		Rootful: candidate.rootful,
		Action:  action,
	}
	exists := reader.Exists(ctx, candidate.rootful, candidate.name)
	if opts.Delete {
		return planAssembleRemove(ctx, reader, paths, desktopDir, candidate, result, exists)
	}
	return planAssembleCreate(ctx, reader, candidate, result, exists, opts.Replace)
}

func planAssembleCreate(
	ctx context.Context,
	reader PlanReader,
	candidate preparedAssembleItem,
	result ActionResult,
	exists bool,
	replace bool,
) ActionResult {
	result.Image = candidate.item.Image
	if exists && !replace {
		result.Status = ActionFailed
		result.StatusCode = StatusCodeInvalidState
		result.Detail = "box already exists; use --replace to replace it"
		return result
	}
	previousHome := ""
	if exists && candidate.item.Ephemeral != "" {
		inspect, err := reader.InspectContainer(ctx, candidate.rootful, candidate.name)
		if err != nil {
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			return result
		}
		previousHome = inspect.ContainerCustomHomeSource
	}
	_, home, err := assembleEphemeral(candidate.item, userenv.LoadTargetUserEnvironment(ctx).Home, previousHome)
	if err != nil {
		result.Status = ActionFailed
		result.StatusCode = StatusCodeInvalidState
		result.Detail = SanitizeDetail(err.Error())
		return result
	}
	result.Home = home

	if exists {
		result.Action = actionReplace
		result.Replaced = true
		if blocked := planAssembleLock(ctx, reader, candidate, result); blocked != nil {
			return *blocked
		}
		result.Status = ActionWouldChange
		result.Detail = "would replace existing box"
		return result
	}

	if candidate.item.Clone != "" && !reader.Exists(ctx, candidate.rootful, candidate.item.Clone) {
		result.Status = ActionFailed
		result.StatusCode = StatusCodeNotFound
		result.Detail = "clone source not found"
		return result
	}
	if candidate.item.Image != "" && !reader.ImageExists(ctx, candidate.rootful, candidate.item.Image) {
		result.Detail = "image is not present locally; create would pull it"
	}
	result.Status = ActionWouldChange
	result.WouldCreate = true
	return result
}

func planAssembleRemove(
	ctx context.Context,
	reader PlanReader,
	paths *exportPaths,
	desktopDir string,
	candidate preparedAssembleItem,
	result ActionResult,
	exists bool,
) ActionResult {
	if !exists {
		records := len(paths.loadOwnerRecords(candidate.owner))
		leftovers := records > 0 || staleDesktopEntryExists(desktopDir, candidate.manager, candidate.name, candidate.rootful)
		if leftovers {
			result.Status = ActionWouldChange
			result.Exports = records
			result.Detail = "would clean stale exports and desktop entry"
		} else {
			result.Status = ActionUnchanged
			result.Detail = "box not found and no leftovers remain"
		}
		return result
	}

	inspect, err := reader.InspectContainer(ctx, candidate.rootful, candidate.name)
	if err != nil {
		result.Status = ActionFailed
		result.StatusCode = StatusCodeManagerError
		result.Detail = SanitizeDetail(fmt.Sprintf("failed to inspect target: %v", err))
		if candidate.rootful {
			result.StatusCode = StatusCodeRootfulUnverified
			result.Detail = detailRootfulUnverified
		}
		return result
	}
	result.Home = cmp.Or(inspect.HomeTarget, inspect.ContainerHome)
	if blocked := planAssembleLock(ctx, reader, candidate, result); blocked != nil {
		return *blocked
	}
	result.Exports = len(paths.loadOwnerRecords(candidate.owner))
	result.Status = ActionWouldChange
	result.Detail = "would remove box and clean its exports"
	return result
}

func planAssembleLock(
	ctx context.Context,
	reader PlanReader,
	candidate preparedAssembleItem,
	result ActionResult,
) *ActionResult {
	locked, err := reader.Locked(ctx, candidate.rootful, candidate.name)
	switch {
	case err != nil && candidate.rootful:
		result.Status = ActionFailed
		result.StatusCode = StatusCodeRootfulUnverified
		result.Detail = detailRootfulUnverified
		return &result
	case err != nil:
		result.Status = ActionSkipped
		result.StatusCode = StatusCodeLockStateUnknown
		result.Detail = "lock state could not be verified with read-only queries"
		return &result
	case locked:
		result.Status = ActionSkipped
		result.StatusCode = StatusCodeLocked
		result.Detail = "locked, run 'otter unlock' first"
		return &result
	default:
		return nil
	}
}

// exportApps exports every app declared in item.Exported.Apps.
func (ac *AssembleCommand) exportApps(ctx context.Context, enterCmd *EnterCommand, item manifest.Item) error {
	for _, app := range item.Exported.Apps {
		_, err := enterCmd.Execute(ctx, EnterOptions{
			ContainerName: item.Name,
			Background:    true,
			CustomCommand: []string{otterExportCommand, "--app", app, "--skip-ask"},
		})
		if err != nil {
			return fmt.Errorf("failed to export app '%s' for item '%s': %w", app, item.Name, err)
		}
	}
	return nil
}

// exportBins exports every bin declared in item.Exported.Bins.
func (ac *AssembleCommand) exportBins(ctx context.Context, enterCmd *EnterCommand, item manifest.Item) error {
	for _, bin := range item.Exported.Bins {
		_, err := enterCmd.Execute(ctx, EnterOptions{
			ContainerName: item.Name,
			Background:    true,
			CustomCommand: []string{otterExportCommand, "--bin", bin, "--export-path", item.Exported.Path},
		})
		if err != nil {
			return fmt.Errorf("failed to export bin '%s' for item '%s': %w", bin, item.Name, err)
		}
	}
	return nil
}
