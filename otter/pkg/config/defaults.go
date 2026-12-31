package config

import (
	"cmp"
	"os"
	"path/filepath"
)

// Autodetect is the preferences value that asks otter to pick the container
// manager or privilege escalator itself.
const Autodetect = "autodetect"

func defaults() FileConfig {
	return FileConfig{
		Container: ContainerConfig{
			Name: "my-container",
		},
		Images: ImagesConfig{
			Default:                    "ghcr.io/reynard-linux/ubuntu-otr:lts",
			StalenessWarnThreshold:     5,
			StalenessAutopullThreshold: 10,
		},
		Preferences: PreferencesConfig{
			ContainerManager: Autodetect,
			SudoProgram:      Autodetect,
		},
	}
}

func toValues(cfg FileConfig) *Values {
	return &Values{
		ContainerManagerType:       cfg.Preferences.ContainerManager,
		SudoProgram:                cfg.Preferences.SudoProgram,
		DefaultContainerImage:      cfg.Images.Default,
		DefaultAlwaysPull:          cfg.Images.AlwaysPull,
		DefaultContainerName:       cfg.Container.Name,
		DefaultHostname:            cfg.Container.Hostname,
		DefaultHomePrefix:          cfg.Container.HomePrefix,
		DefaultShell:               cfg.Settings.Shell,
		DefaultInitSystem:          cfg.Settings.InitSystem,
		DefaultRootful:             cfg.Settings.Rootful,
		DefaultNoEntry:             cfg.Preferences.NoEntry,
		DefaultRemoveHome:          cfg.Preferences.RemoveHome,
		DefaultUsernsNoLimit:       cfg.Settings.UsernsNoLimit,
		DefaultHomeMapping:         cmp.Or(cfg.Settings.HomeMapping, "auto"),
		DefaultCleanPath:           cfg.Settings.CleanPath,
		DefaultNoWorkDir:           cfg.Settings.NoWorkDir,
		DefaultEphemeralPolicy:     cfg.Ephemeral.DefaultPolicy,
		ScriptsDir:                 resolveScriptsDir(cfg.Settings.ScriptsDir),
		StalenessWarnThreshold:     cfg.Images.StalenessWarnThreshold,
		StalenessAutopullThreshold: cfg.Images.StalenessAutopullThreshold,
	}
}

// resolveScriptsDir determines the host directory used to store otter's
// provisioned scripts. The configured value always takes priority; if unset,
// it falls back to $HOME/.local/share/otter. If HOME is also unset, it
// returns an empty string, leaving validation to the caller that actually
// needs the directory (see insidecontainer.ProvisionScripts).
func resolveScriptsDir(configured string) string {
	if configured != "" {
		return configured
	}

	if home := os.Getenv("HOME"); home != "" {
		return filepath.Join(home, ".local", "share", "otter")
	}

	return ""
}
