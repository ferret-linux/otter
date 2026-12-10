package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/hoststate"
	"github.com/ferret-linux/otter/pkg/oplock"
	"github.com/ferret-linux/otter/pkg/ui"
)

// errRecordOfAnotherBox is a host record whose creation token differs from
// the box's: it was made for an earlier box with the same ID.
var errRecordOfAnotherBox = errors.New("its host record was made for another box")

// boxRecordDir is this machine's folder in the home of the user otter acts
// for.
func boxRecordDir(ctx context.Context) (string, error) {
	dir, err := hoststate.DirFor(userenv.LoadTargetUserEnvironment(ctx).Home)
	if err != nil {
		return "", fmt.Errorf("find the box records: %w", err)
	}
	return dir, nil
}

// readBoxRecord returns the inspected box's host record; a box without one
// gets the zero record, unlocked and not ephemeral.
func readBoxRecord(
	ctx context.Context, cm containermanager.ContainerManager, inspect *containermanager.InspectResult,
) (hoststate.Record, error) {
	dir, err := boxRecordDir(ctx)
	if err != nil {
		return hoststate.Record{}, err
	}
	return loadBoxRecord(dir, inspect.Key(cm.Name()), inspect.CreationToken)
}

// loadBoxRecord is readBoxRecord in dir, for the box with this creation
// token.
func loadBoxRecord(dir string, key containermanager.BoxKey, token string) (hoststate.Record, error) {
	record, ok, err := hoststate.Load(dir, key)
	if err != nil {
		return hoststate.Record{}, fmt.Errorf("read the host record: %w", err)
	}
	if ok && record.CreationToken != token {
		return hoststate.Record{}, errRecordOfAnotherBox
	}
	return record, nil
}

// updateBoxRecord applies change to the inspected box's host record under
// the box's operation lock; change reports whether it changed anything. An
// empty record is deleted, as a box without one reads the same.
func updateBoxRecord(
	ctx context.Context, cm containermanager.ContainerManager, inspect *containermanager.InspectResult,
	change func(*hoststate.Record) bool,
) error {
	dir, err := boxRecordDir(ctx)
	if err != nil {
		return err
	}
	key := inspect.Key(cm.Name())
	_, release, err := oplock.Hold(ctx, key, "")
	if err != nil {
		return fmt.Errorf("lock the box to update its host record: %w", err)
	}
	defer release()
	record, err := loadBoxRecord(dir, key, inspect.CreationToken)
	if err != nil {
		return err
	}
	if !change(&record) {
		return nil
	}
	if record.Empty() {
		if err := hoststate.Delete(dir, key); err != nil {
			return fmt.Errorf("delete the host record: %w", err)
		}
		return nil
	}
	record.CreationToken = inspect.CreationToken
	if err := hoststate.Save(dir, key, record); err != nil {
		return fmt.Errorf("update the host record: %w", err)
	}
	return nil
}

// deleteBoxRecord deletes the host record and receipt folder of a box the
// engine has removed; token is its creation token. A zero key deletes only
// the receipt folder, for a box whose ID otter never read.
func deleteBoxRecord(ctx context.Context, key containermanager.BoxKey, token string) error {
	dir, err := boxRecordDir(ctx)
	if err != nil {
		return err
	}
	if key.ID != "" {
		if err := hoststate.Delete(dir, key); err != nil {
			return fmt.Errorf("delete the host record: %w", err)
		}
	}
	if token == "" {
		return nil
	}
	return hoststate.RemoveReceiptDir(dir, token) //nolint:wrapcheck // worded by hoststate
}

// makeReceiptDir creates the receipt folder of a box about to be made with
// this creation token.
func makeReceiptDir(ctx context.Context, token string) (string, error) {
	dir, err := boxRecordDir(ctx)
	if err != nil {
		return "", err
	}
	return hoststate.MakeReceiptDir(dir, token) //nolint:wrapcheck // worded by hoststate
}

// removeReceiptDir deletes the receipt folder of a box whose create failed.
func removeReceiptDir(ctx context.Context, token string) {
	if err := deleteBoxRecord(ctx, containermanager.BoxKey{}, token); err != nil {
		ui.DefaultLogger.Warn("could not remove the receipt folder after a failed create", "error", err)
	}
}
