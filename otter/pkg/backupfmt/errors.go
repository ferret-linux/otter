package backupfmt

import "errors"

// Typed archive sentinels are part of the locked backup-format API. Callers
// map them to user-facing status codes; text remains wrapped for diagnostics.
var (
	ErrMagic               = errors.New("invalid archive magic")
	ErrTruncated           = errors.New("truncated archive")
	ErrAmbiguousMagic      = errors.New("ambiguous archive magic")
	ErrMarker              = errors.New("invalid archive version marker")
	ErrVersion             = errors.New("unsupported archive version")
	ErrProfile             = errors.New("unsupported archive profile")
	ErrProfileDisagreement = errors.New("archive profile disagreement")
	ErrFooterDigest        = errors.New("archive footer digest mismatch")
	ErrPayloadDigest       = errors.New("archive payload checksum mismatch")
	ErrChecksumSyntax      = errors.New("invalid checksum syntax")
	ErrChecksumMismatch    = errors.New("checksum mismatch")
	ErrLimitExceeded       = errors.New("archive limit exceeded")
	ErrTrailingBytes       = errors.New("trailing archive bytes")
	ErrArchiveDefect       = errors.New("archive defect")
	ErrFormatRequest       = errors.New("archive format request mismatch")
)
