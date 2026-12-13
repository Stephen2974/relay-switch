package localfs

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	config = ".codex/config.toml"
	auth   = ".codex/auth.json"
	other  = ".config/opencode/opencode.json"
)

func ptr(s string) *string { return &s }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func rejected(t *testing.T, err error, reason string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("expected error containing %q, got %v", reason, err)
	}
}

func assertFiles(t *testing.T, home string, want files) {
	t.Helper()
	got, err := ReadFiles(t.Context(), home, slices.Sorted(maps.Keys(want)))
	check(t, err)
	if !reflect.DeepEqual(got, want) {
		t.Fatal("wrong configuration contents")
	}
}

func seed(t *testing.T, home, relative, content string) string {
	t.Helper()
	name := filepath.Join(home, relative)
	check(t, os.MkdirAll(filepath.Dir(name), 0700))
	check(t, os.WriteFile(name, []byte(content), 0600))
	return name
}

func noStaging(t *testing.T, home string) {
	t.Helper()
	check(t, filepath.WalkDir(home, func(name string, item os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(item.Name(), ".relay-") {
			t.Errorf("left staging file at %s", name)
		}
		return err
	}))
}

func TestRoundTrip(t *testing.T) {
	home := t.TempDir()
	ctx := t.Context()
	after := files{
		config: ptr("model = '中文'\r\n# user comment\n"), auth: ptr(""),
		other: ptr(strings.Repeat("x", maxFile)), ".claude/settings.json": ptr("{}"),
		".gemini/.env": ptr("A=test\n"), ".gemini/settings.json": ptr("{ }\n"),
	}
	before := make(files)
	for key := range after {
		before[key] = nil
	}
	assertFiles(t, home, before)
	entries, err := os.ReadDir(home)
	check(t, err)
	if len(entries) != 0 {
		t.Fatal("preview created files")
	}
	check(t, WriteFiles(ctx, home, before, after))
	assertFiles(t, home, after)
	extra := seed(t, home, ".codex/other.toml", "unrelated")
	original, err := os.Stat(filepath.Join(home, config))
	check(t, err)
	check(t, WriteFiles(ctx, home, after, after))
	current, err := os.Stat(filepath.Join(home, config))
	check(t, err)
	if !os.SameFile(original, current) {
		t.Fatal("no-op rewrote the file")
	}
	updated := maps.Clone(after)
	updated[config], updated[auth], updated[other] = ptr("new"), nil, ptr("")
	check(t, WriteFiles(ctx, home, after, updated))
	assertFiles(t, home, updated)
	check(t, WriteFiles(ctx, home, updated, before))
	assertFiles(t, home, before)
	data, err := os.ReadFile(extra)
	check(t, err)
	if string(data) != "unrelated" {
		t.Fatal("modified unrelated user files")
	}
	noStaging(t, home)
}

func TestValidate(t *testing.T) {
	home := t.TempDir()
	ctx := t.Context()
	for _, path := range []string{"", "/" + auth, "../" + auth, ".codex/../.codex/auth.json",
		".codex\\auth.json", ".codex/auth.json:stream", ".CODEX/auth.json", ".ssh/config", filepath.Join(home, config)} {
		_, err := ReadFiles(ctx, home, []string{path})
		rejected(t, err, "Agent")
		rejected(t, WriteFiles(ctx, home, files{path: nil}, files{path: ptr("x")}), "Agent")
	}
	_, err := ReadFiles(ctx, home, nil)
	rejected(t, err, "Agent")
	rejected(t, WriteFiles(ctx, home, nil, nil), "Agent")
	rejected(t, WriteFiles(ctx, home, files{auth: nil}, files{config: nil}), "Agent")
	for _, invalid := range []string{"", ".", "relative", home + "/..", filepath.Join(home, "absent")} {
		_, err := ReadFiles(ctx, invalid, []string{auth})
		rejected(t, err, "主目录")
		rejected(t, WriteFiles(ctx, invalid, files{auth: nil}, files{auth: ptr("x")}), "主目录")
	}
	for data, reason := range map[string]string{"\xff": "UTF-8", strings.Repeat("x", maxFile+1): "256"} {
		rejected(t, WriteFiles(ctx, home, files{auth: nil}, files{auth: &data}), reason)
		seed(t, home, auth, data)
		got, err := ReadFiles(ctx, home, []string{config, auth})
		rejected(t, err, reason)
		if got != nil {
			t.Fatal("returned partial preview")
		}
	}
}

func TestStaleAndConcurrent(t *testing.T) {
	home := t.TempDir()
	ctx := t.Context()
	before := files{auth: nil, config: nil}
	after := files{auth: ptr("secret"), config: ptr("text")}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- WriteFiles(ctx, home, before, after) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	check(t, first)
	rejected(t, second, "重新预览")
	seed(t, home, config, "external")
	rejected(t, WriteFiles(ctx, home, after, before), "重新预览")
	assertFiles(t, home, files{auth: ptr("secret"), config: ptr("external")})
	noStaging(t, home)
}

func TestRejectNonFiles(t *testing.T) {
	home := t.TempDir()
	ctx := t.Context()
	dest := filepath.Join(home, auth)
	check(t, os.MkdirAll(dest, 0700))
	_, err := ReadFiles(ctx, home, []string{auth})
	if !errors.Is(err, errLink) {
		t.Fatal(err)
	}
	check(t, os.Remove(dest))
	link := seed(t, home, "outside", "private")
	check(t, os.Link(link, dest))
	_, err = ReadFiles(ctx, home, []string{auth})
	rejected(t, err, "硬链接")
	rejected(t, WriteFiles(ctx, home, files{auth: ptr("private")}, files{auth: nil}), "硬链接")
	check(t, os.Remove(dest))
	if err := os.Symlink(link, dest); err != nil {
		t.Log("symlinks unavailable on this host", err)
		return
	}
	_, err = ReadFiles(ctx, home, []string{auth})
	rejected(t, err, "符号链接")
	rejected(t, WriteFiles(ctx, home, files{auth: ptr("private")}, files{auth: nil}), "符号链接")
}

func TestUnsafeDirectory(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".config")); err != nil {
		t.Skip(err)
	}
	checkUnsafeDir(t, home, outside)
	_, err := ReadFiles(t.Context(), filepath.Join(home, ".config"), []string{config})
	rejected(t, err, "主目录")
}

func checkUnsafeDir(t *testing.T, home, outside string) {
	t.Helper()
	ctx := t.Context()
	_, err := ReadFiles(ctx, home, []string{other})
	rejected(t, err, "联接点")
	rejected(t, WriteFiles(ctx, home, files{other: nil}, files{other: ptr("private")}), "联接点")
	entries, err := os.ReadDir(outside)
	check(t, err)
	if len(entries) > 0 {
		t.Fatal("escaped local home")
	}
}

func TestCancellation(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rejected(t, WriteFiles(ctx, home, files{auth: nil}, files{auth: ptr("private")}), "取消")
	busy <- struct{}{}
	defer func() { <-busy }()
	deadline, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	_, err := ReadFiles(deadline, home, []string{auth})
	rejected(t, err, "超时")
}

func TestRollbackAfterPartialCommit(t *testing.T) {
	for _, tc := range []struct {
		op       string
		from, to *string
	}{
		{"create", nil, ptr("new")},
		{"update", ptr("old"), ptr("new")},
		{"delete", ptr("old"), nil},
	} {
		t.Run(tc.op, func(t *testing.T) {
			home := t.TempDir()
			if tc.from != nil {
				seed(t, home, auth, *tc.from)
			}
			seed(t, home, config, "original")
			err := withHome(t.Context(), home, func(s *scope) error {
				batch := []*change{
					{name: auth, before: staged{text: tc.from}, after: staged{text: tc.to}},
					{name: config, before: staged{text: ptr("original")}, after: staged{text: ptr("replacement")}},
				}
				for _, c := range batch {
					check(t, s.prepare(c))
					defer c.before.cleanup(c.dir)
					defer c.after.cleanup(c.dir)
				}
				// Concurrent edit just as the commit phase starts. Only the
				// second change should fail and the first must be restored.
				seed(t, home, config, "concurrent")
				err := s.commit(t.Context(), batch, files{auth: tc.to, config: ptr("replacement")})
				if batch[0].before.tmp != "" || batch[0].after.tmp != "" {
					t.Fatal("first file did not go through commit and rollback")
				}
				return err
			})
			rejected(t, err, "重新预览")
			assertFiles(t, home, files{auth: tc.from, config: ptr("concurrent")})
			noStaging(t, home)
		})
	}
}

func TestReadOnlyExistingFile(t *testing.T) {
	home := t.TempDir()
	name := seed(t, home, config, "user")
	check(t, os.Chmod(name, 0400))
	defer os.Chmod(name, 0600)
	err := WriteFiles(t.Context(), home, files{auth: nil, config: ptr("user")}, files{auth: ptr("secret"), config: nil})
	rejected(t, err, "权限")
	assertFiles(t, home, files{auth: nil, config: ptr("user")})
	noStaging(t, home)
}

func TestRollbackRefusesAnotherWritersFile(t *testing.T) {
	home := t.TempDir()
	seed(t, home, config, "old")
	err := withHome(t.Context(), home, func(s *scope) error {
		c := &change{name: config, before: staged{text: ptr("old")}, after: staged{text: ptr("new")}}
		check(t, s.prepare(c))
		defer c.before.cleanup(c.dir)
		defer c.after.cleanup(c.dir)
		check(t, s.install(c, &c.before, &c.after))
		// A different process replaces the target, even with identical bytes.
		replacement := seed(t, home, "replacement", "new")
		check(t, os.Rename(replacement, filepath.Join(home, config)))
		return s.install(c, &c.after, &c.before)
	})
	rejected(t, err, "重新预览")
	assertFiles(t, home, files{config: ptr("new")})
	noStaging(t, home)
}
