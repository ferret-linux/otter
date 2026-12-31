package commands

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// CloneHomeChoice is the home clone was asked for: a folder (--home), the
// source's own folder (--reuse-home), your real home (--shared-home), and
// whether to copy the source's home in (--duplicate-home).
type CloneHomeChoice struct {
	Path      string
	Reuse     bool
	Shared    bool
	Duplicate bool
}

// cloneHomePlan is the home a clone gets. An empty Path is your real home.
// Create says clone makes the folder, and CopyFrom names the home it copies
// into it.
type cloneHomePlan struct {
	Path     string
	Action   string
	Create   bool
	CopyFrom string
}

// The ways a clone gets its home.
const (
	cloneHomeNew        = "new"
	cloneHomeReused     = "reused"
	cloneHomeShared     = "shared"
	cloneHomeDuplicated = "duplicated"
	cloneHomeGiven      = "given"
)

// planCloneHome works out a clone's home from the source's custom home
// (empty for a shared one) and what was asked.
func planCloneHome(sourceHome, cloneName string, choice CloneHomeChoice) (cloneHomePlan, error) {
	picked := 0
	for _, set := range []bool{choice.Path != "", choice.Reuse, choice.Shared} {
		if set {
			picked++
		}
	}
	if picked > 1 {
		return cloneHomePlan{}, errors.New("--home, --reuse-home and --shared-home can't be combined")
	}
	if choice.Duplicate && (choice.Reuse || choice.Shared) {
		return cloneHomePlan{}, errors.New("--duplicate-home can't be combined with --reuse-home or --shared-home")
	}
	if choice.Duplicate && sourceHome == "" {
		return cloneHomePlan{}, errors.New(
			"--duplicate-home: the source uses your real home, which clone won't copy; use --home and copy what you need")
	}

	switch {
	case choice.Shared, sourceHome == "" && choice.Path == "":
		return cloneHomePlan{Action: cloneHomeShared}, nil
	case choice.Reuse:
		return cloneHomePlan{Path: sourceHome, Action: cloneHomeReused}, nil
	case choice.Path != "":
		if err := containermanager.CheckHomeDirectory(choice.Path); err != nil {
			return cloneHomePlan{}, fmt.Errorf("--home: %w", err)
		}
		if !choice.Duplicate {
			return cloneHomePlan{Path: choice.Path, Action: cloneHomeGiven}, nil
		}
		exists, err := emptyOrMissing(choice.Path)
		if err != nil {
			return cloneHomePlan{}, fmt.Errorf("--duplicate-home needs an empty --home folder: %w", err)
		}
		return cloneHomePlan{Path: choice.Path, Action: cloneHomeDuplicated, Create: !exists, CopyFrom: sourceHome}, nil
	}

	path := filepath.Join(filepath.Dir(sourceHome), cloneName)
	if err := containermanager.CheckHomeDirectory(path); err != nil {
		return cloneHomePlan{}, fmt.Errorf("the clone's home: %w; pick another with --home", err)
	}
	exists, err := emptyOrMissing(path)
	if err != nil {
		return cloneHomePlan{}, fmt.Errorf("the clone's home %w; pick another with --home", err)
	}
	if choice.Duplicate {
		return cloneHomePlan{Path: path, Action: cloneHomeDuplicated, Create: !exists, CopyFrom: sourceHome}, nil
	}
	return cloneHomePlan{Path: path, Action: cloneHomeNew, Create: !exists}, nil
}

// emptyOrMissing reports whether path exists, and errors when it is not an
// empty folder.
func emptyOrMissing(path string) (bool, error) {
	dir, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	defer dir.Close()
	if _, err := dir.Readdirnames(1); errors.Is(err, io.EOF) {
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("%s is not a folder: %w", path, err)
	}
	return false, fmt.Errorf("%s exists and is not empty", path)
}
