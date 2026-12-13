package vault

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCompatibilityAndReplacement(t *testing.T) {
	// Encrypted by v0.1.0 using a disposable test password and no credentials.
	old, err := base64.StdEncoding.DecodeString("UkVMQVkAARx/+MPCWW7nlvyIC1xBsuD9HodbjS5qF0atKZQvarFnv7qw2VRDpS6EVqk7KoXAdeBdU8dB1uGSKR+Sur6egTeLiow5K20vxnLqnox3L7F8oFUwr+5/Y+6KBv1yfhY=")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "relay.vault")
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	var data struct{ Profiles []struct{ Name string } }
	f, err := Open(path, "demo-passphrase", &data)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if data.Profiles[0].Name != "开发环境" || !f.Check("demo-passphrase") || f.Check("incorrect") {
		t.Fatal("wrong decryption or authentication")
	}
	if err := f.Commit(data); err != nil {
		t.Fatal(err)
	}
	now, err := os.ReadFile(path)
	if err != nil || bytes.Equal(now, old) || bytes.Contains(now, []byte("开发环境")) {
		t.Fatal("encryption failed")
	}
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(f.Commit(data), ErrChanged) {
		t.Fatal("overwrote externally restored backup")
	}
	old[len(old)-1] ^= 1
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, "demo-passphrase", &data); !errors.Is(err, ErrAuth) {
		t.Fatal("tampered vault accepted")
	}
}

func TestNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "vault")
	payload := map[string]string{"token": "demo-secret"}
	f, err := Open(path, "password", &payload)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if f.Commit(payload) == nil {
		t.Fatal("locked write")
	}
	if _, err = Open(path, "wrong-password", &payload); !errors.Is(err, ErrAuth) {
		t.Fatal(err)
	}
	loaded := map[string]string{}
	g, err := Open(path, "password", &loaded)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if loaded["token"] != "demo-secret" {
		t.Fatal("missing data")
	}
}
