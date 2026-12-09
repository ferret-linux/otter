package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

// resolveContainerNames implements the name-resolution shared by the batch
// commands whose --all behavior is a plain "every container, no filtering":
// either every existing container (all=true) or the explicit names given on
// the command line, erroring if neither was supplied.
//
// pause.go and upgrade.go do not use this helper: pause needs to track
// which listed containers are non-running without excluding them from the
// batch, and upgrade's --running flag needs to exclude them outright. Both
// are genuine behavioral differences, not incidental duplication, so they
// keep their own resolution logic.
func resolveContainerNames(ctx context.Context, listCmd *ListCommand, explicit []string, all bool) ([]string, error) {
	switch {
	case all:
		listResult, err := listCmd.Execute(ctx, ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to list containers: %w", err)
		}
		if len(listResult.Containers) == 0 {
			return nil, ErrNoContainersFound
		}
		names := make([]string, 0, len(listResult.Containers))
		for _, container := range listResult.Containers {
			names = append(names, container.Name)
		}
		return names, nil
	case len(explicit) > 0:
		return explicit, nil
	default:
		return nil, errors.New("please specify a container name or use --all")
	}
}

// batchOutcome tracks the result of running an action across multiple
// container names: which succeeded, which failed, and how many were
// skipped. Skips are never counted as failures.
type batchOutcome struct {
	Succeeded []string
	Failed    []string
	Skipped   int
	Results   []ActionResult
}

// BatchResult carries per-target rows from an apply-mode batch command.
type BatchResult struct {
	Results []ActionResult
}

// Envelope returns the finalized apply-mode envelope for this batch result.
// The command label comes from the caller because the same result shape is
// shared by start, stop, restart, pause, upgrade, remove, assemble, generate-
// entry, and registry commands.
func (r *BatchResult) Envelope(command string) ActionEnvelope {
	if r == nil {
		return NewActionEnvelope(command, false, nil, nil)
	}
	return NewActionEnvelope(command, false, r.Results, nil)
}

// batchItemFunc runs the action for a single container name. It returns
// skipped=true when the container was intentionally not acted on (e.g.
// already in the target state, or blocked by a precondition), and err when
// the action itself failed. Per-item logging (Ok/Warn/Error) is the
// responsibility of the supplied function.
type batchItemFunc func(ctx context.Context, name string) (skipped bool, err error)

// batchItemResultFunc is batchItemFunc with a concrete result row: it gets
// the box's row with its scope filled in and returns it completed, so
// status_code and detail survive for every name.
type batchItemResultFunc func(
	ctx context.Context, name string, result ActionResult,
) (skipped bool, completed ActionResult, err error)

// runBatch runs fn for every name, continuing through failures so every
// name is attempted exactly once, and aggregates the results.
func runBatch(ctx context.Context, names []string, fn batchItemFunc) batchOutcome {
	var outcome batchOutcome
	for _, name := range names {
		skipped, err := fn(ctx, name)
		switch {
		case skipped:
			outcome.Skipped++
		case err != nil:
			outcome.Failed = append(outcome.Failed, name)
		default:
			outcome.Succeeded = append(outcome.Succeeded, name)
		}
	}
	return outcome
}

// batchActionResult builds the shared container-scope row for batch commands.
func batchActionResult(name, action string, cm containermanager.ContainerManager, rootful bool) ActionResult {
	return ActionResult{
		Name:    name,
		Manager: cm.Name(),
		Rootful: rootful,
		Action:  action,
	}
}

// batchRun is how a batch command acts on each of its boxes.
type batchRun struct {
	cm      containermanager.ContainerManager
	action  string
	rootful bool
	json    bool
	// all is set when the boxes are every box rather than ones the user
	// named: one the sweep removes is then skipped instead of failing.
	all bool
	// sweeper applies the policies, NewSweeper's when nil.
	sweeper *Sweeper
}

// run applies the boxes' ephemeral policies, then runs fn for each box
// still there, with the sweep's read in its context. It continues through
// failures so every box is attempted once.
func (b batchRun) run(ctx context.Context, names []string, fn batchItemResultFunc) batchOutcome {
	sweeper := b.sweeper
	if sweeper == nil {
		sweeper = NewSweeper(b.cm)
	}
	ctx, gone := sweeper.Before(ctx, names)
	var outcome batchOutcome
	for _, name := range names {
		result := batchActionResult(name, b.action, b.cm, b.rootful)
		var skipped bool
		var err error
		if goneErr := gone[name]; goneErr != nil {
			skipped, result, err = b.gone(result, goneErr)
		} else {
			skipped, result, err = fn(ctx, name, result)
		}
		outcome.Results = append(outcome.Results, result)
		switch {
		case skipped:
			outcome.Skipped++
		case err != nil:
			outcome.Failed = append(outcome.Failed, name)
		default:
			outcome.Succeeded = append(outcome.Succeeded, name)
		}
	}
	return outcome
}

// gone completes the row of a box the sweep removed or could not apply the
// policy of. A named box that was removed fails, as it would on its own;
// under --all it is skipped.
func (b batchRun) gone(result ActionResult, err error) (bool, ActionResult, error) {
	removed, isRemoved := errors.AsType[*RemovedError](err)
	if isRemoved && b.all {
		result.Status = ActionSkipped
		result.StatusCode = StatusCodeNotFound
		// The sweep has said so on stderr.
		result.Detail = SanitizeDetail("removed: " + removed.Reason)
		return true, result, nil
	}
	result.Status = ActionFailed
	result.StatusCode = StatusCodeManagerError
	if isRemoved {
		result.StatusCode = StatusCodeNotFound
	}
	result.Detail = SanitizeDetail(err.Error())
	if !b.json {
		ui.DefaultLogger.Error(err)
	}
	return false, result, err
}

// batchSummaryConfig controls the wording and exit semantics of the final
// summary line produced by summarizeBatch.
type batchSummaryConfig struct {
	// PastVerb is used in success/failure count messages, e.g. "started",
	// "locked", "restarted".
	PastVerb string
	// BaseVerb is used in "failed to X: name1, name2" messages, e.g.
	// "start", "lock", "restart".
	BaseVerb string
	// AllSkippedMessage is logged when every name was skipped and none
	// succeeded. If empty, a generic "already <PastVerb>" message is used.
	AllSkippedMessage string
	// AllSkippedIsError controls whether an all-skipped, zero-succeeded run
	// is treated as a satisfied no-op (false, exit 0) or as the requested
	// action never having happened (true, exit 1).
	AllSkippedIsError bool
}

// lockLikeBatchConfig describes the two mirrored lock/unlock batch commands
// without duplicating their envelope and reporting flow.
type lockLikeBatchConfig struct {
	Action         string
	PastVerb       string
	BaseVerb       string
	SkipErr        error
	SkipStatusCode string
	SkipDetail     string
	SkipLog        string
	FailureLog     string
	SuccessDetail  string
}

// runLockLikeBatch implements the shared flow for lock and unlock. The caller
// supplies only the action-specific error, messages, and per-container call.
func runLockLikeBatch(
	ctx context.Context,
	listCmd *ListCommand,
	cm containermanager.ContainerManager,
	containerNames []string,
	all bool,
	rootful bool,
	jsonOutput bool,
	cfg lockLikeBatchConfig,
	act func(context.Context, string, bool) error,
) (*BatchResult, error) {
	resolved, err := resolveContainerNames(ctx, listCmd, containerNames, all)
	if err != nil {
		return nil, err
	}

	run := batchRun{cm: cm, action: cfg.Action, rootful: rootful, json: jsonOutput, all: all}
	outcome := run.run(ctx, resolved, func(ctx context.Context, name string, result ActionResult) (bool, ActionResult, error) {
		if err := act(ctx, name, jsonOutput); err != nil {
			if errors.Is(err, cfg.SkipErr) {
				result.Status = ActionSkipped
				result.StatusCode = cfg.SkipStatusCode
				result.Detail = cfg.SkipDetail
				if !jsonOutput {
					ui.DefaultLogger.Warn(cfg.SkipLog, "name", name)
				}
				return true, result, nil
			}
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			if !jsonOutput {
				ui.DefaultLogger.Error(cfg.FailureLog, "name", name, "err", err)
			}
			return false, result, err
		}
		result.Status = ActionChanged
		result.Detail = cfg.SuccessDetail
		return false, result, nil
	})

	result := &BatchResult{Results: outcome.Results}
	if jsonOutput {
		return result, nil
	}
	return result, summarizeBatch(outcome, batchSummaryConfig{
		PastVerb: cfg.PastVerb,
		BaseVerb: cfg.BaseVerb,
	})
}

// summarizeBatch logs the final summary line for a batch run and returns
// the error Execute should return (nil for success).
func summarizeBatch(outcome batchOutcome, cfg batchSummaryConfig) error {
	return finishBatch(outcome, cfg, true)
}

// batchExitError computes summarizeBatch's exit decision without logging so
// JSON mode can keep stderr pure.
func batchExitError(outcome batchOutcome, cfg batchSummaryConfig) error {
	return finishBatch(outcome, cfg, false)
}

func finishBatch(outcome batchOutcome, cfg batchSummaryConfig, report bool) error {
	total := len(outcome.Succeeded) + len(outcome.Failed) + outcome.Skipped
	succeeded := len(outcome.Succeeded)
	failed := len(outcome.Failed)

	skipNote := ""
	if outcome.Skipped > 0 {
		skipNote = fmt.Sprintf(" (%d skipped)", outcome.Skipped)
	}

	switch {
	case failed > 0:
		failMsg := fmt.Sprintf("failed to %s: %s", cfg.BaseVerb, strings.Join(outcome.Failed, ", "))
		switch {
		case succeeded > 0:
			failMsg = fmt.Sprintf("%d/%d containers %s, %s%s", succeeded, total, cfg.PastVerb, failMsg, skipNote)
		case outcome.Skipped > 0:
			failMsg += skipNote
		}
		return errors.New(failMsg)
	case succeeded == 0 && outcome.Skipped > 0:
		msg := cfg.AllSkippedMessage
		if msg == "" {
			msg = fmt.Sprintf("all %d containers already %s, nothing to do", total, cfg.PastVerb)
		}
		if cfg.AllSkippedIsError {
			return errors.New(msg)
		}
		if report {
			ui.DefaultLogger.Info(msg)
		}
		return nil
	case outcome.Skipped == 0:
		if report {
			ui.DefaultLogger.Info(fmt.Sprintf("%s all %d containers", cfg.PastVerb, total))
		}
		return nil
	default:
		if report {
			ui.DefaultLogger.Info(fmt.Sprintf("%d/%d containers %s%s", succeeded, total, cfg.PastVerb, skipNote))
		}
		return nil
	}
}

// ReportContainerBatch writes a batch result and maps empty batches to the
// command's success status.
func ReportContainerBatch(w io.Writer, command, failMsg string, jsonOutput bool, result *BatchResult, err error) error {
	if errors.Is(err, ErrNoContainersFound) {
		if jsonOutput {
			return WriteActionEnvelopeResult(w, NewActionEnvelope(command, false, nil, nil), nil, ActionEnvelopeScope{}, "")
		}
		ui.DefaultLogger.Warn("no containers found")
		return nil
	}
	if jsonOutput {
		return WriteActionEnvelopeResult(w, result.Envelope(command), err, ActionEnvelopeScope{}, failMsg)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", failMsg, err)
	}
	return nil
}
