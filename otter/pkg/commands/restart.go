package commands

import (
	"context"
	"fmt"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

type RestartOptions struct {
	ContainerNames []string
	All            bool
	Force          bool
	Rootful        bool
	JSON           bool
}

type RestartCommand struct {
	containerManager containermanager.ContainerManager
	listCmd          *ListCommand
}

func NewRestartCommand(cm containermanager.ContainerManager) *RestartCommand {
	return &RestartCommand{
		containerManager: cm,
		listCmd:          NewListCommand(cm),
	}
}

func (c *RestartCommand) Execute(ctx context.Context, opts *RestartOptions) (*BatchResult, error) {
	containerNames, err := resolveContainerNames(ctx, c.listCmd, opts.ContainerNames, opts.All)
	if err != nil {
		return nil, err
	}

	run := batchRun{cm: c.containerManager, action: "restart", rootful: opts.Rootful, json: opts.JSON, all: opts.All}
	outcome := run.run(ctx, containerNames, func(ctx context.Context, name string, result ActionResult) (bool, ActionResult, error) {
		if inspect, err := sweptInspect(ctx, c.containerManager, name); err == nil {
			var release func()
			ctx, release = holdOperation(ctx, inspect.Key(c.containerManager.Name()), containermanager.StateRestarting)
			defer release()
		}
		if err := c.containerManager.Stop(ctx, []string{name}, opts.Force); err != nil {
			err = fmt.Errorf("failed to restart (stop) '%s': %w", name, err)
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			if !opts.JSON {
				ui.DefaultLogger.Error(err)
			}
			return false, result, err
		}
		if err := startContainer(ctx, c.containerManager, name, nil); err != nil {
			err = fmt.Errorf("failed to restart (start) '%s': %w", name, err)
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			if !opts.JSON {
				ui.DefaultLogger.Error(err)
			}
			return false, result, err
		}
		result.Status = ActionChanged
		result.Detail = "restarted"
		if !opts.JSON {
			ui.DefaultLogger.Info("restarted", "name", name)
		}
		return false, result, nil
	})

	if opts.JSON {
		return &BatchResult{Results: outcome.Results}, nil
	}
	return &BatchResult{Results: outcome.Results}, summarizeBatch(outcome, batchSummaryConfig{
		PastVerb: "restarted",
		BaseVerb: "restart",
	})
}
