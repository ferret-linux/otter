package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

type StopCommand struct {
	containerManager containermanager.ContainerManager
	listCmd          *ListCommand
	// sweeper applies a stop policy once its box is stopped.
	sweeper *Sweeper
}

type StopOptions struct {
	ContainerNames []string
	All            bool
	Force          bool
	Rootful        bool
	JSON           bool
}

var ErrNoContainersFound = errors.New("no containers found")

func NewStopCommand(cm containermanager.ContainerManager) *StopCommand {
	return &StopCommand{
		containerManager: cm,
		listCmd:          NewListCommand(cm),
		sweeper:          NewSweeper(cm),
	}
}

func (c *StopCommand) Execute(ctx context.Context, opts *StopOptions) (*BatchResult, error) {
	containerNames, err := resolveContainerNames(ctx, c.listCmd, opts.ContainerNames, opts.All)
	if err != nil {
		return nil, err
	}

	run := batchRun{cm: c.containerManager, action: "stop", rootful: opts.Rootful, json: opts.JSON, all: opts.All, sweeper: c.sweeper}
	outcome := run.run(ctx, containerNames, func(ctx context.Context, name string, result ActionResult) (bool, ActionResult, error) {
		// Read while it runs: a stopped box's markers cost a quick start
		// on rootless nerdctl.
		stopPolicy := c.sweeper.hasStopPolicy(ctx, name)
		// The provider already inspects each container in Stop to detect
		// paused containers, so a separate existence check is redundant.
		if err := c.containerManager.Stop(ctx, []string{name}, opts.Force); err != nil {
			err = fmt.Errorf("failed to stop '%s': %w", name, err)
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			if !opts.JSON {
				ui.DefaultLogger.Error(err)
			}
			return false, result, err
		}
		result.Status = ActionChanged
		result.Detail = "stopped"
		if !opts.JSON {
			ui.DefaultLogger.Info("stopped", "name", name)
		}
		if stopPolicy {
			// Its policy waited for this; the sweep says so on stderr.
			swept, err := c.sweeper.One(ctx, name)
			switch {
			case err != nil && !opts.JSON:
				ui.DefaultLogger.Warn("could not apply its removal policy", "name", name, "error", err)
			case swept.Removed:
				result.Detail = "stopped and removed: " + swept.Reason
			}
		}
		return false, result, nil
	})

	if opts.JSON {
		return &BatchResult{Results: outcome.Results}, nil
	}
	return &BatchResult{Results: outcome.Results}, summarizeBatch(outcome, batchSummaryConfig{
		PastVerb: "stopped",
		BaseVerb: "stop",
	})
}
