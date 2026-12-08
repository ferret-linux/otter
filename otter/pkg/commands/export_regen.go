package commands

import (
	"cmp"
	"errors"
	"path/filepath"
	"strings"

	"github.com/ferret-linux/otter/pkg/backupfmt"
	"github.com/ferret-linux/otter/pkg/containermanager"
)

// exportCommand is the otter-export command that makes record's export
// again inside a container. A binary is written to dest; an app goes where
// otter-export derives from the container it runs in.
func exportCommand(record backupfmt.ExportRecord, dest string) ([]string, error) {
	var command []string
	switch record.Kind {
	case exportKindApp:
		command = []string{otterExportCommand, "--app=" + cmp.Or(record.Requested, record.Source), "--skip-ask"}
		if record.ExportLabel != "" {
			command = append(command, "--export-label="+record.ExportLabel)
		}
	case exportKindBinary:
		command = []string{
			otterExportCommand,
			"--bin=" + record.Source,
			"--export-path=" + filepath.Dir(dest),
			"--as=" + filepath.Base(dest),
		}
	default:
		return nil, errors.New("unsupported export kind " + record.Kind)
	}
	if record.Sudo {
		command = append(command, "--sudo")
	}
	if record.ExtraFlags != "" {
		command = append(command, "--extra-flags="+record.ExtraFlags)
	}
	if record.EnterFlags != "" {
		command = append(command, "--enter-flags="+record.EnterFlags)
	}
	return command, nil
}

// cloneExportDest is where a clone's copy of record's export goes. An app's
// file is named after its container, as otter-export names it; a binary
// gets the clone's name after its own, so it can't collide with the
// source's.
func cloneExportDest(record ExportRecord, cloneName string) string {
	dir, base := filepath.Dir(record.Path), filepath.Base(record.Path)
	if record.Kind == exportKindBinary {
		return filepath.Join(dir, base+"-"+cloneName)
	}
	owner := record.Owner
	sourceKey := containermanager.ContainerKey(owner.Manager, owner.Rootful, owner.Container)
	cloneKey := containermanager.ContainerKey(owner.Manager, owner.Rootful, cloneName)
	if rest, ok := strings.CutPrefix(base, sourceKey+"-"); ok {
		return filepath.Join(dir, cloneKey+"-"+rest)
	}
	return record.Path
}
