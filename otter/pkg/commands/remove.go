package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

type RmResult struct {
	Containers []containermanager.Container
	Results    []ActionResult
}

// Envelope returns the finalized apply-mode envelope for this remove result.
func (r *RmResult) Envelope(command string) ActionEnvelope {
	if r == nil {
		return NewActionEnvelope(command, false, nil, nil)
	}
	return NewActionEnvelope(command, false, r.Results, nil)
}

type RmCommand struct {
	containerManager containermanager.ContainerManager
	listCmd          *ListCommand
	entryCmd         *EntryCommand
}

type RmOptions struct {
	expectedID     string
	Force          bool
	BypassLock     bool
	All            bool
	RemoveHome     bool
	Prune          bool
	Root           bool
	JSON           bool
	ContainerNames []string
}

func NewRmCommand(cm containermanager.ContainerManager) *RmCommand {
	listCmd := NewListCommand(cm)
	entryCmd := NewEntryCommand(listCmd, cm)
	return &RmCommand{
		containerManager: cm,
		listCmd:          listCmd,
		entryCmd:         entryCmd,
	}
}

// RunRemovePlan writes a read-only plan for removing containers.
func RunRemovePlan(ctx context.Context, w io.Writer, reader PlanReader, opts RmOptions) error {
	envelope, err := PlanRemove(ctx, reader, opts)
	return writePlanResult(w, envelope, err, opts.JSON, "remove", printRemovePlan)
}

// Run removes the selected containers and writes the result for JSON callers.
func (c *RmCommand) Run(ctx context.Context, w io.Writer, opts RmOptions) error {
	if opts.JSON {
		result, err := c.ExecuteReportOnly(ctx, opts)
		scope := ActionEnvelopeScope{Manager: c.containerManager.Name(), Rootful: opts.Root}
		return WriteActionEnvelopeResult(w, result.Envelope("remove"), err, scope, "remove failed")
	}
	if _, err := c.Execute(ctx, opts); err != nil {
		return fmt.Errorf("failed to execute rm command: %w", err)
	}
	return nil
}

func printRemovePlan(w io.Writer, envelope ActionEnvelope) {
	for _, result := range envelope.Results {
		switch result.Status {
		case ActionWouldChange:
			fmt.Fprintf(w, "Would remove: %s\n", result.Name)
			if result.RemoveHome {
				fmt.Fprintf(w, "Would delete home: %s\n", result.Home)
			}
			if result.PruneExports && result.Exports > 0 {
				fmt.Fprintf(w, "Would prune exports: %d records\n", result.Exports)
			}
		case ActionSkipped:
			fmt.Fprintf(w, "Would skip: %s (%s)\n", result.Name, result.StatusCode)
		case ActionFailed:
			fmt.Fprintf(w, "Failed: %s (%s)\n", result.Name, result.StatusCode)
		}
	}
}

func (c *RmCommand) Execute(ctx context.Context, options RmOptions) (*RmResult, error) {
	return c.execute(ctx, options, false)
}

// ExecuteReportOnly performs remove with the same exit semantics but without
// human-oriented logging, so --json can keep stdout and stderr pure.
func (c *RmCommand) ExecuteReportOnly(ctx context.Context, options RmOptions) (*RmResult, error) {
	return c.execute(ctx, options, true)
}

//nolint:gocognit,funlen,gocyclo,nestif,cyclop // remove flow: explicit per-resource cleanup and JSON result collection
func (c *RmCommand) execute(ctx context.Context, options RmOptions, reportOnly bool) (*RmResult, error) {
	if reportOnly {
		options.JSON = true
	}
	if !options.All && len(options.ContainerNames) == 0 {
		return nil, errors.New("please specify a container name or use --all")
	}

	listResult, err := c.listCmd.Execute(ctx, ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed while listing containers: %w", err)
	}

	otterContainersToRemove := getContainersToRemove(listResult.Containers, options.ContainerNames, options.All)

	userEnv := userenv.LoadTargetUserEnvironment(ctx)
	userHome := userEnv.Home

	containersByName := make(map[string]containermanager.Container, len(otterContainersToRemove))
	for _, container := range otterContainersToRemove {
		containersByName[container.Name] = container
	}

	// Named containers are processed even when they are absent from the
	// runtime: their exports may still be on disk from an earlier removal or
	// from a runtime that no longer knows about them. --all only targets
	// containers that actually exist.
	containerNames := make([]string, 0, len(options.ContainerNames)+len(otterContainersToRemove))
	if options.All {
		for _, container := range otterContainersToRemove {
			containerNames = append(containerNames, container.Name)
		}
	} else {
		seen := make(map[string]struct{}, len(options.ContainerNames))
		for _, name := range options.ContainerNames {
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			containerNames = append(containerNames, name)
		}
	}

	var removedOtterContainers []containermanager.Container
	results := make([]ActionResult, 0, len(containerNames))
	appendResult := func(name, status, statusCode, detail string) {
		results = append(results, ActionResult{
			Name:       name,
			Manager:    c.containerManager.Name(),
			Rootful:    options.Root,
			Status:     status,
			StatusCode: statusCode,
			Detail:     SanitizeDetail(detail),
			Action:     actionRemove,
		})
	}
	outcome := runBatch(ctx, containerNames, func(ctx context.Context, name string) (bool, error) {
		container, exists := containersByName[name]
		if !exists {
			if options.RemoveHome && !options.JSON {
				ui.DefaultLogger.Warn(
					"refusing to remove home: container not found, home is unknown",
					"name", name,
				)
			}
			if err := CleanupContainerExports(
				ctx,
				c.containerManager.Name(),
				name,
				options.Root,
				options.Prune,
			); err != nil {
				if !options.JSON {
					ui.DefaultLogger.Error("failed to clean exports", "name", name, "err", err)
				}
				appendResult(name, ActionFailed, StatusCodeCleanupError, err.Error())
				return false, err
			}
			if _, err := c.entryCmd.Execute(
				ctx,
				&EntryOptions{
					ContainerNames: []string{name},
					Delete:         true,
					Root:           options.Root,
					JSON:           options.JSON,
				},
			); err != nil && !options.JSON {
				ui.DefaultLogger.Warn("failed to remove desktop entry", "name", name, "err", err)
			}
			if !options.JSON {
				ui.DefaultLogger.Info("container not found, cleaned exports", "name", name)
			}
			appendResult(name, ActionChanged, "", "container not found, cleaned exports")
			return false, nil
		}

		locked := false
		if !options.BypassLock {
			var err error
			locked, err = readLockState(ctx, c.containerManager, name)
			if err != nil {
				if !options.JSON {
					ui.DefaultLogger.Error(err)
				}
				appendResult(name, ActionFailed, StatusCodeLockStateUnknown, err.Error())
				return false, err
			}
		}
		if locked {
			if options.Prune {
				if err := CleanupContainerExports(
					ctx,
					c.containerManager.Name(),
					name,
					options.Root,
					true,
				); err != nil && !options.JSON {
					ui.DefaultLogger.Warn("failed to prune exports", "name", name, "err", err)
				}
			}
			if !options.JSON {
				ui.DefaultLogger.Warn(fmt.Sprintf("locked, run 'otter unlock %s' first, skipping", name), "name", name)
			}
			detail := fmt.Sprintf("locked, run 'otter unlock %s' first, skipping", name)
			if options.Prune {
				detail = fmt.Sprintf("locked, pruned exports, run 'otter unlock %s' first, skipping", name)
			}
			appendResult(name, ActionSkipped, StatusCodeLocked, detail)
			return true, nil
		}
		ctx, release := holdOperation(ctx, container.Key(c.containerManager.Name()), containermanager.StateRemoving)
		defer release()
		if err := c.removeContainer(ctx, container, options, userHome); err != nil {
			if options.Prune {
				if cleanupErr := CleanupContainerExports(
					ctx,
					c.containerManager.Name(),
					name,
					options.Root,
					true,
				); cleanupErr != nil && !options.JSON {
					ui.DefaultLogger.Warn("failed to prune exports", "name", name, "err", cleanupErr)
				}
			}
			if !options.JSON {
				ui.DefaultLogger.Error("failed to remove", "name", name, "err", err)
			}
			appendResult(name, ActionFailed, StatusCodeManagerError, err.Error())
			return false, err
		}
		removedOtterContainers = append(removedOtterContainers, container)
		if !options.JSON {
			ui.DefaultLogger.Info(verbRemoved, "name", name)
		}
		appendResult(name, ActionChanged, "", verbRemoved)
		return false, nil
	})

	if options.All && len(otterContainersToRemove) == 0 && !options.JSON {
		ui.DefaultLogger.Warn("no containers found to remove")
	}

	if len(containerNames) == 0 {
		return &RmResult{Containers: removedOtterContainers, Results: results}, nil
	}

	summary := batchSummaryConfig{
		PastVerb:          verbRemoved,
		BaseVerb:          actionRemove,
		AllSkippedMessage: "all requested containers are locked, run 'otter unlock' first",
		AllSkippedIsError: true,
	}
	if reportOnly {
		err = batchExitError(outcome, summary)
	} else {
		err = summarizeBatch(outcome, summary)
	}

	return &RmResult{Containers: removedOtterContainers, Results: results}, err
}

func (c *RmCommand) removeContainer(
	ctx context.Context,
	container containermanager.Container,
	options RmOptions,
	userHome string,
) error {
	inspectOutput, err := c.containerManager.InspectContainer(ctx, container.Name)
	if err != nil {
		return fmt.Errorf("error inspecting the container: %w", err)
	}
	target := container.Name
	if options.expectedID != "" {
		if inspectOutput.ContainerID != options.expectedID {
			return fmt.Errorf("container '%s' was replaced before removal", container.Name)
		}
		target = options.expectedID
	}

	// The rootful label is only readable while the container exists. Capture
	// the complete owner tuple now so later cleanup targets the right index.
	owner := ExportOwner{
		Container: container.Name,
		Manager:   c.containerManager.Name(),
		Rootful:   inspectOutput.Rootful,
	}

	key := inspectOutput.Key(owner.Manager)

	homeToRemove := inspectOutput.ContainerCustomHomeSource
	removeHome := removableHome(options, homeToRemove, owner, userHome)

	cmOptions := containermanager.RmOptions{
		Force:         options.Force,
		RemoveHome:    removeHome,
		ContainerHome: homeToRemove,
	}
	if removeHome {
		cmOptions.HomeCleanupImage = homeCleanupImage(ctx, c.containerManager, container.Name)
	}

	err = c.containerManager.Remove(ctx, target, cmOptions)
	if err != nil {
		// Providers can remove the container before a later home-removal
		// failure, in which case its export records should still be cleaned
		// up. But a failed rm often leaves the container in place (e.g. a
		// running container without --force); in that case keep the exports
		// so a retry can still use them.
		if _, inspectErr := c.containerManager.InspectContainer(ctx, container.Name); errors.Is(inspectErr, containermanager.ErrContainerNotFound) {
			if cleanupErr := cleanupRemovedBox(ctx, owner, key, inspectOutput.CreationToken, options.Prune, options.JSON); cleanupErr != nil && !options.JSON {
				ui.DefaultLogger.Warn("failed to clean up after failed removal", "name", container.Name, "err", cleanupErr)
			}
			removePrivateImage(ctx, c.containerManager, inspectOutput.PrivateImage, options.JSON)
		}
		return fmt.Errorf("failed to remove container: %w", err)
	}

	// The box is gone: its image goes even if cleaning up its exports fails.
	cleanupErr := cleanupRemovedBox(ctx, owner, key, inspectOutput.CreationToken, options.Prune, options.JSON)
	removePrivateImage(ctx, c.containerManager, inspectOutput.PrivateImage, options.JSON)
	if cleanupErr != nil {
		return fmt.Errorf("failed to clean up removed container '%s': %w", container.Name, cleanupErr)
	}
	return nil
}

// removableHome reports whether removing owner's box also removes home:
// when the options ask for it, home is a custom home otter made for the
// box, and no other box uses it. A shared home is the user's own.
func removableHome(options RmOptions, home string, owner ExportOwner, userHome string) bool {
	removeHome := options.RemoveHome && home != "" && home != userHome &&
		containermanager.CustomHomeRemovalAllowed(home, owner.Container, userHome)
	if options.RemoveHome && !removeHome && !options.JSON {
		ui.DefaultLogger.Warn("refusing to remove home, path is not an otter-managed custom home", "path", home)
	}
	return removeHome && homeUnshared(userHome, home,
		containermanager.ContainerKey(owner.Manager, owner.Rootful, owner.Container), options.JSON)
}

// homeUnshared reports whether deleting home would affect another box's home.
func homeUnshared(userHome, home, key string, quiet bool) bool {
	users, err := containermanager.HomeUsers(userHome, home, key)
	switch {
	case err != nil:
		if !quiet {
			ui.DefaultLogger.Warn("refusing to remove home, could not tell which boxes use it", "path", home, "err", err)
		}
		return false
	case len(users) > 0:
		if !quiet {
			ui.DefaultLogger.Warn("refusing to remove home, also used by "+strings.Join(users, ", "), "path", home)
		}
		return false
	}
	return true
}

// cleanupRemovedBox removes what a removed box leaves on the host: its
// exports, home anchor, host record and desktop entry. It needs no engine.
func cleanupRemovedBox(
	ctx context.Context, owner ExportOwner, key containermanager.BoxKey, token string, prune, jsonOutput bool,
) error {
	err := CleanupContainerExports(ctx, owner.Manager, owner.Container, owner.Rootful, prune)
	if err != nil {
		err = fmt.Errorf("failed to clean exports: %w", err)
	}
	if recordErr := deleteBoxRecord(ctx, key, token); recordErr != nil {
		err = errors.Join(err, recordErr)
	}
	// The anchor path comes from the container's key, not from the engine's
	// mount list, and only the link itself is removed.
	anchor := containermanager.HomeAnchorPath(userenv.LoadTargetUserEnvironment(ctx).Home,
		containermanager.ContainerKey(owner.Manager, owner.Rootful, owner.Container))
	if anchorErr := containermanager.RemoveHomeAnchor(anchor); anchorErr != nil {
		err = errors.Join(err, anchorErr)
	}

	_, entryErr := (&EntryCommand{manager: owner.Manager}).Execute(
		ctx,
		&EntryOptions{
			ContainerNames: []string{owner.Container},
			Delete:         true,
			Root:           owner.Rootful,
			JSON:           jsonOutput,
		},
	)
	if entryErr != nil {
		entryErr = fmt.Errorf("failed to remove desktop entry: %w", entryErr)
	}

	return errors.Join(err, entryErr)
}

func getContainersToRemove(
	containers []containermanager.Container,
	names []string,
	all bool,
) []containermanager.Container {
	if all {
		return containers
	}

	var filtered []containermanager.Container
	for _, container := range containers {
		if slices.ContainsFunc(names, func(name string) bool {
			return container.Name == name
		}) {
			filtered = append(filtered, container)
		}
	}

	return filtered
}

// PlanRemove computes the remove plan without touching the container runtime,
// locks, hooks, config, exports, desktop entries, or the filesystem.
//
//nolint:gocognit,funlen // plan branches are explicit so each failure mode stays auditable
func PlanRemove(ctx context.Context, reader PlanReader, opts RmOptions) (ActionEnvelope, error) {
	if !opts.All && len(opts.ContainerNames) == 0 {
		return ActionEnvelope{}, errors.New("please specify a container name or use --all")
	}

	containers, err := reader.ListContainers(ctx, opts.Root)
	if err != nil {
		return ActionEnvelope{}, fmt.Errorf("failed while listing containers: %w", err)
	}
	otterContainers := make([]containermanager.Container, 0, len(containers))
	for _, container := range containers {
		if container.IsOtterContainer() {
			otterContainers = append(otterContainers, container)
		}
	}
	slices.SortFunc(otterContainers, func(a, b containermanager.Container) int {
		return strings.Compare(a.Name, b.Name)
	})

	selected := getContainersToRemove(otterContainers, opts.ContainerNames, opts.All)
	containersByName := make(map[string]containermanager.Container, len(selected))
	for _, container := range selected {
		containersByName[container.Name] = container
	}

	names := make([]string, 0, len(opts.ContainerNames)+len(selected))
	if opts.All {
		for _, container := range selected {
			names = append(names, container.Name)
		}
	} else {
		seen := make(map[string]struct{}, len(opts.ContainerNames))
		for _, name := range opts.ContainerNames {
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}

	userEnv := userenv.LoadTargetUserEnvironment(ctx)
	paths, err := newExportPaths(ctx)
	if err != nil {
		return ActionEnvelope{}, err
	}
	desktopDir := filepath.Join(userEnv.DesktopEntryBaseDir, "applications")
	managerName := reader.Name(opts.Root)

	results := make([]ActionResult, 0, len(names))
	for _, name := range names {
		result := ActionResult{Name: name, Manager: managerName, Rootful: opts.Root, Action: actionRemove}
		container, exists := containersByName[name]
		if !exists {
			owner := ExportOwner{Container: name, Manager: managerName, Rootful: opts.Root}
			records := paths.loadOwnerRecords(owner)
			leftovers := len(records) > 0 || staleDesktopEntryExists(desktopDir, managerName, name, opts.Root)
			if leftovers {
				result.Status = ActionWouldChange
				result.Exports = len(records)
				result.Detail = "would clean stale exports and desktop entry"
			} else {
				result.Status = ActionUnchanged
				result.Detail = "container not found and no leftovers remain"
			}
			results = append(results, result)
			continue
		}

		inspect, err := reader.InspectContainer(ctx, opts.Root, name)
		if err != nil {
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(fmt.Sprintf("failed to inspect target: %v", err))
			if opts.Root {
				result.StatusCode = StatusCodeRootfulUnverified
				result.Detail = detailRootfulUnverified
			}
			results = append(results, result)
			continue
		}

		result.Rootful = inspect.Rootful || opts.Root
		if !opts.BypassLock {
			locked, err := reader.Locked(ctx, opts.Root, name)
			switch {
			case err != nil && opts.Root:
				result.Status = ActionFailed
				result.StatusCode = StatusCodeRootfulUnverified
				result.Detail = detailRootfulUnverified
				results = append(results, result)
				continue
			case err != nil:
				result.Status = ActionSkipped
				result.StatusCode = StatusCodeLockStateUnknown
				result.Detail = "lock state could not be verified with read-only queries"
				results = append(results, result)
				continue
			case locked:
				result.Status = ActionSkipped
				result.StatusCode = StatusCodeLocked
				result.Detail = "locked, run 'otter unlock' first"
				if opts.Prune {
					result.PruneExports = true
					result.Detail = "locked with --prune; exports would be pruned"
				}
				results = append(results, result)
				continue
			}
		}

		homeToRemove := inspect.ContainerCustomHomeSource
		if opts.RemoveHome {
			result.Home = homeToRemove
			result.RemoveHome = homeToRemove != "" && homeToRemove != userEnv.Home &&
				containermanager.CustomHomeRemovalAllowed(homeToRemove, container.Name, userEnv.Home)
			if result.RemoveHome {
				key := containermanager.ContainerKey(managerName, result.Rootful, container.Name)
				result.RemoveHome = homeUnshared(userEnv.Home, homeToRemove, key, true)
			}
		}
		if opts.Prune {
			owner := ExportOwner{Container: name, Manager: managerName, Rootful: result.Rootful}
			result.PruneExports = true
			result.Exports = len(paths.loadOwnerRecords(owner))
		}

		result.Status = ActionWouldChange
		results = append(results, result)
	}

	return NewActionEnvelope(actionRemove, true, results, nil), nil
}

func staleDesktopEntryExists(desktopDir, manager, name string, rootful bool) bool {
	filename := manager + "-" + name + ".desktop"
	if rootful {
		filename = exportRootfulPrefix + filename
	}
	if strings.ContainsAny(filename, `/\`) {
		return false
	}
	_, err := os.Lstat(filepath.Join(desktopDir, filename))
	return err == nil
}

// homeCleanupImage returns the image of a container whose home must be
// emptied through the engine before it is removed (rootless docker and
// nerdctl, where it may hold sub-UID files), or "" when you can remove it
// yourself or the engine can't say.
func homeCleanupImage(ctx context.Context, cm containermanager.ContainerManager, name string) string {
	needs, err := cm.NeedsHomeMapping(ctx)
	if err != nil || !needs {
		return ""
	}
	image, ok := cm.ContainerImageID(ctx, name)
	if !ok {
		return ""
	}
	return image
}
