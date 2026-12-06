package backupfmt

import (
	"archive/tar"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Write produces one encoded profile payload followed by the metadata footer at
// EOF. The caller owns the output writer: atomic rename, fsync and owner repair
// happen outside this package.
//
//nolint:cyclop,funlen,gocognit,gocyclo,nestif,nonamedreturns // pinned member writing keeps each validation and checksum step explicit
func Write(w io.Writer, spec WriteSpec) (writeErr error) {
	spec, err := normalizeWriteSpec(spec)
	if err != nil {
		return err
	}
	profile := spec.Manifest.Profile
	order := memberOrderFor(profile)
	imageName := imageMember(profile)
	homeName := homeMember(profile)

	payloadDigest := sha256.New()
	payload := &countingWriter{writer: io.MultiWriter(w, payloadDigest), max: archivePayloadLimit(profile)}
	encoder, err := newPayloadWriter(profile, payload)
	if err != nil {
		return err
	}
	outerRaw := &countingWriter{writer: encoder, max: maxOuterDecompressed}
	tw := tar.NewWriter(outerRaw)
	closed := false
	defer func() {
		if closed {
			return
		}
		_ = tw.Close()
		_ = encoder.Close()
	}()
	checkOuter := func() error {
		if exceedsExpansionRatio(outerRaw.n, payload.n) {
			return errors.New("outer archive exceeds expansion ratio limit")
		}
		return nil
	}
	totalEntries := len(order)
	addEntries := func(count int) error {
		totalEntries += count
		if totalEntries > maxEntries {
			return errors.New("archive entry limit exceeded")
		}
		return nil
	}

	hashes := make(map[string][]byte)
	present := map[string]bool{
		memberVersion:   true,
		memberManifest:  true,
		imageName:       true,
		memberChecksums: true,
	}

	versionData := []byte(VersionToken)
	if len(versionData) > maxVersionBytes {
		return fmt.Errorf("%s exceeds %d bytes", memberVersion, maxVersionBytes)
	}
	if writeErr = writeBytesMember(tw, memberVersion, versionData, hashes); writeErr != nil {
		return writeErr
	}
	if writeErr = checkOuter(); writeErr != nil {
		return writeErr
	}

	manifestData, err := marshalStrictJSON(spec.Manifest)
	if err != nil {
		return err
	}
	if int64(len(manifestData)) > maxManifestBytes {
		return fmt.Errorf("%s exceeds %d bytes", memberManifest, maxManifestBytes)
	}
	if writeErr = writeBytesMember(tw, memberManifest, manifestData, hashes); writeErr != nil {
		return writeErr
	}
	if writeErr = checkOuter(); writeErr != nil {
		return writeErr
	}

	if len(spec.Exports) > 0 {
		exportsData, err := marshalStrictJSON(spec.Exports)
		if err != nil {
			return err
		}
		if int64(len(exportsData)) > maxExportsBytes {
			return fmt.Errorf("%s exceeds %d bytes", memberExports, maxExportsBytes)
		}
		if writeErr = writeBytesMember(tw, memberExports, exportsData, hashes); writeErr != nil {
			return writeErr
		}
		if writeErr = checkOuter(); writeErr != nil {
			return writeErr
		}
		present[memberExports] = true
	}

	var imageStats payloadStats
	imageTemp, imageSize, err := compressImageFile(profile, spec.ImageTarPath, &imageStats)
	if err != nil {
		return err
	}
	defer os.Remove(imageTemp)
	if writeErr = addEntries(imageStats.entries); writeErr != nil {
		return writeErr
	}
	if writeErr = writeFileMember(tw, imageName, imageTemp, imageSize, hashes); writeErr != nil {
		return writeErr
	}
	if writeErr = checkOuter(); writeErr != nil {
		return writeErr
	}
	if err := os.Remove(imageTemp); err != nil {
		return fmt.Errorf("failed to remove temporary image payload: %w", err)
	}

	var homeSize int64
	var homeStats payloadStats
	if spec.HomeDir != "" {
		homeTemp, size, err := compressHomeDir(profile, spec.HomeDir, &homeStats)
		if err != nil {
			return err
		}
		homeSize = size
		defer os.Remove(homeTemp)
		if writeErr = addEntries(homeStats.entries); writeErr != nil {
			return writeErr
		}
		if writeErr = writeFileMember(tw, homeName, homeTemp, homeSize, hashes); writeErr != nil {
			return writeErr
		}
		if writeErr = checkOuter(); writeErr != nil {
			return writeErr
		}
		if err := os.Remove(homeTemp); err != nil {
			return fmt.Errorf("failed to remove temporary home payload: %w", err)
		}
		present[homeName] = true
	}

	checksumData, err := buildChecksums(order, hashes, present)
	if err != nil {
		return err
	}
	if writeErr = checkOuter(); writeErr != nil {
		return writeErr
	}
	if writeErr = writeBytesMember(tw, memberChecksums, checksumData, nil); writeErr != nil {
		return writeErr
	}
	if writeErr = tw.Close(); writeErr != nil {
		return fmt.Errorf("failed to finish archive tar stream: %w", writeErr)
	}
	if writeErr = encoder.Close(); writeErr != nil {
		return fmt.Errorf("failed to finish archive payload stream: %w", writeErr)
	}
	closed = true

	meta := buildFooterMetadata(spec, imageSize, homeSize, imageStats, homeStats)
	return writeFooter(w, meta, payloadDigest.Sum(nil))
}

func normalizeWriteSpec(spec WriteSpec) (WriteSpec, error) {
	if err := validateManifest(spec.Manifest); err != nil {
		return spec, err
	}
	if _, err := ParseProfile(spec.Manifest.Profile); err != nil {
		return spec, err
	}

	exports := spec.Exports
	if len(exports) == 0 && len(spec.Manifest.Exports) > 0 {
		exports = spec.Manifest.Exports
	}
	if err := validateExports(exports); err != nil {
		return spec, err
	}
	if len(exports) > 0 {
		spec.Manifest.Exports = exports
	} else {
		spec.Manifest.Exports = []ExportRecord{}
	}

	if err := validateHomeAgreement(spec.Manifest, spec.HomeDir != ""); err != nil {
		return spec, err
	}
	if spec.ImageTarPath == "" {
		return spec, errors.New("image tar path is required")
	}
	spec.Exports = exports
	return spec, nil
}

type payloadStats struct {
	entries      int
	decodedBytes int64
}

func buildFooterMetadata(spec WriteSpec, imageBytes, homeBytes int64, image, home payloadStats) footerMetadata {
	manifest := spec.Manifest
	return footerMetadata{
		Kind:      manifest.Kind,
		Version:   manifest.Version,
		Profile:   manifest.Profile,
		CreatedAt: manifest.CreatedAt,
		Generator: "otter",
		Preview: footerPreview{
			Container:         manifest.Source.Name,
			Image:             manifest.Source.Image,
			Manager:           manifest.Source.Manager,
			Rootful:           manifest.Source.Rootful,
			ImageBytes:        imageBytes,
			DecodedImageBytes: image.decodedBytes,
			ImageEntries:      image.entries,
			HomePresent:       spec.HomeDir != "",
			HomeBytes:         homeBytes,
			HomeFileBytes:     home.decodedBytes,
			HomeEntries:       home.entries,
			Exports:           len(spec.Exports),
			ExportKinds:       exportKinds(spec.Exports),
		},
	}
}

func exportKinds(records []ExportRecord) []string {
	seen := make(map[string]bool, len(records))
	kinds := make([]string, 0, len(records))
	for _, record := range records {
		if seen[record.Kind] {
			continue
		}
		seen[record.Kind] = true
		kinds = append(kinds, record.Kind)
	}
	sort.Strings(kinds)
	return kinds
}

func writeMemberHeader(tw *tar.Writer, name string, size int64) error {
	header := &tar.Header{
		Name:     name,
		Mode:     0o600,
		Size:     size,
		ModTime:  time.Unix(0, 0).UTC(),
		Typeflag: tar.TypeReg,
		Format:   tar.FormatPAX,
	}
	if err := tw.WriteHeader(header); err != nil {
		return fmt.Errorf("failed to write %s header: %w", name, err)
	}
	return nil
}

func writeBytesMember(tw *tar.Writer, name string, data []byte, hashes map[string][]byte) error {
	if err := writeMemberHeader(tw, name, int64(len(data))); err != nil {
		return err
	}

	writer := io.Writer(tw)
	var digest hash.Hash
	if hashes != nil {
		digest = sha256.New()
		writer = io.MultiWriter(tw, digest)
	}
	if _, err := writer.Write(data); err != nil {
		return fmt.Errorf("failed to write %s: %w", name, err)
	}
	if digest != nil {
		hashes[name] = digest.Sum(nil)
	}
	return nil
}

func writeFileMember(tw *tar.Writer, name, source string, size int64, hashes map[string][]byte) error {
	if err := writeMemberHeader(tw, name, size); err != nil {
		return err
	}

	file, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("failed to open %s payload: %w", name, err)
	}
	defer file.Close()

	writer := io.Writer(tw)
	var digest hash.Hash
	if hashes != nil {
		digest = sha256.New()
		writer = io.MultiWriter(tw, digest)
	}
	if _, err := io.CopyN(writer, file, size); err != nil {
		return fmt.Errorf("failed to write %s: %w", name, err)
	}
	if digest != nil {
		hashes[name] = digest.Sum(nil)
	}
	return nil
}

func buildChecksums(order []string, hashes map[string][]byte, present map[string]bool) ([]byte, error) {
	var out strings.Builder
	for _, name := range order {
		if name == memberChecksums {
			continue
		}
		if !present[name] {
			continue
		}
		sum, ok := hashes[name]
		if !ok {
			return nil, fmt.Errorf("missing checksum for %s", name)
		}
		fmt.Fprintf(&out, "%x  %s\n", sum, name)
	}
	if out.Len() > maxChecksumsBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", memberChecksums, maxChecksumsBytes)
	}
	return []byte(out.String()), nil
}

//nolint:funlen,gocognit,nonamedreturns // named returns drive the failure-only temp cleanup
func compressImageFile(profile, imagePath string, stats *payloadStats) (path string, size int64, err error) {
	info, err := os.Lstat(imagePath)
	if err != nil {
		return "", 0, fmt.Errorf("failed to inspect image tar: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("image tar must be a regular file: %s", imagePath)
	}
	if info.Size() > maxImageDecompressed {
		return "", 0, errors.New("image tar exceeds decompressed limit")
	}

	temp, err := os.CreateTemp("", "otter-image-*")
	if err != nil {
		return "", 0, fmt.Errorf("failed to create temporary image payload: %w", err)
	}
	defer func() {
		if err != nil {
			_ = temp.Close()
			_ = os.Remove(temp.Name())
		}
	}()

	source, err := os.OpenFile(imagePath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, fmt.Errorf("failed to open image tar: %w", err)
	}
	defer source.Close()

	compressed := &countingWriter{writer: temp, max: imagePayloadLimit(profile)}
	encoder, err := newPayloadWriter(profile, compressed)
	if err != nil {
		return "", 0, err
	}
	decompressed := &countingReader{reader: source}

	seen := make(map[string]bool)
	teeReader := io.TeeReader(decompressed, encoder)
	guarded := newPaxGlobalGuard(teeReader)
	tarReader := tar.NewReader(guarded)
	for {
		header, readErr := tarReader.Next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", 0, fmt.Errorf("failed to read image tar: %w", readErr)
		}
		if decompressed.n > maxImageDecompressed {
			return "", 0, errors.New("image tar exceeds decompressed limit")
		}
		if exceedsExpansionRatio(decompressed.n, compressed.n) {
			return "", 0, errors.New("image payload exceeds expansion ratio limit")
		}
		if err := validateImageEntry(header); err != nil {
			return "", 0, fmt.Errorf("invalid image tar entry %s: %w", header.Name, err)
		}
		name := strings.TrimSuffix(header.Name, "/")
		if seen[name] {
			return "", 0, fmt.Errorf("duplicate image tar entry %q", header.Name)
		}
		seen[name] = true
		stats.entries++
		if stats.entries > maxEntries {
			return "", 0, errors.New("archive entry limit exceeded while writing image")
		}
		if _, err := io.CopyN(io.Discard, tarReader, header.Size); err != nil {
			return "", 0, fmt.Errorf("failed to copy image tar entry %s: %w", header.Name, err)
		}
		if exceedsExpansionRatio(decompressed.n, compressed.n) {
			return "", 0, errors.New("image payload exceeds expansion ratio limit")
		}
	}
	// tar.Reader stops at its end marker; drain any trailing engine bytes so
	// the image payload remains byte-for-byte identical to the save output.
	if _, err := io.Copy(io.Discard, guarded); err != nil {
		return "", 0, fmt.Errorf("failed to drain image tar: %w", err)
	}
	if decompressed.n > maxImageDecompressed {
		return "", 0, errors.New("image tar exceeds decompressed limit")
	}
	if exceedsExpansionRatio(decompressed.n, compressed.n) {
		return "", 0, errors.New("image payload exceeds expansion ratio limit")
	}
	if err := encoder.Close(); err != nil {
		return "", 0, fmt.Errorf("failed to finish image compression: %w", err)
	}
	if exceedsExpansionRatio(decompressed.n, compressed.n) {
		return "", 0, errors.New("image payload exceeds expansion ratio limit")
	}
	if err := temp.Close(); err != nil {
		return "", 0, fmt.Errorf("failed to close temporary image payload: %w", err)
	}
	stat, err := os.Stat(temp.Name())
	if err != nil {
		return "", 0, fmt.Errorf("failed to stat temporary image payload: %w", err)
	}
	stats.decodedBytes = decompressed.n
	return temp.Name(), stat.Size(), nil
}

//nolint:cyclop,funlen,gocognit,gocyclo,nonamedreturns // named returns drive cleanup; traversal keeps every check explicit
func compressHomeDir(profile, homeDir string, stats *payloadStats) (path string, size int64, err error) {
	if err := checkSourceHomeDir(homeDir); err != nil {
		return "", 0, err
	}

	temp, err := os.CreateTemp("", "otter-home-*")
	if err != nil {
		return "", 0, fmt.Errorf("failed to create temporary home payload: %w", err)
	}
	defer func() {
		if err != nil {
			_ = temp.Close()
			_ = os.Remove(temp.Name())
		}
	}()

	compressed := &countingWriter{writer: temp, max: homePayloadLimit(profile)}
	encoder, err := newPayloadWriter(profile, compressed)
	if err != nil {
		return "", 0, err
	}
	decompressed := &countingWriter{writer: encoder, max: maxHomeDecompressed}
	inner := tar.NewWriter(decompressed)

	walkErr := filepath.WalkDir(homeDir, func(entryPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entryPath == homeDir {
			return nil
		}
		rel, err := filepath.Rel(homeDir, entryPath)
		if err != nil {
			return fmt.Errorf("invalid home entry %s: %w", entryPath, err)
		}
		name := filepath.ToSlash(rel)
		if entry.IsDir() {
			name += "/"
		}
		if err := validateTarPath(name, entry.IsDir()); err != nil {
			return fmt.Errorf("invalid home entry %s: %w", name, err)
		}

		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("failed to inspect home entry %s: %w", entryPath, err)
		}
		mode := info.Mode()
		switch {
		case mode.IsRegular():
		case mode.IsDir():
		default:
			return fmt.Errorf("unsupported home entry type: %s", name)
		}
		if mode.IsRegular() && info.Size() > maxHomeFileBytes {
			return fmt.Errorf("home entry %s exceeds regular file limit", name)
		}

		stats.entries++
		if stats.entries > maxEntries {
			return errors.New("archive entry limit exceeded while writing home")
		}
		header := &tar.Header{
			Name:     name,
			Mode:     int64(mode.Perm() &^ os.FileMode(dangerousModeBits)),
			Size:     info.Size(),
			ModTime:  info.ModTime(),
			Typeflag: tar.TypeReg,
			Format:   tar.FormatPAX,
		}
		if mode.IsDir() {
			header.Typeflag = tar.TypeDir
			header.Size = 0
		}
		if err := inner.WriteHeader(header); err != nil {
			return fmt.Errorf("failed to write home entry %s: %w", name, err)
		}
		if exceedsExpansionRatio(decompressed.n, compressed.n) {
			return errors.New("home payload exceeds expansion ratio limit")
		}
		if !mode.IsRegular() || info.Size() == 0 {
			return nil
		}
		if info.Size() > math.MaxInt64-stats.decodedBytes {
			return errors.New("home file byte count exceeds integer range")
		}
		stats.decodedBytes += info.Size()

		//nolint:gosec // the walk root and each component are checked for symlinks before opening
		file, err := os.OpenFile(entryPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return fmt.Errorf("failed to open home entry %s: %w", entryPath, err)
		}
		buf := make([]byte, 128<<10)
		for {
			n, readErr := file.Read(buf)
			if n > 0 {
				if _, err := inner.Write(buf[:n]); err != nil {
					_ = file.Close()
					return fmt.Errorf("failed to write home entry %s: %w", name, err)
				}
				if exceedsExpansionRatio(decompressed.n, compressed.n) {
					_ = file.Close()
					return errors.New("home payload exceeds expansion ratio limit")
				}
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
			if readErr != nil {
				_ = file.Close()
				return fmt.Errorf("failed to read home entry %s: %w", entryPath, readErr)
			}
		}
		if err := file.Close(); err != nil {
			return fmt.Errorf("failed to close home entry %s: %w", entryPath, err)
		}
		return nil
	})
	if walkErr != nil {
		return "", 0, fmt.Errorf("walk home directory: %w", walkErr)
	}
	if err := inner.Close(); err != nil {
		return "", 0, fmt.Errorf("failed to finish home tar: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return "", 0, fmt.Errorf("failed to finish home compression: %w", err)
	}
	if exceedsExpansionRatio(decompressed.n, compressed.n) {
		return "", 0, errors.New("home payload exceeds expansion ratio limit")
	}
	if err := temp.Close(); err != nil {
		return "", 0, fmt.Errorf("failed to close temporary home payload: %w", err)
	}
	stat, err := os.Stat(temp.Name())
	if err != nil {
		return "", 0, fmt.Errorf("failed to stat temporary home payload: %w", err)
	}
	return temp.Name(), stat.Size(), nil
}

func checkSourceHomeDir(dir string) error {
	if dir == "" {
		return errors.New("home directory is required")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("failed to inspect home directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsDir() {
		return fmt.Errorf("home must be a real directory: %s", dir)
	}
	return checkNoSymlinkComponents(dir)
}
