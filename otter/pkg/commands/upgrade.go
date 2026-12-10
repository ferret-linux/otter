package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/ferret-linux/otter/internal/insidecontainer"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

type UpgradeOptions struct {
	ContainerNames []string
	All            bool
	Running        bool
	Rootful        bool
	JSON           bool
}

type UpgradeCommand struct {
	cfg              *config.Values
	containerManager containermanager.ContainerManager
	listCmd          *ListCommand
	enterCmd         *EnterCommand
}

func NewUpgradeCommand(
	cfg *config.Values,
	cm containermanager.ContainerManager,
) *UpgradeCommand {
	return &UpgradeCommand{
		cfg:              cfg,
		containerManager: cm,
		listCmd:          NewListCommand(cm),
		enterCmd:         NewEnterCommand(cm),
	}
}

//nolint:gocognit // upgrade resolution and per-box reasons stay explicit
func (c *UpgradeCommand) Execute(ctx context.Context, opts *UpgradeOptions) (*BatchResult, error) {
	var containerNames []string

	switch {
	case opts.All, opts.Running:
		containers, err := c.listCmd.Execute(ctx, ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to list containers: %w", err)
		}

		if len(containers.Containers) == 0 {
			return nil, ErrNoContainersFound
		}

		containerNames = make([]string, 0, len(containers.Containers))
		for _, container := range containers.Containers {
			if opts.Running && !container.IsRunning() {
				continue
			}

			containerNames = append(containerNames, container.Name)
		}

		if len(containerNames) == 0 {
			return nil, ErrNoContainersFound
		}
	case len(opts.ContainerNames) > 0:
		containerNames = opts.ContainerNames
	default:
		return nil, errors.New("please specify a container name or use --all")
	}

	// Scripts are bind-mounted from one host directory for every container,
	// so provision them once for the whole batch instead of once per box.
	if updated, err := provisionForUpgrade(c.cfg.ScriptsDir, c.containerManager.Name()); err != nil {
		if !opts.JSON {
			ui.DefaultLogger.Warn("failed to provision scripts", "err", err)
		}
	} else if !opts.JSON {
		if updated {
			ui.DefaultLogger.Info("otter scripts updated")
		} else {
			ui.DefaultLogger.Info("otter scripts already up to date")
		}
	}

	run := batchRun{cm: c.containerManager, action: "upgrade", rootful: opts.Rootful, json: opts.JSON, all: opts.All || opts.Running}
	outcome := run.run(ctx, containerNames, func(ctx context.Context, name string, result ActionResult) (bool, ActionResult, error) {
		inspect, lockErr := sweptInspect(ctx, c.containerManager, name)
		locked := false
		if lockErr == nil {
			locked, lockErr = sweptLockState(ctx, c.containerManager, inspect, name)
		}
		if lockErr != nil {
			result.Status = ActionFailed
			result.StatusCode = StatusCodeLockStateUnknown
			result.Detail = SanitizeDetail(lockErr.Error())
			if !opts.JSON {
				ui.DefaultLogger.Error(lockErr)
			}
			return false, result, lockErr
		}
		if locked {
			result.Status = ActionSkipped
			result.StatusCode = StatusCodeLocked
			result.Detail = "container is locked"
			if !opts.JSON {
				ui.DefaultLogger.Warn("locked, skipping", "name", name)
			}
			return true, result, nil
		}
		if err := c.upgradeContainer(ctx, name, opts.JSON); err != nil {
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			if !opts.JSON {
				ui.DefaultLogger.Error("failed while upgrading", "name", name, "err", err)
			}
			return false, result, err
		}
		result.Status = ActionChanged
		result.Detail = "upgraded"
		return false, result, nil
	})

	summary := batchSummaryConfig{
		PastVerb:          "upgraded",
		BaseVerb:          "upgrade",
		AllSkippedMessage: "all requested containers are locked, run 'otter unlock' first",
		AllSkippedIsError: true,
	}
	if opts.JSON {
		return &BatchResult{Results: outcome.Results}, batchExitError(outcome, summary)
	}
	return &BatchResult{Results: outcome.Results}, summarizeBatch(outcome, summary)
}

func (c *UpgradeCommand) upgradeContainer(ctx context.Context, name string, jsonOutput bool) error {
	if err := c.containerManager.Start(ctx, name); err != nil {
		return fmt.Errorf("failed to start container '%s' for upgrade: %w", name, err)
	}

	enterOpts := EnterOptions{
		ContainerName: name,
		CustomCommand: []string{"sh", "-c", upgradeScript},
		JSON:          jsonOutput,
	}

	if _, err := c.enterCmd.Execute(ctx, enterOpts); err != nil {
		return fmt.Errorf("failed to upgrade container %s: %w", name, err)
	}

	return nil
}

// provisionForUpgrade refreshes what manager's containers mount from the
// scripts directory: the scripts, and on docker and nerdctl the otter binary
// that home mapping runs. It reports whether anything changed.
func provisionForUpgrade(scriptsDir, manager string) (bool, error) {
	_, updated, err := insidecontainer.ProvisionScripts(scriptsDir)
	if err != nil {
		return false, fmt.Errorf("provision scripts: %w", err)
	}
	if manager != managerDocker && manager != managerNerdctl {
		return updated, nil
	}
	wrote, err := insidecontainer.ProvisionHomeMapBinary(scriptsDir)
	if err != nil {
		return false, fmt.Errorf("provision the home mapping binary: %w", err)
	}
	return updated || wrote, nil
}
