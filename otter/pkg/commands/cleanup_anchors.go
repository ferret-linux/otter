package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

const categoryAnchor = "anchor"

// planAnchors queues the home anchors whose container no longer exists. Only
// the link is removed, never what it points at.
func (p *cleanupPlanner) planAnchors() {
	env := userenv.LoadTargetUserEnvironment(p.ctx)
	if env == nil || env.Home == "" {
		return
	}
	dir := filepath.Join(containermanager.OtterDataDir(env.Home), "containers")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			p.fail(categoryAnchor, managerHost, dir, err.Error())
		}
		return
	}
	if !p.realPathInHome(dir) {
		p.note(categoryAnchor, managerHost, dir, "anchor directory outside target home after symlink resolution")
		return
	}
	for _, entry := range entries {
		p.planAnchor(filepath.Join(dir, entry.Name()), entry)
	}
}

func (p *cleanupPlanner) planAnchor(path string, entry fs.DirEntry) {
	if entry.Type()&fs.ModeSymlink == 0 {
		p.note(categoryAnchor, managerHost, path, "not a link; reported only")
		return
	}
	manager, name, root, ok := parseAnchorKey(entry.Name())
	if !ok {
		p.note(categoryAnchor, managerHost, path, "unrecognised anchor name; reported only")
		return
	}
	scope := scopeLabel(manager, root)
	switch {
	case !p.scopeAllows(manager, root):
		p.note(categoryAnchor, scope, path, "anchor owner outside scope")
		return
	case !p.hasQueryableScope(manager, root):
		p.note(categoryAnchor, scope, path, "owner manager unavailable; deletion vetoed")
		return
	case p.unknown:
		p.note(categoryAnchor, scope, path, "manager query failed; deletion vetoed")
		return
	case p.liveName(manager, root, name):
		return
	}
	p.addAction(CleanupItem{
		Category: categoryAnchor,
		Scope:    scope,
		Path:     path,
		Reason:   "home anchor of a removed container",
		Action:   actionRemove,
	}, nil, nil, "", func() error { return p.recheckAnchorRemoval(path, manager, root, name) })
}

// parseAnchorKey splits a ContainerKey back into its parts.
func parseAnchorKey(key string) (string, string, bool, bool) {
	rest, root := strings.CutPrefix(key, exportRootfulPrefix)
	for _, manager := range supportedManagers {
		name, found := strings.CutPrefix(rest, manager+"-")
		if found && validContainerName(name) && containermanager.ContainerKey(manager, root, name) == key {
			return manager, name, root, true
		}
	}
	return "", "", false, false
}

// liveName reports whether a container of that name exists in the scope.
func (p *cleanupPlanner) liveName(manager string, root bool, name string) bool {
	for _, scope := range p.scopes {
		if scope.manager != manager || scope.root != root || scope.state != "ok" {
			continue
		}
		if _, ok := scope.allNames[name]; ok {
			return true
		}
	}
	return false
}

func (p *cleanupPlanner) recheckAnchorRemoval(path, manager string, root bool, name string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("anchor changed before removal: %w", err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		return errors.New("anchor is no longer a link")
	}
	for _, scope := range p.scopes {
		if scope.manager != manager || scope.root != root || scope.state != "ok" || scope.cm == nil {
			continue
		}
		containers, err := scope.cm.ListContainers(p.ctx)
		if err != nil {
			return fmt.Errorf("could not recheck the anchor's container: %w", err)
		}
		for _, container := range containers {
			if container.Name == name {
				return errors.New("the anchor's container exists again")
			}
		}
		return nil
	}
	return errors.New("the anchor's manager is no longer queryable")
}
