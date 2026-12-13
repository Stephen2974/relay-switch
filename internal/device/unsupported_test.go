//go:build !windows

package device

import (
	"os"
	"testing"
)

func TestUnsupported(t *testing.T) {
	dir := t.TempDir()
	if Supported || Saved(dir) || Remember(dir, "fixture") == nil || Forget(dir) == nil {
		t.Fatal("unsupported platform reported credential support")
	}
	if value, err := Load(dir); err == nil || value != "" {
		t.Fatal("unexpected credential")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("unsupported implementation touched the filesystem")
	}
}
