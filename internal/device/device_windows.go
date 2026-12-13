// Package device stores the optional local unlock credential using the
// current Windows user's DPAPI keys. It never opens or modifies the vault.
package device

import (
	"crypto/sha256"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	Supported   bool = true
	filename         = "relay.dpapi"
	maxPassword      = 4096 // 1024 four-byte Unicode characters
	maxSealed        = 64 << 10
)

var (
	errStore   = errors.New("无法安全访问本机凭据，请检查数据目录、文件权限及链接。")
	errDPAPI   = errors.New("Windows 无法保护或解密本机凭据，请使用主密码重新解锁。")
	errMissing = errors.New("没有保存本机凭据。")
	mu         sync.Mutex
)

// Bind the blob to this application and data directory. The entropy is
// domain separation, not a second secret. The OS provides the user key.
func crypt(dir string, data []byte, protect bool) ([]byte, error) {
	if len(data) == 0 || len(data) > maxSealed {
		return nil, errDPAPI
	}
	sum := sha256.Sum256([]byte("relay-switch/device/v1\x00" + strings.ToUpper(filepath.Clean(dir))))
	entropy := windows.DataBlob{Size: uint32(len(sum)), Data: &sum[0]}
	input := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	// Deliberately omit CRYPTPROTECT_LOCAL_MACHINE. No UI or fallback.
	if protect {
		err = windows.CryptProtectData(&input, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&input, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil || out.Data == nil {
		return nil, errDPAPI
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	buf := unsafe.Slice(out.Data, out.Size)
	defer clear(buf)
	if len(buf) == 0 || len(buf) > maxSealed {
		return nil, errDPAPI
	}
	return append([]byte(nil), buf...), nil
}

// Remember encrypts before opening the destination. An exclusive handle
// prevents another process from replacing the verified file during the write.
func Remember(dir, password string) error {
	mu.Lock()
	defer mu.Unlock()
	if len(password) == 0 || len(password) > maxPassword || !utf8.ValidString(password) {
		return errDPAPI
	}
	plain := []byte(password)
	defer clear(plain)
	sealed, err := crypt(dir, plain, true)
	if err != nil {
		return err
	}
	h, err := openFile(dir, write)
	if err != nil {
		return err
	}
	var n uint32
	if windows.WriteFile(h, sealed, &n, nil) != nil || int(n) != len(sealed) ||
		windows.SetEndOfFile(h) != nil || windows.FlushFileBuffers(h) != nil {
		// A partial credential cannot be used. Dispose of this same handle.
		_ = remove(h)
		_ = windows.CloseHandle(h)
		return errStore
	}
	if windows.CloseHandle(h) != nil {
		return errStore
	}
	return nil
}

func Load(dir string) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	h, err := openFile(dir, read)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]byte, maxSealed+1)
	var n uint32
	if windows.ReadFile(h, buf, &n, nil) != nil || n == 0 || n > maxSealed {
		return "", errStore
	}
	plain, err := crypt(dir, buf[:n], false)
	if err != nil {
		return "", err
	}
	defer clear(plain)
	if len(plain) > maxPassword || !utf8.Valid(plain) {
		return "", errDPAPI
	}
	return string(plain), nil
}

// Saved checks presence without repeatedly decrypting the password. Even a
// stale or corrupt credential remains visible for explicit removal.
func Saved(dir string) bool {
	mu.Lock()
	defer mu.Unlock()
	h, err := openFile(dir, read)
	return err == nil && windows.CloseHandle(h) == nil
}

func Forget(dir string) error {
	mu.Lock()
	defer mu.Unlock()
	h, err := openFile(dir, erase)
	if err == errMissing {
		return nil
	}
	if err != nil {
		return err
	}
	err = remove(h)
	if windows.CloseHandle(h) != nil || err != nil {
		return errStore
	}
	return nil
}

func remove(h windows.Handle) error {
	deleteFile := uint32(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&deleteFile)), 4)
}
