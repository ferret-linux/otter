package manifest

// Additional holds additional container configuration.
type Additional struct {
	Packages []string `toml:"packages"`
	Volumes  []string `toml:"volumes"`
	Flags    []string `toml:"flags"`
}

// Exported holds exported apps and bins configuration.
type Exported struct {
	Apps []string `toml:"apps"`
	Bins []string `toml:"bins"`
	Path string   `toml:"path"`
}

// Hooks holds pre and post init hooks.
type Hooks struct {
	PreInit  []string `toml:"pre-init"`
	PostInit []string `toml:"post-init"`
}

// Settings holds container behaviour settings.
//
// Lock, Entry, Rootful, and InitSystem are *bool rather than bool so that
// mergeItems (resolve.go) can distinguish "not set in this entry's TOML" (nil)
// from "explicitly set to false" (non-nil pointer to false). Parse finalizes
// Lock and Entry to non-nil, but keeps Rootful and InitSystem nil when unset
// so callers can apply config defaults while still honouring explicit values.
type Settings struct {
	Lock       *bool  `toml:"lock"`
	Entry      *bool  `toml:"entry"`
	Shell      string `toml:"shell"`
	Rootful    *bool  `toml:"rootful"`
	InitSystem *bool  `toml:"init-system"`
	Hostname   string `toml:"hostname"`
}

// Hardware holds resource and hardware settings.
//
// GPU is *string for the same reason as the Settings booleans above: nil
// must mean "never set by this item or any base it includes" so inheritance
// can tell that apart from an explicit value, which a zero-value string
// can't do on its own (unlike Memory, "" is never a real gpu mode anyway).
type Hardware struct {
	Memory    string  `toml:"memory"`
	Swap      string  `toml:"swap"`
	GPU       *string `toml:"gpu"`
	CPU       int     `toml:"cpu"`
	Cpuset    string  `toml:"cpuset"`
	PidsLimit int     `toml:"pids-limit"`
}

// Isolation holds namespace isolation settings.
//
// All fields are *bool for the same reason as the Settings booleans above.
type Isolation struct {
	Netns         *bool `toml:"netns"`
	IPC           *bool `toml:"ipc"`
	Process       *bool `toml:"process"`
	Devsys        *bool `toml:"devsys"`
	Groups        *bool `toml:"groups"`
	All           *bool `toml:"all"`
	HostFs        *bool `toml:"unshare-host-fs"`
	Tmpfs         *bool `toml:"tmpfs"`
	UsernsNoLimit *bool `toml:"userns-nolimit"`
}

// Item represents a single [[container]] entry in the manifest file.
//
// StartNow and ForcePull are *bool for the same reason as the Settings
// booleans above.
//
// Clone names a box to make this one from, as otter clone does. CloneFrom
// is "box" (the default) or "image", and the four home and export choices
// are clone's flags of the same names. A clone item keeps its source's
// create options; only the fields it sets change them.
type Item struct {
	Name           string `toml:"name"`
	Image          string `toml:"image"`
	Clone          string `toml:"clone"`
	CloneFrom      string `toml:"clone-from"`
	ReuseHome      *bool  `toml:"reuse-home"`
	SharedHome     *bool  `toml:"shared-home"`
	DuplicateHome  *bool  `toml:"duplicate-home"`
	IncludeExports *bool  `toml:"include-exports"`
	Home           string `toml:"home"`
	// HomeMapping is create's --home-mapping (auto, acl, fuse or chown).
	HomeMapping string `toml:"home-mapping"`
	StartNow    *bool  `toml:"start-now"`
	// Ephemeral is the box's removal policy, as otter dip's --rm-policy;
	// empty for a normal box.
	Ephemeral  string     `toml:"ephemeral"`
	ForcePull  *bool      `toml:"force-pull"`
	Include    string     `toml:"include"`
	Additional Additional `toml:"additional"`
	Exported   Exported   `toml:"exported"`
	Hooks      Hooks      `toml:"hooks"`
	Settings   Settings   `toml:"settings"`
	Hardware   Hardware   `toml:"hardware"`
	Isolation  Isolation  `toml:"isolation"`
}

// manifest is the top-level TOML structure.
type manifest struct {
	Containers []Item `toml:"container"`
}
