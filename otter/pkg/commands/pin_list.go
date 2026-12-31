package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/reynard-linux/otter/pkg/ui"
)

// PinListRow is one desktop launcher otter owns.
type PinListRow struct {
	Container string `json:"container"`
	Engine    string `json:"engine"`
	Rootful   bool   `json:"rootful"`
	Icon      string `json:"icon"`
	Path      string `json:"path"`
}

// listPins returns the launchers otter owns in desktopBaseDir: a canonical
// "[rootful-]<engine>-<name>.desktop" file carrying the pin marker. With
// names, only those containers' launchers.
func listPins(desktopBaseDir string, names []string) ([]PinListRow, error) {
	appsDir := filepath.Join(desktopBaseDir, "applications")
	entries, err := os.ReadDir(appsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return []PinListRow{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", appsDir, err)
	}
	rows := []PinListRow{}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		manager, container, root, ok := parseCanonicalPinName(entry.Name())
		if !ok || (len(names) > 0 && !slices.Contains(names, container)) {
			continue
		}
		path := filepath.Join(appsDir, entry.Name())
		values, err := readDesktopEntry(path)
		if err != nil {
			continue
		}
		if _, owned := values[cleanupPinMarkerKey]; !owned {
			continue
		}
		rows = append(rows, PinListRow{
			Container: container, Engine: manager, Rootful: root, Icon: values["Icon"], Path: path,
		})
	}
	return rows, nil
}

// writePinList prints the rows as JSON or as a table.
func writePinList(w io.Writer, rows []PinListRow, jsonOutput bool) error {
	if jsonOutput {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rows); err != nil {
			return fmt.Errorf("encode pin list: %w", err)
		}
		return nil
	}
	if len(rows) == 0 {
		ui.DefaultLogger.Info("no desktop entries found")
		return nil
	}
	t := ui.NewTable(w, "CONTAINER", "ENGINE", "ROOTFUL", "ICON", "PATH")
	for _, row := range rows {
		t.AddRow(
			[]string{row.Container, row.Engine, strconv.FormatBool(row.Rootful), row.Icon, row.Path},
			[]func(string) string{ui.Teal, ui.Yellow, ui.Dim, ui.Dim, ui.Dim},
		)
	}
	t.Render()
	return nil
}
