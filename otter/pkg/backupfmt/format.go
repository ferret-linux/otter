// Package backupfmt implements the shared container-backup archive format.
//
// An archive is an encoded profile payload followed by metadata at EOF. The
// payload is one pinned-order tar stream (optionally compressed by profile).
// This package owns stream framing, strict validation, checksum verification
// and safe extraction; it deliberately does not own output atomicity, owner
// repair, container-manager operations, or caller-side rollback.
package backupfmt

import "fmt"

// Kind is the value identifying an otter image backup in manifest metadata.
const Kind = "otter-image-backup"

// Version is the only supported archive format version.
const Version = 1

const (
	// ProfileOCL is the raw-tar archive profile identifier.
	ProfileOCL = "ocl"
	// ProfileOCB is the gzip-compressed archive profile identifier.
	ProfileOCB = "ocb"
	// ProfileOCX is the zstd-compressed archive profile identifier.
	ProfileOCX = "ocx"
)

// ParseProfile validates an archive profile identifier.
func ParseProfile(value string) (string, error) {
	switch value {
	case ProfileOCL, ProfileOCB, ProfileOCX:
		return value, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrProfile, value)
	}
}

// ProfileExtension returns the conventional filename extension for a profile.
// The extension is cosmetic: payload magic selects the decoder on restore.
func ProfileExtension(profile string) (string, error) {
	switch profile {
	case ProfileOCL:
		return ".ocl", nil
	case ProfileOCB:
		return ".ocb", nil
	case ProfileOCX:
		return ".ocx", nil
	default:
		return "", fmt.Errorf("%w: %q", ErrProfile, profile)
	}
}

// VersionToken is the exact byte content of the archive-version member.
const VersionToken = "otter-backup-archive-v1" //nolint:gosec // format marker, not a credential

const (
	memberVersion   = "archive-version"
	memberManifest  = "manifest.json"
	memberImage     = "image.tar.gz"
	memberHome      = "home.tar.gz"
	memberExports   = "exports.json"
	memberChecksums = "checksums.sha256"
)

// imageMember and homeMember return the payload member names for a profile.
// The names are part of the wire format: the codec suffix is descriptive only
// and never selects the decoder.
func imageMember(profile string) string {
	switch profile {
	case ProfileOCL:
		return "image.tar"
	case ProfileOCX:
		return "image.tar.zst"
	default:
		return memberImage
	}
}

func homeMember(profile string) string {
	switch profile {
	case ProfileOCL:
		return "home.tar"
	case ProfileOCX:
		return "home.tar.zst"
	default:
		return memberHome
	}
}

// memberOrderFor is the pinned order of outer archive members for a profile.
// home and exports are optional; all other members are required. Exports come
// before payload members so a plan can stop before reading payload bodies.
func memberOrderFor(profile string) []string {
	return []string{
		memberVersion,
		memberManifest,
		memberExports,
		imageMember(profile),
		homeMember(profile),
		memberChecksums,
	}
}

const (
	maxVersionBytes   = 64
	maxManifestBytes  = 1 << 20
	maxExportsBytes   = 1 << 20
	maxChecksumsBytes = 64 << 10

	maxPathBytes = 256

	maxHeaderOverhead = 1 << 20
)

// Header inspection bounds both input and decoded metadata before the first
// payload, including extension headers consumed internally by the tar reader.
const (
	maxHeaderDecodedBytes = maxVersionBytes + maxManifestBytes + maxExportsBytes + maxHeaderOverhead
	maxHeaderEncodedBytes = 2 * maxHeaderDecodedBytes
)

const (
	maxNameBytes        = 128
	maxImageBytes       = 512
	maxHostnameBytes    = 64
	maxHomePathBytes    = 4096
	maxHooksBytes       = 64 << 10
	maxExportTextBytes  = 1024
	maxExportLabelBytes = 256
	maxCPUThreads       = 4096
	maxListItems        = 256
	maxListItemBytes    = 4096
	defaultMaxEntries   = 200000
)

// maxEntries is a variable rather than a constant so the overlay-only test
// probes can exercise the aggregate cap without writing 200000 tar headers.
//
//nolint:gochecknoglobals // overlay-only probes mutate this cap during isolated test runs
var maxEntries = defaultMaxEntries

// dangerousModeBits are stripped (and, on input, rejected) because they can
// turn an extracted archive file into an execution or traversal primitive.
const dangerousModeBits = 0o4000 | 0o2000 | 0o1000 | 0o0002

// Manifest is the complete, required manifest.json schema.
type Manifest struct {
	Kind      string         `json:"kind"`
	Profile   string         `json:"profile"`
	Version   int            `json:"version"`
	CreatedAt string         `json:"created_at"`
	Source    Source         `json:"source"`
	Locked    bool           `json:"locked"`
	Exports   []ExportRecord `json:"exports"`
}

// Source is the complete, required source object inside Manifest.
type Source struct {
	Name string `json:"name"`
	// Image is the registry image the source was created from.
	Image              string   `json:"image"`
	Manager            string   `json:"manager"`
	Rootful            bool     `json:"rootful"`
	Hostname           string   `json:"hostname"`
	Platform           string   `json:"platform"`
	Shell              string   `json:"shell"`
	Init               bool     `json:"init"`
	GPU                string   `json:"gpu"`
	Unshare            Unshare  `json:"unshare"`
	Home               string   `json:"home"`
	HomeIncluded       bool     `json:"home_included"`
	HomeIncludedReason string   `json:"home_included_reason"`
	Volumes            []string `json:"volumes"`
	AdditionalFlags    []string `json:"additional_flags"`
	ExtraPackages      []string `json:"extra_packages"`
	Memory             string   `json:"memory"`
	Swap               string   `json:"swap"`
	Cpuset             string   `json:"cpuset"`
	CPUThreads         int      `json:"cpu_threads"`
	PidsLimit          int      `json:"pids_limit"`
	UsernsNoLimit      bool     `json:"userns_nolimit"`
	Nopasswd           bool     `json:"nopasswd"`
	AlwaysPull         bool     `json:"always_pull"`
	GenerateEntry      bool     `json:"generate_entry"`
	PreInitHooks       string   `json:"pre_init_hooks"`
	PostInitHooks      string   `json:"post_init_hooks"`
	// HomeMapping is the source's home mapping choice; empty where its
	// engine maps users itself.
	HomeMapping string `json:"home_mapping"`
	// ClonedFrom is what the source was cloned from; null when it is not a
	// clone.
	ClonedFrom *CloneOrigin `json:"cloned_from"`
}

// CloneOrigin is the source container a clone was made from, and whether its
// filesystem ("box") or its image ("image") was copied.
type CloneOrigin struct {
	Source string `json:"source"`
	From   string `json:"from"`
}

// Unshare is the complete, required unshare object inside Source.
type Unshare struct {
	Devsys  bool `json:"devsys"`
	Groups  bool `json:"groups"`
	IPC     bool `json:"ipc"`
	Netns   bool `json:"netns"`
	Process bool `json:"process"`
	HostFS  bool `json:"host_fs"`
	Tmpfs   bool `json:"tmpfs"`
}

// ExportRecord is one validated generator-input record in exports.json and
// Manifest.Exports. It never contains wrapper or icon bytes.
type ExportRecord struct {
	Version      int         `json:"version"`
	Kind         string      `json:"kind"`
	Path         string      `json:"path"`
	Source       string      `json:"source"`
	Icon         string      `json:"icon"`
	Requested    string      `json:"requested"`
	OriginalName string      `json:"original_name"`
	ExportLabel  string      `json:"export_label"`
	ExportPath   string      `json:"export_path"`
	ExportedAs   string      `json:"exported_as"`
	Sudo         bool        `json:"sudo"`
	EnterFlags   string      `json:"enter_flags"`
	ExtraFlags   string      `json:"extra_flags"`
	SkipAsk      bool        `json:"skip_ask"`
	CreatedAt    string      `json:"created_at"`
	UpdatedAt    string      `json:"updated_at"`
	Owner        ExportOwner `json:"owner"`
}

// ExportOwner is the full owner tuple used for collision and re-point checks.
// On restore it is regenerated; it is never used to replay archived bytes.
type ExportOwner struct {
	Container string `json:"container"`
	Manager   string `json:"manager"`
	Rootful   bool   `json:"rootful"`
}

// WriteSpec describes one archive to produce. Atomicity and final owner
// repair of the destination are the caller's responsibility.
type WriteSpec struct {
	Manifest     Manifest
	ImageTarPath string
	HomeDir      string
	Exports      []ExportRecord
	// TempDir holds the encoded image and home payloads while the archive is
	// assembled. Empty uses the system temporary directory.
	TempDir string
}

// ProbeInfo is the plan-facing result of bounded, no-apply archive reads.
type ProbeInfo struct {
	Name         string
	Manager      string
	Rootful      bool
	HomeIncluded bool
	Exports      int
}
