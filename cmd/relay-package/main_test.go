package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func content(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	must(t, err)
	return data
}

func fixture(t *testing.T) string {
	t.Helper()
	artwork := content(t, filepath.Join("..", "..", "assets", "relay.png"))
	t.Chdir(t.TempDir())
	dir := "v0.3.0"
	for _, d := range []string{dir, "assets", "docs"} {
		must(t, os.Mkdir(d, 0755))
	}
	must(t, os.WriteFile("assets/relay.png", artwork, 0644))
	for _, name := range []string{"docs/relay.svg", "docs/guide.md", "docs/skip.log", "README.md"} {
		must(t, os.WriteFile(name, []byte("doc "+name), 0644))
	}
	for _, name := range []string{"Relay-Windows-x64.exe", "Relay-Windows-arm64.exe", "relay-linux-amd64", "relay-linux-arm64", "relay-darwin-amd64", "relay-darwin-arm64", notices} {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("input "+name), 0644))
	}
	return dir
}

func unpack(t *testing.T, data []byte) map[string]entry {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(data))
	must(t, err)
	defer r.Close()
	tr := tar.NewReader(r)
	files := map[string]entry{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		must(t, err)
		if _, exists := files[h.Name]; exists || h.Typeflag != tar.TypeReg || h.ModTime.Unix() != 0 {
			t.Fatalf("unexpected tar header for %s", h.Name)
		}
		body, err := io.ReadAll(tr)
		must(t, err)
		files[h.Name] = entry{h.Name, body, h.Mode}
	}
	_, err = io.Copy(io.Discard, r)
	must(t, err)
	return files
}

func TestReleaseLayout(t *testing.T) {
	dir := fixture(t)
	must(t, pack(dir))
	archives := map[string]string{
		"Relay-Linux-x64.tar.gz":   "relay-linux-amd64",
		"Relay-Linux-arm64.tar.gz": "relay-linux-arm64",
		"Relay-macOS-x64.tar.gz":   "relay-darwin-amd64",
		"Relay-macOS-arm64.tar.gz": "relay-darwin-arm64",
	}
	for archive, source := range archives {
		files := unpack(t, content(t, filepath.Join(dir, archive)))
		expect := func(name string, data []byte, mode int64) {
			t.Helper()
			item, ok := files[name]
			if !ok || item.mode != mode || !bytes.Equal(item.data, data) {
				t.Fatalf("%s: invalid %s", archive, name)
			}
			delete(files, name)
		}
		for _, doc := range []string{"README.md", "docs/relay.svg", "docs/guide.md"} {
			expect(doc, content(t, doc), 0644)
		}
		expect(notices, content(t, filepath.Join(dir, notices)), 0644)
		exe := "relay-switch"
		if strings.HasPrefix(archive, "Relay-macOS-") {
			const prefix = "Relay Switch.app/Contents/"
			exe = prefix + "MacOS/relay-switch"
			expect(prefix+"Resources/"+notices, content(t, filepath.Join(dir, notices)), 0644)
			const icon = prefix + "Resources/relay.icns"
			data := files[icon].data
			if len(data) < 16 || string(data[:4]) != "icns" || string(data[8:12]) != "ic08" ||
				int(binary.BigEndian.Uint32(data[4:])) != len(data) || int(binary.BigEndian.Uint32(data[12:])) != len(data)-8 ||
				!bytes.Equal(data[16:], content(t, "assets/relay.png")) {
				t.Fatal("invalid ICNS payload")
			}
			expect(icon, data, 0644)
			const plist = prefix + "Info.plist"
			data = files[plist].data
			var properties struct {
				XMLName xml.Name `xml:"plist"`
			}
			must(t, xml.Unmarshal(data, &properties))
			for key, value := range map[string]string{
				"CFBundleExecutable": "relay-switch", "CFBundleIdentifier": "io.github.Stephen2974.RelaySwitch",
				"CFBundleIconFile": "relay.icns", "CFBundlePackageType": "APPL",
				"CFBundleVersion": "0.3.0", "CFBundleShortVersionString": "0.3.0",
			} {
				if !strings.Contains(string(data), "<key>"+key+"</key><string>"+value+"</string>") {
					t.Fatalf("invalid plist key %s", key)
				}
			}
			expect(plist, data, 0644)
		}
		expect(exe, content(t, filepath.Join(dir, source)), 0755)
		if len(files) != 0 {
			t.Fatalf("unexpected archive entries %v", slices.Sorted(maps.Keys(files)))
		}
	}
	names := append(slices.Sorted(maps.Keys(archives)), "Relay-Windows-x64.exe", "Relay-Windows-arm64.exe", notices)
	slices.Sort(names)
	var expected strings.Builder
	for _, name := range names {
		fmt.Fprintf(&expected, "%x  %s\n", sha256.Sum256(content(t, filepath.Join(dir, name))), name)
	}
	for run := range 2 {
		if run == 1 {
			must(t, pack(dir))
		}
		if string(content(t, filepath.Join(dir, manifest))) != expected.String() {
			t.Fatal("unexpected or unstable checksums")
		}
	}
}

func TestPackageFailuresDoNotPublishPartialArchives(t *testing.T) {
	for _, name := range []string{"Relay-Windows-arm64.exe", "relay-darwin-arm64", "assets/relay.png"} {
		t.Run(name, func(t *testing.T) {
			dir := fixture(t)
			if name == "assets/relay.png" {
				must(t, os.WriteFile(name, []byte("not PNG"), 0644))
			} else {
				must(t, os.Remove(filepath.Join(dir, name)))
			}
			if err := pack(dir); err == nil {
				t.Fatal("expected packaging error")
			}
			items, err := os.ReadDir(dir)
			must(t, err)
			for _, item := range items {
				if item.IsDir() || strings.HasSuffix(item.Name(), ".tar.gz") || item.Name() == manifest {
					t.Fatalf("unexpected partial output: %s", item.Name())
				}
			}
		})
	}
}
