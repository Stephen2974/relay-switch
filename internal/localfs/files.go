// Package localfs manages the six Agent files under an explicit local home.
// All operations below the home use directory handles, never the process cwd.
package localfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const maxFile = 256 << 10

type files = map[string]*string

var (
	errPath    = errors.New("只允许操作受支持的 Agent 配置文件。")
	errHome    = errors.New("本机主目录不可用，请检查目录、链接和访问权限。")
	errSize    = errors.New("配置文件不能超过 256 KiB。")
	errFormat  = errors.New("配置文件必须是 UTF-8 文本。")
	errIO      = errors.New("本机文件操作失败，请检查可用空间、文件占用及读写权限。")
	errLink    = errors.New("拒绝访问符号链接、联接点、硬链接或非常规配置文件。")
	errDir     = errors.New("本机配置目录不安全，请检查目录权限、符号链接和联接点。")
	errChanged = errors.New("本机配置目录或文件在操作期间发生变化，请重新预览。")
	errPrivate = errors.New("无法为本机配置文件设置私有权限，请检查磁盘类型和用户权限。")
)

func allowed(name string) bool {
	switch name {
	case ".codex/config.toml", ".codex/auth.json", ".claude/settings.json",
		".config/opencode/opencode.json", ".gemini/.env", ".gemini/settings.json":
		return true
	}
	return false
}

func checkContext(ctx context.Context) error {
	switch ctx.Err() {
	case context.Canceled:
		return errors.New("本机文件操作已取消。")
	case context.DeadlineExceeded:
		return errors.New("本机文件操作超时。")
	}
	return nil
}

// Requests from different windows may refer to the same home via different
// spellings. Serialize the small local transactions, including previews.
var busy = make(chan struct{}, 1)

type scope struct {
	home *os.Root
	dirs map[string]*os.Root
}

func withHome(ctx context.Context, home string, fn func(*scope) error) error {
	slash := filepath.ToSlash(home)
	if !filepath.IsAbs(home) || strings.HasPrefix(slash, "//") || strings.Contains(slash+"/", "/../") {
		return errHome
	}
	home = filepath.Clean(home)
	if filepath.Dir(home) == home {
		return errHome
	}
	select {
	case <-ctx.Done():
		return checkContext(ctx)
	case busy <- struct{}{}:
		defer func() { <-busy }()
	}
	if err := checkContext(ctx); err != nil {
		return err
	}
	info, err := os.Lstat(home)
	if err != nil || !safeDir(info) {
		return errHome
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return errHome
	}
	defer root.Close()
	if !sameDir(root, info) {
		return errChanged
	}
	s := &scope{home: root, dirs: make(map[string]*os.Root)}
	defer func() {
		for _, dir := range s.dirs {
			dir.Close()
		}
	}()
	return fn(s)
}

func sameDir(root *os.Root, expected os.FileInfo) bool {
	actual, err := root.Stat(".")
	return err == nil && safeDir(actual) && os.SameFile(expected, actual)
}

// Pin each directory separately. Re-check it through its parent before each
// operation, so a directory swapped during a transfer is never silently used.
func (s *scope) directory(name string, create bool) (*os.Root, error) {
	info, err := os.Lstat(s.home.Name())
	if err != nil || !safeDir(info) || !sameDir(s.home, info) {
		return nil, errChanged
	}
	parent := s.home
	prefix := ""
	for part := range strings.SplitSeq(path.Dir(name), "/") {
		prefix = path.Join(prefix, part)
		dir := s.dirs[prefix]
		info, err := parent.Lstat(part)
		if errors.Is(err, os.ErrNotExist) {
			if dir != nil {
				return nil, errChanged
			}
			if !create {
				return nil, nil
			}
			if err := mkdirPrivate(parent, part); err != nil {
				return nil, errPrivate
			}
			info, err = parent.Lstat(part)
		}
		if err != nil {
			return nil, errIO
		}
		if !safeDir(info) {
			return nil, errDir
		}
		if dir == nil {
			dir, err = parent.OpenRoot(part)
			if err != nil {
				return nil, errIO
			}
			s.dirs[prefix] = dir
		}
		if !sameDir(dir, info) {
			return nil, errChanged
		}
		parent = dir
	}
	return parent, nil
}

func (s *scope) read(name string) (*string, error) {
	dir, err := s.directory(name, false)
	if err != nil || dir == nil {
		return nil, err
	}
	return readText(dir, path.Base(name))
}

func readText(dir *os.Root, base string) (*string, error) {
	info, err := dir.Lstat(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errIO
	}
	if !info.Mode().IsRegular() || isLink(info) {
		return nil, errLink
	}
	if info.Size() > maxFile {
		return nil, errSize
	}
	f, err := openRead(dir, base)
	if err != nil {
		return nil, errIO
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !singleFile(f, opened) {
		return nil, errLink
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, errIO
	}
	if len(data) > maxFile {
		return nil, errSize
	}
	final, err := dir.Lstat(base)
	if err != nil || isLink(final) || !os.SameFile(info, final) || !final.ModTime().Equal(info.ModTime()) ||
		final.Size() != info.Size() || int64(len(data)) != info.Size() {
		return nil, errChanged
	}
	if !utf8.Valid(data) {
		return nil, errFormat
	}
	value := string(data)
	return &value, nil
}

// ReadFiles returns nil entries for absent files. It never creates directories.
func ReadFiles(ctx context.Context, home string, paths []string) (map[string]*string, error) {
	if len(paths) == 0 {
		return nil, errPath
	}
	for _, name := range paths {
		if !allowed(name) {
			return nil, errPath
		}
	}
	result := make(files)
	err := withHome(ctx, home, func(s *scope) error {
		for _, name := range paths {
			if err := checkContext(ctx); err != nil {
				return err
			}
			value, err := s.read(name)
			if err != nil {
				return fmt.Errorf("~/%s %w", name, err)
			}
			result[name] = value
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
