package policy

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/php-workx/fuse/internal/config"
)

const (
	defaultLKGMaxAge   = 7 * 24 * time.Hour
	lkgSuffix          = ".lkg"
	lkgLockSuffix      = ".lock"
	lkgClockSkew       = time.Minute
	lkgHeaderAllowance = 8192
)

type LoadState string

const (
	StateDefault LoadState = "default"
	StatePrimary LoadState = "primary"
	StateLKG     LoadState = "last_known_good"
	StateInvalid LoadState = "invalid"
)

// Snapshot describes the effective policy without conflating corruption and absence.
type Snapshot struct {
	Policy   *PolicyConfig
	State    LoadState
	Revision string
	Code     string
	Age      time.Duration
	Warning  string
}

// LoadSnapshot loads a validated policy and optionally refreshes its LKG.
func LoadSnapshot(path string, enabled bool, maxAge time.Duration, refresh bool) (Snapshot, error) {
	if maxAge <= 0 {
		maxAge = defaultLKGMaxAge
	}
	data, _, missing, readErr := config.ReadBoundedFile(path, config.MaxYAMLBytes)
	if readErr == nil {
		if cfg, err := loadPolicyFromBytes(data); err == nil {
			snap := Snapshot{Policy: cfg, State: StatePrimary, Code: "policy_primary", Revision: digest(data)}
			if enabled && refresh {
				if err := saveLKGBytes(data, path, path+lkgSuffix); err != nil {
					snap.Warning = "could not refresh last-known-good policy"
				}
			}
			return snap, nil
		}
	}
	_, lkgErr := os.Lstat(path + lkgSuffix)
	if missing && os.IsNotExist(lkgErr) {
		// The persistent refresh lock is evidence that a primary policy was previously configured.
		if _, lockErr := os.Lstat(path + lkgSuffix + lkgLockSuffix); !os.IsNotExist(lockErr) {
			return invalidSnapshot("prior policy refresh recorded, but both policy and LKG are missing")
		}
		return Snapshot{State: StateDefault, Code: "policy_default", Revision: digest(nil)}, nil
	}
	if !enabled {
		return invalidSnapshot("last-known-good fallback disabled")
	}
	snap, err := loadLKGSnapshot(path+lkgSuffix, maxAge)
	if err != nil {
		return invalidSnapshot("no valid last-known-good policy (" + err.Error() + ")")
	}
	snap.Warning = "primary policy unavailable or invalid; using last-known-good policy"
	return snap, nil
}

func invalidSnapshot(reason string) (Snapshot, error) {
	return Snapshot{State: StateInvalid, Code: "policy_invalid"}, fmt.Errorf("policy invalid: %s", reason)
}

// LoadPolicyWithLKG is the compatibility API for callers requiring a primary or LKG.
func LoadPolicyWithLKG(path string, maxAge time.Duration) (*PolicyConfig, error) {
	snap, err := LoadSnapshot(path, true, maxAge, true)
	if err != nil {
		return nil, err
	}
	if snap.State == StateDefault {
		return nil, os.ErrNotExist
	}
	return snap.Policy, nil
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// saveLKGBytes serializes refreshes across hook processes and rejects stale readers.
func saveLKGBytes(data []byte, sourcePath, lkgPath string) error {
	lock, err := acquireLKGRefreshLock(lkgPath + lkgLockSuffix)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	current, _, _, err := config.ReadBoundedFile(sourcePath, config.MaxYAMLBytes)
	if err != nil || !bytes.Equal(current, data) {
		return fmt.Errorf("primary policy changed before LKG refresh")
	}
	return writeLKGBytes(data, sourcePath, lkgPath)
}

// writeLKGBytes uses a private, unique same-directory file; failed refresh leaves prior LKG intact.
func writeLKGBytes(data []byte, sourcePath, lkgPath string) error {
	file, err := os.CreateTemp(filepath.Dir(lkgPath), ".policy-lkg-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer func() { _ = os.Remove(name) }()
	header := fmt.Sprintf("# LKG saved: %s\n# Original: %s (sha256: %s)\n", time.Now().UTC().Format(time.RFC3339), sourcePath, digest(data))
	if _, err = file.WriteString(header); err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return replaceLKG(name, lkgPath)
}

func LoadLKG(path string, maxAge time.Duration) (*PolicyConfig, error) {
	snap, err := loadLKGSnapshot(path, maxAge)
	return snap.Policy, err
}

func loadLKGSnapshot(path string, maxAge time.Duration) (Snapshot, error) {
	if maxAge <= 0 {
		maxAge = defaultLKGMaxAge
	}
	data, mtime, _, err := config.ReadBoundedFile(path, config.MaxYAMLBytes+lkgHeaderAllowance)
	if err != nil {
		return Snapshot{}, fmt.Errorf("LKG inaccessible")
	}
	now := time.Now()
	first, rest, ok := strings.Cut(string(data), "\n")
	if !ok || !strings.HasPrefix(first, "# LKG saved: ") {
		return Snapshot{}, fmt.Errorf("LKG timestamp header invalid")
	}
	saved, err := time.Parse(time.RFC3339, strings.TrimPrefix(first, "# LKG saved: "))
	if err != nil || saved.After(now.Add(lkgClockSkew)) || mtime.After(now.Add(lkgClockSkew)) || now.Sub(saved) > maxAge || now.Sub(mtime) > maxAge {
		return Snapshot{}, fmt.Errorf("LKG timestamp invalid or expired")
	}
	second, body, ok := strings.Cut(rest, "\n")
	marker := " (sha256: "
	idx := strings.LastIndex(second, marker)
	if !ok || !strings.HasPrefix(second, "# Original: ") || idx < 0 || !strings.HasSuffix(second, ")") {
		return Snapshot{}, fmt.Errorf("LKG checksum header invalid")
	}
	if second[idx+len(marker):len(second)-1] != digest([]byte(body)) {
		return Snapshot{}, fmt.Errorf("LKG checksum invalid")
	}
	if len(body) > config.MaxYAMLBytes {
		return Snapshot{}, fmt.Errorf("LKG body exceeds size limit")
	}
	cfg, err := loadPolicyFromBytes([]byte(body))
	if err != nil {
		return Snapshot{}, fmt.Errorf("LKG policy validation failed")
	}
	return Snapshot{Policy: cfg, State: StateLKG, Code: "policy_lkg", Revision: digest([]byte(body)), Age: max(now.Sub(saved), now.Sub(mtime))}, nil
}
