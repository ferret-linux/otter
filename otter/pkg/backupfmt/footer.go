package backupfmt

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	footerMagic     = "OTTERMETA1"
	footerMagicLen  = 10
	footerDigestLen = 32
	footerLenLen    = 4
	// footerTrailerLen is the fixed EOF trailer: two digests, the metadata
	// length and the magic. The metadata JSON itself precedes it.
	footerTrailerLen = footerDigestLen*2 + footerLenLen + footerMagicLen
	maxFooterMeta    = 64 << 10
)

// footerMetadata is the look-only metadata stored outside the encoded payload.
// It binds kind, version and profile to the payload and offers advisory hints;
// it never authorizes restore decisions. The full restore manifest stays inside
// the payload.
type footerMetadata struct {
	Kind      string        `json:"kind"`
	Version   int           `json:"version"`
	Profile   string        `json:"profile"`
	CreatedAt string        `json:"created_at"`
	Generator string        `json:"generator"`
	Preview   footerPreview `json:"preview"`
}

// footerPreview is advisory display data. It is not used for restore state.
type footerPreview struct {
	Container    string   `json:"container"`
	Image        string   `json:"image"`
	Manager      string   `json:"manager"`
	Rootful      bool     `json:"rootful"`
	ImageBytes   int64    `json:"image_bytes"`
	ImageEntries int      `json:"image_entries"`
	HomePresent  bool     `json:"home_present"`
	HomeBytes    int64    `json:"home_bytes"`
	HomeEntries  int      `json:"home_entries"`
	Exports      int      `json:"exports"`
	ExportKinds  []string `json:"export_kinds"`
}

// archiveFooter is the parsed trailing metadata plus the boundary it implies.
type archiveFooter struct {
	meta       footerMetadata
	payloadEnd int64
	payloadSHA [footerDigestLen]byte
}

// writeFooter appends the locked metadata footer at EOF.
func writeFooter(w io.Writer, meta footerMetadata, payloadSHA []byte) error {
	if err := validateFooterMetadata(meta); err != nil {
		return err
	}
	if len(payloadSHA) != footerDigestLen {
		return fmt.Errorf("payload digest must be %d bytes", footerDigestLen)
	}
	data, err := marshalStrictJSON(meta)
	if err != nil {
		return err
	}
	if len(data) > maxFooterMeta {
		return fmt.Errorf("archive metadata exceeds %d bytes", maxFooterMeta)
	}
	metaSHA := sha256.Sum256(data)

	var out bytes.Buffer
	out.Grow(len(data) + footerTrailerLen)
	out.Write(data)
	out.Write(metaSHA[:])
	out.Write(payloadSHA)
	var length [footerLenLen]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(data))) //nolint:gosec // length is bounded by maxFooterMeta
	out.Write(length[:])
	out.WriteString(footerMagic)
	if _, err := w.Write(out.Bytes()); err != nil {
		return fmt.Errorf("failed to write archive footer: %w", err)
	}
	return nil
}

// readFooter reads the footer from EOF without searching. The metadata digest
// is always checked; the payload digest is returned for Verify to enforce.
func readFooter(reader io.ReaderAt, size int64) (archiveFooter, error) {
	if size < footerTrailerLen {
		return archiveFooter{}, fmt.Errorf("%w: missing metadata footer", ErrTruncated)
	}
	trailer := make([]byte, footerTrailerLen)
	if _, err := reader.ReadAt(trailer, size-footerTrailerLen); err != nil {
		return archiveFooter{}, fmt.Errorf("failed to read archive footer: %w", err)
	}
	if string(trailer[footerTrailerLen-footerMagicLen:]) != footerMagic {
		return archiveFooter{}, fmt.Errorf("%w: metadata footer marker not at EOF", ErrMagic)
	}
	lengthAt := footerDigestLen * 2
	metaLen := int64(binary.BigEndian.Uint32(trailer[lengthAt : lengthAt+footerLenLen]))
	if metaLen > maxFooterMeta {
		return archiveFooter{}, fmt.Errorf("%w: metadata footer exceeds %d bytes", ErrTruncated, maxFooterMeta)
	}
	if metaLen+footerTrailerLen > size {
		return archiveFooter{}, fmt.Errorf("%w: metadata footer length exceeds archive", ErrTruncated)
	}
	payloadEnd := size - metaLen - footerTrailerLen
	metaJSON := make([]byte, metaLen)
	if _, err := reader.ReadAt(metaJSON, payloadEnd); err != nil {
		return archiveFooter{}, fmt.Errorf("failed to read archive metadata: %w", err)
	}
	metaSHA := sha256.Sum256(metaJSON)
	if !bytes.Equal(metaSHA[:], trailer[:footerDigestLen]) {
		return archiveFooter{}, fmt.Errorf("%w: metadata checksum mismatch", ErrFooterDigest)
	}

	var meta footerMetadata
	if err := decodeStrictJSON(metaJSON, &meta, footerKeys); err != nil {
		return archiveFooter{}, fmt.Errorf("archive metadata: %w", err)
	}
	if err := validateFooterMetadata(meta); err != nil {
		return archiveFooter{}, fmt.Errorf("archive metadata: %w", err)
	}
	footer := archiveFooter{meta: meta, payloadEnd: payloadEnd}
	copy(footer.payloadSHA[:], trailer[footerDigestLen:footerDigestLen*2])
	return footer, nil
}

func validateFooterMetadata(meta footerMetadata) error {
	if meta.Kind != Kind {
		return fmt.Errorf("invalid kind %q", meta.Kind)
	}
	if meta.Version != Version {
		return fmt.Errorf("%w: invalid version %d", ErrVersion, meta.Version)
	}
	if _, err := ParseProfile(meta.Profile); err != nil {
		return err
	}
	if err := validateTimestamp("created_at", meta.CreatedAt); err != nil {
		return err
	}
	if err := checkText("generator", meta.Generator, 1, maxNameBytes, false); err != nil {
		return err
	}
	preview := meta.Preview
	if err := validName("preview.container", preview.Container); err != nil {
		return err
	}
	if err := checkText("preview.image", preview.Image, 1, maxImageBytes, true); err != nil {
		return err
	}
	if err := validManager("preview.manager", preview.Manager); err != nil {
		return err
	}
	if preview.ImageBytes < 0 || preview.HomeBytes < 0 {
		return errors.New("invalid preview byte count")
	}
	if preview.ImageEntries < 0 || preview.HomeEntries < 0 || preview.Exports < 0 {
		return errors.New("invalid preview entry count")
	}
	if preview.ImageEntries > defaultMaxEntries || preview.HomeEntries > defaultMaxEntries || preview.Exports > defaultMaxEntries {
		return fmt.Errorf("%w: preview entry count exceeds limit", ErrLimitExceeded)
	}
	seen := make(map[string]bool, len(preview.ExportKinds))
	for _, kind := range preview.ExportKinds {
		if kind != "app" && kind != "binary" {
			return fmt.Errorf("invalid preview export kind %q", kind)
		}
		if seen[kind] {
			return fmt.Errorf("duplicate preview export kind %q", kind)
		}
		seen[kind] = true
	}
	return nil
}

// sniffProfile selects the decoder from payload magic only. Profile names in
// the footer, the manifest, an extension or a --format request never do.
func sniffProfile(reader io.ReaderAt, payloadEnd int64) (string, error) {
	if payloadEnd < 2 {
		return "", fmt.Errorf("%w: payload is too short", ErrTruncated)
	}
	var head [10]byte
	length := int64(len(head))
	if payloadEnd < length {
		length = payloadEnd
	}
	if _, err := reader.ReadAt(head[:length], 0); err != nil {
		return "", fmt.Errorf("failed to read payload magic: %w", err)
	}
	if head[0] == 0x1f && head[1] == 0x8b {
		return ProfileOCB, nil
	}
	return "", fmt.Errorf("%w: no known payload magic", ErrAmbiguousMagic)
}

// hashPayloadSection hashes exactly the encoded payload bytes before the
// footer. It never decompresses them.
func hashPayloadSection(reader io.ReaderAt, payloadEnd int64) ([footerDigestLen]byte, error) {
	digest := sha256.New()
	section := io.NewSectionReader(reader, 0, payloadEnd)
	if _, err := io.Copy(digest, section); err != nil {
		return [footerDigestLen]byte{}, fmt.Errorf("failed to hash archive payload: %w", err)
	}
	var sum [footerDigestLen]byte
	copy(sum[:], digest.Sum(nil))
	return sum, nil
}
