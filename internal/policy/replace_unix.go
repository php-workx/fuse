//go:build !windows

package policy

import "os"

func replaceLKG(from, to string) error { return os.Rename(from, to) }
