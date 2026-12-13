// Command relay-notices collects upstream license texts for a release. Run it
// from the module root after go mod download and npm ci --prefix web.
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
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

type component struct {
	name, dir, checksum string
}

func goCommand(args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

// Keep platform-specific requirements even when generating from a different
// release host. Go 1.27 records direct and indirect imports explicitly.
func goModules() ([]component, error) {
	raw, err := goCommand("mod", "edit", "-json")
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
	// Query only the module's requirements, excluding packages used solely by
	// test suites within third-party modules.
	args := []string{"list", "-m", "-mod=readonly", "-json"}
	data, err := goCommand(append(args, slices.Sorted(maps.Keys(versions))...)...)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var result []component
	for dec.More() {
		var m struct {
			Path, Version, Dir, Sum string
			Main                    bool
			Replace                 *struct{}
		}
		if err := dec.Decode(&m); err != nil {
			return nil, err
		}
		if m.Replace != nil || m.Main || m.Version != versions[m.Path] {
			return nil, fmt.Errorf("unexpected selection for %s, verify go.mod", m.Path)
		}
		if m.Dir == "" || m.Sum == "" || !checksums[m.Path+" "+m.Version+" "+m.Sum] {
			return nil, fmt.Errorf("missing module directory or go.sum checksum for %s, run go mod download", m.Path)
		}
		result = append(result, component{m.Path + " " + m.Version, m.Dir, m.Sum})
		delete(versions, m.Path)
	}
	if len(versions) != 0 {
		return nil, fmt.Errorf("missing Go modules: %v", slices.Sorted(maps.Keys(versions)))
	}
	return result, nil
}

func goRuntime() ([]component, error) {
	root := runtime.GOROOT()
	parts := []component{{"Go runtime and standard library " + runtime.Version(), root, ""}}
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
		parts = append(parts, component{"Go standard library vendor " + fields[1] + " " + fields[2], filepath.Join(vendor, filepath.FromSlash(fields[1])), ""})
	}
	parts = append(parts, component{"Go crypto/internal/boring (conditional build notice)", filepath.Join(root, "src", "crypto", "internal", "boring"), ""})
	return parts, nil
}

func npmModules(web string) ([]component, error) {
	data, err := os.ReadFile(filepath.Join(web, "package-lock.json"))
	if err != nil {
		return nil, err
	}
	var lock struct {
		LockfileVersion int
		Packages        map[string]struct {
			Version, Integrity string
			Dev, DevOptional   bool
		}
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	if lock.LockfileVersion < 2 || len(lock.Packages) == 0 {
		return nil, fmt.Errorf("unsupported npm lockfile")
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
		raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			return nil, fmt.Errorf("%s: run npm ci --prefix web: %w", path, err)
		}
		var installed struct{ Name, Version string }
		if err := json.Unmarshal(raw, &installed); err != nil {
			return nil, err
		}
		if installed.Name == "" || installed.Version != pkg.Version || pkg.Integrity == "" {
			return nil, fmt.Errorf("package-lock mismatch at %s", path)
		}
		name := installed.Name + " " + installed.Version
		if !seen[name+pkg.Integrity] {
			result = append(result, component{name, dir, pkg.Integrity})
			seen[name+pkg.Integrity] = true
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("empty npm production tree")
	}
	return result, nil
}

func (c component) writeTo(out *bytes.Buffer) error {
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\n%s\n%s\n", strings.Repeat("=", 76), c.name)
	if c.checksum != "" {
		fmt.Fprintf(out, "Source integrity  %s\n", c.checksum)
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
		raw, err := os.ReadFile(filepath.Join(c.dir, name))
		if err != nil {
			return err
		}
		if !utf8.Valid(raw) || len(bytes.TrimSpace(raw)) == 0 {
			return fmt.Errorf("invalid %s in %s", name, c.name)
		}
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		fmt.Fprintf(out, "\n[%s]\n%s\n", name, strings.TrimRight(text, "\n"))
	}
	if !found {
		return fmt.Errorf("no upstream license file found for %s", c.name)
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
	packages, err := npmModules("web")
	if err != nil {
		return err
	}
	var out bytes.Buffer
	out.WriteString("Relay Switch — Third-party notices\n\n")
	out.WriteString("This file collects upstream notices for the Go runtime, Go module\nrequirements and npm production dependency tree, including peer packages.\nThese notices apply to their respective third-party components.\n")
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
	path := flag.String("out", "dist/v0.2.0/THIRD_PARTY_NOTICES.txt", "output path for generated third-party notices")
	flag.Parse()
	if err := generate(*path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
