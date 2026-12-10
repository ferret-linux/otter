package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

// ErrAllManagersScopeFailures is returned after a complete listing envelope
// has been written when one or more manager scopes could not be queried.
var ErrAllManagersScopeFailures = errors.New("one or more manager scopes failed")

type ListOptions struct{}

type ListResult struct {
	Containers []containermanager.Container
}

type ListCommand struct {
	containerManager containermanager.ContainerManager
	// out is where Run prints, stdout when nil; sweeper applies policies
	// first, NewSweeper's when nil.
	out     io.Writer
	sweeper *Sweeper
}

func NewListCommand(cm containermanager.ContainerManager) *ListCommand {
	return &ListCommand{
		containerManager: cm,
	}
}

// Run lists containers in the selected format.
func (c *ListCommand) Run(ctx context.Context, jsonOutput bool) error {
	// Boxes whose policy is due go before they are listed; the rest are
	// marked from what the sweep read.
	sweeper := c.sweeper
	if sweeper == nil {
		sweeper = NewSweeper(c.containerManager)
	}
	containers, err := c.containerManager.ListContainers(ctx)
	if err != nil {
		return fmt.Errorf("failed while listing containers: %w", err)
	}
	infos := map[string]*EphemeralInfo{}
	removed := map[string]bool{}
	for _, row := range sweeper.sweep(ctx, boxNames(containers), true) {
		switch {
		case row.Action == SweepRemoved:
			removed[row.Name] = true
		case row.info != nil:
			infos[row.Name] = row.info
		}
	}
	containers = slices.DeleteFunc(containers, func(c containermanager.Container) bool { return removed[c.Name] })
	result := &ListResult{Containers: otterContainers(containers)}
	states := ResolveListStates(ctx, c.containerManager, result.Containers)
	w := c.out
	if w == nil {
		w = os.Stdout
	}
	if jsonOutput {
		if err := printListJSON(w, result, states, infos); err != nil {
			return fmt.Errorf("failed to print list as JSON: %w", err)
		}
	} else {
		printList(w, result, states, infos)
	}
	return nil
}

func (c *ListCommand) Execute(ctx context.Context, _ ListOptions) (*ListResult, error) {
	containers, err := c.containerManager.ListContainers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed while listing containers: %w", err)
	}
	return &ListResult{Containers: otterContainers(containers)}, nil
}

// otterContainers are otter's boxes among containers, sorted by name to keep
// `otter list` output stable for downstream UIs; see
// https://github.com/89luca89/distrobox/issues/2071.
func otterContainers(containers []containermanager.Container) []containermanager.Container {
	var boxes []containermanager.Container
	for _, container := range containers {
		if container.IsOtterContainer() {
			boxes = append(boxes, container)
		}
	}
	slices.SortFunc(boxes, func(a, b containermanager.Container) int {
		return strings.Compare(a.Name, b.Name)
	})
	return boxes
}

// printListJSON prints the containers with their resolved states (see
// ResolveListStates), keyed by container ID, and each ephemeral box's
// marker (null for a normal box).
func printListJSON(w io.Writer, result *ListResult, states map[string]string, infos map[string]*EphemeralInfo) error {
	type containerJSON struct {
		ID        string         `json:"id"`
		Name      string         `json:"name"`
		State     string         `json:"state"`
		Image     string         `json:"image"`
		Ephemeral *EphemeralInfo `json:"ephemeral"`
	}

	out := make([]containerJSON, 0, len(result.Containers))
	for _, c := range result.Containers {
		out = append(out, containerJSON{
			ID:        c.ID,
			Name:      c.Name,
			State:     states[c.ID],
			Image:     c.Image,
			Ephemeral: infos[c.Name],
		})
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return fmt.Errorf("failed to encode list output as JSON: %w", err)
	}
	return nil
}

// printList renders the containers with their resolved states, an
// ephemeral box's policy after its name.
func printList(w io.Writer, result *ListResult, states map[string]string, infos map[string]*EphemeralInfo) {
	if len(result.Containers) == 0 {
		ui.DefaultLogger.Warn("no containers found")
		return
	}

	t := ui.NewTable(w, "ID", "NAME", "STATE", "IMAGE")
	for _, c := range result.Containers {
		id := c.ID
		if len(id) > containerIDDisplayLength {
			id = id[:containerIDDisplayLength]
		}
		state, stateColor := formatState(states[c.ID])
		name, nameColor := c.Name, ui.Teal
		if info := infos[c.Name]; info != nil {
			suffix := ephemeralSuffix + info.Policy
			name = c.Name + suffix
			nameColor = func(string) string { return ui.Teal(c.Name) + ui.Dim(suffix) }
		}
		t.AddRow(
			[]string{id, name, state, ui.TrimImageRef(c.Image)},
			[]func(string) string{ui.Dim, nameColor, stateColor, ui.Dim},
		)
	}
	t.Render()
}

// formatState renders a state with its marker and colour: green while
// running, yellow while changing or paused, teal when never started, dim
// when stopped, and red when broken.
func formatState(state string) (string, func(string) string) {
	switch state {
	case containermanager.StateRunning:
		return "● " + state, ui.Green
	case containermanager.StateStarting, containermanager.StateRestarting,
		containermanager.StateStopping, containermanager.StateRemoving, containermanager.StateCopying:
		return "◐ " + state, ui.Yellow
	case containermanager.StatePaused:
		return "◑ " + state, ui.Yellow
	case containermanager.StateCreated:
		return "○ " + state, ui.Teal
	case containermanager.StateBroken:
		return "✕ " + state, ui.Red
	default:
		return "○ " + state, ui.Dim
	}
}

// ManagerFactory builds a concrete manager for one engine and scope. The CLI
// passes providers.NewByType after filtering installed engines; tests inject
// deterministic fakes.
type ManagerFactory func(managerType string, root bool, sudoCommand string) (containermanager.ContainerManager, error)

// RunListAllManagers reports every runtime scope, including query failures.
func RunListAllManagers(ctx context.Context, w io.Writer, opts ListAllManagersOptions,
	installed []string,
	build ManagerFactory,
	jsonOutput bool,
) error {
	envelope := ListAllManagers(ctx, opts, installed, build)
	if jsonOutput {
		if err := WriteAllManagersListJSON(w, envelope); err != nil {
			return fmt.Errorf("failed to write all-managers list JSON: %w", err)
		}
	} else {
		PrintAllManagersList(envelope)
	}
	if len(envelope.Errors) > 0 {
		return ErrAllManagersScopeFailures
	}
	return nil
}

// ListAllManagersOptions carries the already-resolved root scope and the
// escalator program to use for rootful reads. It never triggers validation.
type ListAllManagersOptions struct {
	Root      bool
	Escalator string
}

// AllManagersListRow is the distinct row shape used only by --all-managers.
// Declaration order is the public JSON field order.
type AllManagersListRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Manager string `json:"manager"`
	Rootful bool   `json:"rootful"`
	State   string `json:"state"`
	Image   string `json:"image"`
}

// AllManagersListError is the explicit error shape used only by --all-managers.
// Rootful stays mandatory so rootless failures are distinguishable in JSON.
type AllManagersListError struct {
	Manager    string `json:"manager"`
	Rootful    bool   `json:"rootful"`
	StatusCode string `json:"status_code"`
	Detail     string `json:"detail"`
}

// AllManagersListEnvelope is a listing envelope with no summary, matching the
// documented ok,dry_run,command,results,errors order.
type AllManagersListEnvelope struct {
	OK      bool                   `json:"ok"`
	DryRun  bool                   `json:"dry_run"`
	Command string                 `json:"command"`
	Results []AllManagersListRow   `json:"results"`
	Errors  []AllManagersListError `json:"errors"`
}

// ListAllManagers queries each supplied manager type in rootless scope and,
// when requested, rootful scope. A failed scope contributes only its own
// error row; other scopes and managers still produce results.
func ListAllManagers(
	ctx context.Context,
	opts ListAllManagersOptions,
	managerTypes []string,
	factory ManagerFactory,
) AllManagersListEnvelope {
	envelope := AllManagersListEnvelope{
		DryRun:  false,
		Command: "list",
		Results: []AllManagersListRow{},
		Errors:  []AllManagersListError{},
	}
	if factory == nil {
		envelope.Errors = append(envelope.Errors, AllManagersListError{
			StatusCode: StatusCodeManagerError,
			Detail:     "failed while listing containers: no manager factory available",
		})
		return envelope
	}

	scopes := []bool{false}
	if opts.Root {
		scopes = append(scopes, true)
	}
	for _, managerType := range managerTypes {
		for _, rootful := range scopes {
			sudoCommand := ""
			if rootful {
				sudoCommand = opts.Escalator
			}
			rows, err := listManagerScope(ctx, managerType, rootful, sudoCommand, factory)
			if err != nil {
				envelope.Errors = appendScopeError(envelope.Errors, managerType, rootful, err)
				continue
			}
			envelope.Results = append(envelope.Results, rows...)
		}
	}

	slices.SortStableFunc(envelope.Results, func(a, b AllManagersListRow) int {
		for _, compare := range []int{
			strings.Compare(a.Manager, b.Manager),
			strings.Compare(a.Name, b.Name),
			strings.Compare(a.ID, b.ID),
			compareBool(a.Rootful, b.Rootful),
			strings.Compare(a.State, b.State),
			strings.Compare(a.Image, b.Image),
		} {
			if compare != 0 {
				return compare
			}
		}
		return 0
	})
	envelope.OK = len(envelope.Errors) == 0
	return envelope
}

func listManagerScope(
	ctx context.Context,
	managerType string,
	rootful bool,
	sudoCommand string,
	factory ManagerFactory,
) ([]AllManagersListRow, error) {
	cm, err := factory(managerType, rootful, sudoCommand)
	if err != nil {
		return nil, err
	}
	result, err := NewListCommand(cm).Execute(ctx, ListOptions{})
	if err != nil {
		return nil, err
	}
	states := ResolveListStates(ctx, cm, result.Containers)
	rows := make([]AllManagersListRow, 0, len(result.Containers))
	for _, container := range result.Containers {
		rows = append(rows, AllManagersListRow{
			ID:      container.ID,
			Name:    container.Name,
			Manager: managerType,
			Rootful: rootful,
			State:   states[container.ID],
			Image:   container.Image,
		})
	}
	return rows, nil
}

func appendScopeError(errs []AllManagersListError, manager string, rootful bool, err error) []AllManagersListError {
	return append(errs, AllManagersListError{
		Manager:    manager,
		Rootful:    rootful,
		StatusCode: StatusCodeManagerError,
		Detail:     SanitizeDetail("failed while listing containers: " + err.Error()),
	})
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// PrintAllManagersList renders the all-managers table. The manager column is
// appended after image; rootful remains JSON-only.
func PrintAllManagersList(envelope AllManagersListEnvelope) {
	if len(envelope.Results) == 0 {
		ui.DefaultLogger.Warn("no containers found")
		return
	}

	t := ui.NewTable(os.Stdout, "ID", "NAME", "STATE", "IMAGE", "MANAGER")
	for _, row := range envelope.Results {
		id := row.ID
		if len(id) > containerIDDisplayLength {
			id = id[:containerIDDisplayLength]
		}
		status, statusColor := formatState(row.State)
		t.AddRow(
			[]string{id, row.Name, status, ui.TrimImageRef(row.Image), row.Manager},
			[]func(string) string{ui.Dim, ui.Teal, statusColor, ui.Dim, ui.Dim},
		)
	}
	t.Render()
}

// WriteAllManagersListJSON writes one indented, ANSI-free listing envelope.
func WriteAllManagersListJSON(w io.Writer, envelope AllManagersListEnvelope) error {
	data, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal all-managers list output: %w", err)
	}
	data = append(data, '\n')
	if _, err := io.Copy(w, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("failed to write all-managers list output: %w", err)
	}
	return nil
}
