// Package vault maintains the versioned encrypted snapshot shared with Relay v0.1.
package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/crypto/argon2"
)

const (
	magic     = "RELAY\x00\x01"
	saltLen   = 16
	nonceLen  = 12
	headerLen = len(magic) + saltLen
	limit     = 256 << 20
)

var (
	ErrAuth    = errors.New("密码错误或保险库文件已损坏。")
	ErrDisk    = errors.New("无法读取或写入保险库，请检查数据目录权限与磁盘空间。")
	ErrChanged = errors.New("运行期间保险库文件被替换或修改。请停止服务并检查数据目录。")
	ErrSize    = errors.New("保险库超过 256 MiB，请先清理不再需要的历史记录。")
)

type File struct {
	path      string
	salt, key []byte
	digest    [32]byte
	exists    bool
}

func derive(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 4, 32)
}

func (f *File) aead() cipher.AEAD {
	c, err := aes.NewCipher(f.key)
	if err != nil {
		panic("invalid vault key size")
	}
	a, err := cipher.NewGCM(c)
	if err != nil {
		panic("invalid GCM")
	}
	return a
}

func read(path string) ([]byte, error) {
	stat, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !stat.Mode().IsRegular() {
		return nil, ErrDisk
	}
	if stat.Size() > limit {
		return nil, ErrSize
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, ErrDisk
	}
	return data, nil
}

// Open decrypts into dst. For a new vault, dst supplies the initial schema.
func Open(path, password string, dst any) (*File, error) {
	data, err := read(path)
	if err != nil {
		return nil, err
	}
	f := &File{path: path, salt: make([]byte, saltLen)}
	if data == nil {
		rand.Read(f.salt)
		f.key = derive(password, f.salt)
		if err := f.Commit(dst); err != nil {
			f.Close()
			return nil, err
		}
		return f, nil
	}
	if len(data) < headerLen+nonceLen+16 || !bytes.HasPrefix(data, []byte(magic)) {
		return nil, ErrAuth
	}
	copy(f.salt, data[len(magic):headerLen])
	f.key = derive(password, f.salt)
	plain, err := f.aead().Open(nil, data[headerLen:headerLen+nonceLen], data[headerLen+nonceLen:], data[:headerLen])
	defer clear(plain)
	if err != nil || json.Unmarshal(plain, dst) != nil {
		f.Close()
		return nil, ErrAuth
	}
	f.digest = sha256.Sum256(data)
	f.exists = true
	return f, nil
}

// Re-authenticating a browser tab never swaps out other sessions' vault state.
func (f *File) Check(password string) bool {
	candidate := derive(password, f.salt)
	defer clear(candidate)
	return subtle.ConstantTimeCompare(candidate, f.key) == 1
}

func (f *File) Close() {
	clear(f.key)
	f.key = nil
}

func (f *File) Commit(value any) error {
	if f.key == nil {
		return ErrAuth
	}
	plain, err := json.Marshal(value)
	if err != nil {
		return ErrDisk
	}
	defer clear(plain)
	if len(plain)+headerLen+nonceLen+16 > limit {
		return ErrSize
	}
	nonce := make([]byte, nonceLen)
	rand.Read(nonce)
	header := append([]byte(magic), f.salt...)
	raw := append(header, nonce...)
	raw = f.aead().Seal(raw, nonce, plain, header)
	dir := filepath.Dir(f.path)
	if os.MkdirAll(dir, 0700) != nil {
		return ErrDisk
	}
	tmp, err := os.CreateTemp(dir, ".relay-*")
	if err != nil {
		return ErrDisk
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return ErrDisk
	}
	current, err := read(f.path)
	if err != nil {
		return err
	}
	if f.exists != (current != nil) || (f.exists && f.digest != sha256.Sum256(current)) {
		return ErrChanged
	}
	if err = os.Rename(tmp.Name(), f.path); err != nil {
		return ErrDisk
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	f.digest = sha256.Sum256(raw)
	f.exists = true
	return nil
}
