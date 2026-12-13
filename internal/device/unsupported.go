//go:build !windows

// Package device stores optional credentials in the current Windows user's
// DPAPI context. Other platforms never persist or access any credentials.
package device

import "errors"

const Supported bool = false

var errUnsupported = errors.New("此平台不支持记住主密码。")

func Remember(dir, password string) error { return errUnsupported }
func Load(dir string) (string, error)     { return "", errUnsupported }
func Forget(dir string) error             { return errUnsupported }
func Saved(dir string) bool               { return false }
