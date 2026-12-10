package containermanager

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// HoldMountPath is where every container sees the host's hold directory.
// otter-init waits there, doing nothing else, while otter copies files into
// or out of the container (see the nerdctl quick start).
const HoldMountPath = LibDir + "/hold"

// AnchorMountPath is where every container sees the host's home anchors,
// read-only. otter-init reads its own anchor there on every boot to learn
// whether, and where, the container has a custom home; the host bridge at
// /run/host may be unshared.
const AnchorMountPath = LibDir + "/anchors"

const rootfulKeyPrefix = "rootful-"

// ContainerKey names a container across engines and modes: the engine, then
// the name, with a "rootful-" prefix for rootful containers. Desktop entries
// use the same naming.
func ContainerKey(manager string, rootful bool, name string) string {
	key := manager + "-" + name
	if rootful {
		key = rootfulKeyPrefix + key
	}
	return key
}

// BoxKey names one box by its engine, mode and full ID, which stay fixed
// for the box's life while its name can change.
type BoxKey struct {
	Manager string
	Rootful bool
	ID      string
}

// String is the key in ContainerKey's form, with the ID for the name.
func (k BoxKey) String() string {
	return ContainerKey(k.Manager, k.Rootful, k.ID)
}

// validFileName accepts names without path separators or leading dots, so
// a key can never address a file outside the folder it names a file in.
var validFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// FileName is String, checked to be safe as a file name.
func (k BoxKey) FileName() (string, error) {
	name := k.String()
	if k.Manager == "" || k.ID == "" || !validFileName.MatchString(name) {
		return "", fmt.Errorf("invalid box key %q", name)
	}
	return name, nil
}

// OtterDataDir is otter's data directory in userHome.
func OtterDataDir(userHome string) string {
	return filepath.Join(userHome, ".local", "share", "otter")
}

// HomeAnchorPath is the link a container mounts as its home: it points at the
// container's custom home, or at the user's real home for a shared home.
func HomeAnchorPath(userHome, key string) string {
	return filepath.Join(OtterDataDir(userHome), "containers", key)
}

// HoldDir is the host directory mounted read-only at HoldMountPath.
func HoldDir(userHome string) string {
	return filepath.Join(OtterDataDir(userHome), "hold")
}

// CheckHomeDirectory checks that target is an absolute directory or can be
// created below an existing directory. It leaves the filesystem untouched.
func CheckHomeDirectory(target string) error {
	if !filepath.IsAbs(target) {
		return fmt.Errorf("home %q must be an absolute path", target)
	}
	for path := filepath.Clean(target); ; path = filepath.Dir(path) {
		info, err := os.Stat(path)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("home path %s is not a directory", path)
			}
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("home path %s: %w", path, err)
		}
		if _, linkErr := os.Lstat(path); !errors.Is(linkErr, fs.ErrNotExist) {
			return fmt.Errorf("home path %s: %w", path, err)
		}
	}
}

// EnsureHomeAnchor points anchor at target, replacing an existing link.
// target must be an absolute path to an existing directory. Anything at
// anchor other than a symlink is left alone and reported.
func EnsureHomeAnchor(anchor, target string) error {
	if !filepath.IsAbs(target) {
		return fmt.Errorf("home %q must be an absolute path", target)
	}
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("home %s: %w", target, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("home %s is not a directory", target)
	}
	if existing, err := os.Lstat(anchor); err == nil && existing.Mode()&fs.ModeSymlink == 0 {
		return fmt.Errorf("home anchor %s exists and is not a link; remove it first", anchor)
	}
	//nolint:gosec // 0755: the directory only holds links, and traversal is needed
	if err := os.MkdirAll(filepath.Dir(anchor), 0o755); err != nil {
		return fmt.Errorf("create home anchor directory: %w", err)
	}
	// Create the new link beside the anchor and rename it over, so the
	// anchor never goes missing for a container being started.
	tmp := anchor + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("create home anchor: %w", err)
	}
	if err := os.Rename(tmp, anchor); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("create home anchor: %w", err)
	}
	return nil
}

// ResolveHomeAnchor returns the directory anchor points at.
func ResolveHomeAnchor(anchor string) (string, error) {
	target, err := filepath.EvalSymlinks(anchor)
	if err != nil {
		return "", fmt.Errorf("home anchor %s is missing or points nowhere", anchor)
	}
	return target, nil
}

// HomeUsers returns the keys of the containers with homes at or below home,
// except exceptKey. Anchors that point nowhere are skipped.
func HomeUsers(userHome, home, exceptKey string) ([]string, error) {
	want, err := filepath.EvalSymlinks(home)
	if err != nil {
		want = filepath.Clean(home)
	}
	separator := string(filepath.Separator)
	descendants := strings.TrimSuffix(want, separator) + separator
	dir := filepath.Join(OtterDataDir(userHome), "containers")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read home anchors: %w", err)
	}
	var users []string
	for _, entry := range entries {
		key := entry.Name()
		if key == exceptKey || entry.Type()&fs.ModeSymlink == 0 {
			continue
		}
		if target, err := ResolveHomeAnchor(filepath.Join(dir, key)); err == nil &&
			(target == want || strings.HasPrefix(target, descendants)) {
			users = append(users, key)
		}
	}
	return users, nil
}

// RemoveHomeAnchor deletes the anchor link itself, never what it points at.
// A missing anchor is not an error.
func RemoveHomeAnchor(anchor string) error {
	info, err := os.Lstat(anchor)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("home anchor %s: %w", anchor, err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		return fmt.Errorf("home anchor %s is not a link; not removing it", anchor)
	}
	if err := os.Remove(anchor); err != nil {
		return fmt.Errorf("remove home anchor: %w", err)
	}
	return nil
}

// CheckHomeAnchor fails, naming the anchor, when the container mounts a home
// anchor that is missing or dangling: the engine would fail the start with a
// mount error instead.
func CheckHomeAnchor(inspect *InspectResult) error {
	if inspect == nil || inspect.HomeAnchor == "" {
		return nil
	}
	_, err := ResolveHomeAnchor(inspect.HomeAnchor)
	return err
}
