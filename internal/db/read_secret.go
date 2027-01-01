package db

import (
	"errors"
	"io"
	"os"
	"runtime"
)

// ReadExistingApprovalSecret never initializes or replaces a signing key.
func ReadExistingApprovalSecret(path string) ([]byte, error) {
	expected, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !expected.Mode().IsRegular() || (runtime.GOOS != "windows" && expected.Mode().Perm()&0o077 != 0) {
		return nil, errors.New("invalid approval secret file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(expected, actual) || !actual.Mode().IsRegular() {
		return nil, errors.New("approval secret changed")
	}
	key, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("invalid approval secret length")
	}
	return key, nil
}
