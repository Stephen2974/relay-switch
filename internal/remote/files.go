package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Files distinguishes an absent file (nil) from an empty file.
type Files = map[string]*string

func allowed(name string) bool {
	switch name {
	case ".codex/config.toml", ".codex/auth.json", ".claude/settings.json",
		".config/opencode/opencode.json", ".gemini/.env", ".gemini/settings.json":
		return true
	}
	return false
}

var (
	errPath   = errors.New("只允许操作受支持的 Agent 配置文件。")
	errSize   = errors.New("配置文件不能超过 256 KiB。")
	errFormat = errors.New("配置文件必须是 UTF-8 文本。")
	errRename = errors.New("远端 SFTP 不支持原子替换，请启用 posix-rename 扩展。")
)

func fileError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrPermission) {
		return errors.New("远端文件权限不足，请检查 SSH 用户对配置目录的读写权限。")
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errConnection
	}
	return errors.New("远端文件操作失败，请检查 SFTP、可用空间及文件权限。")
}

type transfer func(context.Context, time.Duration, func(*sftp.Client) error) error

func temporary(server Server) transfer {
	return func(ctx context.Context, timeout time.Duration, fn func(*sftp.Client) error) error {
		client, err := connect(ctx, server)
		if err != nil {
			return err
		}
		defer client.Close()
		return runSFTP(ctx, client, timeout, func() { client.Close() }, fn)
	}
}

func runSFTP(ctx context.Context, client *ssh.Client, timeout time.Duration, abort func(), fn func(*sftp.Client) error) (result error) {
	if err := contextErr(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Subsystem negotiation, transfers and even SFTP close can block.
	// Interrupt the underlying SSH transport if the peer stops responding.
	stop := context.AfterFunc(ctx, abort)
	defer func() {
		if !stop() {
			abort()
		}
		if cause := contextErr(ctx); cause != nil {
			result = cause
		}
	}()
	fs, err := sftp.NewClient(client)
	if err != nil {
		return errors.New("无法打开 SFTP，请检查服务器是否启用了 SFTP 子系统。")
	}
	defer fs.Close()
	return fn(fs)
}

func checkSFTP(fs *sftp.Client) error {
	_, err := fs.Getwd()
	return fileError(err)
}

func Check(ctx context.Context, s Server) error {
	return temporary(s)(ctx, connectTimeout, checkSFTP)
}

func checkDir(info os.FileInfo, dir string) error {
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝访问符号链接或非常规目录 ~/%s。", dir)
	}
	if info.Mode().Perm()&0002 != 0 {
		return fmt.Errorf("~/%s 允许其他用户写入，请先收紧目录权限。", dir)
	}
	return nil
}

// pkg/sftp v1 has no permission argument on Mkdir. Set and verify the
// directory's mode before putting anything inside it.
func privateDir(fs *sftp.Client, dir string) error {
	if err := fs.Mkdir(dir); err != nil {
		return fileError(err)
	}
	info, err := fs.Lstat(dir)
	if err != nil {
		return fileError(err)
	}
	if err := checkDir(info, dir); err != nil {
		return err
	}
	if err := fs.Chmod(dir, 0700); err != nil {
		return fileError(err)
	}
	info, err = fs.Lstat(dir)
	if err != nil {
		return fileError(err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("远端 SFTP 无法设置目录权限为 0700，已停止操作。")
	}
	return nil
}

// Validate every path component, including dot. Relative SFTP paths are
// interpreted by the subsystem relative to the logged-in user's directory.
func directory(fs *sftp.Client, dir string, create bool) (bool, error) {
	if dir != "." {
		if ok, err := directory(fs, path.Dir(dir), create); !ok || err != nil {
			return false, err
		}
	}
	info, err := fs.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) && dir != "." {
		if !create {
			return false, nil
		}
		return true, privateDir(fs, dir)
	}
	if err != nil {
		return false, fileError(err)
	}
	return true, checkDir(info, dir)
}

func read(fs *sftp.Client, name string) (*string, error) {
	if ok, err := directory(fs, path.Dir(name), false); err != nil || !ok {
		return nil, err
	}
	info, err := fs.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fileError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("拒绝读取符号链接或非常规文件 ~/%s。", name)
	}
	if info.Size() > maxFile {
		return nil, errSize
	}
	f, err := fs.Open(name)
	if err != nil {
		return nil, fileError(err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, fileError(err)
	}
	if len(data) > maxFile {
		return nil, errSize
	}
	if int64(len(data)) != info.Size() {
		return nil, fmt.Errorf("~/%s 在读取期间发生变化，请重试。", name)
	}
	if !utf8.Valid(data) {
		return nil, errFormat
	}
	value := string(data)
	return &value, nil
}

func ReadFiles(ctx context.Context, s Server, paths []string) (Files, error) {
	return readFiles(ctx, paths, temporary(s))
}

func readFiles(ctx context.Context, paths []string, run transfer) (Files, error) {
	if len(paths) == 0 {
		return nil, errPath
	}
	for _, name := range paths {
		if !allowed(name) {
			return nil, errPath
		}
	}
	result := make(Files, len(paths))
	err := run(ctx, time.Minute, func(fs *sftp.Client) error {
		for _, name := range paths {
			value, err := read(fs, name)
			if err != nil {
				return err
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

func equal(a, b *string) bool {
	return a == b || a != nil && b != nil && *a == *b
}

type transaction struct {
	fs   *sftp.Client
	dirs map[string]string
	tmp  map[string]bool
}

func (t *transaction) cleanup() {
	// Never recursively remove anything on a remote host.
	for name := range t.tmp {
		t.fs.Remove(name)
	}
	for _, dir := range t.dirs {
		t.fs.RemoveDirectory(dir)
	}
}

// OpenFile creates with a default mode on SFTP v3. A private directory on
// the same filesystem prevents even a briefly public handle to a future key.
func (t *transaction) stage(name string, content *string) (string, error) {
	if content == nil {
		return "", nil
	}
	parent := path.Dir(name)
	if _, err := directory(t.fs, parent, true); err != nil {
		return "", err
	}
	dir := t.dirs[parent]
	if dir == "" {
		var id [16]byte
		rand.Read(id[:])
		dir = path.Join(parent, ".relay-"+hex.EncodeToString(id[:]))
		if err := privateDir(t.fs, dir); err != nil {
			return "", err
		}
		t.dirs[parent] = dir
	}
	tmp := path.Join(dir, path.Base(name))
	f, err := t.fs.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return "", fileError(err)
	}
	t.tmp[tmp] = true
	if err := writePrivate(t.fs, f, *content); err != nil {
		f.Close()
		return "", err
	}
	return tmp, fileError(f.Close())
}

func writePrivate(fs *sftp.Client, f *sftp.File, content string) error {
	if err := f.Chmod(0600); err != nil {
		return fileError(err)
	}
	info, err := f.Stat()
	if err != nil {
		return fileError(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return errors.New("远端 SFTP 无法设置文件权限为 0600，已停止操作。")
	}
	if n, err := f.Write([]byte(content)); err != nil || n != len(content) {
		return errors.New("远端文件写入不完整，请检查磁盘空间。")
	}
	if _, ok := fs.HasExtension("fsync@openssh.com"); ok {
		return fileError(f.Sync())
	}
	return nil
}

func verify(fs *sftp.Client, name string, want *string) error {
	actual, err := read(fs, name)
	if err != nil {
		return err
	}
	if !equal(actual, want) {
		return fmt.Errorf("~/%s 在预览后已被修改，请重新预览。", name)
	}
	return nil
}

func (t *transaction) commit(name, tmp string, expected *string) error {
	if err := verify(t.fs, name, expected); err != nil {
		return err
	}
	var err error
	switch {
	case tmp == "":
		err = t.fs.Remove(name)
	case expected == nil:
		err = t.fs.Rename(tmp, name)
	default:
		err = t.fs.PosixRename(tmp, name)
	}
	if err != nil {
		return fileError(err)
	}
	delete(t.tmp, tmp)
	return nil
}

func apply(fs *sftp.Client, before, after Files) (result error) {
	t := transaction{fs, make(map[string]string), make(map[string]bool)}
	defer t.cleanup()
	var changed, committed []string
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if err := verify(fs, name, before[name]); err != nil {
			return err
		}
		if !equal(before[name], after[name]) {
			if before[name] != nil && after[name] != nil {
				if _, ok := fs.HasExtension("posix-rename@openssh.com"); !ok {
					return errRename
				}
			}
			changed = append(changed, name)
		}
	}
	staged := make(map[string]string)
	for _, name := range changed {
		tmp, err := t.stage(name, after[name])
		if err != nil {
			return err
		}
		staged[name] = tmp
	}
	// SFTP guarantees one rename at a time. Restore the completed prefix on a
	// later failure, but never overwrite another process's intervening edit.
	defer func() {
		if result == nil {
			return
		}
		var failed []string
		for _, name := range slices.Backward(committed) {
			tmp, err := t.stage(name, before[name])
			if err != nil || t.commit(name, tmp, after[name]) != nil {
				failed = append(failed, name)
			}
		}
		if len(failed) > 0 {
			result = errors.New("自动回滚未完成，请核对并从备份恢复 " + strings.Join(failed, "、"))
		}
	}()
	for _, name := range changed {
		if err := t.commit(name, staged[name], before[name]); err != nil {
			return err
		}
		committed = append(committed, name)
	}
	for _, name := range committed {
		if err := verify(fs, name, after[name]); err != nil {
			return errors.New("远端配置写入后校验失败。")
		}
	}
	return nil
}

var writers sync.Map

type endpoint struct {
	host, user string
	port       int
}

func targetOf(s Server) endpoint {
	return endpoint{strings.ToLower(s.Host), s.Username, s.Port}
}

// WriteFiles stages verified private files and atomically replaces each
// destination. Callers retain an encrypted recovery journal across disconnects.
func WriteFiles(ctx context.Context, s Server, before, after Files) error {
	return writeFiles(ctx, targetOf(s), before, after, temporary(s))
}

func writeFiles(ctx context.Context, target endpoint, before, after Files, run transfer) error {
	if len(before) == 0 || len(before) != len(after) {
		return errPath
	}
	for name, value := range after {
		if _, ok := before[name]; !ok || !allowed(name) {
			return errPath
		}
		if value != nil && len(*value) > maxFile {
			return errSize
		}
		if value != nil && !utf8.ValidString(*value) {
			return errFormat
		}
	}
	done := make(chan struct{})
	for {
		previous, busy := writers.LoadOrStore(target, done)
		if !busy {
			break
		}
		select {
		case <-ctx.Done():
			return contextErr(ctx)
		case <-previous.(chan struct{}):
		}
	}
	defer close(done)
	defer writers.Delete(target)
	return run(ctx, 90*time.Second, func(fs *sftp.Client) error {
		return apply(fs, before, after)
	})
}
