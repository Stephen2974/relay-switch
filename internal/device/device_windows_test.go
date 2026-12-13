package device

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

const sample = "临时 test password - 令牌 🔐"

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRememberLoadForget(t *testing.T) {
	dir := t.TempDir()
	if !Supported || Saved(dir) {
		t.Fatal("unexpected starting state")
	}
	if v, err := Load(dir); err == nil || v != "" {
		t.Fatal("loaded a missing password")
	}
	check(t, Forget(dir))
	vault := filepath.Join(dir, "relay.vault")
	check(t, os.WriteFile(vault, []byte("unrelated"), 0600))
	for _, password := range []string{sample, strings.Repeat("🔐", 1024), "second-password"} {
		check(t, Remember(dir, password))
		if !Saved(dir) {
			t.Fatal("missing saved credential")
		}
		raw, err := os.ReadFile(filepath.Join(dir, filename))
		check(t, err)
		if len(raw) == 0 || bytes.Contains(raw, []byte(password)) {
			t.Fatal("plaintext on disk")
		}
		p, err := Load(dir)
		check(t, err)
		if p != password {
			t.Fatal("unexpected recovered password")
		}
	}
	check(t, Forget(dir))
	check(t, Forget(dir))
	files, err := os.ReadDir(dir)
	check(t, err)
	if Saved(dir) || len(files) != 1 || files[0].Name() != "relay.vault" {
		t.Fatal("unexpected files after forget")
	}
	raw, err := os.ReadFile(vault)
	check(t, err)
	if string(raw) != "unrelated" {
		t.Fatal("vault changed")
	}
}

func TestProtectedACLAndInvalidValues(t *testing.T) {
	dir := t.TempDir()
	check(t, Remember(dir, sample))
	f, err := os.Open(filepath.Join(dir, filename))
	check(t, err)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	check(t, err)
	if !private(windows.Handle(f.Fd()), user.User.Sid) {
		t.Fatal("unprotected ACL")
	}
	check(t, f.Close())
	for _, invalid := range []string{"", strings.Repeat("a", maxPassword+1), "\xff"} {
		if Remember(dir, invalid) == nil {
			t.Fatal("accepted invalid password")
		}
	}
	if p, err := Load(dir); err != nil || p != sample {
		t.Fatal("bad input clobbered prior credential")
	}
}

func TestTamperAndTransplant(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	check(t, Remember(dir, sample))
	check(t, Remember(other, sample))
	raw, err := os.ReadFile(filepath.Join(dir, filename))
	check(t, err)
	if _, err := crypt(other, raw, false); err == nil {
		t.Fatal("credential was not directory-bound")
	}
	raw[len(raw)-1] ^= 1
	for _, data := range [][]byte{raw, nil, []byte("invalid"), bytes.Repeat([]byte("a"), maxSealed+1)} {
		check(t, os.WriteFile(filepath.Join(dir, filename), data, 0600))
		if p, err := Load(dir); err == nil || p != "" || strings.Contains(err.Error(), dir) {
			t.Fatal("tampering not rejected safely")
		}
		if !Saved(dir) {
			t.Fatal("corrupt credential should still be removable")
		}
	}
	check(t, Forget(dir))
}

func reject(t *testing.T, dir string) {
	t.Helper()
	if err := Remember(dir, sample); err == nil || Saved(dir) {
		t.Fatal("accepted unsafe credential path")
	}
	if p, err := Load(dir); err == nil || p != "" {
		t.Fatal("loaded unsafe credential")
	}
	if Forget(dir) == nil {
		t.Fatal("forgot unsafe credential")
	}
}

func TestRejectUnsafeObjects(t *testing.T) {
	t.Run("directory", func(t *testing.T) {
		dir := t.TempDir()
		check(t, os.Mkdir(filepath.Join(dir, filename), 0700))
		reject(t, dir)
	})
	t.Run("inherited permissions", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, filename)
		check(t, os.WriteFile(path, []byte("unrelated"), 0600))
		reject(t, dir)
		raw, err := os.ReadFile(path)
		check(t, err)
		if string(raw) != "unrelated" {
			t.Fatal("unmanaged file was changed")
		}
	})
	t.Run("hard link", func(t *testing.T) {
		dir := t.TempDir()
		check(t, Remember(dir, sample))
		other := filepath.Join(dir, "another-file")
		check(t, os.Link(filepath.Join(dir, filename), other))
		reject(t, dir)
		check(t, os.Remove(other))
		if p, err := Load(dir); err != nil || p != sample {
			t.Fatal("hardlink altered credential")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		dir, other := t.TempDir(), t.TempDir()
		check(t, Remember(other, sample))
		if err := os.Symlink(filepath.Join(other, filename), filepath.Join(dir, filename)); err != nil {
			t.Skipf("creating symlinks unavailable: %v", err)
		}
		reject(t, dir)
		if p, err := Load(other); err != nil || p != sample {
			t.Fatal("symlink altered target")
		}
	})
}

// Junctions exercise both parent and final-component reparse protection,
// including on Windows installations without symlink privileges.
func TestJunctions(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	check(t, os.Mkdir(filepath.Join(other, "subdir"), 0700))
	link := filepath.Join(dir, filename)
	check(t, os.Mkdir(link, 0700))
	name, err := windows.UTF16PtrFromString(link)
	check(t, err)
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	check(t, err)
	target, err := windows.UTF16FromString(`\??\` + other)
	check(t, err)
	display, err := windows.UTF16FromString(other)
	check(t, err)
	b := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	for _, v := range []int{8 + 2*(len(target)+len(display)), 0, 0, 2 * (len(target) - 1), 2 * len(target), 2 * (len(display) - 1)} {
		b = binary.LittleEndian.AppendUint16(b, uint16(v))
	}
	for _, v := range append(target, display...) {
		b = binary.LittleEndian.AppendUint16(b, v)
	}
	var n uint32
	err = windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &b[0], uint32(len(b)), nil, 0, &n, nil)
	check(t, windows.CloseHandle(h))
	check(t, err)
	defer os.Remove(link)
	reject(t, dir)
	reject(t, link)
	reject(t, filepath.Join(link, "subdir"))
	for _, d := range []string{other, filepath.Join(other, "subdir")} {
		if _, err := os.Lstat(filepath.Join(d, filename)); !os.IsNotExist(err) {
			t.Fatal("junction target changed")
		}
	}
}
