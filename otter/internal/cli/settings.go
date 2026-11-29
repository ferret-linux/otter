package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	tea "charm.land/bubbletea/v2"
	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
)

func newSettingsCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "settings",
		Aliases: []string{"conf"},
		Usage:   "View/edit otter settings",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:   "list-json",
				Hidden: true,
				Usage:  "print current settings as JSON (GUI bridge)",
			},
			&cli.BoolFlag{
				Name:   "apply-json",
				Hidden: true,
				Usage:  "apply settings from JSON on stdin (GUI bridge)",
			},
		},
		Commands: []*cli.Command{
			{
				Name:  "list", //nolint:goconst // command names stay literal at registration sites
				Usage: "List settings",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: flagJSON, Usage: flagJSONUsage},
				},
				Action: settingsListAction,
			},
			{
				Name:      "get",
				Usage:     "Get one setting",
				ArgsUsage: "<field>",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: flagJSON, Usage: flagJSONUsage},
				},
				Action: settingsGetAction,
			},
			{
				Name:      "set",
				Usage:     "Set one or more settings",
				ArgsUsage: "<field> <value> [field value ...]",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: flagJSON, Usage: flagJSONUsage},
				},
				Action: settingsSetAction,
			},
		},
		Action: settingsAction,
	}
}

func settingsListAction(_ context.Context, cmd *cli.Command) error {
	entries, err := commands.SettingsList()
	if err != nil {
		return fmt.Errorf("list settings: %w", err)
	}
	writer := cmd.Root().Writer
	if cmd.Bool(flagJSON) {
		return writeSettingsJSON(writer, entries)
	}
	for _, entry := range entries {
		printSettingsEntry(writer, entry, "")
	}
	return nil
}

func settingsGetAction(_ context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New("expected exactly one settings field")
	}
	entry, err := commands.SettingsGet(cmd.Args().First())
	if err != nil {
		return fmt.Errorf("get settings: %w", err)
	}
	writer := cmd.Root().Writer
	if cmd.Bool(flagJSON) {
		return writeSettingsJSON(writer, entry)
	}
	printSettingsEntry(writer, entry, "")
	return nil
}

func settingsSetAction(_ context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 2 || len(args)%2 != 0 {
		return errors.New("expected one or more field value pairs")
	}
	pairs := make([]commands.SettingsPair, 0, len(args)/2)
	for i := 0; i < len(args); i += 2 {
		pairs = append(pairs, commands.SettingsPair{Field: args[i], Value: args[i+1]})
	}
	results, err := commands.SettingsSet(pairs)
	if err != nil {
		return fmt.Errorf("set settings: %w", err)
	}
	writer := cmd.Root().Writer
	if cmd.Bool(flagJSON) {
		rows := make([]commands.ActionResult, 0, len(results))
		for _, result := range results {
			rows = append(rows, commands.ActionResult{
				Name:   result.Field,
				Status: result.Status,
				Action: "settings set",
			})
		}
		envelope := commands.NewActionEnvelope("settings set", false, rows, nil)
		if err := commands.WriteActionEnvelope(writer, envelope); err != nil {
			return fmt.Errorf("write settings result: %w", err)
		}
		if !envelope.OK {
			return fmt.Errorf("settings set failed: %d target(s)", envelope.Summary.Failed)
		}
		return nil
	}
	for _, result := range results {
		fmt.Fprintf(writer, "%s %s=%s\n", result.Status, result.Field, result.Value)
	}
	return nil
}

func writeSettingsJSON(writer io.Writer, value any) error {
	enc := json.NewEncoder(writer)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return fmt.Errorf("encode settings JSON: %w", err)
	}
	return nil
}

func printSettingsEntry(writer io.Writer, entry commands.SettingsEntry, prefix string) {
	fmt.Fprintf(writer, "%s%s=%v\n", prefix, entry.Field, entry.Value)
}

func settingsAction(_ context.Context, cmd *cli.Command) error {
	switch {
	case cmd.Bool("list-json"):
		entries, err := commands.SettingsList()
		if err != nil {
			return fmt.Errorf("list settings: %w", err)
		}
		return writeSettingsJSON(os.Stdout, entries)
	case cmd.Bool("apply-json"):
		if err := commands.SettingsApplyJSON(os.Stdin); err != nil {
			return fmt.Errorf("apply settings: %w", err)
		}
		return nil
	}

	m, err := commands.NewSettingsModel()
	if err != nil {
		return fmt.Errorf("failed to start settings editor: %w", err)
	}

	p := tea.NewProgram(m)
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("settings editor exited with error: %w", err)
	}
	return nil
}
