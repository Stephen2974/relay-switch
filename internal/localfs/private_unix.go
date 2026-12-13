//go:build unix

package localfs

import (
	"os"
	"syscall"
)

func isLink(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}

func safeDir(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.IsDir() && !isLink(info) && info.Mode().Perm()&0002 == 0 && stat.Uid == uint32(os.Geteuid())
}

func singleFile(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && stat.Nlink == 1 && stat.Uid == uint32(os.Geteuid())
}

func openRead(dir *os.Root, name string) (*os.File, error) {
	// O_NONBLOCK prevents a FIFO swapped in after Lstat from hanging the UI.
	return dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

func mkdirPrivate(dir *os.Root, name string) error {
	return dir.Mkdir(name, 0700)
}

func newPrivateFile(dir *os.Root, name string) (*os.File, error) {
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0600); err != nil {
		f.Close()
		dir.Remove(name)
		return nil, err
	}
	return f, nil
}
