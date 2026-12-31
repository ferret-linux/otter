package providers

import (
	"context"
	"strings"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// inspectStatus runs a status-only container inspect. Errors go through
// inspectError so the wording matches a full InspectContainer call.
func inspectStatus(
	ctx context.Context,
	run func(context.Context, []string, runOptions) (string, error),
	args []string,
	containerName string,
) (string, error) {
	out, err := run(ctx, args, runOptions{})
	if err != nil {
		return "", inspectError(containerName, err)
	}
	return engineStatus(out), nil
}

// engineStatus is a box's status as its engine reports it. nerdctl reports
// none for a box that has never started, which is created.
func engineStatus(status string) string {
	if status = strings.TrimSpace(status); status == "" {
		return containermanager.CreatedStatus
	}
	return status
}
