package config

import (
	"fmt"
	"io"
	"os"
	"time"
)

// MaxYAMLBytes bounds local configuration and policy reads.
const MaxYAMLBytes = 1 << 20

// ReadBoundedFile distinguishes a genuinely absent path from an existing but unreadable file.
func ReadBoundedFile(path string, limit int64) (data []byte, modified time.Time, missing bool, err error) {
	if _, statErr := os.Lstat(path); statErr != nil {
		return nil, time.Time{}, os.IsNotExist(statErr), statErr
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, time.Time{}, false, fmt.Errorf("not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	defer func() { _ = file.Close() }()
	info, err = file.Stat()
	if err != nil {
		return nil, time.Time{}, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, time.Time{}, false, fmt.Errorf("not a regular file or exceeds %d bytes", limit)
	}
	data, err = io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, time.Time{}, false, err
	}
	if int64(len(data)) > limit {
		return nil, time.Time{}, false, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return data, info.ModTime(), false, nil
}
