package backupfmt

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const (
	gzipHeaderLen = 10
	// zstdWindowSize is the explicit encoder/decoder window chosen for ocx.
	// Benchmarking 1.5 GiB container image tars over the pinned powers of two
	// (8..512 MiB) picked 256 MiB: it produced the smallest output, while
	// 512 MiB tied it byte for byte and doubled encode time. The backup-format
	// docs carry the measured table.
	zstdWindowSize = 256 << 20
	zstdMagic      = 0xFD2FB528
	// zstdMaxFrameHeader is the largest possible zstd frame header: magic,
	// descriptor, window, 4-byte dictionary id and 8-byte content size.
	zstdMaxFrameHeader = 18
	// tarHeaderBlock is the fixed tar header size used for raw-profile sniffing.
	tarHeaderBlock = 512
)

// gzipHeader is the exact 10-byte member header required for ocb. XFL=2 marks
// best compression and OS=255 marks an unknown platform.
//
//nolint:gochecknoglobals // immutable format constant
var gzipHeader = [gzipHeaderLen]byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02, 0xff}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// sniffProfile selects the decoder from payload magic only. Profile names in
// the footer, the manifest, an extension or a --format request never do.
func sniffProfile(reader io.ReaderAt, payloadEnd int64) (string, error) {
	head, err := readPayloadHead(reader, payloadEnd)
	if err != nil {
		return "", err
	}
	if len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b {
		if len(head) < gzipHeaderLen || !bytes.Equal(head[:gzipHeaderLen], gzipHeader[:]) {
			return "", fmt.Errorf("%w: unsupported gzip header", ErrMagic)
		}
		return ProfileOCB, nil
	}
	if len(head) >= 4 && binary.LittleEndian.Uint32(head[:4]) == zstdMagic {
		if _, err := inspectZstdFrameHeader(head); err != nil {
			return "", fmt.Errorf("%w: %w", ErrMagic, err)
		}
		return ProfileOCX, nil
	}
	if err := inspectRawTarHead(head); err != nil {
		return "", fmt.Errorf("%w: no known payload magic: %w", ErrAmbiguousMagic, err)
	}
	return ProfileOCL, nil
}

func readPayloadHead(reader io.ReaderAt, payloadEnd int64) ([]byte, error) {
	if payloadEnd < 2 {
		return nil, fmt.Errorf("%w: payload is too short", ErrTruncated)
	}
	length := int64(zstdMaxFrameHeader)
	if length < tarHeaderBlock {
		length = tarHeaderBlock
	}
	if length > payloadEnd {
		length = payloadEnd
	}
	head := make([]byte, length)
	if _, err := reader.ReadAt(head, 0); err != nil {
		return nil, fmt.Errorf("failed to read payload magic: %w", err)
	}
	return head, nil
}

// inspectRawTarHead accepts only a tar whose first logical member is the
// archive-version marker. The raw profile is never compressed, so the first
// block is also the first member header.
func inspectRawTarHead(head []byte) error {
	if len(head) < tarHeaderBlock {
		return ErrTruncated
	}
	block := head[:tarHeaderBlock]
	magic := string(block[257:263])
	version := string(block[263:265])
	switch magic {
	case "ustar\x00":
		if version != "00" {
			return errors.New("invalid ustar version")
		}
	case "ustar ":
		if version != " \x00" && version != "00" {
			return errors.New("invalid gnu tar version")
		}
	default:
		return errors.New("missing ustar magic")
	}
	if err := validateTarChecksum(block); err != nil {
		return err
	}
	name := block[0:100]
	if index := bytes.IndexByte(name, 0); index >= 0 {
		name = name[:index]
	}
	if string(name) != memberVersion {
		return fmt.Errorf("first member is %q", name)
	}
	return nil
}

func validateTarChecksum(block []byte) error {
	stored := strings.TrimRight(string(block[148:156]), "\x00 ")
	expected, err := strconv.ParseUint(stored, 8, 64)
	if err != nil {
		return errors.New("invalid tar checksum field")
	}
	var unsigned, signed uint64
	for i, value := range block {
		if i >= 148 && i < 156 {
			value = ' '
		}
		unsigned += uint64(value)
		signed += uint64(int64(int8(value)))
	}
	if expected != unsigned && expected != signed {
		return errors.New("invalid tar checksum")
	}
	return nil
}

// newPayloadWriter returns the encoder for a profile payload. Raw profiles use
// the identity codec.
func newPayloadWriter(profile string, w io.Writer) (io.WriteCloser, error) {
	switch profile {
	case ProfileOCL:
		return nopWriteCloser{Writer: w}, nil
	case ProfileOCB:
		return newGzipWriter(w)
	case ProfileOCX:
		return newZstdWriter(w)
	default:
		return nil, fmt.Errorf("%w: %q", ErrProfile, profile)
	}
}

func newGzipWriter(w io.Writer) (*gzip.Writer, error) {
	gz, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return nil, fmt.Errorf("failed to create gzip writer: %w", err)
	}
	gz.Header = gzip.Header{OS: 255}
	return gz, nil
}

func newZstdWriter(w io.Writer) (*zstd.Encoder, error) {
	encoder, err := zstd.NewWriter(w,
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithWindowSize(zstdWindowSize),
		zstd.WithEncoderConcurrency(1),
		zstd.WithEncoderCRC(true),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create zstd writer: %w", err)
	}
	return encoder, nil
}

// newPayloadReader returns the decoder for a profile payload. The caller owns
// trailing checks because raw payloads end at a tar boundary.
func newPayloadReader(profile string, buffered *bufio.Reader) (io.ReadCloser, error) {
	switch profile {
	case ProfileOCL:
		return io.NopCloser(buffered), nil
	case ProfileOCB:
		return newGzipReader(buffered)
	case ProfileOCX:
		return newZstdStream(buffered)
	default:
		return nil, fmt.Errorf("%w: %q", ErrProfile, profile)
	}
}

func newGzipReader(r *bufio.Reader) (*gzip.Reader, error) {
	head, err := r.Peek(gzipHeaderLen)
	if err != nil {
		return nil, fmt.Errorf("%w: truncated gzip header", ErrTruncated)
	}
	if !bytes.Equal(head, gzipHeader[:]) {
		return nil, fmt.Errorf("%w: unsupported gzip header", ErrMagic)
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("invalid gzip stream: %w", err)
	}
	gz.Multistream(false)
	return gz, nil
}

type zstdStream struct {
	decoder *zstd.Decoder
}

//nolint:wrapcheck // io.Reader must return the original error, including io.EOF
func (s *zstdStream) Read(p []byte) (int, error) { return s.decoder.Read(p) }

func (s *zstdStream) Close() error {
	s.decoder.Close()
	return nil
}

func newZstdStream(source *bufio.Reader) (*zstdStream, error) {
	frame, err := newZstdFrameReader(source)
	if err != nil {
		return nil, err
	}
	decoder, err := zstd.NewReader(frame,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxWindow(zstdWindowSize),
		zstd.WithDecodeBuffersBelow(0),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create zstd reader: %w", err)
	}
	return &zstdStream{decoder: decoder}, nil
}

type zstdHeader struct {
	length int
	window uint64
	hasFCS bool
	fcs    uint64
}

// inspectZstdFrameHeader parses and validates the frame header. It rejects
// skippable and legacy frames, reserved bits, dictionaries, missing checksums,
// oversized windows and oversized content sizes.
//
//nolint:funlen,gocognit // every frame-header rule stays in one linear validator
func inspectZstdFrameHeader(head []byte) (zstdHeader, error) {
	if len(head) < 5 {
		return zstdHeader{}, ErrTruncated
	}
	if binary.LittleEndian.Uint32(head[:4]) != zstdMagic {
		return zstdHeader{}, ErrMagic
	}
	descriptor := head[4]
	fcsFlag := descriptor >> 6
	singleSegment := (descriptor >> 5) & 1
	if (descriptor>>4)&1 != 0 || (descriptor>>3)&1 != 0 {
		return zstdHeader{}, errors.New("reserved zstd frame bits are set")
	}
	if (descriptor>>2)&1 == 0 {
		return zstdHeader{}, errors.New("zstd frame is missing a checksum")
	}
	if descriptor&3 != 0 {
		return zstdHeader{}, errors.New("zstd dictionaries are not supported")
	}

	position := 5
	var window uint64
	if singleSegment == 0 {
		if len(head) <= position {
			return zstdHeader{}, ErrTruncated
		}
		descriptorWindow := head[position]
		position++
		exponent := uint64(descriptorWindow >> 3)
		mantissa := uint64(descriptorWindow & 7)
		base := uint64(1) << (10 + exponent)
		window = base + (base/8)*mantissa
	}

	fcsSize := 0
	switch fcsFlag {
	case 0:
		if singleSegment == 1 {
			fcsSize = 1
		}
	case 1:
		fcsSize = 2
	case 2:
		fcsSize = 4
	case 3:
		fcsSize = 8
	}
	header := zstdHeader{hasFCS: fcsSize > 0}
	if fcsSize > 0 {
		if len(head) < position+fcsSize {
			return zstdHeader{}, ErrTruncated
		}
		switch fcsSize {
		case 1:
			header.fcs = uint64(head[position])
		case 2:
			header.fcs = uint64(binary.LittleEndian.Uint16(head[position:])) + 256
		case 4:
			header.fcs = uint64(binary.LittleEndian.Uint32(head[position:]))
		case 8:
			header.fcs = binary.LittleEndian.Uint64(head[position:])
		}
		position += fcsSize
	}
	if singleSegment == 1 {
		window = header.fcs
	}
	if window == 0 || window > zstdWindowSize {
		return zstdHeader{}, fmt.Errorf("zstd window %d is out of bounds", window)
	}
	if header.hasFCS && header.fcs > math.MaxInt64 {
		return zstdHeader{}, fmt.Errorf("%w: zstd content size exceeds integer range", ErrLimitExceeded)
	}
	header.length = position
	header.window = window
	return header, nil
}

type zstdFrameStage uint8

const (
	zstdNextBlock zstdFrameStage = iota
	zstdNextChecksum
	zstdNextDone
)

// zstdFrameReader exposes exactly one zstd frame to the decoder and never
// reads beyond it. The caller can therefore reject concatenated frames and
// trailing bytes by inspecting the underlying buffered reader afterwards.
type zstdFrameReader struct {
	source    *bufio.Reader
	remaining int64
	stage     zstdFrameStage
	done      bool
}

func newZstdFrameReader(source *bufio.Reader) (*zstdFrameReader, error) {
	head, err := source.Peek(zstdMaxFrameHeader)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to read zstd frame header: %w", err)
	}
	header, err := inspectZstdFrameHeader(head)
	if err != nil {
		return nil, fmt.Errorf("invalid zstd frame header: %w", err)
	}
	return &zstdFrameReader{source: source, remaining: int64(header.length), stage: zstdNextBlock}, nil
}

func (r *zstdFrameReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	if r.remaining == 0 {
		if err := r.advance(); err != nil {
			return 0, err
		}
		if r.done {
			return 0, io.EOF
		}
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := io.ReadFull(r.source, p)
	r.remaining -= int64(n)
	if err != nil {
		return n, fmt.Errorf("%w: truncated zstd frame: %w", ErrTruncated, err)
	}
	return n, nil
}

func (r *zstdFrameReader) advance() error {
	switch r.stage {
	case zstdNextBlock:
		header, err := r.source.Peek(3)
		if err != nil {
			return fmt.Errorf("%w: truncated zstd block header", ErrTruncated)
		}
		block := uint32(header[0]) | uint32(header[1])<<8 | uint32(header[2])<<16
		last := block&1 != 0
		blockType := (block >> 1) & 3
		size := int64(block >> 3)
		switch blockType {
		case 0, 2:
			r.remaining = size + 3
		case 1:
			// An RLE block regenerates Block_Size bytes from one byte.
			r.remaining = 1 + 3
		default:
			return errors.New("reserved zstd block type")
		}
		if last {
			r.stage = zstdNextChecksum
		}
		return nil
	case zstdNextChecksum:
		r.remaining = 4
		r.stage = zstdNextDone
		return nil
	case zstdNextDone:
		r.done = true
		return nil
	default:
		return errors.New("invalid zstd frame state")
	}
}
