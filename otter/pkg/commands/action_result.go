package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Action statuses are shared by every command that emits an action envelope.
const (
	ActionWouldChange = "would_change"
	ActionChanged     = "changed"
	ActionUnchanged   = "unchanged"
	ActionSkipped     = "skipped"
	ActionFailed      = "failed"

	// actionSettingsSet is the field-scoped action label whose rows omit
	// container-manager identity.
	actionSettingsSet = "settings set"
)

// Closed status codes shared by action and listing envelopes.
const (
	StatusCodeLocked             = "locked"
	StatusCodeLockStateUnknown   = "lock_state_unknown"
	StatusCodeRootfulUnverified  = "rootful_unverified"
	StatusCodeInvalidInput       = "invalid_input"
	StatusCodeNotFound           = "not_found"
	StatusCodeManagerError       = "manager_error"
	StatusCodeChecksumMismatch   = "checksum_mismatch"
	StatusCodeUnsupportedArchive = "unsupported_archive"
	StatusCodeHomeConflict       = "home_conflict"
	StatusCodeExportConflict     = "export_conflict"
	StatusCodeImageInUse         = "image_in_use"
	StatusCodeInvalidState       = "invalid_state"
	StatusCodeCleanupError       = "cleanup_error"
)

// Shared detail text for target queries whose result cannot be trusted.
const detailRootfulUnverified = "rootful query failed or escalator could not be resolved"

// ActionSummary has a fixed six-key shape. Keep field order stable because the
// JSON is a public machine-readable contract.
type ActionSummary struct {
	Targets     int `json:"targets"`
	WouldChange int `json:"would_change"`
	Changed     int `json:"changed"`
	Unchanged   int `json:"unchanged"`
	Skipped     int `json:"skipped"`
	Failed      int `json:"failed"`
}

// ActionError describes a command- or scope-level failure with no target row.
type ActionError struct {
	Manager    string `json:"manager,omitempty"`
	Rootful    bool   `json:"rootful,omitempty"`
	StatusCode string `json:"status_code"`
	Detail     string `json:"detail"`
}

// ActionResult is the concrete row shape shared by action-result commands.
// Optional command-specific fields stay omitted unless they carry meaning.
type ActionResult struct {
	Name         string `json:"name"`
	Manager      string `json:"manager"`
	Rootful      bool   `json:"rootful"`
	Status       string `json:"status"`
	StatusCode   string `json:"status_code,omitempty"`
	Detail       string `json:"detail,omitempty"`
	Action       string `json:"action"`
	RemoveHome   bool   `json:"remove_home,omitempty"`
	PruneExports bool   `json:"prune_exports,omitempty"`
	Home         string `json:"home,omitempty"`
	Exports      int    `json:"exports,omitempty"`
	Image        string `json:"image,omitempty"`
	Replaced     bool   `json:"replaced,omitempty"`
	Created      bool   `json:"created,omitempty"`
	WouldCreate  bool   `json:"would_create,omitempty"`
	Archive      string `json:"archive,omitempty"`
	HomeIncluded bool   `json:"home_included,omitempty"`
	TargetName   string `json:"target_name,omitempty"`
	SourceName   string `json:"source_name,omitempty"`
}

// MarshalJSON keeps container rows' manager/rootful fields mandatory while
// omitting both from field-scoped settings rows.
func (r ActionResult) MarshalJSON() ([]byte, error) {
	var manager *string
	var rootful *bool
	if r.Action != actionSettingsSet {
		manager = &r.Manager
		rootful = &r.Rootful
	}
	data, err := json.Marshal(struct {
		Name         string  `json:"name"`
		Manager      *string `json:"manager,omitempty"`
		Rootful      *bool   `json:"rootful,omitempty"`
		Status       string  `json:"status"`
		StatusCode   string  `json:"status_code,omitempty"`
		Detail       string  `json:"detail,omitempty"`
		Action       string  `json:"action"`
		RemoveHome   bool    `json:"remove_home,omitempty"`
		PruneExports bool    `json:"prune_exports,omitempty"`
		Home         string  `json:"home,omitempty"`
		Exports      int     `json:"exports,omitempty"`
		Image        string  `json:"image,omitempty"`
		Replaced     bool    `json:"replaced,omitempty"`
		Created      bool    `json:"created,omitempty"`
		WouldCreate  bool    `json:"would_create,omitempty"`
		Archive      string  `json:"archive,omitempty"`
		HomeIncluded bool    `json:"home_included,omitempty"`
		TargetName   string  `json:"target_name,omitempty"`
		SourceName   string  `json:"source_name,omitempty"`
	}{
		Name: r.Name, Manager: manager, Rootful: rootful, Status: r.Status,
		StatusCode: r.StatusCode, Detail: r.Detail, Action: r.Action,
		RemoveHome: r.RemoveHome, PruneExports: r.PruneExports, Home: r.Home,
		Exports: r.Exports, Image: r.Image, Replaced: r.Replaced, Created: r.Created,
		WouldCreate: r.WouldCreate, Archive: r.Archive, HomeIncluded: r.HomeIncluded,
		TargetName: r.TargetName, SourceName: r.SourceName,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal action result: %w", err)
	}
	return data, nil
}

// ActionEnvelope is the fixed top-level shape for action-result JSON.
type ActionEnvelope struct {
	OK      bool           `json:"ok"`
	DryRun  bool           `json:"dry_run"`
	Command string         `json:"command"`
	Summary ActionSummary  `json:"summary"`
	Results []ActionResult `json:"results"`
	Errors  []ActionError  `json:"errors"`

	// commandFailed records a command-level failure that has no scope error
	// row because target rows already describe the scope. It is not part of
	// the JSON contract.
	commandFailed bool
}

// SanitizeDetail reduces arbitrary diagnostics to one safe line for JSON.
func SanitizeDetail(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "\r", " ")
	return strings.ReplaceAll(value, "\n", " ")
}

// NewActionEnvelope builds and finalizes one action envelope.
func NewActionEnvelope(command string, dryRun bool, results []ActionResult, errs []ActionError) ActionEnvelope {
	if results == nil {
		results = []ActionResult{}
	}
	if errs == nil {
		errs = []ActionError{}
	}
	envelope := ActionEnvelope{
		DryRun:  dryRun,
		Command: command,
		Results: results,
		Errors:  errs,
	}
	envelope.Finalize()
	return envelope
}

// Finalize recomputes the summary and ok flag from the result rows and errors.
func (e *ActionEnvelope) Finalize() {
	summary := ActionSummary{Targets: len(e.Results)}
	for _, result := range e.Results {
		switch result.Status {
		case ActionWouldChange:
			summary.WouldChange++
		case ActionChanged:
			summary.Changed++
		case ActionUnchanged:
			summary.Unchanged++
		case ActionSkipped:
			summary.Skipped++
		case ActionFailed:
			summary.Failed++
		}
	}
	e.Summary = summary
	e.OK = summary.Failed == 0 && len(e.Errors) == 0 && !e.commandFailed
}

func validActionStatus(status string) bool {
	return slices.Contains([]string{
		ActionWouldChange,
		ActionChanged,
		ActionUnchanged,
		ActionSkipped,
		ActionFailed,
	}, status)
}

func validActionStatusCode(code string) bool {
	return slices.Contains([]string{
		StatusCodeLocked,
		StatusCodeLockStateUnknown,
		StatusCodeRootfulUnverified,
		StatusCodeInvalidInput,
		StatusCodeNotFound,
		StatusCodeManagerError,
		StatusCodeChecksumMismatch,
		StatusCodeUnsupportedArchive,
		StatusCodeHomeConflict,
		StatusCodeExportConflict,
		StatusCodeImageInUse,
		StatusCodeInvalidState,
		StatusCodeCleanupError,
	}, code)
}

func validateActionResult(result ActionResult) error {
	if result.Name == "" || result.Action == "" {
		return errors.New("action row name and action are required")
	}
	// Settings rows are field-scoped and have no container-manager identity.
	if result.Action != actionSettingsSet && result.Manager == "" {
		return errors.New("action row manager is required")
	}
	if !validActionStatus(result.Status) {
		return fmt.Errorf("invalid action status %q", result.Status)
	}
	if result.Status != ActionSkipped && result.Status != ActionFailed && result.StatusCode != "" {
		return fmt.Errorf("status code is invalid for action status %q", result.Status)
	}
	if result.StatusCode != "" && !validActionStatusCode(result.StatusCode) {
		return fmt.Errorf("invalid action status code %q", result.StatusCode)
	}
	if strings.ContainsAny(result.Detail, "\r\n") {
		return errors.New("action detail must be single-line")
	}
	return nil
}

func validateActionError(actionError ActionError) error {
	if actionError.StatusCode != "" && !validActionStatusCode(actionError.StatusCode) {
		return fmt.Errorf("invalid action error status code %q", actionError.StatusCode)
	}
	if strings.ContainsAny(actionError.Detail, "\r\n") {
		return errors.New("action error detail must be single-line")
	}
	return nil
}

// Validate rejects malformed envelopes before they reach stdout.
func (e *ActionEnvelope) Validate() error {
	if e.Command == "" {
		return errors.New("action envelope command is required")
	}
	for _, result := range e.Results {
		if err := validateActionResult(result); err != nil {
			return err
		}
	}
	for _, actionError := range e.Errors {
		if err := validateActionError(actionError); err != nil {
			return err
		}
	}
	if e.Summary.Targets != len(e.Results) {
		return errors.New("action summary targets does not match results")
	}
	sum := e.Summary.WouldChange + e.Summary.Changed + e.Summary.Unchanged + e.Summary.Skipped + e.Summary.Failed
	if sum != e.Summary.Targets {
		return errors.New("action summary buckets do not sum to targets")
	}
	return nil
}

// WriteActionEnvelope writes exactly one indented JSON document and one newline
// in a single write, so stdout bytes stay deterministic and ANSI-free.
func WriteActionEnvelope(w io.Writer, envelope ActionEnvelope) error {
	if err := envelope.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal action envelope: %w", err)
	}
	data = append(data, '\n')
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("failed to write action envelope: %w", err)
	}
	return nil
}

// ActionEnvelopeScope identifies the manager scope responsible for a
// command-level error that has no per-target row.
type ActionEnvelopeScope struct {
	Manager string
	Rootful bool
}

// WriteActionEnvelopeResult writes one apply-mode result envelope and returns
// the standard non-zero exit error when the command failed. A command-level
// error is attached as a scope error only when no target rows exist: when rows
// exist they are authoritative and the failure is carried out of band so the
// envelope's errors array stays empty.
func WriteActionEnvelopeResult(
	w io.Writer,
	envelope ActionEnvelope,
	err error,
	scope ActionEnvelopeScope,
	failureMessage string,
) error {
	if err != nil {
		if len(envelope.Results) == 0 {
			envelope.Errors = append(envelope.Errors, ActionError{
				Manager:    scope.Manager,
				Rootful:    scope.Rootful,
				StatusCode: StatusCodeManagerError,
				Detail:     SanitizeDetail(err.Error()),
			})
		} else {
			envelope.commandFailed = true
		}
		envelope.Finalize()
	}
	if writeErr := WriteActionEnvelope(w, envelope); writeErr != nil {
		return fmt.Errorf("failed to write %s JSON: %w", envelope.Command, writeErr)
	}
	if failureMessage == "" {
		failureMessage = envelope.Command + " failed"
	}
	if err != nil {
		return fmt.Errorf("%s: %w", failureMessage, err)
	}
	if !envelope.OK {
		return fmt.Errorf("%s: %d target(s)", failureMessage, envelope.Summary.Failed)
	}
	return nil
}
