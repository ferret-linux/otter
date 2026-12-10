package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ephemeral"
)

const categoryEphemeralHome = "ephemeral-home"

// ephemeralHomeSettle is how old an ephemeral home's owner marker must be
// before cleanup judges it: otter dip makes the home before the box.
const ephemeralHomeSettle = 10 * time.Minute

const categoryEphemeralBox = "ephemeral"

// planEphemeralBoxes queues the ephemeral boxes whose policy is due, in each
// queried scope. Applying one sweeps it again, so a box a session opened
// meanwhile, or one another otter removed, is left alone.
func (p *cleanupPlanner) planEphemeralBoxes() {
	for _, scope := range p.scopes {
		if scope.state != "ok" || scope.cm == nil {
			continue
		}
		label := scopeLabel(scope.manager, scope.root)
		sweeper := NewSweeper(scope.cm)
		rows, err := sweeper.All(p.ctx, false)
		if err != nil {
			p.fail(categoryEphemeralBox, label, "", err.Error())
			continue
		}
		for _, row := range rows {
			switch row.Action {
			case SweepUnreadable:
				p.note(categoryEphemeralBox, label, row.Name, "ephemeral marker unreadable; kept: "+row.Error)
			case SweepWouldRemove:
				action := p.ephemeralBoxAction(sweeper, label, row)
				p.actions[action.key] = action
			}
		}
	}
}

// ephemeralBoxAction removes a due box when cleanup applies, through the
// sweep; one that is gone or no longer due counts as nothing done.
func (p *cleanupPlanner) ephemeralBoxAction(sweeper *Sweeper, label string, row SweepRow) cleanupAction {
	name := row.Name
	return cleanupAction{
		CleanupItem: CleanupItem{
			Category: categoryEphemeralBox,
			Scope:    label,
			Path:     name,
			Reason:   row.Reason,
			Action:   actionRemove,
		},
		key: categoryEphemeralBox + ":" + label + ":" + name,
		apply: func() error {
			removed, _, err := sweeper.remove(p.ctx, name, row.key)
			if err != nil {
				return err
			}
			if !removed {
				return errCleanupAlreadyAbsent
			}
			return nil
		},
	}
}

// planEphemeralHomes queues the homes under ephemeral/ whose box is gone, left
// by a crash between removing a box and its home. The owner marker names
// only the box, not its engine, so a home is kept while any home anchor
// points at it or any queried scope has a box of that name, and every
// scope must have answered.
func (p *cleanupPlanner) planEphemeralHomes() {
	env := userenv.LoadTargetUserEnvironment(p.ctx)
	if env == nil || env.Home == "" {
		return
	}
	data := containermanager.OtterDataDir(env.Home)
	root := ephemeral.HomesRoot(data)
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			p.fail(categoryEphemeralHome, managerHost, root, err.Error())
		}
		return
	}
	if !p.realPathInHome(root) {
		p.note(categoryEphemeralHome, managerHost, root, "ephemeral homes outside target home after symlink resolution")
		return
	}
	for _, entry := range entries {
		p.planEphemeralHome(data, filepath.Join(root, entry.Name()), entry)
	}
}

func (p *cleanupPlanner) planEphemeralHome(data, path string, entry fs.DirEntry) {
	if !entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
		p.note(categoryEphemeralHome, managerHost, path, "not a folder; reported only")
		return
	}
	owner, marked := containermanager.CustomHomeOwner(path)
	switch {
	case owner == "" || !ephemeral.PolicyHome(data, path):
		p.note(categoryEphemeralHome, managerHost, path, "no box owns it; reported only")
		return
	case time.Since(marked) < ephemeralHomeSettle:
		return
	case p.unknown:
		p.note(categoryEphemeralHome, managerHost, path, "manager query failed; deletion vetoed")
		return
	case p.liveIdentity(owner, "") || p.ephemeralHomeAnchored(data, path):
		return
	}
	p.actions[path] = cleanupAction{
		CleanupItem: CleanupItem{
			Category: categoryEphemeralHome,
			Scope:    managerHost,
			Path:     path,
			Reason:   fmt.Sprintf("ephemeral home of '%s', which no longer exists", owner),
			Action:   actionRemove,
		},
		key: path,
		apply: func() error {
			if err := p.recheckEphemeralHome(data, path, owner); err != nil {
				return err
			}
			if err := os.RemoveAll(path); err != nil {
				return fmt.Errorf("remove the home: %w", err)
			}
			return nil
		},
	}
}

// ephemeralHomeAnchored reports whether a home anchor, other than one
// cleanup is removing, points at or below home. Anchors sort before ephemeral/,
// so they are removed first and the recheck no longer sees them.
func (p *cleanupPlanner) ephemeralHomeAnchored(data, home string) bool {
	dir := filepath.Join(data, "containers")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	want, err := filepath.EvalSymlinks(home)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		anchor := filepath.Join(dir, entry.Name())
		if action, queued := p.actions[anchor]; queued && action.Category == categoryAnchor {
			continue
		}
		target, err := filepath.EvalSymlinks(anchor)
		if err == nil && pathWithin(want, target) {
			return true
		}
	}
	return false
}

// recheckEphemeralHome checks again, just before removal, that the home is
// still the same box's and that box is still gone.
func (p *cleanupPlanner) recheckEphemeralHome(data, path, owner string) error {
	if now, _ := containermanager.CustomHomeOwner(path); now != owner {
		return errors.New("the home changed owner before removal")
	}
	if p.ephemeralHomeAnchored(data, path) {
		return errors.New("a home anchor points at it again")
	}
	for _, scope := range p.scopes {
		if scope.state != "ok" || scope.cm == nil {
			continue
		}
		containers, err := scope.cm.ListContainers(p.ctx)
		if err != nil {
			return fmt.Errorf("could not recheck the home's box: %w", err)
		}
		for _, container := range containers {
			if container.Name == owner {
				return fmt.Errorf("a box named '%s' exists again", owner)
			}
		}
	}
	return nil
}
