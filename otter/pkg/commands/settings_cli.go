package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/ephemeral"
)

// SettingsEntry is the stable machine-readable shape shared by the settings
// CLI and the settings TUI. Field order is part of the JSON contract.
type SettingsEntry struct {
	Section     string   `json:"section"`
	Field       string   `json:"field"`
	Kind        string   `json:"kind"`
	Value       any      `json:"value"`
	Description string   `json:"description"`
	Options     []string `json:"options,omitempty"`
	Numeric     bool     `json:"numeric,omitempty"`
}

// SettingsPair is one field/value argument pair for `settings set`.
type SettingsPair struct {
	Field string
	Value string
}

// SettingsSetResult records whether one pair changed the effective config.
type SettingsSetResult struct {
	Field  string
	Status string
	Value  string
}

// SettingsSetEnvelope converts settings results into the field-scoped action
// envelope used by `settings set --json`.
func SettingsSetEnvelope(results []SettingsSetResult) ActionEnvelope {
	rows := make([]ActionResult, 0, len(results))
	for _, result := range results {
		rows = append(rows, ActionResult{
			Name:   result.Field,
			Status: result.Status,
			Action: actionSettingsSet,
		})
	}
	return NewActionEnvelope(actionSettingsSet, false, rows, nil)
}

// WriteSettingsJSON writes one indented JSON document plus a newline. It is
// the shared output contract for settings list/get --json.
func WriteSettingsJSON(w io.Writer, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode settings JSON: %w", err)
	}
	data = append(data, '\n')
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("failed to write settings JSON: %w", err)
	}
	return nil
}

func settingsEntryFromInternal(e settingsEntry, cfg *config.FileConfig) SettingsEntry {
	result := SettingsEntry{
		Section:     e.section,
		Field:       e.field,
		Description: e.description,
		Numeric:     e.numeric,
		Options:     e.options,
	}
	if e.kind == settingsKindToggle {
		result.Kind = "toggle"
		result.Value = e.getBool(cfg)
	} else {
		result.Kind = "text"
		result.Value = e.getText(cfg)
	}
	return result
}

func settingsEntries(cfg *config.FileConfig) []SettingsEntry {
	entries := make([]SettingsEntry, 0)
	for _, e := range buildSettingsEntries() {
		if !e.isSection {
			entries = append(entries, settingsEntryFromInternal(e, cfg))
		}
	}
	return entries
}

// SettingsList returns every editable field in schema order.
func SettingsList() ([]SettingsEntry, error) {
	cfg, err := config.LoadFileConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to load settings: %w", err)
	}
	return settingsEntries(cfg), nil
}

// SettingsGet returns exactly one field by name.
func SettingsGet(field string) (SettingsEntry, error) {
	cfg, err := config.LoadFileConfig()
	if err != nil {
		return SettingsEntry{}, fmt.Errorf("failed to load settings: %w", err)
	}
	for _, e := range buildSettingsEntries() {
		if !e.isSection && e.field == field {
			return settingsEntryFromInternal(e, cfg), nil
		}
	}
	return SettingsEntry{}, fmt.Errorf("unknown settings field %q", field)
}

// parseSettingsToggle accepts only the literal lowercase spellings used by
// the CLI and the TUI. strconv.ParseBool's extra spellings are deliberately
// not accepted.
func parseSettingsToggle(value string) (bool, error) {
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("settings field expects true or false, got %q", value)
	}
}

// validateSettingsValue is the single validation rule used by the settings
// CLI and TUI. Numeric fields must be non-negative ints; option fields use
// exact membership; a field's check must pass unless the value is empty;
// other text accepts any string, including the empty one.
func validateSettingsValue(e settingsEntry, value string) error {
	if e.kind == settingsKindToggle {
		_, err := parseSettingsToggle(value)
		return err
	}
	if e.numeric {
		if n, err := strconv.Atoi(value); err != nil || n < 0 {
			return fmt.Errorf("settings field %q must be a whole number", e.field)
		}
	}
	if e.check != nil && value != "" {
		if err := e.check(value); err != nil {
			return fmt.Errorf("settings field %q %w", e.field, err)
		}
	}
	if len(e.options) > 0 && !slices.Contains(e.options, value) {
		return fmt.Errorf("settings field %q must be one of: %s", e.field, strings.Join(e.options, ", "))
	}
	return nil
}

// SettingsSet validates all pairs before mutating anything, then applies them
// in argv order under one config lock and writes the effective merged config
// once. This is not a sparse patch.
//
//nolint:gocognit // validation and application stay explicit for auditability
func SettingsSet(pairs []SettingsPair) ([]SettingsSetResult, error) {
	if len(pairs) == 0 {
		return nil, errors.New("expected one or more field value pairs")
	}

	byField := make(map[string]settingsEntry, len(buildSettingsEntries()))
	for _, e := range buildSettingsEntries() {
		if !e.isSection {
			byField[e.field] = e
		}
	}
	results := make([]SettingsSetResult, 0, len(pairs))
	err := config.WithConfigLock(func() error {
		cfg, err := config.LoadFileConfig()
		if err != nil {
			return fmt.Errorf("failed to load settings: %w", err)
		}

		// Validate the whole payload before mutating the loaded config, so a
		// late bad pair cannot leave earlier pairs half-applied.
		seen := make(map[string]struct{}, len(pairs))
		for _, pair := range pairs {
			if _, duplicate := seen[pair.Field]; duplicate {
				return fmt.Errorf("duplicate settings field %q", pair.Field)
			}
			seen[pair.Field] = struct{}{}
			e, ok := byField[pair.Field]
			if !ok {
				return fmt.Errorf("unknown settings field %q", pair.Field)
			}
			if err := validateSettingsValue(e, pair.Value); err != nil {
				return err
			}
		}

		for _, pair := range pairs {
			e := byField[pair.Field]
			before := settingsEntryFromInternal(e, cfg).Value
			if e.kind == settingsKindToggle {
				value, err := parseSettingsToggle(pair.Value)
				if err != nil {
					return err
				}
				e.setBool(cfg, value)
			} else {
				e.setText(cfg, pair.Value)
			}
			after := settingsEntryFromInternal(e, cfg).Value
			status := ActionChanged
			if fmt.Sprint(before) == fmt.Sprint(after) {
				status = ActionUnchanged
			}
			results = append(results, SettingsSetResult{Field: pair.Field, Status: status, Value: pair.Value})
		}
		if err := config.SaveFileConfig(cfg); err != nil {
			return fmt.Errorf("failed to save settings: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to apply settings: %w", err)
	}
	return results, nil
}

// RunSettingsList writes every setting in the selected format.
func RunSettingsList(w io.Writer, jsonOutput bool) error {
	entries, err := SettingsList()
	if err != nil {
		return fmt.Errorf("list settings: %w", err)
	}
	if jsonOutput {
		return WriteSettingsJSON(w, entries)
	}
	for _, entry := range entries {
		fmt.Fprintf(w, "%s=%v\n", entry.Field, entry.Value)
	}
	return nil
}

// RunSettingsGet writes one setting in the selected format.
func RunSettingsGet(w io.Writer, field string, jsonOutput bool) error {
	entry, err := SettingsGet(field)
	if err != nil {
		return fmt.Errorf("get settings: %w", err)
	}
	if jsonOutput {
		return WriteSettingsJSON(w, entry)
	}
	fmt.Fprintf(w, "%s=%v\n", entry.Field, entry.Value)
	return nil
}

// RunSettingsSet applies settings and writes the outcome.
func RunSettingsSet(w io.Writer, pairs []SettingsPair, jsonOutput bool) error {
	results, err := SettingsSet(pairs)
	if err != nil {
		return fmt.Errorf("set settings: %w", err)
	}
	if jsonOutput {
		return WriteActionEnvelopeResult(w, SettingsSetEnvelope(results), nil, ActionEnvelopeScope{}, "settings set failed")
	}
	for _, result := range results {
		fmt.Fprintf(w, "%s %s=%s\n", result.Status, result.Field, result.Value)
	}
	return nil
}

func checkEphemeralPolicy(value string) error {
	if value == "" {
		return nil
	}
	if _, err := ephemeral.ParsePolicy(value); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func checkAbsolutePath(value string) error {
	if !filepath.IsAbs(value) {
		return errors.New("must be an absolute path")
	}
	return nil
}

func checkHostname(value string) error {
	if !config.ValidHostname(value) {
		return errors.New("must be a valid hostname: dot-separated labels of letters, digits and '-'")
	}
	return nil
}

func checkContainerName(value string) error {
	if !validContainerName(value) {
		return errors.New("must be a valid container name: letters, digits, '_', '.' or '-', starting with a letter or digit")
	}
	return nil
}
