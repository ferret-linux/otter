package containermanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/reynard-linux/otter/pkg/config"
)

// bindGOOS is the OS used to decide bind-mount propagation. It is a package
// variable so external tests can exercise non-Linux branches without cross-
// compiling.
//
//nolint:gochecknoglobals // deliberate test seam for the bind-propagation branch
var bindGOOS = runtime.GOOS

// BindPropagation returns the propagation suffix for shared bind mounts.
//
// rslave/rshared are Linux mount-propagation options. Non-Linux hosts use a VM
// that mounts host paths privately (Docker Desktop / Colima), so propagation
// must be dropped there — mirroring the reference shell
// (distrobox-create:677-685).
func BindPropagation() string {
	if bindGOOS != "linux" {
		return ""
	}
	return ":rslave"
}

// ReadOnlyBindPropagation is BindPropagation for read-only mounts.
func ReadOnlyBindPropagation() string {
	if bindGOOS != "linux" {
		return ":ro"
	}
	return ":ro,rslave"
}

func PathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// x11SocketDir is where X servers put their sockets. It is a package variable
// so tests can point it at a fixture.
//
//nolint:gochecknoglobals // deliberate test seam for TmpMountOptions
var x11SocketDir = "/tmp/.X11-unix"

// TmpMountOptions returns the run flags that give a container its /tmp.
//
// By default the container shares the host's /tmp. With unshareTmpfs it gets a
// private tmpfs instead, and only the host's X11 socket directory is bound
// back, read-only, so X clients still reach the host's display. Init
// containers always take this path: their boot cleans /tmp (Devuan's
// bootclean, systemd-tmpfiles, ...) and must not reach the host's files or
// its X sockets. Clients can connect through a read-only bind; nothing can
// delete or create sockets through it. The tmpfs is exec, like a host /tmp:
// Docker's default noexec would break programs that run from /tmp.
func TmpMountOptions(unshareTmpfs bool) []string {
	if !unshareTmpfs {
		return []string{"--volume", "/tmp:/tmp" + BindPropagation()}
	}
	options := []string{"--tmpfs", "/tmp:rw,exec,nosuid,nodev,mode=1777"}
	if PathExists(x11SocketDir) {
		options = append(options, "--volume", x11SocketDir+":/tmp/.X11-unix"+ReadOnlyBindPropagation())
	}
	return options
}

// ProbeFileExistsInContainer runs one strictly read-only file test inside a
// container. It deliberately bypasses provider run(), which collapses stderr
// into error strings and hides exit-code classification. When the runtime
// refuses exec because the container is stopped, it reads the file through
// the runtime's copy command instead.
func ProbeFileExistsInContainer(
	ctx context.Context,
	binary string,
	root bool,
	sudoCommand string,
	containerName string,
	path string,
) (bool, error) {
	if !validContainerProbePath(path) {
		return false, errors.New("container file probe path must be an absolute POSIX path")
	}
	if binary == "" {
		return false, errors.New("container file probe engine is not configured")
	}

	var prefix []string
	program := binary
	if root {
		if sudoCommand == "" || sudoCommand == config.Autodetect {
			return false, errors.New("root container file probe requires a resolved escalator")
		}
		prefix = []string{binary}
		program = sudoCommand
	}

	args := slices.Concat(prefix, []string{"exec", containerName, "sh", "-c", containerFileExistsScript, "sh", path})
	cmd := exec.CommandContext(ctx, program, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == nil && execRefusedInactiveContainer(stderr.String()) {
			return probeInactiveContainerFile(ctx, program, prefix, containerName, path)
		}
		return false, fmt.Errorf("container file probe failed: %w; stderr: %q", err, sanitizeProbeText(stderr.String()))
	}
	if strings.TrimSpace(stderr.String()) != "" {
		return false, fmt.Errorf("container file probe wrote to stderr: %q", sanitizeProbeText(stderr.String()))
	}

	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 1 {
		return false, errors.New("container file probe returned ambiguous stdout")
	}
	switch lines[0] {
	case filePresentSentinel:
		return true, nil
	case fileAbsentSentinel:
		return false, nil
	default:
		return false, fmt.Errorf("container file probe returned unexpected sentinel %q", sanitizeProbeText(lines[0]))
	}
}

func validContainerProbePath(path string) bool {
	if path == "" || !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	return filepath.Clean(path) == path
}

func sanitizeProbeText(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	if len(value) > 120 {
		return value[:120]
	}
	return value
}

// EnsureCustomHome creates a custom home directory and records ownership when
// the path resolves inside the target user's home and is not the home itself.
// Paths outside the home are still created and usable for containers, but are
// never marked and therefore never eligible for --rm-home.
func EnsureCustomHome(path, containerName, userHome string) error {
	if path == "" {
		return nil
	}
	//nolint:gosec // 0755 matches distrobox custom-home compatibility.
	if err := os.MkdirAll(path, 0o755); err != nil {
		return fmt.Errorf("failed to create custom home directory: %w", err)
	}
	realHome, realPath, ok := resolvedCustomHomePath(userHome, path)
	if !ok || realPath == realHome {
		return nil
	}
	marker := filepath.Join(path, customHomeMarkerName)
	// A home another box owns stays that box's: a second box using it (a
	// clone's --reuse-home) must not take away the owner's --rm-home.
	if owner := customHomeOwner(marker); owner != "" && owner != containerName {
		return nil
	}
	// The directory is under the target user's control. Never follow a
	// planted symlink here: a privileged create could otherwise truncate
	// whatever that symlink points at. O_NONBLOCK also keeps a planted FIFO
	// from blocking the privileged operation.
	markerFile, err := os.OpenFile(marker,
		os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return fmt.Errorf("failed to mark custom home directory: %w", err)
	}
	if _, err := markerFile.WriteString(containerName + "\n"); err != nil {
		_ = markerFile.Close()
		return fmt.Errorf("failed to mark custom home directory: %w", err)
	}
	if err := markerFile.Close(); err != nil {
		return fmt.Errorf("failed to mark custom home directory: %w", err)
	}
	return nil
}

// CustomHomeOwner returns the box a custom home's marker names, and when
// the marker was written; empty when there is no regular marker file.
func CustomHomeOwner(home string) (string, time.Time) {
	marker := filepath.Join(home, customHomeMarkerName)
	owner := customHomeOwner(marker)
	if owner == "" {
		return "", time.Time{}
	}
	info, err := os.Lstat(marker)
	if err != nil {
		return "", time.Time{}
	}
	return owner, info.ModTime()
}

// customHomeOwner returns the box a custom home's marker names; empty when
// there is no regular marker file.
func customHomeOwner(marker string) string {
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// CustomHomeRemovalAllowed reports whether --rm-home may remove path. The path
// must resolve inside the target user's home, must not be the home itself, and
// must carry a marker for the same container, so a raw --home value or symlink
// cannot redirect deletion.
func CustomHomeRemovalAllowed(path, containerName, userHome string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	realHome, resolved, ok := resolvedCustomHomePath(userHome, path)
	if !ok || resolved == realHome {
		return false
	}
	switch resolved {
	case "/", "/home", "/root", "/usr", "/etc", "/var", "/opt", "/srv", "/boot", "/dev", "/proc", "/sys":
		return false
	}
	data, err := os.ReadFile(filepath.Join(resolved, customHomeMarkerName))
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(data)) == strings.TrimSpace(containerName)
}

// resolvedCustomHomePath resolves both the target home and a custom-home path,
// allowing missing trailing components so a directory can be created on
// demand. It reports false when either path is unusable or escapes the home.
func resolvedCustomHomePath(base, path string) (string, string, bool) {
	if base == "" || path == "" || !filepath.IsAbs(base) || !filepath.IsAbs(path) {
		return "", "", false
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", "", false
	}
	clean := filepath.Clean(path)
	var target string
	if _, err := os.Lstat(clean); err == nil {
		target, err = filepath.EvalSymlinks(clean)
		if err != nil {
			return "", "", false
		}
	} else {
		realParent, err := filepath.EvalSymlinks(filepath.Dir(clean))
		if err != nil {
			return "", "", false
		}
		target = filepath.Join(realParent, filepath.Base(clean))
	}
	rel, err := filepath.Rel(realBase, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", "", false
	}
	return realBase, target, true
}

// NvidiaToolkitAvailable reports whether the NVIDIA Container Toolkit is
// actually usable on this host: nvidia-ctk on PATH (the real binary, not an
// inference from OS/distro), and a generated CDI spec present at one of the
// two locations nvidia-ctk writes to by default.
func NvidiaToolkitAvailable() bool {
	if _, err := exec.LookPath("nvidia-ctk"); err != nil {
		return false
	}
	return PathExists("/etc/cdi/nvidia.yaml") || PathExists("/var/run/cdi/nvidia.yaml")
}

func IsSymlink(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0
}

func Btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// BuildXDGPaths returns the container's standard XDG search paths. Host
// XDG_*_DIRS values are intentionally ignored: FilterEnvVars removes them
// from the bulk copy, and re-reading them here would put host configuration
// back into the container after the filter.
func BuildXDGPaths(standardPaths []string) string {
	return strings.Join(standardPaths, ":")
}

func FilterEnvVars() []string {
	result := []string{}

	// Compile regex for XDG_.*_DIRS pattern
	xdgDirsPattern := regexp.MustCompile(`^XDG_.*_DIRS$`)

	// Excluded prefixes
	excludedPrefixes := []string{
		"CONTAINER_ID",
		"FPATH",
		// All LD_* variables control the dynamic loader (LD_PRELOAD,
		// LD_AUDIT, LD_LIBRARY_PATH, ...). Filtering the whole class is
		// safer than enumerating them and avoids future gaps.
		"LD_",
		// macOS loader variables are the same class as LD_*: they can
		// reinterpret binaries inside the container.
		"DYLD_",
		// Bash function imports (BASH_FUNC_name%%) can shadow commands in
		// an interactive shell without any BASH_ENV/ENV variable.
		"BASH_FUNC_",
		"HOST",
		"HOSTNAME",
		"HOME",
		"PATH",
		"PROFILEREAD",
		"PWD", // host PWD is replaced by --env=PWD=<workdir>
		"SHELL",
		"XDG_SEAT",
		"XDG_VTNR",
		"_", // Variables starting with underscore
	}

	// Exact keys that must never leak in from the host and override the
	// values otter sets itself. "container" is the runtime identity marker
	// otter providers set at creation time; the OTTER_* entries are export
	// identity/path markers with the same rule.
	excludedExact := []string{
		"container",
		"OTTER_HOST_HOME",
		"OTTER_HOST_PATH",
		"OTTER_HOST_UID",
		"OTTER_PATH",
		"OTTER_IMAGE_VARIANT",
		"OTTER_HOSTNAME_EXPLICIT",
		"OTTER_UNSHARE_HOST_FS",
		// Host loader/runtime vars would reinterpret binaries inside the
		// container or make non-interactive shells source host files.
		// LD_* is covered by the prefix rule above.
		"BASH_ENV",
		"ENV",
		"GLOBIGNORE",
		"CDPATH",
		"IFS",
		"PS4",
		"PROMPT_COMMAND",
		"PYTHONPATH",
		"PYTHONHOME",
		"PYTHONINSPECT",
		"PYTHONSTARTUP",
		"NODE_OPTIONS",
		"NODE_PATH",
		"PERL5LIB",
		"PERL5OPT",
		"RUBYLIB",
		"RUBYOPT",
		"JAVA_TOOL_OPTIONS",
		"_JAVA_OPTIONS",
		"CLASSPATH",
	}

	for _, env := range os.Environ() {
		// Must contain '='
		if !strings.Contains(env, "=") {
			continue
		}

		// Exclude if contains ", `, or $
		if strings.ContainsAny(env, "\"`$") {
			continue
		}

		// Split into key and value; the Contains check above guarantees two parts.
		key, _, _ := strings.Cut(env, "=")

		// Check excluded prefixes
		excluded := false
		for _, prefix := range excludedPrefixes {
			if strings.HasPrefix(key, prefix) {
				excluded = true
				break
			}
		}

		if excluded || slices.Contains(excludedExact, key) || xdgDirsPattern.MatchString(key) {
			continue
		}

		result = append(result, env)
	}

	return result
}

func GetWorkDir(hostHome, containerHome string, noWorkDir, unshareHostFs bool) (string, error) {
	workDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("error getting working dir: %w", err)
	}

	if noWorkDir {
		return containerHome, nil
	}

	if workDir == hostHome {
		return containerHome, nil
	}

	if prefix := hostHome + "/"; strings.HasPrefix(workDir, prefix) {
		return containerHome + "/" + strings.TrimPrefix(workDir, prefix), nil
	}

	if unshareHostFs {
		return containerHome, nil
	}

	return "/run/host" + workDir, nil
}

// ReceiptMountPath is where a box sees its host receipt folder.
const ReceiptMountPath = LibDir + "/receipts"

// HelperPath is where every box mounts otter's helper binary.
const HelperPath = "/usr/libexec/otter-helper"

// SessionCommand is the helper's first argument for running a session.
const SessionCommand = "run-session"

// SessionProbeScript prints the kernel's boot ID, then each of the PIDs it
// is given that is alive, with its /proc stat line. It only reads.
const SessionProbeScript = `cat /proc/sys/kernel/random/boot_id || exit 1
for pid; do
	stat=$(cat "/proc/$pid/stat" 2>/dev/null) || continue
	printf '%s %s\n' "$pid" "$stat"
done`

// ParseSessionProbe reads SessionProbeScript's output: the boot ID and the
// start ticks of each live PID.
func ParseSessionProbe(out string) (string, map[int]uint64, error) {
	bootID, rest, _ := strings.Cut(out, "\n")
	bootID = strings.TrimSpace(bootID)
	if bootID == "" {
		return "", nil, fmt.Errorf("unexpected session probe %q", out)
	}
	alive := map[int]uint64{}
	for line := range strings.Lines(rest) {
		pidText, stat, _ := strings.Cut(strings.TrimSpace(line), " ")
		pid, err := strconv.Atoi(pidText)
		if err != nil || pid <= 0 {
			return "", nil, fmt.Errorf("unexpected session probe line %q", line)
		}
		ticks, err := ProcessStart(stat)
		if err != nil {
			return "", nil, err
		}
		alive[pid] = ticks
	}
	return bootID, alive, nil
}

// ProcessStart is the start time, in clock ticks since boot, of the process
// whose /proc/<pid>/stat is stat: with the boot ID, it tells a process from
// a later one with the same PID.
func ProcessStart(stat string) (uint64, error) {
	// The command name, in parentheses, may hold spaces and parentheses;
	// the fields after it are plain. starttime is the 22nd field, the 20th
	// after the name.
	name := strings.LastIndexByte(stat, ')')
	if name < 0 {
		return 0, fmt.Errorf("unexpected process stat %q", stat)
	}
	fields := strings.Fields(stat[name+1:])
	if len(fields) < 20 {
		return 0, fmt.Errorf("unexpected process stat %q", stat)
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("unexpected process start %q: %w", fields[19], err)
	}
	return ticks, nil
}

// BuildCommandArgs returns the in-container command for enter. tty reports
// whether the engine exec allocates a terminal.
func BuildCommandArgs(customCommand []string, user string, tty bool, unshareGroups bool) []string {
	args := customCommand
	if len(args) == 0 {
		// Default: execute user's shell with login
		safeUser := strings.ReplaceAll(user, "'", "'\\''")
		args = []string{"/bin/sh", "-c", fmt.Sprintf("shell=$(getent passwd '%s' | cut -f 7 -d :); [ -n \"$shell\" ] || shell=/bin/sh; exec \"$shell\" -l", safeUser)}
	}

	// Handle unshare_groups mode - use su to trigger proper login.
	// Deliberately not passing -m/--preserve-environment: a real login is
	// exactly what should resolve $HOME (and other login-context vars) from
	// the target user's own passwd entry, rather than inheriting whatever
	// the outer (typically root) exec's environment happened to have.
	//
	// su runs under otter-subreaper: a process the session double-forks and
	// detaches (fish's fish_update_completions worker, a daemon) is reaped by
	// the session's own subreaper instead of falling through to the box's PID
	// 1, and the session still ends as soon as su does. python3 -I keeps the
	// session's PYTHON* variables out of the helper.
	if unshareGroups {
		unshareArgs := []string{"python3", "-I", "/usr/lib/otter/scripts/otter-subreaper", "su"}
		// su --pty puts the session on a new pseudo-terminal. Only do that
		// when the exec itself has one: under a pipe or redirect it would
		// turn the output's line endings into CRLF.
		if tty {
			unshareArgs = append(unshareArgs, "--pty")
		}
		unshareArgs = append(unshareArgs, "-s", "/bin/sh", "-c", `"$0" "$@"`, "--", user)
		unshareArgs = append(unshareArgs, args...)
		return withSession(unshareArgs)
	}

	return withSession(args)
}

// withSession runs a session's command through the helper, which accounts
// for the session (see insidecontainer.RunSession).
func withSession(args []string) []string {
	return append([]string{HelperPath, SessionCommand, "--"}, args...)
}

// InitShutdownCommand runs, as root inside an init container, the init's own
// shutdown (shutdown_initsystem in setup_initsystem.sh). It exits 3 when the
// container manager's stop signal is the right way (systemd).
//
//nolint:gochecknoglobals // immutable command shared by the providers
var InitShutdownCommand = []string{
	"sh", "-c",
	". /usr/lib/otter/scripts/initialization-scripts/setup_initsystem.sh && shutdown_initsystem",
}

// InitShutdownTimeout bounds how long `otter stop` waits for an init's own
// shutdown before the container manager's stop takes over.
const InitShutdownTimeout = 30 * time.Second

// initShutdownPoll is how often ShutdownInits checks whether a container has
// exited. A package variable so tests can run fast.
//
//nolint:gochecknoglobals // deliberate test seam for ShutdownInits
var initShutdownPoll = 250 * time.Millisecond

// ShutdownInits asks each running init container's init to shut down
// natively, then waits up to timeout for them to exit. The container
// managers stop init containers with SIGRTMIN+3, which only systemd handles;
// every other init ignored it and was killed after the stop timeout without
// running its shutdown. Containers that are still running afterwards, because
// their init has no native command (systemd) or did not finish in time, are
// left to the manager's own stop, which callers run next.
func ShutdownInits(
	ctx context.Context,
	names []string,
	shutdown func(ctx context.Context, name string) error,
	running func(ctx context.Context, name string) bool,
	timeout time.Duration,
) {
	waiting := make([]string, 0, len(names))
	for _, name := range names {
		execCtx, cancel := context.WithTimeout(ctx, timeout)
		err := shutdown(execCtx, name)
		cancel()
		// A shutdown that kills the container also ends the exec session
		// with an error; only a container still running without having been
		// asked (exit 3, or an unknown init) is skipped.
		if err == nil || !running(ctx, name) {
			waiting = append(waiting, name)
		}
	}

	deadline := time.Now().Add(timeout)
	for len(waiting) > 0 && time.Now().Before(deadline) {
		still := waiting[:0]
		for _, name := range waiting {
			if running(ctx, name) {
				still = append(still, name)
			}
		}
		waiting = still
		if len(waiting) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(initShutdownPoll):
		}
	}
}

// SwapLimit returns the engines' --memory-swap value for create's --memory
// and --swap: memory plus swap, in bytes. An empty swap gives "" (the
// engine's default). Swap is "0" or a number with an m or g suffix, like
// --memory.
func SwapLimit(memory, swap string) (string, error) {
	if swap == "" {
		return "", nil
	}
	if memory == "" {
		return "", errors.New("--swap needs --memory")
	}
	memBytes, err := limitBytes(memory)
	if err != nil {
		return "", fmt.Errorf("invalid --memory %q: %w", memory, err)
	}
	swapBytes := uint64(0)
	if swap != "0" {
		if swapBytes, err = limitBytes(swap); err != nil {
			return "", fmt.Errorf("invalid --swap %q, use 0 or an m or g suffix (e.g. 512m, 2g)", swap)
		}
	}
	if memBytes > math.MaxInt64 || swapBytes > math.MaxInt64-memBytes {
		return "", errors.New("combined memory and swap limit is too large")
	}
	return strconv.FormatUint(memBytes+swapBytes, 10), nil
}

// limitBytes parses "<digits>m" or "<digits>g".
func limitBytes(value string) (uint64, error) {
	if len(value) < 2 {
		return 0, errors.New("too short")
	}
	var unit uint64
	switch value[len(value)-1] {
	case 'm':
		unit = 1 << 20
	case 'g':
		unit = 1 << 30
	default:
		return 0, errors.New("unit must be m or g")
	}
	n, err := strconv.ParseUint(value[:len(value)-1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse: %w", err)
	}
	if n > math.MaxUint64/unit {
		return 0, errors.New("too large")
	}
	return n * unit, nil
}
