package cli

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/urfave/cli/v3"

	"github.com/ferret-linux/otter/pkg/commands"
	"github.com/ferret-linux/otter/pkg/config"
)

func newSettingsCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "settings",
		Aliases: []string{"cfg"},
		Usage:   "View/edit otter settings",
		Commands: []*cli.Command{
			{
				Name:    "list", //nolint:goconst // command names stay literal at registration sites
				Aliases: []string{"ls"},
				Usage:   "List settings",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
				},
				Action: settingsListAction,
			},
			{
				Name:      "get",
				Aliases:   []string{"pl"},
				Usage:     "Get one setting",
				ArgsUsage: "<field>",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
				},
				Action: settingsGetAction,
			},
			{
				Name:      "set",
				Aliases:   []string{"up"},
				Usage:     "Set one or more settings",
				ArgsUsage: "<field> <value> [field value ...]",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: flagJSON, Aliases: []string{"j"}, Usage: flagJSONUsage},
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
		if err := commands.WriteSettingsJSON(writer, entries); err != nil {
			return fmt.Errorf("%w", err)
		}
		return nil
	}
	for _, entry := range entries {
		fmt.Fprintf(writer, "%s=%v\n", entry.Field, entry.Value)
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
		if err := commands.WriteSettingsJSON(writer, entry); err != nil {
			return fmt.Errorf("%w", err)
		}
		return nil
	}
	fmt.Fprintf(writer, "%s=%v\n", entry.Field, entry.Value)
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
		if err := commands.WriteActionEnvelopeResult(
			writer,
			commands.SettingsSetEnvelope(results),
			nil,
			commands.ActionEnvelopeScope{},
			"settings set failed",
		); err != nil {
			return fmt.Errorf("%w", err)
		}
		return nil
	}
	for _, result := range results {
		fmt.Fprintf(writer, "%s %s=%s\n", result.Status, result.Field, result.Value)
	}
	return nil
}

func settingsAction(_ context.Context, _ *cli.Command) error {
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
