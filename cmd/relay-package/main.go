// Command relay-package creates reproducible Unix archives and release checksums.
// Run from the module root after compiling all six targets and generating notices.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	appRoot  = "Relay Switch.app/Contents/"
	notices  = "THIRD_PARTY_NOTICES.txt"
	manifest = "SHA256SUMS.txt"
)

var windowsBinaries = []string{"Relay-Windows-x64.exe", "Relay-Windows-arm64.exe"}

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

// Encode the supplied artwork unchanged as the 256px PNG representation.
// Each big-endian ICNS length includes the element's own eight-byte header.
func appIcon() ([]byte, error) {
	data, err := readFile(filepath.Join("assets", "relay.png"))
	if err != nil {
		return nil, err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 256 || cfg.Height != 256 {
		return nil, errors.New("assets/relay.png must be a 256x256 PNG")
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		return nil, fmt.Errorf("assets/relay.png: %w", err)
	}
	icon := binary.BigEndian.AppendUint32([]byte("icns"), uint32(16+len(data)))
	icon = append(icon, "ic08"...)
	icon = binary.BigEndian.AppendUint32(icon, uint32(8+len(data)))
	return append(icon, data...), nil
}

func appPlist(dir string) []byte {
	version := "0.3.0"
	// The release script uses dist/vX.Y.Z. Tests and local builds may use
	// an arbitrary temporary directory, so never interpolate its raw name.
	if match := regexp.MustCompile(`^v([0-9]+\.[0-9]+\.[0-9]+)$`).FindStringSubmatch(filepath.Base(filepath.Clean(dir))); match != nil {
		version = match[1]
	}
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundlePackageType</key><string>APPL</string>
    <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
    <key>CFBundleName</key><string>Relay Switch</string>
    <key>CFBundleDisplayName</key><string>Relay Switch</string>
    <key>CFBundleExecutable</key><string>relay-switch</string>
    <key>CFBundleIdentifier</key><string>io.github.Stephen2974.RelaySwitch</string>
    <key>CFBundleVersion</key><string>%[1]s</string>
    <key>CFBundleShortVersionString</key><string>%[1]s</string>
    <key>CFBundleIconFile</key><string>relay.icns</string>
    <key>LSMinimumSystemVersion</key><string>13.0</string>
    <key>LSApplicationCategoryType</key><string>public.app-category.developer-tools</string>
    <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
`, version))
}

func tarball(files []entry) ([]byte, error) {
	var output bytes.Buffer
	gz, err := gzip.NewWriterLevel(&output, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gz)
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
	icon, err := appIcon()
	if err != nil {
		return err
	}
	legal, err := readFile(filepath.Join(dir, notices))
	if err != nil {
		return err
	}
	docs = append(docs, entry{notices, legal, 0644})
	checksums := map[string][sha256.Size]byte{
		notices: sha256.Sum256(legal),
	}
	for _, name := range windowsBinaries {
		exe, err := readFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		checksums[name] = sha256.Sum256(exe)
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
		files := []entry{{"relay-switch", data, 0755}}
		if strings.HasPrefix(target.source, "relay-darwin-") {
			files = []entry{
				{appRoot + "MacOS/relay-switch", data, 0755},
				{appRoot + "Info.plist", appPlist(dir), 0644},
				{appRoot + "Resources/relay.icns", icon, 0644},
				{appRoot + "Resources/" + notices, legal, 0644},
			}
		}
		compressed, err := tarball(append(files, docs...))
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
		fmt.Fprintln(os.Stderr, "Usage: go run ./cmd/relay-package dist/v0.3.0")
		os.Exit(2)
	}
	if err := pack(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "relay-package:", err)
		os.Exit(1)
	}
}
