package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

type PauseOptions struct {
	ContainerNames []string
	All            bool
	Rootful        bool
	JSON           bool
}

type PauseCommand struct {
	containerManager containermanager.ContainerManager
	listCmd          *ListCommand
}

func NewPauseCommand(cm containermanager.ContainerManager) *PauseCommand {
	return &PauseCommand{
		containerManager: cm,
		listCmd:          NewListCommand(cm),
	}
}

//nolint:gocognit // resolution and per-box skip reasons stay explicit
func (c *PauseCommand) Execute(ctx context.Context, opts *PauseOptions) (*BatchResult, error) {
	var containerNames []string
	skipNotRunning := map[string]bool{}

	switch {
	case opts.All:
		containers, err := c.listCmd.Execute(ctx, ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to list containers: %w", err)
		}
		if len(containers.Containers) == 0 {
			return nil, ErrNoContainersFound
		}
		for _, container := range containers.Containers {
			containerNames = append(containerNames, container.Name)
			if !container.IsRunning() {
				skipNotRunning[container.Name] = true
			}
		}
	case len(opts.ContainerNames) > 0:
		containerNames = opts.ContainerNames
	default:
		return nil, errors.New("please specify a container name or use --all")
	}

	run := batchRun{cm: c.containerManager, action: "pause", rootful: opts.Rootful, json: opts.JSON, all: opts.All}
	outcome := run.run(ctx, containerNames, func(ctx context.Context, name string, result ActionResult) (bool, ActionResult, error) {
		if skipNotRunning[name] {
			result.Status = ActionSkipped
			result.StatusCode = StatusCodeInvalidState
			result.Detail = "container is not running"
			if !opts.JSON {
				ui.DefaultLogger.Warn("not running, skipping", "name", name)
			}
			return true, result, nil
		}
		if err := c.containerManager.Pause(ctx, name); err != nil {
			err = fmt.Errorf("failed to pause '%s': %w", name, err)
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			if !opts.JSON {
				ui.DefaultLogger.Error(err)
			}
			return false, result, err
		}
		result.Status = ActionChanged
		result.Detail = containermanager.PausedStatus
		if !opts.JSON {
			ui.DefaultLogger.Info(containermanager.PausedStatus, "name", name)
		}
		return false, result, nil
	})

	if opts.JSON {
		return &BatchResult{Results: outcome.Results}, nil
	}
	return &BatchResult{Results: outcome.Results}, summarizeBatch(outcome, batchSummaryConfig{
		PastVerb:          containermanager.PausedStatus,
		BaseVerb:          "pause",
		AllSkippedMessage: fmt.Sprintf("all %d containers already stopped, nothing to do", len(containerNames)),
	})
}
