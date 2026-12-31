package insidecontainer

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/hoststate"
)

// Exit statuses of a session that never ran its command, as a shell's.
const (
	sessionCancelled = 125
	commandNotRun    = 126
	commandNotFound  = 127
	signalBase       = 128
)

// termGrace is how long a session's command has to end after a
// termination before the helper kills it.
const termGrace = time.Second

// RunSession runs a session's command (args, after "--") and returns its
// exit status. A session otter admitted, with OTTER_SESSION_TOKEN set,
// records in the box's receipt folder that it started and ended, so the host
// counts it even when the command that started it is gone. The command
// keeps the session's terminal, process group and environment; the helper
// passes on the hangup and termination the host sends it.
func RunSession(args []string) int {
	return runSession(args, containermanager.ReceiptMountPath)
}

// runSession is RunSession with the box's receipt folder.
func runSession(args []string, receipts string) int {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "otter: no session command")
		return commandNotRun
	}
	token := os.Getenv("OTTER_SESSION_TOKEN")
	_ = os.Unsetenv("OTTER_SESSION_TOKEN")
	path, err := exec.LookPath(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "otter: %s: %v\n", args[0], err)
		return commandNotFound
	}
	if token == "" {
		// Nothing counts this session: become the command.
		err := syscall.Exec(path, args, os.Environ())
		fmt.Fprintf(os.Stderr, "otter: %s: %v\n", args[0], err)
		return commandNotRun
	}

	if err := startReceipt(receipts, token); errors.Is(err, hoststate.ErrRevoked) {
		fmt.Fprintln(os.Stderr, "otter:", err)
		return sessionCancelled
	}
	// Any other receipt failure leaves the session uncounted, never refused.

	signals := make(chan os.Signal, 4)
	// SIGINT and SIGQUIT come from the terminal, which sends them to the
	// command too; the helper only outlives them.
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	defer signal.Stop(signals)
	cmd := exec.Command(path, args[1:]...) //nolint:noctx // the session runs until its command ends
	cmd.Args[0] = args[0]
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "otter: %s: %v\n", args[0], err)
		endReceipt(receipts, token, commandNotRun)
		return commandNotRun
	}
	go func() {
		for sig := range signals {
			switch sig {
			case syscall.SIGHUP:
				_ = cmd.Process.Signal(sig)
			case syscall.SIGTERM:
				// A command that ignores termination is killed, so the
				// session ends as the host asked.
				_ = cmd.Process.Signal(sig)
				time.AfterFunc(termGrace, func() { _ = cmd.Process.Kill() })
			}
		}
	}()
	_ = cmd.Wait()
	status := exitStatus(cmd.ProcessState)
	endReceipt(receipts, token, status)
	return status
}

// exitStatus is a finished command's status as a shell reports it.
func exitStatus(state *os.ProcessState) int {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return signalBase + int(ws.Signal())
	}
	return state.ExitCode()
}

// startReceipt claims the session's token with this process's identity.
func startReceipt(dir, token string) error {
	ticks, err := hoststate.SelfStart()
	if err != nil {
		return err //nolint:wrapcheck // worded by hoststate
	}
	return hoststate.WriteStart(dir, hoststate.StartReceipt{ //nolint:wrapcheck // worded by hoststate
		Token: token, PID: os.Getpid(), StartTicks: ticks, BootID: hoststate.BootID(), Time: time.Now(),
	})
}

// endReceipt records the session's end; a failure leaves it to the host to
// see the session's process gone.
func endReceipt(dir, token string, status int) {
	_ = hoststate.WriteEnd(dir, hoststate.EndReceipt{Token: token, Status: status, Time: time.Now()})
}
