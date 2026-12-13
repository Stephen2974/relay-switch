//go:build unix

package localfs

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestUnixPermissions(t *testing.T) {
	home := t.TempDir()
	seed(t, home, auth, "old")
	check(t, WriteFiles(t.Context(), home, files{auth: ptr("old"), other: nil}, files{auth: ptr("new"), other: ptr("value")}))
	for name, want := range map[string]os.FileMode{auth: 0600, ".config": 0700, ".config/opencode": 0700, other: 0600} {
		info, err := os.Stat(filepath.Join(home, name))
		check(t, err)
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("%s permissions %o, expected %o", name, got, want)
		}
	}
	check(t, os.Chmod(filepath.Join(home, ".config"), 0777))
	_, err := ReadFiles(t.Context(), home, []string{other})
	rejected(t, err, "权限")
	check(t, syscall.Mkfifo(filepath.Join(home, config), 0600))
	_, err = ReadFiles(t.Context(), home, []string{config})
	rejected(t, err, "非常规")
}

func TestDirectoryReplacedAfterStaging(t *testing.T) {
	home := t.TempDir()
	seed(t, home, config, "old")
	err := withHome(t.Context(), home, func(s *scope) error {
		c := &change{name: config, before: staged{text: ptr("old")}, after: staged{text: ptr("next")}}
		check(t, s.prepare(c))
		defer c.before.cleanup(c.dir)
		defer c.after.cleanup(c.dir)
		check(t, os.Rename(filepath.Join(home, ".codex"), filepath.Join(home, "moved")))
		seed(t, home, config, "old")
		return s.install(c, &c.before, &c.after)
	})
	rejected(t, err, "重新预览")
	assertFiles(t, home, files{config: ptr("old")})
	noStaging(t, home)
}
