package commands

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/reynard-linux/otter/pkg/config"
)

// createOptionsFromRecord turns a container's record back into the create
// options that made it.
func createOptionsFromRecord(record *CreateRecord) CreateOptions {
	return CreateOptions{
		ContainerImage:          record.Image,
		OCIImage:                record.Image,
		ContainerHostname:       record.Hostname,
		ContainerPlatform:       record.Platform,
		ContainerShell:          record.Shell,
		GPU:                     record.GPU,
		ContainerUserCustomHome: record.Home,
		AdditionalVolumes:       slices.Clone(record.Volumes),
		AdditionalFlags:         slices.Clone(record.AdditionalFlags),
		AdditionalPackages:      slices.Clone(record.ExtraPackages),
		ContainerPreInitHook:    record.PreInitHooks,
		ContainerInitHook:       record.PostInitHooks,
		Memory:                  record.Memory,
		Swap:                    record.Swap,
		Cpuset:                  record.Cpuset,
		CPUThreads:              record.CPUThreads,
		PidsLimit:               record.PidsLimit,
		Init:                    record.Init,
		Rootful:                 record.Rootful,
		NoUsernsLimit:           record.UsernsNoLimit,
		Nopasswd:                record.Nopasswd,
		GenerateEntry:           record.Entry,
		HomeMapping:             record.HomeMapping,
		UnshareDevsys:           record.Unshare.Devsys,
		UnshareGroups:           record.Unshare.Groups,
		UnshareIpc:              record.Unshare.IPC,
		UnshareNetNs:            record.Unshare.Netns,
		UnshareProcess:          record.Unshare.Process,
		UnshareHostFs:           record.Unshare.HostFS,
		UnshareTmpfs:            record.Unshare.Tmpfs,
	}
}

// CloneOverrides are the create flags given to clone. Set holds the names of
// the flags given, as create spells them; unshare-all and initsystem are
// expanded by the caller into the flags they imply.
type CloneOverrides struct {
	Options CreateOptions
	Set     map[string]bool
}

// cloneOverrideFields names, for each create flag, the option it sets.
//
//nolint:gochecknoglobals // immutable flag table
var cloneOverrideFields = map[string]string{
	flagImage:             "ContainerImage",
	"hostname":            "ContainerHostname",
	flagShell:             "ContainerShell",
	flagAlwaysPull:        "ContainerAlwaysPull",
	"home":                "ContainerUserCustomHome",
	"home-mapping":        "HomeMapping",
	"volume":              "AdditionalVolumes",
	"additional-flags":    "AdditionalFlags",
	"additional-packages": "AdditionalPackages",
	"post-init-hooks":     "ContainerInitHook",
	"pre-init-hooks":      "ContainerPreInitHook",
	"initsystem":          "Init",
	"memory":              "Memory",
	"swap":                "Swap",
	"cpuset":              "Cpuset",
	"pids-limit":          "PidsLimit",
	"cpu-threads":         "CPUThreads",
	"gpu":                 "GPU",
	"no-userns-limit":     "NoUsernsLimit",
	"platform":            "ContainerPlatform",
	"unshare-devsys":      "UnshareDevsys",
	"unshare-groups":      "UnshareGroups",
	"unshare-ipc":         "UnshareIpc",
	"unshare-netns":       "UnshareNetNs",
	"unshare-process":     "UnshareProcess",
	"unshare-host-fs":     "UnshareHostFs",
	"unshare-tmpfs":       "UnshareTmpfs",
	flagNoEntry:           "GenerateEntry",
	nopasswdFlag:          "Nopasswd",
}

// CloneOverrideFlags are the create flags a clone can change, by the names
// create gives them.
func CloneOverrideFlags() []string {
	flags := make([]string, 0, len(cloneOverrideFields))
	for flag := range cloneOverrideFields {
		flags = append(flags, flag)
	}
	slices.Sort(flags)
	return flags
}

// flagNoEntry is create's --no-entry, the opposite of GenerateEntry.
const flagNoEntry = "no-entry"

// flagImage is create's --image, and clone's --from image.
const flagImage = "image"

// nopasswdFlag is create's flag for a container without a root password.
const nopasswdFlag = "disable-root-password-i-fully-understand-the-risks-and-accept-the-responsibilities"

// boxRefusedFlags are the create flags that only act on a container's first
// start or on its image, so they can't change a copy of a box.
func boxRefusedFlags() []string {
	return []string{
		flagImage, "platform", flagShell, "initsystem", flagAlwaysPull,
		"pre-init-hooks", "post-init-hooks", "additional-packages",
	}
}

// applyCloneOverrides puts the given flags' options over the source's. A
// list flag replaces the recorded list.
func applyCloneOverrides(base CreateOptions, over CloneOverrides, from string) (CreateOptions, error) {
	keys := make([]string, 0, len(over.Set))
	for key, set := range over.Set {
		if set {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		field, ok := cloneOverrideFields[key]
		if !ok {
			return CreateOptions{}, fmt.Errorf("--%s is not a create option a clone can change", key)
		}
		if from == cloneFromBox && slices.Contains(boxRefusedFlags(), key) {
			return CreateOptions{}, fmt.Errorf(
				"--%s can't change a copy of the box: it only applies on a box's first start; use --from image", key)
		}
		value := reflect.ValueOf(over.Options).FieldByName(field)
		if list, ok := value.Interface().([]string); ok {
			value = reflect.ValueOf(slices.Clone(list))
		}
		reflect.ValueOf(&base).Elem().FieldByName(field).Set(value)
	}
	return base, nil
}

// cloneOverrideValue shows the value a create flag sets in opts, as the
// flag would be given.
func cloneOverrideValue(key string, opts CreateOptions) string {
	field, ok := cloneOverrideFields[key]
	if !ok {
		return ""
	}
	value := reflect.ValueOf(opts).FieldByName(field).Interface()
	switch v := value.(type) {
	case []string:
		return strings.Join(v, " ")
	case bool:
		if key == flagNoEntry {
			v = !v
		}
		return strconv.FormatBool(v)
	default:
		return fmt.Sprint(v)
	}
}

// A clone copies its source's filesystem ("box") or starts from its image
// ("image").
const cloneFromBox = "box"

// defaultHostname is the hostname create gives a container when none is
// set: the configured default, else the host's own, prefixed with the
// container's name when it has its own network namespace.
func defaultHostname(cfg *config.Values, name string, unshareNetNs bool) (string, error) {
	if cfg != nil && cfg.DefaultHostname != "" {
		return cfg.DefaultHostname, nil
	}
	hostname, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("unable to get hostname: %w", err)
	}
	if !unshareNetNs {
		return hostname, nil
	}
	label := config.HostnameLabel(name)
	if derived := label + "." + hostname; config.ValidHostname(derived) {
		return derived, nil
	}
	return label, nil
}

// cloneHostname keeps a hostname the source was given, and leaves the clone
// its own default when the source had only its default.
func cloneHostname(recorded, sourceDefault string) string {
	if recorded == sourceDefault {
		return ""
	}
	return recorded
}

// nextCloneName is the first free name of <source>-clone, <source>-clone-2,
// and so on.
func nextCloneName(source string, exists func(string) bool) string {
	name := source + "-clone"
	for n := 2; exists(name); n++ {
		name = source + "-clone-" + strconv.Itoa(n)
	}
	return name
}
