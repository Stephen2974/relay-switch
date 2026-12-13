// Command relay-notices collects upstream license texts for a release. Run it
// from the module root after go mod download, npm ci --prefix web and the web build.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

type component struct {
	name, dir, checksum string
	licenseFrom         string
	// Additional source directories in the production import graph, relative
	// to dir. They may contain licenses for code vendored by an upstream.
	subdirs map[string]bool
}

func goCommand(env []string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Env = append(append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GOPROXY=off"), env...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

// Mirror the release build tags. Query imports without compiling, so one
// host collects even OS-specific dependencies (e.g. purego and go-ole).
var platforms = []struct{ os, tags string }{
	{"windows", "production"},
	{"darwin", "production,purego"},
	{"linux", "production,purego,gtk3"},
}

type moduleIndex struct {
	versions  map[string]string
	checksums map[string]bool
	used      map[string]component
}

func (index moduleIndex) addPackages(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var pkg struct {
			ImportPath string
			Standard   bool
			Module     *struct {
				Path, Version, Dir, Sum string
				Main                    bool
				Replace                 *struct{}
			}
		}
		if err := dec.Decode(&pkg); err != nil {
			return err
		}
		m := pkg.Module
		if pkg.Standard || (m != nil && m.Main) {
			continue
		}
		if m == nil || m.Replace != nil || m.Version == "" || m.Version != index.versions[m.Path] {
			return fmt.Errorf("missing or inconsistent go.mod requirement for %s", pkg.ImportPath)
		}
		if m.Dir == "" || m.Sum == "" || !index.checksums[m.Path+" "+m.Version+" "+m.Sum] {
			return fmt.Errorf("missing module directory or go.sum checksum for %s, run go mod download", m.Path)
		}
		c, ok := index.used[m.Path]
		if !ok {
			c = component{name: m.Path + " " + m.Version, dir: m.Dir, checksum: m.Sum, subdirs: map[string]bool{}}
			index.used[m.Path] = c
		}
		if pkg.ImportPath != m.Path {
			dir, ok := strings.CutPrefix(pkg.ImportPath, m.Path+"/")
			if !ok || !fs.ValidPath(dir) || strings.ContainsAny(dir, "\\:") {
				return fmt.Errorf("invalid package %q in %s", pkg.ImportPath, m.Path)
			}
			// e.g. Wails' internal/go-common-file-dialog/cfd has a license
			// in its parent directory, separate from the module's own.
			for ; dir != "."; dir = path.Dir(dir) {
				c.subdirs[dir] = true
			}
		}
	}
	return nil
}

func goModules() ([]component, error) {
	raw, err := goCommand(nil, "mod", "edit", "-json")
	if err != nil {
		return nil, err
	}
	var manifest struct {
		Require []struct{ Path, Version string }
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}
	versions := map[string]string{}
	for _, r := range manifest.Require {
		versions[r.Path] = r.Version
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("empty go.mod dependency list")
	}
	sums, err := os.ReadFile("go.sum")
	if err != nil {
		return nil, err
	}
	checksums := map[string]bool{}
	for line := range strings.SplitSeq(string(sums), "\n") {
		checksums[strings.TrimSpace(line)] = true
	}
	// go mod tidy also records test and tool requirements. Start at the
	// actual executable, not ./... or every entry in go.mod.
	index := moduleIndex{versions, checksums, map[string]component{}}
	for _, target := range platforms {
		for _, arch := range []string{"amd64", "arm64"} {
			env := []string{"GOOS=" + target.os, "GOARCH=" + arch, "CGO_ENABLED=0"}
			data, err := goCommand(env, "list", "-mod=readonly", "-buildvcs=false", "-deps", "-json=Module,Standard,ImportPath", "-tags="+target.tags, ".")
			if err != nil {
				return nil, fmt.Errorf("go list for %s/%s: %w", target.os, arch, err)
			}
			if err := index.addPackages(data); err != nil {
				return nil, fmt.Errorf("%s/%s: %w", target.os, arch, err)
			}
		}
	}
	if len(index.used) == 0 {
		return nil, fmt.Errorf("empty production Go module graph")
	}
	var result []component
	for _, name := range slices.Sorted(maps.Keys(index.used)) {
		result = append(result, index.used[name])
	}
	return result, nil
}

func goRuntime() ([]component, error) {
	root := runtime.GOROOT()
	parts := []component{{name: "Go runtime and standard library " + runtime.Version(), dir: root}}
	// The distribution vendors its own copies of several golang.org/x modules.
	// Versions and notices can differ from those in the application's go.mod.
	vendor := filepath.Join(root, "src", "vendor")
	data, err := os.ReadFile(filepath.Join(vendor, "modules.txt"))
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if !strings.HasPrefix(line, "# ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || !fs.ValidPath(fields[1]) {
			return nil, fmt.Errorf("invalid Go vendor entry %q", line)
		}
		parts = append(parts, component{name: "Go standard library vendor " + fields[1] + " " + fields[2], dir: filepath.Join(vendor, filepath.FromSlash(fields[1]))})
	}
	parts = append(parts, component{name: "Go crypto/internal/boring (conditional build notice)", dir: filepath.Join(root, "src", "crypto", "internal", "boring")})
	return parts, nil
}

type npmManifest struct {
	Name, Version, License string
}

// @wailsio/runtime publishes only dist and types. The go.sum-pinned Wails
// release contains the package's source manifest and the repository LICENSE.
// Verify an exact match rather than substituting a generic MIT license.
func wailsRuntimeSource(installed npmManifest, modules []component) (component, error) {
	const source = "internal/runtime/desktop/@wailsio/runtime/package.json"
	for _, mod := range modules {
		if mod.name != "github.com/wailsapp/wails/v3 v"+installed.Version {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(mod.dir, filepath.FromSlash(source)))
		if err != nil {
			return component{}, fmt.Errorf("read %s from %s: %w", source, mod.name, err)
		}
		var upstream npmManifest
		if err := json.Unmarshal(raw, &upstream); err != nil || installed.License != "MIT" || upstream != installed {
			return component{}, fmt.Errorf("mismatched @wailsio/runtime license or version in %s", mod.name)
		}
		return mod, nil
	}
	return component{}, fmt.Errorf("no matching Wails Go module for @wailsio/runtime %s", installed.Version)
}

func npmModules(web string, modules []component) ([]component, error) {
	root, err := os.OpenRoot(web)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := root.ReadFile("package-lock.json")
	if err != nil {
		return nil, err
	}
	var lock struct {
		LockfileVersion int
		Packages        map[string]struct {
			Version, Integrity, License string
			Dependencies                map[string]string
			Dev                         bool
		}
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	if lock.LockfileVersion < 2 || len(lock.Packages) == 0 {
		return nil, fmt.Errorf("unsupported npm lockfile")
	}
	data, err = root.ReadFile("package.json")
	if err != nil {
		return nil, err
	}
	var manifest struct{ Dependencies map[string]string }
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	if len(manifest.Dependencies) == 0 || !maps.Equal(manifest.Dependencies, lock.Packages[""].Dependencies) {
		return nil, fmt.Errorf("production dependencies differ between package.json and package-lock.json")
	}
	for name := range manifest.Dependencies {
		if pkg, ok := lock.Packages["node_modules/"+name]; !ok || pkg.Dev {
			return nil, fmt.Errorf("missing production package %s in package-lock.json", name)
		}
	}
	var result []component
	seen := map[string]bool{}
	for _, path := range slices.Sorted(maps.Keys(lock.Packages)) {
		pkg := lock.Packages[path]
		if path == "" || pkg.Dev {
			continue
		}
		if !strings.HasPrefix(path, "node_modules/") || !fs.ValidPath(path) || strings.ContainsAny(path, "\\:") {
			return nil, fmt.Errorf("unsafe npm package directory %q", path)
		}
		dir := filepath.Join(web, filepath.FromSlash(path))
		raw, err := root.ReadFile(filepath.FromSlash(path + "/package.json"))
		if err != nil {
			return nil, fmt.Errorf("%s: run npm ci --prefix web: %w", path, err)
		}
		var installed npmManifest
		if err := json.Unmarshal(raw, &installed); err != nil {
			return nil, err
		}
		if installed.Name == "" || !strings.HasSuffix(path, "node_modules/"+installed.Name) || installed.Version == "" || installed.Version != pkg.Version || pkg.Integrity == "" {
			return nil, fmt.Errorf("package-lock mismatch at %s", path)
		}
		if installed.License == "" || installed.License != pkg.License {
			return nil, fmt.Errorf("missing or inconsistent license declaration at %s", path)
		}
		name := installed.Name + " " + installed.Version
		if !seen[name+pkg.Integrity] {
			c := component{name: name, dir: dir, checksum: pkg.Integrity}
			if installed.Name == "@wailsio/runtime" {
				mod, err := wailsRuntimeSource(installed, modules)
				if err != nil {
					return nil, err
				}
				c.dir, c.licenseFrom = mod.dir, mod.name
			}
			result = append(result, c)
			seen[name+pkg.Integrity] = true
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("empty npm production tree")
	}
	return result, nil
}

func (c component) writeTo(out *bytes.Buffer) error {
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	fmt.Fprintf(out, "\n%s\n%s\n", strings.Repeat("=", 76), c.name)
	if c.checksum != "" {
		fmt.Fprintf(out, "Source integrity  %s\n", c.checksum)
	}
	if c.licenseFrom != "" {
		fmt.Fprintf(out, "License source    %s (repository root)\n", c.licenseFrom)
	}
	for _, dir := range append([]string{"."}, slices.Sorted(maps.Keys(c.subdirs))...) {
		if err := writeLicenses(out, root.FS(), dir); err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
	}
	return nil
}

func writeLicenses(out *bytes.Buffer, source fs.FS, dir string) error {
	files, err := fs.ReadDir(source, dir)
	if err != nil {
		return err
	}
	found := false
	for _, entry := range files {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		prefix, _, _ := strings.Cut(strings.ToUpper(name), ".")
		switch prefix {
		case "LICENSE", "LICENCE", "COPYING":
			found = true
		case "NOTICE", "COPYRIGHT", "PATENTS":
		default:
			continue
		}
		name = path.Join(dir, name)
		raw, err := fs.ReadFile(source, name)
		if err != nil {
			return err
		}
		if !utf8.Valid(raw) || len(bytes.TrimSpace(raw)) == 0 {
			return fmt.Errorf("invalid %s", name)
		}
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		fmt.Fprintf(out, "\n[%s]\n%s\n", name, strings.TrimRight(text, "\n"))
	}
	if dir == "." && !found {
		return fmt.Errorf("no upstream license file found")
	}
	return nil
}

func generate(path string) error {
	toolchain, err := goRuntime()
	if err != nil {
		return err
	}
	modules, err := goModules()
	if err != nil {
		return err
	}
	packages, err := npmModules("web", modules)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	out.WriteString("Relay Switch — Third-party notices\n\n")
	out.WriteString("This file collects upstream notices for the Go runtime and standard library,\nGo modules imported in Windows, macOS and Linux builds (x64 and arm64),\nand the npm production dependency tree, including peer packages.\nThese notices apply to their respective third-party components.\n")
	for _, group := range []struct {
		title string
		items []component
	}{
		{"Go toolchain notices", toolchain},
		{"Go modules", modules},
		{"npm production packages", packages},
	} {
		fmt.Fprintf(&out, "\n\n%s (%d)\n", group.title, len(group.items))
		for _, c := range group.items {
			if err := c.writeTo(&out); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(path, out.Bytes(), 0644); err != nil {
		return err
	}
	fmt.Printf("%s: %d toolchain components, %d Go modules, %d npm packages, %d bytes\n", path, len(toolchain), len(modules), len(packages), out.Len())
	return nil
}

func main() {
	path := flag.String("out", "dist/v0.3.0/THIRD_PARTY_NOTICES.txt", "output path for generated third-party notices")
	flag.Parse()
	if err := generate(*path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
