// Command fixtures generates backup archives for the container-free e2e suite.
// It uses the production writer so every fixture matches the real framing.
package main

import (
	"archive/tar"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ferret-linux/otter/pkg/backupfmt"
)

const footerTrailerLen = 78

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "fixtures: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	out := flag.String("out", "", "output directory")
	flag.Parse()
	if *out == "" {
		return errors.New("output directory is required")
	}
	if err := os.MkdirAll(*out, 0o750); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}

	imagePath := filepath.Join(*out, "image.tar")
	if err := writeImageTar(imagePath); err != nil {
		return err
	}

	validPath := filepath.Join(*out, "valid.ocb")
	if err := writeArchive(validPath, imagePath); err != nil {
		return err
	}

	data, err := os.ReadFile(validPath)
	if err != nil {
		return fmt.Errorf("read valid archive: %w", err)
	}
	payloadEnd, err := payloadEnd(data)
	if err != nil {
		return err
	}
	corrupt := append([]byte{}, data...)
	// Flip the last payload byte, inside the outer gzip trailer. Header-only
	// planning still succeeds because it never reads that far; verification
	// detects the payload digest mismatch.
	corrupt[payloadEnd-1] ^= 0xff
	if err := os.WriteFile(filepath.Join(*out, "checksum-corrupt.ocb"), corrupt, 0o600); err != nil { //nolint:gosec // output path is an operator-provided fixture directory
		return fmt.Errorf("write checksum-corrupt archive: %w", err)
	}
	return nil
}

func writeImageTar(path string) error {
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create image tar: %w", err)
	}
	tw := tar.NewWriter(file)
	payload := []byte("image")
	header := &tar.Header{
		Name:     "marker",
		Mode:     0o600,
		Size:     int64(len(payload)),
		Typeflag: tar.TypeReg,
		Format:   tar.FormatPAX,
	}
	if err := tw.WriteHeader(header); err != nil {
		_ = file.Close()
		return fmt.Errorf("write image tar header: %w", err)
	}
	if _, err := tw.Write(payload); err != nil {
		_ = file.Close()
		return fmt.Errorf("write image tar body: %w", err)
	}
	if err := tw.Close(); err != nil {
		_ = file.Close()
		return fmt.Errorf("finish image tar: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close image tar: %w", err)
	}
	return nil
}

func writeArchive(path, imagePath string) error {
	manifest := backupfmt.Manifest{
		Kind:      backupfmt.Kind,
		Profile:   backupfmt.ProfileOCB,
		Version:   backupfmt.Version,
		CreatedAt: "2026-11-29T16:00:00Z",
		Source: backupfmt.Source{
			Name:               "dev",
			Image:              "example/image:latest",
			Manager:            "podman",
			Hostname:           "otter-host",
			Shell:              "bash",
			HomeIncludedReason: "none",
			Memory:             "2g",
			CPUThreads:         1,
		},
		Exports: []backupfmt.ExportRecord{},
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create archive: %w", err)
	}
	if err := backupfmt.Write(file, backupfmt.WriteSpec{Manifest: manifest, ImageTarPath: imagePath}); err != nil {
		_ = file.Close()
		return fmt.Errorf("write archive: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close archive: %w", err)
	}
	return nil
}

// payloadEnd derives the payload boundary from the footer's metadata length.
func payloadEnd(data []byte) (int, error) {
	if len(data) < footerTrailerLen {
		return 0, errors.New("archive is too short")
	}
	trailer := data[len(data)-footerTrailerLen:]
	metaLen := int(binary.BigEndian.Uint32(trailer[64:68]))
	end := len(data) - metaLen - footerTrailerLen
	if end <= 1 {
		return 0, errors.New("archive payload is too short")
	}
	return end, nil
}
