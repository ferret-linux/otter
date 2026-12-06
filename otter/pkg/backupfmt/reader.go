package backupfmt

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"
)

const (
	streamBufferSize = 64 << 10
	tarBlockSize     = 512
	maxHomeFileBytes = 512 << 20
)

type scanMode uint8

const (
	scanHeaders scanMode = iota
	scanVerify
	scanExtract
)

type payloadHandler func(name string, reader io.Reader, size int64, state *scanState) error

type scanState struct {
	totalEntries int
}

func (s *scanState) addEntry() error {
	s.totalEntries++
	if s.totalEntries > maxEntries {
		return fmt.Errorf("archive entry limit of %d exceeded", maxEntries)
	}
	return nil
}

type scanResult struct {
	manifest     Manifest
	exports      []ExportRecord
	version      string
	checksumData []byte
	checksums    map[string]string
	hashes       map[string][]byte
	seen         map[string]bool
}

// Archive is a validated archive whose source is held open for streaming
// reads. The source is addressed through a section reader bounded by the
// footer, so every pass reads the same handle. It is not safe for concurrent
// use.
type Archive struct {
	path        string
	source      io.ReaderAt
	closeSource func() error
	size        int64
	payloadEnd  int64
	footer      archiveFooter
	profile     string
	meta        *scanResult
	verified    *scanResult
}

// Open validates the footer and the header/metadata portion of the archive at
// path. It does not hash payloads, decompress nested streams, or extract. The
// caller must Close the archive; the same open handle is reused for every later
// pass so verification and extraction cannot target a replaced path.
func Open(filePath string) (*Archive, error) {
	info, err := os.Lstat(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect archive: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("archive must be a regular file: %s", filePath)
	}
	if info.Size() <= 0 || info.Size() > maxArchiveSize {
		return nil, fmt.Errorf("%w: archive size is out of bounds", ErrLimitExceeded)
	}
	file, err := os.OpenFile(filePath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to open archive: %w", err)
	}
	stat, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("failed to inspect open archive: %w", err)
	}
	if stat.Mode()&os.ModeSymlink != 0 || !stat.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("archive must be a regular file: %s", filePath)
	}
	archive := &Archive{
		path:        filePath,
		source:      file,
		closeSource: file.Close,
		size:        stat.Size(),
	}
	if err := archive.loadHeaders(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return archive, nil
}

// Read validates an archive from an io.Reader. The reader must implement
// io.ReaderAt so every pass reads the same handle; non-seekable readers should
// use Open. compressedLimit is the maximum archive size (0 uses the format
// default).
func Read(reader io.Reader, compressedLimit int64) (*Archive, error) {
	source, ok := reader.(io.ReaderAt)
	if !ok {
		return nil, errors.New("backupfmt.Read requires an io.ReaderAt; use Open for file paths")
	}
	size := compressedLimit
	if seeker, ok := reader.(io.Seeker); ok {
		end, err := seeker.Seek(0, io.SeekEnd)
		if err != nil {
			return nil, fmt.Errorf("failed to size archive: %w", err)
		}
		size = end
	}
	if size <= 0 {
		return nil, errors.New("archive size is required")
	}
	if size > maxArchiveSize || (compressedLimit > 0 && size > compressedLimit) {
		return nil, fmt.Errorf("%w: archive size is out of bounds", ErrLimitExceeded)
	}
	archive := &Archive{
		source:      source,
		closeSource: func() error { return nil },
		size:        size,
	}
	if err := archive.loadHeaders(); err != nil {
		return nil, err
	}
	return archive, nil
}

// Close releases the archive source. It is safe to call more than once.
func (a *Archive) Close() error {
	if a == nil || a.closeSource == nil {
		return nil
	}
	closeSource := a.closeSource
	a.closeSource = nil
	return closeSource()
}

func (a *Archive) scan(mode scanMode, onPayload payloadHandler) (*scanResult, error) {
	if a == nil || a.source == nil {
		return nil, errors.New("archive source is not available")
	}
	section := io.NewSectionReader(a.source, 0, a.payloadEnd)
	return scanArchive(section, a.payloadEnd, a.profile, mode, onPayload)
}

func (a *Archive) loadHeaders() error {
	footer, err := readFooter(a.source, a.size)
	if err != nil {
		return err
	}
	profile, err := sniffProfile(a.source, footer.payloadEnd)
	if err != nil {
		return err
	}
	if footer.meta.Profile != profile {
		return fmt.Errorf("%w: footer %q, payload %q", ErrProfileDisagreement, footer.meta.Profile, profile)
	}
	a.footer = footer
	a.payloadEnd = footer.payloadEnd
	a.profile = profile
	result, err := a.scan(scanHeaders, nil)
	if err != nil {
		return err
	}
	a.meta = result
	return nil
}

func (a *Archive) activeMeta() *scanResult {
	if a.verified != nil {
		return a.verified
	}
	return a.meta
}

// Profile returns the sniffed archive profile.
func (a *Archive) Profile() string {
	if a == nil {
		return ""
	}
	return a.profile
}

// Verify hashes the encoded payload against the footer and then streams the
// whole payload, checking every member digest against checksums.sha256. Apply
// must call it before using any metadata to make create, home, or export
// decisions. It writes nothing and never decompresses nested payload streams.
func (a *Archive) Verify() error {
	if a.activeMeta() == nil {
		return errors.New("archive metadata is not loaded")
	}
	got, err := hashPayloadSection(a.source, a.payloadEnd)
	if err != nil {
		return err
	}
	if got != a.footer.payloadSHA {
		return fmt.Errorf("%w: payload checksum mismatch", ErrPayloadDigest)
	}
	result, err := a.scan(scanVerify, nil)
	if err != nil {
		return fmt.Errorf("checksum verification failed: %w", err)
	}
	a.verified = result
	return nil
}

// Probe returns the plan-facing view of an archive. It performs no temp-file
// creation, payload buffering, inner payload decompression, or extraction.
func (a *Archive) Probe() (ProbeInfo, error) {
	meta := a.activeMeta()
	if meta == nil {
		return ProbeInfo{}, errors.New("archive metadata is not loaded")
	}
	return ProbeInfo{
		Name:         meta.manifest.Source.Name,
		Manager:      meta.manifest.Source.Manager,
		Rootful:      meta.manifest.Source.Rootful,
		HomeIncluded: meta.manifest.Source.HomeIncluded,
		Exports:      len(meta.exports),
		ArchivePath:  a.path,
	}, nil
}

// StagingSizes holds the archive size and its advisory decoded byte counts.
type StagingSizes struct {
	ArchiveBytes  int64
	ImageTarBytes int64
	HomeFileBytes int64
}

// RestoreStagingSizes returns byte counts for inspection.
func (a *Archive) RestoreStagingSizes() StagingSizes {
	preview := a.footer.meta.Preview
	return StagingSizes{ArchiveBytes: a.size, ImageTarBytes: preview.DecodedImageBytes, HomeFileBytes: preview.HomeFileBytes}
}

// Manifest returns a copy of the active manifest. In apply mode it is the
// checksum-verified manifest after Verify; in plan mode it is header-only.
func (a *Archive) Manifest() (Manifest, error) {
	meta := a.activeMeta()
	if meta == nil {
		return Manifest{}, errors.New("archive metadata is not loaded")
	}
	manifest := meta.manifest
	manifest.Exports = cloneExports(manifest.Exports)
	return manifest, nil
}

// Exports returns a copy of the active export records.
func (a *Archive) Exports() ([]ExportRecord, error) {
	meta := a.activeMeta()
	if meta == nil {
		return nil, errors.New("archive metadata is not loaded")
	}
	return cloneExports(meta.exports), nil
}

func cloneExports(records []ExportRecord) []ExportRecord {
	if records == nil {
		return nil
	}
	cloned := make([]ExportRecord, len(records))
	copy(cloned, records)
	return cloned
}

// Extract writes verified payloads only. It verifies first when the caller has
// not already done so, and rechecks the in-memory digests after scanning so a
// source changed between passes cannot be extracted.
//
// homeDir must be an existing, empty, non-symlinked directory and is used only
// when the archive contains a home payload. imageTarPath must be an absolute path
// whose parent has no symlink components and which does not yet exist. All
// created paths are owned by the caller: remove them on success or failure
// when they are no longer needed. This package never deletes them implicitly.
func (a *Archive) Extract(homeDir, imageTarPath string) error {
	meta := a.activeMeta()
	if meta == nil {
		return errors.New("archive metadata is not loaded")
	}
	if a.verified == nil {
		if err := a.Verify(); err != nil {
			return err
		}
		meta = a.verified
	}
	if err := preflightExtract(a.profile, meta, homeDir, imageTarPath); err != nil {
		return err
	}

	imageName := imageMember(a.profile)
	homeName := homeMember(a.profile)
	handler := func(name string, reader io.Reader, size int64, state *scanState) error {
		switch name {
		case imageName:
			return extractImagePayload(a.profile, reader, size, imageTarPath, state)
		case homeName:
			return extractHomePayload(a.profile, reader, size, homeDir, state)
		default:
			return fmt.Errorf("unexpected payload member %s", name)
		}
	}
	extracted, err := a.scan(scanExtract, handler)
	if err != nil {
		return err
	}
	if a.verified != nil {
		return compareVerifiedHashes(extracted, a.verified)
	}
	return nil
}

func compareVerifiedHashes(extracted, verified *scanResult) error {
	if len(extracted.hashes) != len(verified.hashes) {
		return errors.New("archive changed during extraction")
	}
	for name, want := range verified.hashes {
		got, ok := extracted.hashes[name]
		if !ok || !bytes.Equal(got, want) {
			return fmt.Errorf("archive changed during extraction of %s", name)
		}
	}
	return nil
}

func preflightExtract(profile string, meta *scanResult, homeDir, imageTarPath string) error {
	if err := checkImageDestination(imageTarPath); err != nil {
		return err
	}
	if meta.seen[homeMember(profile)] {
		if err := checkQuarantineDir(homeDir); err != nil {
			return err
		}
	}
	return nil
}

//nolint:funlen,gocognit,gocyclo,cyclop // strict streaming validation keeps every cap and ordering rule local
func scanArchive(source io.Reader, payloadEnd int64, profile string, mode scanMode, onPayload payloadHandler) (*scanResult, error) {
	if payloadEnd <= 0 || payloadEnd > archivePayloadLimit(profile) {
		return nil, fmt.Errorf("%w: invalid payload size limit", ErrLimitExceeded)
	}
	if _, err := ParseProfile(profile); err != nil {
		return nil, err
	}
	imageName := imageMember(profile)
	homeName := homeMember(profile)

	compressed := &countingReader{reader: io.LimitReader(source, payloadEnd+1)}
	buffered := bufio.NewReaderSize(compressed, streamBufferSize)
	decoder, err := newPayloadReader(profile, buffered)
	if err != nil {
		return nil, fmt.Errorf("invalid outer %s stream: %w", profile, err)
	}
	defer decoder.Close()

	guarded := newPaxGlobalGuard(decoder)
	monitored := &monitoredReader{
		reader:     guarded,
		compressed: compressed,
		max:        maxOuterDecompressed,
	}
	tarReader := tar.NewReader(monitored)
	state := &scanState{}
	result := &scanResult{
		checksums: make(map[string]string),
		hashes:    make(map[string][]byte),
		seen:      make(map[string]bool),
	}
	lastIndex := -1

	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid outer tar stream: %w", err)
		}
		if err := state.addEntry(); err != nil {
			return nil, err
		}
		if err := validateOuterHeader(header); err != nil {
			return nil, err
		}
		if result.seen[header.Name] {
			return nil, fmt.Errorf("duplicate outer member %q", header.Name)
		}
		index, ok := memberIndex(profile, header.Name)
		if !ok {
			return nil, fmt.Errorf("unexpected outer member %q", header.Name)
		}
		if index <= lastIndex {
			return nil, fmt.Errorf("unexpected outer member order at %q", header.Name)
		}
		lastIndex = index
		result.seen[header.Name] = true

		limit := memberSizeLimit(profile, header.Name)
		if header.Size > limit {
			return nil, fmt.Errorf("%s exceeds size limit", header.Name)
		}

		if mode == scanHeaders {
			switch header.Name {
			case imageName:
				return result, finishHeaders(result, profile)
			case memberVersion, memberManifest, memberExports:
			default:
				return result, finishHeaders(result, profile)
			}
		}

		switch header.Name {
		case memberVersion, memberManifest, memberExports, memberChecksums:
			data, digest, err := readMemberBytes(tarReader, header.Size)
			if err != nil {
				return nil, fmt.Errorf("failed to read %s: %w", header.Name, err)
			}
			if mode != scanHeaders && header.Name != memberChecksums {
				result.hashes[header.Name] = digest
			}
			if err := storeMetadata(result, header.Name, data); err != nil {
				return nil, err
			}
		case imageName, homeName:
			if err := consumePayload(tarReader, header, mode, onPayload, state, result.hashes); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unexpected outer member %q", header.Name)
		}
	}

	if err := checkStreamTrailing(guarded, "outer"); err != nil {
		return nil, err
	}
	if compressed.n > payloadEnd {
		return nil, fmt.Errorf("%w: archive exceeds encoded size limit", ErrLimitExceeded)
	}
	if _, err := buffered.Peek(1); err == nil {
		return nil, fmt.Errorf("%w: trailing data after outer %s stream", ErrTrailingBytes, profile)
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to check outer %s trailing data: %w", profile, err)
	}

	if mode == scanHeaders {
		return result, finishHeaders(result, profile)
	}
	if err := finishScan(result, profile); err != nil {
		return nil, err
	}
	if mode == scanVerify {
		if err := compareChecksums(result, profile); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func consumePayload(tarReader *tar.Reader, header *tar.Header, mode scanMode, onPayload payloadHandler, state *scanState, hashes map[string][]byte) error {
	switch mode {
	case scanHeaders:
		if _, err := io.CopyN(io.Discard, tarReader, header.Size); err != nil {
			return fmt.Errorf("failed to skip %s: %w", header.Name, err)
		}
		return nil
	case scanVerify:
		digest, err := hashPayload(tarReader, header.Size)
		if err != nil {
			return fmt.Errorf("failed to hash %s: %w", header.Name, err)
		}
		hashes[header.Name] = digest
		return nil
	case scanExtract:
		if onPayload == nil {
			return errors.New("payload handler is required for extraction")
		}
		limited := &countingReader{reader: io.LimitReader(tarReader, header.Size)}
		digest := sha256.New()
		payloadReader := io.TeeReader(limited, digest)
		if err := onPayload(header.Name, payloadReader, header.Size, state); err != nil {
			return err
		}
		remaining := header.Size - limited.n
		if remaining < 0 {
			return fmt.Errorf("payload handler read past %s", header.Name)
		}
		if remaining > 0 {
			if _, err := io.CopyN(io.Discard, payloadReader, remaining); err != nil {
				return fmt.Errorf("failed to finish %s: %w", header.Name, err)
			}
		}
		hashes[header.Name] = digest.Sum(nil)
		return nil
	default:
		return fmt.Errorf("unknown scan mode %d", mode)
	}
}

func storeMetadata(result *scanResult, name string, data []byte) error {
	result.seen[name] = true
	switch name {
	case memberVersion:
		if string(data) != VersionToken {
			return fmt.Errorf("%w: invalid archive-version token", ErrMarker)
		}
		result.version = string(data)
	case memberManifest:
		manifest, err := parseManifestJSON(data)
		if err != nil {
			return err
		}
		result.manifest = manifest
	case memberExports:
		records, err := parseExportsJSON(data)
		if err != nil {
			return err
		}
		result.exports = records
	case memberChecksums:
		result.checksumData = data
	}
	return nil
}

// finishHeaders validates only the data a plan is allowed to read: the
// archive-version, manifest.json, optional exports.json and the first payload
// header. Home presence is taken from the full manifest, never from payload
// bytes that a plan must not read.
func finishHeaders(result *scanResult, profile string) error {
	for _, name := range []string{memberVersion, memberManifest, imageMember(profile)} {
		if !result.seen[name] {
			return fmt.Errorf("missing required outer member %s", name)
		}
	}
	if result.version != VersionToken {
		return fmt.Errorf("%w: invalid archive-version token", ErrMarker)
	}
	if result.manifest.Profile != profile {
		return fmt.Errorf("%w: manifest %q, payload %q", ErrProfileDisagreement, result.manifest.Profile, profile)
	}
	if err := validateHomeAgreement(result.manifest, result.manifest.Source.HomeIncluded); err != nil {
		return err
	}
	return validateExportsAgreement(result)
}

func validateExportsAgreement(result *scanResult) error {
	if result.seen[memberExports] {
		if !reflect.DeepEqual(result.manifest.Exports, result.exports) {
			return errors.New("exports.json disagrees with manifest.exports")
		}
		return nil
	}
	if len(result.manifest.Exports) != 0 {
		return errors.New("manifest.exports requires exports.json")
	}
	return nil
}

func finishScan(result *scanResult, profile string) error {
	for _, name := range []string{memberVersion, memberManifest, imageMember(profile), memberChecksums} {
		if !result.seen[name] {
			return fmt.Errorf("missing required outer member %s", name)
		}
	}
	if result.version != VersionToken {
		return fmt.Errorf("%w: invalid archive-version token", ErrMarker)
	}
	if result.manifest.Profile != profile {
		return fmt.Errorf("%w: manifest %q, payload %q", ErrProfileDisagreement, result.manifest.Profile, profile)
	}
	if err := validateHomeAgreement(result.manifest, result.seen[homeMember(profile)]); err != nil {
		return err
	}
	if err := validateExportsAgreement(result); err != nil {
		return err
	}

	checksums, err := parseChecksums(result.checksumData, result.seen, profile)
	if err != nil {
		return err
	}
	result.checksums = checksums
	return nil
}

func compareChecksums(result *scanResult, profile string) error {
	for _, name := range memberOrderFor(profile) {
		if name == memberChecksums || !result.seen[name] {
			continue
		}
		want, ok := result.checksums[name]
		if !ok {
			return fmt.Errorf("%w: missing checksum for %s", ErrChecksumMismatch, name)
		}
		got := hex.EncodeToString(result.hashes[name])
		if want != got {
			return fmt.Errorf("%w: checksum mismatch for %s", ErrChecksumMismatch, name)
		}
	}
	return nil
}

//nolint:gocognit // strict checksum grammar checks stay explicit
func parseChecksums(data []byte, present map[string]bool, profile string) (map[string]string, error) {
	order := memberOrderFor(profile)
	imageName := imageMember(profile)
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("%w: missing final newline", ErrChecksumSyntax)
	}
	lines := bytes.Split(data[:len(data)-1], []byte{'\n'})
	sums := make(map[string]string, len(lines))
	for _, line := range lines {
		if len(line) < 66 {
			return nil, fmt.Errorf("%w: invalid checksum line", ErrChecksumSyntax)
		}
		if line[64] != ' ' || line[65] != ' ' {
			return nil, fmt.Errorf("%w: invalid checksum separator", ErrChecksumSyntax)
		}
		for _, c := range line[:64] {
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return nil, fmt.Errorf("%w: checksum must be 64 lowercase hex characters", ErrChecksumSyntax)
			}
		}
		name := string(line[66:])
		if name == memberChecksums {
			return nil, fmt.Errorf("%w: checksums.sha256 must not cover itself", ErrChecksumSyntax)
		}
		if _, ok := memberIndex(profile, name); !ok {
			return nil, fmt.Errorf("%w: unexpected checksum path %q", ErrChecksumSyntax, name)
		}
		if _, duplicate := sums[name]; duplicate {
			return nil, fmt.Errorf("%w: duplicate checksum path %q", ErrChecksumSyntax, name)
		}
		sums[name] = string(line[:64])
	}

	expected := 0
	for _, name := range order {
		if name == memberChecksums {
			continue
		}
		required := name == memberVersion || name == memberManifest || name == imageName || present[name]
		if required {
			expected++
			if _, ok := sums[name]; !ok {
				return nil, fmt.Errorf("%w: missing checksum for %s", ErrChecksumSyntax, name)
			}
		}
	}
	if len(sums) != expected {
		return nil, fmt.Errorf("%w: extra checksum entry", ErrChecksumSyntax)
	}
	return sums, nil
}

func readMemberBytes(tarReader *tar.Reader, size int64) ([]byte, []byte, error) {
	var buffer bytes.Buffer
	digest := sha256.New()
	writer := io.MultiWriter(&buffer, digest)
	written, err := io.CopyN(writer, tarReader, size)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read member bytes: %w", err)
	}
	if written != size {
		return nil, nil, io.ErrUnexpectedEOF
	}
	return buffer.Bytes(), digest.Sum(nil), nil
}

func hashPayload(tarReader *tar.Reader, size int64) ([]byte, error) {
	digest := sha256.New()
	if _, err := io.CopyN(digest, tarReader, size); err != nil {
		return nil, fmt.Errorf("failed to hash member payload: %w", err)
	}
	return digest.Sum(nil), nil
}

func validateOuterHeader(header *tar.Header) error {
	if err := validateTarPath(header.Name, false); err != nil {
		return err
	}
	return validateTarEntryType(header, false)
}

func validateTarEntryType(header *tar.Header, allowDirectories bool) error {
	if header.Mode&dangerousModeBits != 0 {
		return fmt.Errorf("unsafe mode on tar entry %s", header.Name)
	}
	if header.Typeflag == tar.TypeGNUSparse {
		return fmt.Errorf("sparse tar entry is not allowed: %s", header.Name)
	}
	// Go expands PAX sparse files to TypeReg while retaining these records.
	for key := range header.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") || strings.HasPrefix(key, "SCHILY.sparse.") {
			return fmt.Errorf("sparse tar entry is not allowed: %s", header.Name)
		}
	}
	switch header.Typeflag {
	case tar.TypeReg:
		if header.Linkname != "" {
			return fmt.Errorf("regular tar entry %s has a link target", header.Name)
		}
		return nil
	case tar.TypeDir:
		if !allowDirectories {
			return fmt.Errorf("directories are not allowed for %s", header.Name)
		}
		if header.Linkname != "" {
			return fmt.Errorf("directory tar entry %s has a link target", header.Name)
		}
		return nil
	default:
		return fmt.Errorf("unsupported tar entry type for %s", header.Name)
	}
}

// validateImageEntry accepts regular files and directories in engine archives.
func validateImageEntry(header *tar.Header) error {
	if err := validateTarPath(header.Name, header.Typeflag == tar.TypeDir); err != nil {
		return err
	}
	if err := validateTarEntryType(header, true); err != nil {
		return err
	}
	// Engine image layers can exceed the per-file limit used for custom homes.
	if header.Size > maxImageDecompressed {
		return fmt.Errorf("image tar entry %s exceeds the image size limit", header.Name)
	}
	return nil
}

func validateTarPath(name string, allowDirectories bool) error {
	if name == "" {
		return errors.New("empty tar path")
	}
	if len(name) > maxPathBytes {
		return fmt.Errorf("tar path exceeds %d bytes", maxPathBytes)
	}
	if !utf8.ValidString(name) {
		return errors.New("invalid UTF-8 tar path")
	}
	if strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return fmt.Errorf("control character in tar path %q", name)
	}
	if strings.HasPrefix(name, "/") {
		return fmt.Errorf("absolute tar path %q", name)
	}
	if strings.Contains(name, `\`) {
		return fmt.Errorf("backslash in tar path %q", name)
	}

	trimmed := name
	if strings.HasSuffix(trimmed, "/") {
		if !allowDirectories {
			return fmt.Errorf("trailing slash on regular tar path %q", name)
		}
		trimmed = strings.TrimSuffix(trimmed, "/")
		if trimmed == "" || strings.HasSuffix(trimmed, "/") {
			return fmt.Errorf("invalid tar path %q", name)
		}
	}
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return fmt.Errorf("invalid tar path %q", name)
	}
	if path.Clean(trimmed) != trimmed {
		return fmt.Errorf("non-canonical tar path %q", name)
	}
	for _, part := range strings.Split(trimmed, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("non-canonical tar path %q", name)
		}
	}
	return nil
}

func memberIndex(profile, name string) (int, bool) {
	for i, member := range memberOrderFor(profile) {
		if member == name {
			return i, true
		}
	}
	return 0, false
}

func memberSizeLimit(profile, name string) int64 {
	switch name {
	case memberVersion:
		return maxVersionBytes
	case memberManifest:
		return maxManifestBytes
	case memberExports:
		return maxExportsBytes
	case memberChecksums:
		return maxChecksumsBytes
	case imageMember(profile):
		return imagePayloadLimit(profile)
	case homeMember(profile):
		return homePayloadLimit(profile)
	default:
		return 0
	}
}

type monitoredReader struct {
	reader     io.Reader
	compressed *countingReader
	max        int64
	n          int64
}

//nolint:wrapcheck // io.Reader must return the original error, including io.EOF
func (m *monitoredReader) Read(p []byte) (int, error) {
	n, err := m.reader.Read(p)
	m.n += int64(n)
	if m.n > m.max {
		return n, fmt.Errorf("decompressed stream exceeds %d bytes", m.max)
	}
	if exceedsExpansionRatio(m.n, m.compressed.n) {
		return n, errors.New("expansion ratio exceeds 20:1")
	}
	return n, err
}

// paxGlobalGuard rejects PAX global header blocks before archive/tar can fold
// their records into later entries. It serves bytes in tar-block units so the
// check is always made on a 512-byte boundary.
type paxGlobalGuard struct {
	reader io.Reader
	block  [tarBlockSize]byte
	used   int
}

func newPaxGlobalGuard(reader io.Reader) io.Reader {
	return &paxGlobalGuard{reader: reader}
}

func (g *paxGlobalGuard) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if g.used == tarBlockSize {
		g.used = 0
	}
	if g.used == 0 {
		if _, err := io.ReadFull(g.reader, g.block[:]); err != nil {
			if errors.Is(err, io.EOF) {
				//nolint:wrapcheck // io.EOF must stay unwrapped for tar.Reader
				return 0, err
			}
			return 0, fmt.Errorf("read tar header block: %w", err)
		}
		if isPaxGlobalBlock(g.block[:]) {
			return 0, errors.New("PAX global tar headers are not allowed")
		}
	}
	n := copy(p, g.block[g.used:])
	g.used += n
	return n, nil
}

func isPaxGlobalBlock(block []byte) bool {
	if len(block) < tarBlockSize || block[156] != tar.TypeXGlobalHeader {
		return false
	}
	magic := string(block[257:263])
	return magic == "ustar\x00" || magic == "ustar "
}

type countingReader struct {
	reader io.Reader
	n      int64
}

//nolint:wrapcheck // io.Reader must return the original error, including io.EOF
func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.n += int64(n)
	return n, err
}

type countingWriter struct {
	writer io.Writer
	n      int64
	max    int64
}

//nolint:wrapcheck // io.Writer must return the original error from the wrapped writer
func (c *countingWriter) Write(p []byte) (int, error) {
	if c.max > 0 && c.n+int64(len(p)) > c.max {
		return 0, fmt.Errorf("compressed stream exceeds %d bytes", c.max)
	}
	n, err := c.writer.Write(p)
	c.n += int64(n)
	return n, err
}

func exceedsExpansionRatio(decompressed, compressed int64) bool {
	if compressed <= 0 {
		return decompressed > ratioSlack
	}
	if compressed > (math.MaxInt64-ratioSlack)/maxExpansionRatio {
		return false
	}
	return decompressed > compressed*maxExpansionRatio+ratioSlack
}

func checkImageDestination(filePath string) error {
	if filePath == "" || !filepath.IsAbs(filePath) {
		return errors.New("image tar destination must be an absolute path")
	}
	parent := filepath.Dir(filePath)
	info, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("failed to inspect image destination parent: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("image destination parent must be a real directory")
	}
	if err := checkNoSymlinkComponents(parent); err != nil {
		return err
	}
	if _, err := os.Lstat(filePath); err == nil {
		return fmt.Errorf("image destination already exists: %s", filePath)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("failed to inspect image destination: %w", err)
	}
	return nil
}

func checkQuarantineDir(dir string) error {
	if dir == "" || !filepath.IsAbs(dir) {
		return errors.New("home quarantine directory must be absolute")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("failed to inspect home quarantine directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("home quarantine path must be a real directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read home quarantine directory: %w", err)
	}
	if len(entries) != 0 {
		return errors.New("home quarantine directory must be empty")
	}
	return checkNoSymlinkComponents(dir)
}

func checkNoSymlinkComponents(location string) error {
	current := filepath.Clean(location)
	for {
		info, err := os.Lstat(current)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink component %s", current)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
		current = parent
	}
}

//nolint:gocognit // staged image validation keeps each stream and structural check explicit
func extractImagePayload(profile string, reader io.Reader, size int64, destination string, state *scanState) (err error) {
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("failed to create image destination: %w", err)
	}
	closeFile := true
	defer func() {
		if closeFile {
			_ = file.Close()
		}
		if err != nil {
			_ = os.Remove(destination)
		}
	}()

	// The engine expects its own tar bytes verbatim. Write the whole
	// decompressed stream before validating it: re-tarring its entries would
	// discard the engine's headers and break image load.
	limited := &countingReader{reader: io.LimitReader(reader, size)}
	buffered := bufio.NewReaderSize(limited, streamBufferSize)
	decoder, err := newPayloadReader(profile, buffered)
	if err != nil {
		return fmt.Errorf("invalid inner image payload: %w", err)
	}
	guarded := newPaxGlobalGuard(decoder)
	monitored := &monitoredReader{
		reader:     guarded,
		compressed: limited,
		max:        maxImageDecompressed,
	}
	if _, err := io.Copy(file, monitored); err != nil {
		return fmt.Errorf("failed to stage image tar: %w", err)
	}
	if err := checkStreamTrailing(guarded, "inner image"); err != nil {
		return err
	}
	if _, err := buffered.Peek(1); err == nil {
		return errors.New("trailing data after inner image payload")
	} else if !errors.Is(err, io.EOF) {
		return fmt.Errorf("failed to check inner image payload trailing data: %w", err)
	}
	if err := decoder.Close(); err != nil {
		return fmt.Errorf("failed to close inner image payload: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("failed to close staged image tar: %w", err)
	}
	closeFile = false

	validateFile, err := os.Open(destination)
	if err != nil {
		return fmt.Errorf("failed to reopen staged image tar: %w", err)
	}
	defer validateFile.Close()

	seen := make(map[string]bool)
	tarReader := tar.NewReader(newPaxGlobalGuard(validateFile))
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("invalid image tar: %w", err)
		}
		if err := state.addEntry(); err != nil {
			return err
		}
		if err := validateImageEntry(header); err != nil {
			return err
		}
		name := strings.TrimSuffix(header.Name, "/")
		if seen[name] {
			return fmt.Errorf("duplicate image tar entry %q", header.Name)
		}
		seen[name] = true
		if _, err := io.CopyN(io.Discard, tarReader, header.Size); err != nil {
			return fmt.Errorf("failed to consume image entry %s: %w", header.Name, err)
		}
	}
}

//nolint:gocognit // quarantined home extraction keeps every path and mode check explicit
func extractHomePayload(profile string, reader io.Reader, size int64, root string, state *scanState) error {
	dirModes := make(map[string]os.FileMode)
	err := readInnerPayload(profile, reader, size, maxHomeDecompressed, func(tarReader *tar.Reader) error {
		seen := make(map[string]bool)
		for {
			header, err := tarReader.Next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("invalid home tar: %w", err)
			}
			if err := state.addEntry(); err != nil {
				return err
			}
			if err := validateTarPath(header.Name, true); err != nil {
				return err
			}
			if err := validateTarEntryType(header, true); err != nil {
				return err
			}
			if header.Typeflag == tar.TypeReg && header.Size > maxHomeFileBytes {
				return fmt.Errorf("home tar entry %s exceeds regular file limit", header.Name)
			}
			if header.Mode&dangerousModeBits != 0 {
				return fmt.Errorf("unsafe mode on home entry %s", header.Name)
			}
			if seen[header.Name] {
				return fmt.Errorf("duplicate home tar entry %q", header.Name)
			}
			seen[header.Name] = true

			trimmed := strings.TrimSuffix(header.Name, "/")
			if header.Typeflag == tar.TypeDir {
				if err := safeMkdirAll(root, trimmed); err != nil {
					return err
				}
				dirPath := filepath.Join(root, filepath.FromSlash(trimmed))
				// Keep the directory writable while nested entries are
				// extracted. The archived mode is applied once the whole
				// home tree is in place, so read-only directories can still
				// contain restored children.
				//nolint:gosec // directories need owner search permissions while nested entries are extracted
				if err := os.Chmod(dirPath, 0o700); err != nil {
					return fmt.Errorf("failed to prepare home directory mode: %w", err)
				}
				dirModes[dirPath] = safeMode(header.Mode, true)
				continue
			}

			parent := path.Dir(trimmed)
			if err := safeMkdirAll(root, parent); err != nil {
				return err
			}
			target := filepath.Join(root, filepath.FromSlash(trimmed))
			file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
			if err != nil {
				return fmt.Errorf("failed to create home entry %s: %w", header.Name, err)
			}
			_, copyErr := io.CopyN(file, tarReader, header.Size)
			chmodErr := file.Chmod(safeMode(header.Mode, false))
			closeErr := file.Close()
			if copyErr != nil {
				_ = os.Remove(target)
				return fmt.Errorf("failed to extract home entry %s: %w", header.Name, copyErr)
			}
			if chmodErr != nil {
				_ = os.Remove(target)
				return fmt.Errorf("failed to set home entry mode: %w", chmodErr)
			}
			if closeErr != nil {
				_ = os.Remove(target)
				return fmt.Errorf("failed to close home entry: %w", closeErr)
			}
		}
	})
	if err != nil {
		return err
	}
	return applyHomeDirModes(dirModes)
}

func applyHomeDirModes(dirModes map[string]os.FileMode) error {
	paths := make([]string, 0, len(dirModes))
	for dirPath := range dirModes {
		paths = append(paths, dirPath)
	}
	sort.Slice(paths, func(i, j int) bool {
		left := strings.Count(paths[i], string(os.PathSeparator))
		right := strings.Count(paths[j], string(os.PathSeparator))
		if left != right {
			return left > right
		}
		return paths[i] < paths[j]
	})
	for _, dirPath := range paths {
		info, err := os.Lstat(dirPath)
		if err != nil {
			return fmt.Errorf("inspect home directory %s: %w", dirPath, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("home path component is not a real directory: %s", dirPath)
		}
		if err := os.Chmod(dirPath, dirModes[dirPath]); err != nil {
			return fmt.Errorf("failed to set home directory mode: %w", err)
		}
	}
	return nil
}

func safeMkdirAll(root, relative string) error {
	if relative == "" || relative == "." {
		return nil
	}
	current := root
	for _, part := range strings.Split(relative, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if err := os.Mkdir(current, 0o700); err != nil {
				return fmt.Errorf("failed to create home directory %s: %w", current, err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("failed to inspect home directory %s: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("home path component is not a real directory: %s", current)
		}
	}
	return nil
}

func safeMode(mode int64, directory bool) os.FileMode {
	perm := os.FileMode(uint32(mode&0o777)) &^ os.FileMode(dangerousModeBits)
	if directory {
		if perm&0o700 == 0 {
			perm |= 0o700
		}
		return perm
	}
	if perm == 0 {
		perm = 0o600
	}
	return perm
}

func readInnerPayload(profile string, reader io.Reader, size, maxDecompressed int64, visit func(*tar.Reader) error) error {
	limited := &countingReader{reader: io.LimitReader(reader, size)}
	buffered := bufio.NewReaderSize(limited, streamBufferSize)
	decoder, err := newPayloadReader(profile, buffered)
	if err != nil {
		return fmt.Errorf("invalid inner %s payload: %w", profile, err)
	}
	defer decoder.Close()

	guarded := newPaxGlobalGuard(decoder)
	monitored := &monitoredReader{
		reader:     guarded,
		compressed: limited,
		max:        maxDecompressed,
	}
	if err := visit(tar.NewReader(monitored)); err != nil {
		return err
	}
	if err := checkStreamTrailing(guarded, "inner"); err != nil {
		return err
	}
	if _, err := buffered.Peek(1); err == nil {
		return errors.New("trailing data after inner payload stream")
	} else if !errors.Is(err, io.EOF) {
		return fmt.Errorf("failed to check inner payload trailing data: %w", err)
	}
	return nil
}

// checkStreamTrailing reads at most one byte after the tar end marker. Reading
// all remaining bytes would let a crafted stream defeat the decompressor caps.
func checkStreamTrailing(decoder io.Reader, label string) error {
	n, err := io.CopyN(io.Discard, decoder, 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("invalid %s stream footer: %w", label, err)
	}
	if n > 0 {
		return fmt.Errorf("trailing data after %s tar archive", label)
	}
	return nil
}
