package config

type ContainerConfig struct {
	Hostname   string `toml:"hostname"`
	Name       string `toml:"name"`
	HomePrefix string `toml:"home-prefix"`
}

type ImagesConfig struct {
	Default                    string `toml:"default"`
	AlwaysPull                 bool   `toml:"always-pull"`
	StalenessWarnThreshold     int    `toml:"staleness-warn-threshold"`
	StalenessAutopullThreshold int    `toml:"staleness-autopull-threshold"`
}

type SettingsConfig struct {
	Shell         string `toml:"shell"`
	InitSystem    bool   `toml:"init-system"`
	Rootful       bool   `toml:"rootful"`
	UsernsNoLimit bool   `toml:"userns-nolimit"`
	ScriptsDir    string `toml:"scripts-dir"`
	HomeMapping   string `toml:"home-mapping"`
	CleanPath     bool   `toml:"clean-path"`
	NoWorkDir     bool   `toml:"no-workdir"`
}

type EphemeralConfig struct {
	DefaultPolicy string `toml:"default-policy"`
}

type PreferencesConfig struct {
	ContainerManager string `toml:"container-manager"`
	SudoProgram      string `toml:"sudo-program"`
	NoEntry          bool   `toml:"no-entry"`
	RemoveHome       bool   `toml:"rm-home"`
}

// FileConfig is the raw, on-disk shape of otter.conf, exported so
// pkg/commands' settings TUI can load, edit, and write back the same
// struct the file loader itself merges — see LoadFileConfig/SaveFileConfig
// in loader.go/writer.go. This is deliberately distinct from Values: a
// Values is a DERIVED/resolved form (e.g. ScriptsDir applies a fallback in
// toValues), so editing it directly would risk baking resolved defaults
// into the user's file as if they had been explicitly set.
type FileConfig struct {
	Container   ContainerConfig   `toml:"container"`
	Images      ImagesConfig      `toml:"images"`
	Settings    SettingsConfig    `toml:"settings"`
	Preferences PreferencesConfig `toml:"preferences"`
	Ephemeral   EphemeralConfig   `toml:"ephemeral"`
}

type Values struct {
	ContainerManagerType       string
	SudoProgram                string
	DefaultContainerImage      string
	DefaultAlwaysPull          bool
	DefaultContainerName       string
	DefaultHostname            string
	DefaultHomePrefix          string
	DefaultShell               string
	DefaultInitSystem          bool
	DefaultRootful             bool
	DefaultNoEntry             bool
	DefaultRemoveHome          bool
	DefaultUsernsNoLimit       bool
	DefaultHomeMapping         string
	DefaultCleanPath           bool
	DefaultNoWorkDir           bool
	DefaultEphemeralPolicy     string
	ScriptsDir                 string
	StalenessWarnThreshold     int
	StalenessAutopullThreshold int
}
