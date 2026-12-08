package containermanager

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// LibDir is otter's directory in a container: the scripts, the helpers the
// images bake in, the hold and anchor mounts, and the container's own flags
// (container.ready, container.official and the like).
const LibDir = "/usr/lib/otter"

// MarkerDir holds the marker files: what otter records about a container and
// reads back from the host. otter copies this directory out whole, so it holds
// only these small files, never a mount or anything large.
const MarkerDir = LibDir + "/markers"

// markerParent is where WriteMarkers extracts its archive. Every image has
// it, so the engine creates the directories down to MarkerDir.
const markerParent = "/usr/lib"

// Marker files recording the create options that no label or engine value
// holds. otter writes all of them right after the engine creates the
// container; an option that was not given leaves its marker empty.
const (
	MarkerPlatform        = "platform"
	MarkerVolumes         = "volumes"
	MarkerOCIImage        = "oci-image"
	MarkerExtraPackages   = "extra-packages"
	MarkerPreInitHooks    = "pre-init-hooks"
	MarkerPostInitHooks   = "post-init-hooks"
	MarkerAdditionalFlags = "additional-flags"
	MarkerClonedFrom      = "cloned-from"
)

// CloneOrigin is what a container was cloned from: the source container and
// whether its filesystem ("box") or its image ("image") was copied. The zero
// value means the container is not a clone.
type CloneOrigin struct {
	Source string `json:"source"`
	From   string `json:"from"`
}

// Home mapping markers. MarkerHomeMapping holds the choice and is written by
// create only where the engine can't map the container user to the host
// user itself (rootless docker and nerdctl); an absent file means it can.
// otter-init writes the others on every boot: the mode in use, why it fell
// back, the path of a running FUSE layer, and the custom home its recursive
// ACL pass ran on.
const (
	MarkerHomeMapping  = "home-mapping"
	MarkerHomeMapped   = "home-mapped"
	MarkerHomeFallback = "home-fallback"
	MarkerHomeLayer    = "home-layer"
	MarkerHomeACL      = "home-acl"
)

// The home mapping choices.
const (
	HomeMappingAuto  = "auto"
	HomeMappingACL   = "acl"
	HomeMappingFUSE  = "fuse"
	HomeMappingChown = "chown"
)

// HomeMappings lists the home mapping choices.
func HomeMappings() []string {
	return []string{HomeMappingAuto, HomeMappingACL, HomeMappingFUSE, HomeMappingChown}
}

// ValidHomeMapping reports whether v is one of the home mapping choices.
func ValidHomeMapping(v string) error {
	switch v {
	case HomeMappingAuto, HomeMappingACL, HomeMappingFUSE, HomeMappingChown:
		return nil
	}
	return fmt.Errorf("invalid home mapping %q: must be one of auto, acl, fuse, chown", v)
}

// MarkerBootstrapped is written by otter-init once a container's first run
// has finished. A container without it has never been set up.
const MarkerBootstrapped = "bootstrapped"

// MarkerLock holds "locked" while the container is locked, and is empty
// otherwise. otter can write a file into a stopped container but never
// delete one, so the lock is a marker's content, never its presence.
const MarkerLock = "lock"

// MarkerEphemeral makes a box ephemeral (see pkg/ephemeral); empty means it
// is not.
const MarkerEphemeral = "ephemeral"

// LockMarker returns the lock marker for the given state, ready for
// WriteMarkers.
func LockMarker(locked bool) map[string][]byte {
	if locked {
		return map[string][]byte{MarkerLock: []byte("locked\n")}
	}
	return map[string][]byte{MarkerLock: {}}
}

// Locked reports whether marker files read back from a container hold the
// lock.
func Locked(files map[string][]byte) bool {
	return strings.TrimSpace(string(files[MarkerLock])) == "locked"
}

// NopasswdMountPath is mounted (from /dev/null) to tell otter-init that the
// user needs no password for sudo.
const NopasswdMountPath = "/run/.nopasswd"

// markerArchiveRoot is the top directory of a marker tar stream: the base
// name of MarkerDir, as the engines' "cp" archives it.
const markerArchiveRoot = "markers"

// Markers are the create options kept in marker files.
type Markers struct {
	Platform        string
	Volumes         []string
	OCIImage        string
	ExtraPackages   []string
	PreInitHooks    string
	PostInitHooks   string
	AdditionalFlags []string
	// HomeMapping is the home mapping choice; empty when the engine maps
	// users itself, and then no file is written.
	HomeMapping string
	ClonedFrom  CloneOrigin
}

// Files encodes the markers, one file per marker name. Single values are one
// line, lists one item per line, hooks byte for byte. An empty HomeMapping
// writes no file.
func (m Markers) Files() (map[string][]byte, error) {
	files := make(map[string][]byte, 8)
	single := map[string]string{MarkerPlatform: m.Platform, MarkerOCIImage: m.OCIImage}
	if m.HomeMapping != "" {
		single[MarkerHomeMapping] = m.HomeMapping
	}
	for name, value := range single {
		if strings.Contains(value, "\n") {
			return nil, fmt.Errorf("%s: value must be a single line", name)
		}
		files[name] = nil
		if value != "" {
			files[name] = []byte(value + "\n")
		}
	}
	lists := map[string][]string{
		MarkerVolumes:         m.Volumes,
		MarkerExtraPackages:   m.ExtraPackages,
		MarkerAdditionalFlags: m.AdditionalFlags,
	}
	for name, items := range lists {
		var buf bytes.Buffer
		for _, item := range items {
			if item == "" || strings.Contains(item, "\n") {
				return nil, fmt.Errorf("%s: items must be non-empty single lines, got %q", name, item)
			}
			buf.WriteString(item)
			buf.WriteByte('\n')
		}
		files[name] = buf.Bytes()
	}
	files[MarkerPreInitHooks] = []byte(m.PreInitHooks)
	files[MarkerPostInitHooks] = []byte(m.PostInitHooks)
	origin, err := m.ClonedFrom.file()
	if err != nil {
		return nil, err
	}
	files[MarkerClonedFrom] = origin
	return files, nil
}

// file encodes the origin as "<source>\n<from>\n", or nothing.
func (o CloneOrigin) file() ([]byte, error) {
	if o == (CloneOrigin{}) {
		return []byte{}, nil
	}
	if o.Source == "" || strings.Contains(o.Source, "\n") || (o.From != "box" && o.From != "image") {
		return nil, fmt.Errorf("%s: invalid origin %q from %q", MarkerClonedFrom, o.Source, o.From)
	}
	return []byte(o.Source + "\n" + o.From + "\n"), nil
}

// ParseMarkers decodes marker files. Every marker must be present, except
// the home-mapping marker, which only some engines have.
func ParseMarkers(files map[string][]byte) (Markers, error) {
	for _, name := range []string{
		MarkerPlatform, MarkerVolumes, MarkerOCIImage, MarkerExtraPackages,
		MarkerPreInitHooks, MarkerPostInitHooks, MarkerAdditionalFlags, MarkerClonedFrom,
	} {
		if _, ok := files[name]; !ok {
			return Markers{}, fmt.Errorf("marker %s/%s is missing", MarkerDir, name)
		}
	}
	var origin CloneOrigin
	if lines := markerLines(files[MarkerClonedFrom]); len(lines) > 0 {
		if len(lines) != 2 {
			return Markers{}, fmt.Errorf("marker %s/%s: want a source and box or image", MarkerDir, MarkerClonedFrom)
		}
		origin = CloneOrigin{Source: lines[0], From: lines[1]}
	}
	return Markers{
		ClonedFrom:      origin,
		Platform:        strings.TrimSuffix(string(files[MarkerPlatform]), "\n"),
		Volumes:         markerLines(files[MarkerVolumes]),
		OCIImage:        strings.TrimSuffix(string(files[MarkerOCIImage]), "\n"),
		ExtraPackages:   markerLines(files[MarkerExtraPackages]),
		PreInitHooks:    string(files[MarkerPreInitHooks]),
		PostInitHooks:   string(files[MarkerPostInitHooks]),
		AdditionalFlags: markerLines(files[MarkerAdditionalFlags]),
		HomeMapping:     strings.TrimSuffix(string(files[MarkerHomeMapping]), "\n"),
	}, nil
}

func markerLines(data []byte) []string {
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// MarkerWriteDest is where an engine's "cp - name:<dest>" extracts the
// stream WriteMarkerTar writes.
const MarkerWriteDest = markerParent

// WriteMarkerTar writes files as a tar stream of "otter/markers/<name>"
// entries, with their directories, ready to be extracted into
// MarkerWriteDest by an engine's "cp".
func WriteMarkerTar(w io.Writer, files map[string][]byte) error {
	tw := tar.NewWriter(w)
	root := strings.TrimPrefix(MarkerDir, markerParent+"/")
	for _, dir := range []string{path.Dir(root), root} {
		if err := tw.WriteHeader(&tar.Header{Name: dir + "/", Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
			return fmt.Errorf("write marker archive: %w", err)
		}
	}
	for name, data := range files {
		if name == "" || strings.ContainsAny(name, "/\\") {
			return fmt.Errorf("invalid marker name %q", name)
		}
		if err := tw.WriteHeader(&tar.Header{
			Name: root + "/" + name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg,
		}); err != nil {
			return fmt.Errorf("write marker archive: %w", err)
		}
		if _, err := tw.Write(data); err != nil {
			return fmt.Errorf("write marker archive: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("write marker archive: %w", err)
	}
	return nil
}

// ReadMarkerTar reads an engine's "cp name:/usr/lib/otter/markers -" stream
// and returns the regular files directly under the archived directory, keyed
// by name. Anything else is skipped.
func ReadMarkerTar(r io.Reader) (map[string][]byte, error) {
	files := map[string][]byte{}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read marker archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		dir, name := path.Split(path.Clean(hdr.Name))
		if path.Clean(dir) != markerArchiveRoot {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("read marker archive: %w", err)
		}
		files[name] = data
	}
}
