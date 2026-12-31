package policy

import (
	"fmt"
	"os"
	"time"
)

const refreshLockTimeout = 500 * time.Millisecond

// Keep a persistent lock file: unlinking it would let two processes lock different inodes.
func acquireLKGRefreshLock(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid LKG refresh lock")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(refreshLockTimeout)
	for {
		acquired, err := tryLKGRefreshLock(file)
		if acquired {
			return file, nil
		}
		if err != nil || time.Now().After(deadline) {
			_ = file.Close()
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("LKG refresh lock busy")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
