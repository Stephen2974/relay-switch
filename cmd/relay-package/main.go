// Command relay-package creates reproducible Unix archives and release checksums.
// Run from the module root after compiling all five targets and generating notices.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	windows  = "Relay-Windows-x64.exe"
	notices  = "THIRD_PARTY_NOTICES.txt"
	manifest = "SHA256SUMS.txt"
)

var targets = []struct{ source, archive string }{
	{"relay-linux-amd64", "Relay-Linux-x64.tar.gz"},
	{"relay-linux-arm64", "Relay-Linux-arm64.tar.gz"},
	{"relay-darwin-amd64", "Relay-macOS-x64.tar.gz"},
	{"relay-darwin-arm64", "Relay-macOS-arm64.tar.gz"},
}

type entry struct {
	name string
	data []byte
	mode int64
}

func readFile(name string) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, fmt.Errorf("expected a nonempty regular file at %s", name)
	}
	return os.ReadFile(name)
}

func documents() ([]entry, error) {
	files, err := os.ReadDir("docs")
	if err != nil {
		return nil, err
	}
	names := []string{"README.md", "docs/relay.svg"}
	// ReadDir sorts by filename. Use forward slashes even when building on Windows.
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".md") {
			names = append(names, "docs/"+file.Name())
		}
	}
	var docs []entry
	for _, name := range names {
		data, err := readFile(filepath.FromSlash(name))
		if err != nil {
			return nil, err
		}
		docs = append(docs, entry{name, data, 0644})
	}
	return docs, nil
}

func tarball(binary []byte, docs []entry) ([]byte, error) {
	var output bytes.Buffer
	gz, err := gzip.NewWriterLevel(&output, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gz)
	files := append([]entry{{"relay-switch", binary, 0755}}, docs...)
	for _, item := range files {
		// Explicit metadata keeps host permissions, owner and build time out of the archive.
		h := tar.Header{
			Name: item.name, Mode: item.mode, Size: int64(len(item.data)),
			Typeflag: tar.TypeReg, Format: tar.FormatPAX, ModTime: time.Unix(0, 0),
		}
		if err := tw.WriteHeader(&h); err != nil {
			return nil, err
		}
		if _, err := tw.Write(item.data); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func pack(dir string) (result error) {
	docs, err := documents()
	if err != nil {
		return err
	}
	exe, err := readFile(filepath.Join(dir, windows))
	if err != nil {
		return err
	}
	legal, err := readFile(filepath.Join(dir, notices))
	if err != nil {
		return err
	}
	docs = append(docs, entry{notices, legal, 0644})
	checksums := map[string][sha256.Size]byte{
		windows: sha256.Sum256(exe),
		notices: sha256.Sum256(legal),
	}

	// Prepare all artifacts on the destination volume first. Publish the checksum
	// file last so a failed build never advertises archives it didn't generate.
	staging, err := os.MkdirTemp(dir, ".relay-package-")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(staging)) }()
	var publish []string
	for _, target := range targets {
		data, err := readFile(filepath.Join(dir, target.source))
		if err != nil {
			return err
		}
		compressed, err := tarball(data, docs)
		if err != nil {
			return fmt.Errorf("%s: %w", target.archive, err)
		}
		if err := os.WriteFile(filepath.Join(staging, target.archive), compressed, 0644); err != nil {
			return err
		}
		checksums[target.archive] = sha256.Sum256(compressed)
		publish = append(publish, target.archive)
	}
	var content strings.Builder
	for _, name := range slices.Sorted(maps.Keys(checksums)) {
		fmt.Fprintf(&content, "%x  %s\n", checksums[name], name)
	}
	if err := os.WriteFile(filepath.Join(staging, manifest), []byte(content.String()), 0644); err != nil {
		return err
	}
	for _, name := range append(publish, manifest) {
		if err := os.Rename(filepath.Join(staging, name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	fmt.Print(content.String())
	return nil
}

func main() {
	if len(os.Args) != 2 || os.Args[1] == "" {
		fmt.Fprintln(os.Stderr, "Usage: go run ./cmd/relay-package dist/v0.2.0")
		os.Exit(2)
	}
	if err := pack(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "relay-package:", err)
		os.Exit(1)
	}
}
