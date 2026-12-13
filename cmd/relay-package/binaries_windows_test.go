package main

import (
	"bytes"
	"debug/buildinfo"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// The release script opts in after building all targets. Inspect binaries on
// disk without attempting to execute an ARM64, macOS or Linux program.
func TestReleaseExecutables(t *testing.T) {
	stage := os.Getenv("RELAY_TEST_RELEASE_DIR")
	if stage == "" {
		t.Skip("set RELAY_TEST_RELEASE_DIR to the absolute staging directory")
	}
	if !filepath.IsAbs(stage) {
		t.Fatal("RELAY_TEST_RELEASE_DIR must be absolute")
	}
	for _, arch := range []struct {
		goarch, label string
		machine       uint16
	}{
		{"amd64", "x64", pe.IMAGE_FILE_MACHINE_AMD64},
		{"arm64", "arm64", pe.IMAGE_FILE_MACHINE_ARM64},
	} {
		for _, target := range []struct {
			os, tags, name string
		}{
			{"windows", "production", "Relay-Windows-" + arch.label + ".exe"},
			{"darwin", "production,purego", "relay-darwin-" + arch.goarch},
			{"linux", "production,purego,gtk3", "relay-linux-" + arch.goarch},
		} {
			t.Run(target.name, func(t *testing.T) {
				path := filepath.Join(stage, target.name)
				info, err := buildinfo.ReadFile(path)
				must(t, err)
				settings := map[string]string{}
				for _, item := range info.Settings {
					settings[item.Key] = item.Value
				}
				for k, want := range map[string]string{
					"GOOS": target.os, "GOARCH": arch.goarch, "CGO_ENABLED": "0",
					"-tags": target.tags, "-trimpath": "true",
				} {
					if settings[k] != want {
						t.Fatalf("%s = %q, expected %q", k, settings[k], want)
					}
				}
				if target.os == "windows" {
					checkWindowsResources(t, path, arch.machine)
				}
			})
		}
	}
}

func checkWindowsResources(t *testing.T, path string, machine uint16) {
	t.Helper()
	exe, err := pe.Open(path)
	must(t, err)
	defer exe.Close()
	header, ok := exe.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || exe.Machine != machine || header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Fatal("expected a native 64-bit Windows GUI program for this architecture")
	}
	// Loading only as data lets Windows itself locate and read each resource
	// without loading code or dependencies from the target architecture.
	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_AS_DATAFILE)
	must(t, err)
	defer windows.FreeLibrary(h)
	load := func(id, typ windows.ResourceID) []byte {
		t.Helper()
		resource, err := windows.FindResource(h, id, typ)
		must(t, err)
		data, err := windows.LoadResourceData(h, resource)
		must(t, err)
		return data
	}
	assets := filepath.Join("..", "..", "assets")
	if !bytes.Equal(load(1, windows.RT_MANIFEST), content(t, filepath.Join(assets, "relay.manifest"))) {
		t.Fatal("application manifest changed or missing")
	}
	if len(load(1, windows.RT_VERSION)) == 0 {
		t.Fatal("empty VERSIONINFO")
	}
	group := load(1, windows.RT_GROUP_ICON)
	icon := content(t, filepath.Join(assets, "relay.ico"))
	if len(group) < 6 || len(icon) < 6 || !bytes.Equal(group[:6], icon[:6]) {
		t.Fatal("icon group does not match relay.ico")
	}
	count := int(binary.LittleEndian.Uint16(group[4:]))
	if count == 0 || len(group) < 6+14*count {
		t.Fatal("incomplete Windows icon group")
	}
	for i := range count {
		id := binary.LittleEndian.Uint16(group[6+i*14+12:])
		data := load(windows.ResourceID(id), windows.RT_ICON)
		if len(data) == 0 || !bytes.Contains(icon, data) {
			t.Fatalf("icon image %d differs from relay.ico", id)
		}
	}
}
