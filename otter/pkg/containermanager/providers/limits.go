package providers

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// resourceLimitArgs returns the engine create flags for swap, cpuset and the
// pids limit. The three engines spell them the same way. create validates
// the swap before any provider runs (SwapLimit), so an invalid one is never
// seen here.
func resourceLimitArgs(opts containermanager.CreateOptions) []string {
	var args []string
	if swapLimit, err := containermanager.SwapLimit(opts.Memory, opts.Swap); err == nil && swapLimit != "" {
		args = append(args, "--memory-swap", swapLimit)
	}
	if opts.Cpuset != "" {
		args = append(args, "--cpuset-cpus", opts.Cpuset)
	}
	if opts.PidsLimit > 0 {
		args = append(args, "--pids-limit", strconv.Itoa(opts.PidsLimit))
	}
	return args
}

// updateArgs returns the engine update command for opts, with the flags
// create uses for the same limits.
func updateArgs(name string, opts containermanager.UpdateOptions) ([]string, error) {
	args := []string{"update"}
	if opts.Memory != "" {
		args = append(args, "--memory", opts.Memory)
	}
	swapLimit, err := containermanager.SwapLimit(opts.Memory, opts.Swap)
	if err != nil {
		return nil, fmt.Errorf("swap limit: %w", err)
	}
	if swapLimit != "" {
		args = append(args, "--memory-swap", swapLimit)
	}
	if opts.CPUThreads > 0 {
		args = append(args, "--cpus", strconv.Itoa(opts.CPUThreads))
	}
	if opts.Cpuset != "" {
		args = append(args, "--cpuset-cpus", opts.Cpuset)
	}
	if opts.PidsLimit > 0 {
		args = append(args, "--pids-limit", strconv.Itoa(opts.PidsLimit))
	}
	if len(args) == 1 {
		return nil, errors.New("no limit to update")
	}
	return append(args, name), nil
}

// applyResourceLimits turns the engine's values back into create's: swap is
// what --memory-swap adds on top of memory, in Memory's format.
func applyResourceLimits(config *containermanager.InspectResult, memory, memorySwap int64, cpuset string, pidsLimit *int64) {
	if memory > 0 && memorySwap >= memory {
		config.Swap = fmt.Sprintf("%dmb", (memorySwap-memory)/1024/1024)
	}
	config.Cpuset = cpuset
	if pidsLimit != nil && *pidsLimit > 0 {
		config.PidsLimit = int(*pidsLimit)
	}
}

// cpuThreads reads --cpus back from inspect: podman and docker record it as
// NanoCpus, nerdctl as a CFS quota over a period.
func cpuThreads(nanoCPUs, quota, period int64) int {
	if nanoCPUs > 0 {
		return int(nanoCPUs / 1e9)
	}
	if quota > 0 && period > 0 {
		return int(quota / period)
	}
	return 0
}
