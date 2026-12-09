package commands

import (
	"context"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

type StartOptions struct {
	ContainerNames []string
	All            bool
	Rootful        bool
	JSON           bool
}

type StartCommand struct {
	containerManager containermanager.ContainerManager
	listCmd          *ListCommand
}

func NewStartCommand(cm containermanager.ContainerManager) *StartCommand {
	return &StartCommand{
		containerManager: cm,
		listCmd:          NewListCommand(cm),
	}
}

func (c *StartCommand) Execute(ctx context.Context, opts *StartOptions) (*BatchResult, error) {
	containerNames, err := resolveContainerNames(ctx, c.listCmd, opts.ContainerNames, opts.All)
	if err != nil {
		return nil, err
	}

	run := batchRun{cm: c.containerManager, action: "start", rootful: opts.Rootful, json: opts.JSON, all: opts.All}
	outcome := run.run(ctx, containerNames, func(ctx context.Context, name string, result ActionResult) (bool, ActionResult, error) {
		if err := c.startOne(ctx, name); err != nil {
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			if !opts.JSON {
				ui.DefaultLogger.Error(err)
			}
			return false, result, err
		}
		result.Status = ActionChanged
		result.Detail = "started"
		return false, result, nil
	})

	if opts.JSON {
		return &BatchResult{Results: outcome.Results}, nil
	}
	return &BatchResult{Results: outcome.Results}, summarizeBatch(outcome, batchSummaryConfig{
		PastVerb: "started",
		BaseVerb: "start",
	})
}

func (c *StartCommand) startOne(ctx context.Context, containerName string) error {
	// Nothing has changed the box since the sweep read it.
	inspect, _ := sweptRead(ctx, containerName)
	return startContainer(ctx, c.containerManager, containerName, inspect)
}
