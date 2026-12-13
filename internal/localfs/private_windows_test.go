package localfs

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPrivateACL(t *testing.T) {
	home := t.TempDir()
	seed(t, home, auth, "old")
	check(t, WriteFiles(t.Context(), home, files{auth: ptr("old"), other: nil}, files{auth: ptr("new"), other: ptr("value")}))
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	check(t, err)
	for _, name := range []string{auth, ".config", ".config/opencode", other} {
		f, err := os.Open(filepath.Join(home, name))
		check(t, err)
		ok := privateACL(windows.Handle(f.Fd()), user.User.Sid)
		check(t, f.Close())
		if !ok {
			t.Fatalf("unprotected ACL on %s", name)
		}
	}
}

// Creating a junction does not require Developer Mode or symlink privilege.
// Build the mount-point reparse buffer for two disposable test directories.
func TestWindowsJunction(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(home, ".config")
	check(t, os.Mkdir(link, 0700))
	name, err := windows.UTF16PtrFromString(link)
	check(t, err)
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	check(t, err)
	target, err := windows.UTF16FromString("\\??\\" + outside)
	check(t, err)
	display, err := windows.UTF16FromString(outside)
	check(t, err)
	b := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	b = binary.LittleEndian.AppendUint16(b, uint16(8+2*(len(target)+len(display))))
	for _, v := range []int{0, 0, 2 * (len(target) - 1), 2 * len(target), 2 * (len(display) - 1)} {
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
	checkUnsafeDir(t, home, outside)
	_, err = ReadFiles(t.Context(), link, []string{auth})
	rejected(t, err, "主目录")
}
