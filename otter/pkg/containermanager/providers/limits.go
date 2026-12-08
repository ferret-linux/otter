package providers

import (
	"fmt"
	"strconv"

	"github.com/ferret-linux/otter/pkg/containermanager"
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
