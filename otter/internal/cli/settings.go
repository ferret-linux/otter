package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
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
	if err := commands.RunSettingsList(cmd.Root().Writer, cmd.Bool(flagJSON)); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func settingsGetAction(_ context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New("expected exactly one settings field")
	}
	if err := commands.RunSettingsGet(cmd.Root().Writer, cmd.Args().First(), cmd.Bool(flagJSON)); err != nil {
		return fmt.Errorf("%w", err)
	}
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
	if err := commands.RunSettingsSet(cmd.Root().Writer, pairs, cmd.Bool(flagJSON)); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}

func settingsAction(_ context.Context, _ *cli.Command) error {
	if err := commands.RunSettingsEditor(); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
