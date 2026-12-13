package testssh

import (
	"errors"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/pkg/sftp"
)

func relative(name string) string {
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		return "."
	}
	return name
}

func (f *Fixture) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	return f.root.Open(relative(r.Filepath))
}

func (f *Fixture) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	flags := r.Pflags()
	if !flags.Excl || !flags.Creat {
		return nil, os.ErrPermission
	}
	return f.root.OpenFile(relative(r.Filepath), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
}

func (f *Fixture) rename(r *sftp.Request, overwrite bool) error {
	src, dst := relative(r.Filepath), relative(r.Target)
	if dst == f.options.FailRename {
		return os.ErrPermission
	}
	if !overwrite {
		if _, err := f.root.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			return os.ErrExist
		}
	}
	if err := f.root.Rename(src, dst); err != nil {
		return err
	}
	if mode, ok := f.modes.LoadAndDelete(src); ok {
		f.modes.Store(dst, mode)
	}
	return nil
}

func (f *Fixture) PosixRename(r *sftp.Request) error {
	return f.rename(r, true)
}

func (f *Fixture) Filecmd(r *sftp.Request) error {
	name := relative(r.Filepath)
	switch r.Method {
	case "Mkdir":
		return f.root.Mkdir(name, 0700)
	case "Remove", "Rmdir":
		f.modes.Delete(name)
		return f.root.Remove(name)
	case "Rename":
		return f.rename(r, false)
	case "Setstat":
		mode := os.FileMode(r.Attributes().Mode).Perm()
		if !r.AttrFlags().Permissions || (mode != 0600 && mode != 0700) {
			return os.ErrPermission
		}
		if f.options.DenyPrivateMode && mode == 0600 {
			mode = 0644
		}
		f.modes.Store(name, mode)
		if runtime.GOOS != "windows" {
			return f.root.Chmod(name, mode)
		}
		return nil
	default:
		return os.ErrPermission
	}
}

type entry struct {
	os.FileInfo
	mode os.FileMode
}

func (e entry) Mode() os.FileMode { return e.mode }

func (e entry) ListAt(out []os.FileInfo, offset int64) (int, error) {
	if offset != 0 || len(out) == 0 {
		return 0, io.EOF
	}
	out[0] = e
	return 1, io.EOF
}

func (f *Fixture) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	name := relative(r.Filepath)
	info, err := f.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	mode := info.Mode()
	// Windows doesn't implement POSIX permission bits. Preserve the mode
	// requested via SFTP to exercise permission checks on all hosts.
	if runtime.GOOS == "windows" {
		mode &^= 0022
		if perm, ok := f.modes.Load(name); ok {
			mode = mode.Type() | perm.(os.FileMode)
		}
	}
	if name == f.options.Symlink {
		mode = os.ModeSymlink | 0777
	}
	return entry{info, mode}, nil
}
