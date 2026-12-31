package cli

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
)

func newDocsCommand(_ *config.Values) *cli.Command {
	return &cli.Command{
		Name:    "docs",
		Aliases: []string{"dc", "man"},
		Usage:   "Browse otter's documentation",
		Action:  docsAction,
	}
}

func docsAction(_ context.Context, _ *cli.Command) error {
	if err := commands.RunDocs(); err != nil {
		return fmt.Errorf("%w", err)
	}
	return nil
}
