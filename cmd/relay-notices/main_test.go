package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

const imported = `{"ImportPath":"sample.test/mod/internal/ui/dialog","Module":{"Path":"sample.test/mod","Version":"v1.0.0","Dir":"cache","Sum":"h1:ok"}}`

func newIndex() moduleIndex {
	return moduleIndex{
		versions:  map[string]string{"sample.test/mod": "v1.0.0", "sample.test/test-only": "v2.0.0"},
		checksums: map[string]bool{"sample.test/mod v1.0.0 h1:ok": true},
		used:      map[string]component{},
	}
}

func TestProductionGraphUnion(t *testing.T) {
	index := newIndex()
	for _, data := range []string{
		`{"ImportPath":"fmt","Standard":true}{"ImportPath":"app","Module":{"Main":true}}` + imported,
		imported + strings.Replace(imported, "ui/dialog", "other", 1),
	} {
		if err := index.addPackages([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	dirs := map[string]bool{"internal": true, "internal/ui": true, "internal/ui/dialog": true, "internal/other": true}
	if len(index.used) != 1 || !maps.Equal(index.used["sample.test/mod"].subdirs, dirs) {
		t.Fatalf("wrong production imports: %+v", index.used)
	}
}

func TestRejectUnverifiedImports(t *testing.T) {
	for _, data := range []string{
		`{"ImportPath":"sample.test/mod"}`,
		strings.ReplaceAll(imported, "sample.test/mod", "sample.test/unlisted"),
		strings.Replace(imported, "v1.0.0", "v1.1.0", 1),
		strings.Replace(imported, "h1:ok", "h1:bad", 1),
		strings.Replace(imported, `"Dir":"cache"`, `"Dir":"cache","Replace":{}`, 1),
		strings.Replace(imported, "internal", "..", 1),
	} {
		if err := newIndex().addPackages([]byte(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}

func TestRequireLicenseText(t *testing.T) {
	for _, data := range [][]byte{nil, []byte(" \n"), {0xff}} {
		source := fstest.MapFS{"NOTICE": {Data: []byte("notice only")}}
		if data != nil {
			source["LICENSE.md"] = &fstest.MapFile{Data: data}
		}
		if err := writeLicenses(new(bytes.Buffer), source, "."); err == nil {
			t.Errorf("accepted missing or invalid license: %q", data)
		}
	}
}

func put(t *testing.T, root, name, text string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeLicenseUsesVersionMatchedSource(t *testing.T) {
	dir := t.TempDir()
	const runtime = `{"name":"@wailsio/runtime","version":"3.1.0","license":"MIT"}`
	const manifest = `{"dependencies":{"@wailsio/runtime":"3.1.0"}}`
	const lock = `{"lockfileVersion":3,"packages":{"":` + manifest + `,"node_modules/@wailsio/runtime":{"version":"3.1.0","integrity":"sha512-fixture","license":"MIT"},"node_modules/dev":{"dev":true}}}`
	put(t, dir, "package.json", manifest)
	put(t, dir, "package-lock.json", lock)
	put(t, dir, "node_modules/@wailsio/runtime/package.json", runtime)
	const source = "internal/runtime/desktop/@wailsio/runtime/package.json"
	mod := component{name: "github.com/wailsapp/wails/v3 v3.1.0", dir: filepath.Join(dir, "wails"), subdirs: map[string]bool{"internal/lib": true}}
	modules := []component{mod}
	put(t, mod.dir, source, runtime)
	put(t, mod.dir, "LICENSE", "fixture\r\n")
	put(t, mod.dir, "internal/lib/LICENSE.txt", "nested fixture")
	put(t, mod.dir, "unused/LICENSE", "unrelated fixture")
	packages, err := npmModules(dir, modules)
	if err != nil || len(packages) != 1 {
		t.Fatalf("unexpected packages %+v: %v", packages, err)
	}
	var out bytes.Buffer
	for _, c := range []component{mod, packages[0]} {
		if err := c.writeTo(&out); err != nil {
			t.Fatal(err)
		}
	}
	text := out.String()
	if !strings.Contains(text, "License source    "+mod.name) || strings.Count(text, "[LICENSE]\nfixture\n") != 2 || strings.Count(text, "[internal/lib/LICENSE.txt]") != 1 || strings.Contains(text, "unrelated") || strings.Contains(text, dir) {
		t.Fatal(text)
	}
	if _, err := npmModules(dir, nil); err == nil {
		t.Fatal("runtime accepted without Go release")
	}
	for _, bad := range []string{strings.Replace(runtime, "3.1.0", "3.0.0", 1), strings.Replace(runtime, "MIT", "unknown", 1)} {
		put(t, mod.dir, source, bad)
		if _, err := npmModules(dir, modules); err == nil {
			t.Fatal("accepted mismatched Wails manifest")
		}
	}
	put(t, mod.dir, source, runtime)
	put(t, dir, "package-lock.json", strings.Replace(lock, "MIT", "", 1))
	if _, err := npmModules(dir, modules); err == nil {
		t.Fatal("accepted missing license declaration")
	}
}
