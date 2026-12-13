package localfs

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

type staged struct {
	text *string
	tmp  string
	info os.FileInfo
}

type change struct {
	name          string
	dir           *os.Root
	original      os.FileInfo
	before, after staged
}

func same(a, b *string) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func (s *scope) verify(name string, expected *string) error {
	actual, err := s.read(name)
	if err != nil {
		return fmt.Errorf("~/%s %w", name, err)
	}
	if !same(actual, expected) {
		return fmt.Errorf("~/%s 在预览后已被修改，请重新预览。", name)
	}
	return nil
}

// Prepare recovery data as well as new content before committing the first
// file. Rollback then needs no additional space for a copy of the old text.
func (f *staged) prepare(dir *os.Root) error {
	if f.text == nil {
		return nil
	}
	tmp := ".relay-" + rand.Text() + ".tmp"
	file, err := newPrivateFile(dir, tmp)
	if err != nil {
		return errPrivate
	}
	f.tmp = tmp
	f.info, err = file.Stat()
	if err != nil || !singleFile(file, f.info) {
		file.Close()
		return errLink
	}
	n, err := file.WriteString(*f.text)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err != nil || n != len(*f.text) || closeErr != nil {
		return errIO
	}
	return nil
}

func (f *staged) cleanup(dir *os.Root) error {
	if f.tmp == "" {
		return nil
	}
	info, err := dir.Lstat(f.tmp)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !os.SameFile(f.info, info) || dir.Remove(f.tmp) != nil {
		return errIO
	}
	f.tmp = ""
	return nil
}

func (s *scope) prepare(c *change) error {
	dir, err := s.directory(c.name, c.after.text != nil)
	if err != nil {
		return err
	}
	if dir == nil {
		return errChanged
	}
	if c.before.text != nil {
		info, err := dir.Lstat(path.Base(c.name))
		if err != nil || !info.Mode().IsRegular() || isLink(info) || info.Mode().Perm()&0200 == 0 {
			return errIO
		}
		c.original = info
	}
	c.dir = dir
	if err := c.before.prepare(dir); err != nil {
		return err
	}
	return c.after.prepare(dir)
}

// install makes one atomic change. A missing destination uses a hard link
// followed by unlinking our own staging name, so a concurrent creation can
// never be overwritten. Only same-directory operations are allowed.
func (s *scope) install(c *change, from, to *staged) error {
	if to.text != nil {
		content, err := readText(c.dir, to.tmp)
		if err != nil || !same(content, to.text) {
			return errChanged
		}
		info, err := c.dir.Lstat(to.tmp)
		if err != nil || !os.SameFile(to.info, info) {
			return errChanged
		}
		to.info = info
	}
	if err := s.verify(c.name, from.text); err != nil {
		return err
	}
	base := path.Base(c.name)
	if from.text != nil {
		// Even when the bytes match, refuse to clobber a replacement inode,
		// a newly read-only file, or a changed file during rollback.
		expected := from.info
		if from == &c.before {
			expected = c.original
		}
		info, err := c.dir.Lstat(base)
		if err != nil || !os.SameFile(info, expected) || info.Mode() != expected.Mode() ||
			!info.ModTime().Equal(expected.ModTime()) || isLink(info) {
			return errChanged
		}
	}
	switch {
	case to.text == nil:
		if err := c.dir.Remove(base); err != nil {
			return errIO
		}
	case from.text == nil:
		if err := c.dir.Link(to.tmp, base); err != nil {
			if errors.Is(err, os.ErrExist) {
				return errChanged
			}
			return errIO
		}
		// Verification also rejects a staging link that could not be removed.
		to.cleanup(c.dir)
	default:
		if err := c.dir.Rename(to.tmp, base); err != nil {
			return errIO
		}
		to.tmp = ""
	}
	return nil
}

func (s *scope) commit(ctx context.Context, changes []*change, after files) (result error) {
	var committed []*change
	defer func() {
		if result == nil {
			return
		}
		// A canceled request must not prevent recovery. Refuse rollback over
		// intervening edits, including edits made by an Agent itself.
		var failed []string
		for _, c := range slices.Backward(committed) {
			if s.install(c, &c.after, &c.before) != nil || s.verify(c.name, c.before.text) != nil {
				failed = append(failed, c.name)
			}
		}
		if len(failed) > 0 {
			result = errors.New("本机自动回滚未完成，请核对并从备份恢复 " + strings.Join(failed, "、"))
		}
	}()
	for _, c := range changes {
		if err := checkContext(ctx); err != nil {
			return err
		}
		if err := s.install(c, &c.before, &c.after); err != nil {
			return err
		}
		committed = append(committed, c)
	}
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if err := checkContext(ctx); err != nil {
			return err
		}
		if err := s.verify(name, after[name]); err != nil {
			return err
		}
	}
	return nil
}

func (s *scope) apply(ctx context.Context, before, after files) (result error) {
	var changes []*change
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if err := checkContext(ctx); err != nil {
			return err
		}
		if err := s.verify(name, before[name]); err != nil {
			return err
		}
		if !same(before[name], after[name]) {
			changes = append(changes, &change{name: name, before: staged{text: before[name]}, after: staged{text: after[name]}})
		}
	}
	defer func() {
		for _, c := range changes {
			for _, f := range []*staged{&c.before, &c.after} {
				if err := f.cleanup(c.dir); err != nil {
					result = errors.Join(result, errors.New("本机临时文件清理失败，请检查配置目录中的 .relay-*.tmp 文件。"))
				}
			}
		}
	}()
	for _, c := range changes {
		if err := checkContext(ctx); err != nil {
			return err
		}
		if err := s.prepare(c); err != nil {
			return fmt.Errorf("~/%s %w", c.name, err)
		}
	}
	return s.commit(ctx, changes, after)
}

// WriteFiles compares the entire preview before staging. Every key must occur
// in both maps. A nil value indicates absence, including a requested delete.
func WriteFiles(ctx context.Context, home string, before, after map[string]*string) error {
	if len(before) == 0 || len(before) != len(after) {
		return errPath
	}
	for name, value := range after {
		if _, ok := before[name]; !ok || !allowed(name) {
			return errPath
		}
		for _, content := range []*string{before[name], value} {
			if content != nil && len(*content) > maxFile {
				return errSize
			}
			if content != nil && !utf8.ValidString(*content) {
				return errFormat
			}
		}
	}
	return withHome(ctx, home, func(s *scope) error {
		return s.apply(ctx, before, after)
	})
}
