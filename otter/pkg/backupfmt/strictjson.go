package backupfmt

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	jsonKeyCreatedAt = "created_at"
	jsonKeyManager   = "manager"
	jsonKeyKind      = "kind"
	jsonKeyRootful   = "rootful"
	jsonKeyVersion   = "version"
	jsonKeySource    = "source"
	sourceObjectPath = ".source"
)

// A clone copies its source's filesystem (box) or its image.
const (
	cloneFromBox   = "box"
	cloneFromImage = "image"
)

//nolint:gochecknoglobals // immutable JSON schema tables shared by the strict decoder
var manifestKeys = map[string][]string{
	"": {jsonKeyKind, "profile", jsonKeyVersion, jsonKeyCreatedAt, jsonKeySource, "locked", "exports"},
	sourceObjectPath: {
		"name", "image", jsonKeyManager, jsonKeyRootful, "hostname", "platform", "shell",
		"init", "gpu", "unshare", "home", "home_included", "home_included_reason",
		"volumes", "additional_flags", "extra_packages", "memory", "swap", "cpuset",
		"cpu_threads", "pids_limit", "userns_nolimit", "nopasswd", "always_pull",
		"generate_entry", "pre_init_hooks", "post_init_hooks",
	},
	".source.cloned_from": {jsonKeySource, "from"},
	".source.unshare":     {"devsys", "groups", "ipc", "netns", "process", "host_fs", "tmpfs"},
	".exports[]":          exportRecordKeys,
	".exports[].owner":    exportOwnerKeys,
}

//nolint:gochecknoglobals // immutable JSON schema tables shared by the strict decoder
var exportsKeys = map[string][]string{
	"[]":       exportRecordKeys,
	"[].owner": exportOwnerKeys,
}

//nolint:gochecknoglobals // immutable JSON schema tables shared by the strict decoder
var footerKeys = map[string][]string{
	"": {jsonKeyKind, jsonKeyVersion, "profile", jsonKeyCreatedAt, "generator", "preview"},
	".preview": {
		"container", "image", jsonKeyManager, jsonKeyRootful, "image_bytes", "image_entries",
		"home_present", "home_bytes", "home_entries", "exports", "export_kinds",
		"decoded_image_bytes", "home_file_bytes",
	},
}

//nolint:gochecknoglobals // immutable JSON schema tables shared by the strict decoder
var exportRecordKeys = []string{
	jsonKeyVersion, jsonKeyKind, "path", jsonKeySource, "icon", "requested", "original_name",
	"export_label", "export_path", "exported_as", "sudo", "enter_flags",
	"extra_flags", "skip_ask", jsonKeyCreatedAt, "updated_at", "owner",
}

//nolint:gochecknoglobals // immutable JSON schema tables shared by the strict decoder
var exportOwnerKeys = []string{"container", jsonKeyManager, jsonKeyRootful}

// decodeStrictJSON rejects unknown fields, duplicate keys at every object
// level, missing keys for the configured object paths, leading/trailing
// whitespace, and any bytes after the first JSON value.
func decodeStrictJSON(data []byte, dst any, keys map[string][]string) error {
	if len(data) == 0 {
		return errors.New("empty JSON")
	}
	if isJSONSpace(data[0]) || isJSONSpace(data[len(data)-1]) {
		return errors.New("leading or trailing JSON whitespace")
	}
	if err := checkJSONKeys(data, keys); err != nil {
		return err
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return fmt.Errorf("trailing JSON data: %w", err)
	}
	return nil
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// checkJSONKeys walks the token stream so duplicate keys are detected even
// when encoding/json would otherwise keep the last value silently.
func checkJSONKeys(data []byte, schemas map[string][]string) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := walkJSONValue(dec, "", schemas); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return fmt.Errorf("trailing JSON data: %w", err)
	}
	return nil
}

//nolint:gocognit // strict schema walking keeps each object and array rule local
func walkJSONValue(dec *json.Decoder, objectPath string, schemas map[string][]string) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("invalid JSON token: %w", err)
	}

	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}

	switch delim {
	case '{':
		seen := make(map[string]bool)
		keys := make([]string, 0)
		for dec.More() {
			keyToken, err := dec.Token()
			if err != nil {
				return fmt.Errorf("invalid JSON object key: %w", err)
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("non-string JSON object key at %q", objectPath)
			}
			if seen[key] {
				return fmt.Errorf("duplicate JSON key %q at %q", key, objectPath)
			}
			seen[key] = true
			keys = append(keys, key)
			if err := walkJSONValue(dec, objectPath+"."+key, schemas); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil {
			return fmt.Errorf("unterminated JSON object at %q: %w", objectPath, err)
		}
		if end != json.Delim('}') {
			return fmt.Errorf("expected end of JSON object at %q", objectPath)
		}
		return checkExactJSONKeys(objectPath, keys, schemas)
	case '[':
		for dec.More() {
			if err := walkJSONValue(dec, objectPath+"[]", schemas); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil {
			return fmt.Errorf("unterminated JSON array at %q: %w", objectPath, err)
		}
		if end != json.Delim(']') {
			return fmt.Errorf("expected end of JSON array at %q", objectPath)
		}
		return nil
	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

func checkExactJSONKeys(objectPath string, keys []string, schemas map[string][]string) error {
	required, configured := schemas[objectPath]
	if !configured {
		return nil
	}
	allowed := make(map[string]bool, len(required))
	for _, key := range required {
		allowed[key] = true
	}
	if objectPath == sourceObjectPath {
		// These fields were added to version 1. Earlier archives use the
		// default home mapping and carry no clone origin.
		allowed["home_mapping"] = true
		allowed["cloned_from"] = true
	}
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if !allowed[key] {
			return fmt.Errorf("unknown field %q at %q", key, objectPath)
		}
		seen[key] = true
	}
	for _, key := range required {
		if !seen[key] {
			return fmt.Errorf("missing JSON key %q at %q", key, objectPath)
		}
	}
	return nil
}

func marshalStrictJSON(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal JSON: %w", err)
	}
	return data, nil
}

func parseManifestJSON(data []byte) (Manifest, error) {
	var manifest Manifest
	if err := decodeStrictJSON(data, &manifest, manifestKeys); err != nil {
		return Manifest{}, fmt.Errorf("manifest.json: %w", err)
	}
	if err := validateManifest(manifest); err != nil {
		return Manifest{}, fmt.Errorf("manifest.json: %w", err)
	}
	return manifest, nil
}

func parseExportsJSON(data []byte) ([]ExportRecord, error) {
	var records []ExportRecord
	if err := decodeStrictJSON(data, &records, exportsKeys); err != nil {
		return nil, fmt.Errorf("exports.json: %w", err)
	}
	if err := validateExports(records); err != nil {
		return nil, fmt.Errorf("exports.json: %w", err)
	}
	return records, nil
}

func validateManifest(m Manifest) error {
	if m.Kind != Kind {
		return fmt.Errorf("invalid kind %q", m.Kind)
	}
	if _, err := ParseProfile(m.Profile); err != nil {
		return err
	}
	if m.Version != Version {
		return fmt.Errorf("%w: invalid version %d", ErrVersion, m.Version)
	}
	if err := validateTimestamp("created_at", m.CreatedAt); err != nil {
		return err
	}
	if err := validateSource(m.Source); err != nil {
		return err
	}
	return validateExports(m.Exports)
}

func validateSource(s Source) error {
	if err := validName("source.name", s.Name); err != nil {
		return err
	}
	if err := checkText("source.image", s.Image, 1, maxImageBytes, true); err != nil {
		return err
	}
	if err := validManager("source.manager", s.Manager); err != nil {
		return err
	}
	if err := validHostname("source.hostname", s.Hostname); err != nil {
		return err
	}
	if err := validShell(s.Shell); err != nil {
		return err
	}
	if err := validGPU(s.GPU); err != nil {
		return err
	}
	if err := validMemory(s.Memory); err != nil {
		return err
	}
	if s.Home != "" {
		if err := validHomePath("source.home", s.Home); err != nil {
			return err
		}
	}
	switch s.HomeIncludedReason {
	case "custom-home", "no-home", "none":
	default:
		return fmt.Errorf("invalid source.home_included_reason %q", s.HomeIncludedReason)
	}
	if s.CPUThreads < 0 || s.CPUThreads > maxCPUThreads {
		return fmt.Errorf("source.cpu_threads out of range: %d", s.CPUThreads)
	}
	return validateSourceOptions(s)
}

// validateSourceOptions checks the create options from the source's record.
func validateSourceOptions(s Source) error {
	if s.PidsLimit < 0 {
		return fmt.Errorf("source.pids_limit out of range: %d", s.PidsLimit)
	}
	switch s.HomeMapping {
	case "", "auto", "acl", "fuse", "chown":
	default:
		return fmt.Errorf("invalid source.home_mapping %q", s.HomeMapping)
	}
	for field, value := range map[string]string{
		"source.platform": s.Platform, "source.swap": s.Swap, "source.cpuset": s.Cpuset,
	} {
		if err := checkText(field, value, 0, maxNameBytes, true); err != nil {
			return err
		}
	}
	for field, items := range map[string][]string{
		"source.volumes":          s.Volumes,
		"source.additional_flags": s.AdditionalFlags,
		"source.extra_packages":   s.ExtraPackages,
	} {
		if err := validList(field, items); err != nil {
			return err
		}
	}
	if err := validHooks("source.pre_init_hooks", s.PreInitHooks); err != nil {
		return err
	}
	if err := validHooks("source.post_init_hooks", s.PostInitHooks); err != nil {
		return err
	}
	if origin := s.ClonedFrom; origin != nil {
		if err := checkText("source.cloned_from.source", origin.Source, 1, maxNameBytes, true); err != nil {
			return err
		}
		if origin.From != cloneFromBox && origin.From != cloneFromImage {
			return fmt.Errorf("invalid source.cloned_from.from %q", origin.From)
		}
	}
	return nil
}

// validList checks a list option: bounded, each item one non-empty line.
func validList(field string, items []string) error {
	if len(items) > maxListItems {
		return fmt.Errorf("too many %s entries: %d", field, len(items))
	}
	for _, item := range items {
		if err := checkText(field, item, 1, maxListItemBytes, false); err != nil {
			return err
		}
	}
	return nil
}

func validateHomeAgreement(m Manifest, homePresent bool) error {
	reason := m.Source.HomeIncludedReason
	switch reason {
	case "custom-home":
		if !m.Source.HomeIncluded || !homePresent || m.Source.Home == "" {
			return fmt.Errorf("home_included_reason %q disagrees with home payload", reason)
		}
	case "no-home":
		if m.Source.HomeIncluded || homePresent {
			return fmt.Errorf("home_included_reason %q disagrees with home payload", reason)
		}
	case "none":
		if m.Source.HomeIncluded || homePresent || m.Source.Home != "" {
			return fmt.Errorf("home_included_reason %q disagrees with home payload", reason)
		}
	default:
		return fmt.Errorf("invalid home_included_reason %q", reason)
	}
	return nil
}

func validateExports(records []ExportRecord) error {
	for i, record := range records {
		if err := validateExport(record); err != nil {
			return fmt.Errorf("exports[%d]: %w", i, err)
		}
	}
	return nil
}

func validateExport(record ExportRecord) error {
	if record.Version != Version {
		return fmt.Errorf("invalid version %d", record.Version)
	}
	switch record.Kind {
	case "app", "binary":
	default:
		return fmt.Errorf("invalid kind %q", record.Kind)
	}
	if err := validExportHostPath("path", record.Path); err != nil {
		return err
	}
	if err := checkText("source", record.Source, 1, maxExportTextBytes, true); err != nil {
		return err
	}
	if err := validExportHostPath("icon", record.Icon); err != nil {
		return err
	}
	if err := checkText("requested", record.Requested, 1, maxExportLabelBytes, true); err != nil {
		return err
	}
	if err := checkText("original_name", record.OriginalName, 0, maxExportLabelBytes, false); err != nil {
		return err
	}
	if err := checkText("export_label", record.ExportLabel, 0, maxExportLabelBytes, false); err != nil {
		return err
	}
	if err := validExportHostPath("export_path", record.ExportPath); err != nil {
		return err
	}
	if err := validName("exported_as", record.ExportedAs); err != nil {
		return err
	}
	if err := checkText("enter_flags", record.EnterFlags, 0, maxExportTextBytes, false); err != nil {
		return err
	}
	if err := checkText("extra_flags", record.ExtraFlags, 0, maxExportTextBytes, false); err != nil {
		return err
	}
	if err := validateTimestamp("created_at", record.CreatedAt); err != nil {
		return err
	}
	if err := validateTimestamp("updated_at", record.UpdatedAt); err != nil {
		return err
	}
	if err := validName("owner.container", record.Owner.Container); err != nil {
		return err
	}
	return validManager("owner.manager", record.Owner.Manager)
}

func validName(field, value string) error {
	if len(value) < 1 || len(value) > maxNameBytes {
		return fmt.Errorf("invalid %s length", field)
	}
	for i := range len(value) {
		c := value[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		digit := c >= '0' && c <= '9'
		if i == 0 && !letter && !digit {
			return fmt.Errorf("invalid %s %q", field, value)
		}
		if i > 0 && !letter && !digit && c != '_' && c != '.' && c != '-' {
			return fmt.Errorf("invalid %s %q", field, value)
		}
	}
	if value == "." || value == ".." {
		return fmt.Errorf("invalid %s %q", field, value)
	}
	return nil
}

func validHostname(field, value string) error {
	if len(value) < 1 || len(value) > maxHostnameBytes {
		return fmt.Errorf("invalid %s length", field)
	}
	for label := range strings.SplitSeq(value, ".") {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("invalid %s %q", field, value)
		}
		for i := range len(label) {
			c := label[i]
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' {
				continue
			}
			return fmt.Errorf("invalid %s %q", field, value)
		}
	}
	return nil
}

func validManager(field, value string) error {
	switch value {
	case "podman", "docker", "nerdctl":
		return nil
	default:
		return fmt.Errorf("invalid %s %q", field, value)
	}
}

func validShell(shell string) error {
	switch shell {
	case "", "bash", "zsh", "fish", "nu":
		return nil
	default:
		return fmt.Errorf("invalid source.shell %q", shell)
	}
}

func validGPU(gpu string) error {
	switch gpu {
	case "", "mesa", "nvidia", "nvidia-toolkit":
		return nil
	default:
		return fmt.Errorf("invalid source.gpu %q", gpu)
	}
}

func validMemory(memory string) error {
	if memory == "" {
		return nil
	}
	if len(memory) > 32 || (memory[len(memory)-1] != 'm' && memory[len(memory)-1] != 'g') {
		return fmt.Errorf("invalid source.memory %q", memory)
	}
	value, err := strconv.ParseUint(memory[:len(memory)-1], 10, 64)
	if err != nil || value == 0 {
		return fmt.Errorf("invalid source.memory %q", memory)
	}
	return nil
}

// validExportHostPath accepts absolute host paths and canonical ~/... forms.
// The `~` is expanded against the restored target home later, never against
// the archive's origin home.
func validExportHostPath(field, value string) error {
	if value == "" {
		return nil
	}
	if len(value) > maxExportTextBytes || !utf8.ValidString(value) {
		return fmt.Errorf("invalid %s", field)
	}
	body := value
	if strings.HasPrefix(value, "~") {
		if !strings.HasPrefix(value, "~/") {
			return fmt.Errorf("invalid %s %q", field, value)
		}
		body = value[1:]
	} else if !path.IsAbs(value) {
		return fmt.Errorf("invalid %s %q", field, value)
	}
	// A clean absolute path cannot contain a ".." element.
	if path.Clean(body) != body || strings.Contains(body, `\`) || strings.ContainsRune(body, 0) {
		return fmt.Errorf("invalid %s %q", field, value)
	}
	return nil
}

func validHomePath(field, value string) error {
	if len(value) > maxHomePathBytes || !path.IsAbs(value) || path.Clean(value) != value {
		return fmt.Errorf("invalid %s %q", field, value)
	}
	if strings.Contains(value, `\`) || strings.Contains(value, "\x00") {
		return fmt.Errorf("invalid %s %q", field, value)
	}
	return nil
}

func validHooks(field, value string) error {
	if len(value) > maxHooksBytes || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return fmt.Errorf("invalid %s", field)
	}
	return nil
}

func checkText(field, value string, minLen, maxLen int, noLeadingDash bool) error {
	if len(value) < minLen || len(value) > maxLen {
		return fmt.Errorf("invalid %s length", field)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("invalid %s encoding", field)
	}
	if strings.IndexFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return fmt.Errorf("invalid %s control character", field)
	}
	if noLeadingDash && strings.HasPrefix(value, "-") {
		return fmt.Errorf("%s must not start with '-'", field)
	}
	return nil
}

func validateTimestamp(field, value string) error {
	if len(value) > 64 {
		return fmt.Errorf("invalid %s length", field)
	}
	if _, err := time.Parse(time.RFC3339, value); err != nil {
		return fmt.Errorf("invalid %s %q: %w", field, value, err)
	}
	return nil
}
