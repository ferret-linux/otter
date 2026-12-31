// Command fixtures generates backup archives for the container-free e2e suite.
// It uses the production writer so every fixture matches the real framing.
package main

import (
	"archive/tar"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"

	"github.com/reynard-linux/otter/pkg/backupfmt"
)

// footerTrailerLen is the fixed EOF trailer: two SHA-256 digests, the metadata
// length and the magic. The payload digest starts one digest into the trailer.
const footerTrailerLen = 78

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "fixtures: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	out := flag.String("out", "", "output directory")
	decode := flag.Bool("decode-zstd", false, "decode a Zstandard stream from stdin to stdout")
	flag.Parse()
	if *decode {
		return decodeZstd()
	}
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

	home := filepath.Join(*out, "home")
	if err := os.MkdirAll(home, 0o750); err != nil {
		return fmt.Errorf("create fixture home: %w", err)
	}
	if err := os.WriteFile(filepath.Join(home, "marker"), []byte("home fixture"), 0o600); err != nil {
		return fmt.Errorf("write fixture home: %w", err)
	}

	for _, profile := range []string{
		backupfmt.ProfileOCL,
		backupfmt.ProfileOCB,
		backupfmt.ProfileOCX,
	} {
		extension, err := backupfmt.ProfileExtension(profile)
		if err != nil {
			return fmt.Errorf("resolve %s extension: %w", profile, err)
		}
		validPath := filepath.Join(*out, "valid"+extension)
		if err := writeArchive(validPath, imagePath, profile, ""); err != nil {
			return fmt.Errorf("write %s archive: %w", profile, err)
		}

		if err := writeArchive(filepath.Join(*out, "inspect"+extension), imagePath, profile, home); err != nil {
			return fmt.Errorf("write %s inspection fixture: %w", profile, err)
		}

		data, err := os.ReadFile(validPath)
		if err != nil {
			return fmt.Errorf("read %s archive: %w", profile, err)
		}
		corrupt := append([]byte{}, data...)
		// Corrupt the footer's payload digest itself. Planning still succeeds
		// because it does not verify the payload; apply fails the checksum
		// gate before extracting anything. This is codec-independent, unlike
		// flipping encoded bytes which trips zstd's own frame CRC.
		if len(corrupt) < footerTrailerLen {
			return fmt.Errorf("%s archive is shorter than its footer", profile)
		}
		corrupt[len(corrupt)-footerTrailerLen+32] ^= 0xff
		corruptPath := filepath.Join(*out, "checksum-corrupt"+extension)
		if err := os.WriteFile(corruptPath, corrupt, 0o600); err != nil { //nolint:gosec // output path is an operator-provided fixture directory
			return fmt.Errorf("write checksum-corrupt %s archive: %w", profile, err)
		}
	}
	return nil
}

func decodeZstd() error {
	reader, err := zstd.NewReader(os.Stdin)
	if err != nil {
		return fmt.Errorf("open Zstandard stream: %w", err)
	}
	defer reader.Close()
	if _, err := io.Copy(os.Stdout, reader); err != nil {
		return fmt.Errorf("decode Zstandard stream: %w", err)
	}
	return nil
}

func writeImageTar(path string) error {
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create image tar: %w", err)
	}
	tw := tar.NewWriter(file)
	if err := tw.WriteHeader(&tar.Header{Name: "blobs/", Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
		_ = file.Close()
		return fmt.Errorf("write image tar directory: %w", err)
	}
	payload := []byte("image")
	header := &tar.Header{
		Name:     "blobs/marker",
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

func writeArchive(path, imagePath, profile, home string) error {
	manifest := backupfmt.Manifest{
		Kind:      backupfmt.Kind,
		Profile:   profile,
		Version:   backupfmt.Version,
		CreatedAt: "2026-11-29T16:00:00Z",
		Source: backupfmt.Source{
			Name:               "dev",
			Image:              "example/image:latest",
			Manager:            "podman",
			Hostname:           "otter-host",
			Shell:              "bash",
			HomeIncludedReason: "none",
			Volumes:            []string{"/a:/b"},
			AdditionalFlags:    []string{},
			ExtraPackages:      []string{"git"},
			Memory:             "2g",
			CPUThreads:         1,
			PostInitHooks:      "echo restored",
			HomeMapping:        "fuse",
			ClonedFrom:         &backupfmt.CloneOrigin{Source: "dev", From: "box"},
		},
		Exports: []backupfmt.ExportRecord{},
	}
	if home != "" {
		manifest.Source.Home = home
		manifest.Source.HomeIncluded = true
		manifest.Source.HomeIncludedReason = "custom-home"
		manifest.Locked = true
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create archive: %w", err)
	}
	if err := backupfmt.Write(file, backupfmt.WriteSpec{Manifest: manifest, ImageTarPath: imagePath, HomeDir: home}); err != nil {
		_ = file.Close()
		return fmt.Errorf("write archive: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close archive: %w", err)
	}
	return nil
}
