package db

import (
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// EnsureSecret reads the HMAC secret from path, creating it if it does
// not exist. The secret is 32 bytes of cryptographically random data.
// The file is created with mode 0o600.
func EnsureSecret(path string) ([]byte, error) {
	// Try to read existing secret.
	data, err := os.ReadFile(path)
	if err == nil {
		if len(data) != 32 {
			return nil, fmt.Errorf("invalid approval secret length; repair or restore the original secret")
		}
		return data, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read approval secret: %w", err)
	}

	// Ensure parent directory exists.
	dir := filepath.Dir(path)
	if mkdirErr := os.MkdirAll(dir, 0o700); mkdirErr != nil {
		return nil, fmt.Errorf("create secret directory: %w", mkdirErr)
	}

	// Generate new secret.
	secret := make([]byte, 32)
	if _, randErr := rand.Read(secret); randErr != nil {
		return nil, fmt.Errorf("generate secret: %w", randErr)
	}

	if err := writeNewSecret(path, secret, (*os.File).Write); err != nil {
		return nil, err
	}
	return secret, nil
}

func writeNewSecret(path string, secret []byte, write func(*os.File, []byte) (int, error)) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create approval secret: %w", err)
	}
	created, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	complete := false
	defer func() {
		_ = f.Close()
		if !complete {
			if current, statErr := os.Lstat(path); statErr == nil && os.SameFile(created, current) {
				_ = os.Remove(path)
			}
		}
	}()
	n, err := write(f, secret)
	if err != nil {
		return fmt.Errorf("write approval secret: %w", err)
	}
	if n != len(secret) {
		return io.ErrShortWrite
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	complete = true
	return nil
}

// EnsureApprovalSecret serializes initialization across database handles and
// refuses to replace a lost key for existing signed approval state.
func (d *DB) EnsureApprovalSecret(path string) ([]byte, error) {
	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
		var count int
		if queryErr := tx.QueryRow("SELECT (SELECT COUNT(*) FROM approvals WHERE signature_version=2)+" +
			"(SELECT COUNT(*) FROM pending_requests WHERE authorization_version=2)").Scan(&count); queryErr != nil {
			return nil, queryErr
		}
		if count > 0 {
			return nil, fmt.Errorf("approval secret missing for existing signed state; restore original secret")
		}
	}
	secret, err := EnsureSecret(path)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return secret, nil
}
