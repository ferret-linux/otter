package containermanager

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DelegatedControllers returns the cgroup controllers your user's systemd
// service hands on to the rootless containers it runs. ok is false when
// that can't be read (no systemd, or cgroup v1), and callers then refuse
// nothing.
func DelegatedControllers() (map[string]bool, bool) {
	return delegatedControllers("/sys/fs/cgroup", os.Getuid())
}

func delegatedControllers(root string, uid int) (map[string]bool, bool) {
	path := filepath.Join(root, "user.slice", fmt.Sprintf("user-%d.slice", uid),
		fmt.Sprintf("user@%d.service", uid), "cgroup.controllers")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	controllers := map[string]bool{}
	for _, name := range strings.Fields(string(data)) {
		controllers[name] = true
	}
	return controllers, true
}
