package db

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestNewSecretWriteFailureRemovesOnlyIncompleteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	key := make([]byte, 32)
	write := func(f *os.File, data []byte) (int, error) {
		n, err := f.Write(data[:8])
		if err != nil {
			return n, err
		}
		return n, errors.New("write interrupted")
	}
	if err := writeNewSecret(path, key, write); err == nil {
		t.Fatal("write error ignored")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("partial secret retained: %v", err)
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeNewSecret(path, key, write); err == nil {
		t.Fatal("existing secret overwritten")
	}
	if data, err := os.ReadFile(path); err != nil || len(data) != 32 {
		t.Fatalf("existing secret lost: %v", err)
	}
}

func TestNewSecretShortWriteAndSyncFailureAreRecoverable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(*os.File, []byte) (int, error)
		want  error
	}{
		{"short write", func(f *os.File, data []byte) (int, error) { return f.Write(data[:8]) }, io.ErrShortWrite},
		{"sync failure", func(f *os.File, data []byte) (int, error) {
			n, err := f.Write(data)
			if err != nil {
				return n, err
			}
			return n, f.Close()
		}, os.ErrClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secret")
			if err := writeNewSecret(path, make([]byte, 32), tc.write); !errors.Is(err, tc.want) {
				t.Fatalf("expected %v, got %v", tc.want, err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("incomplete secret persisted: %v", err)
			}
			key, err := EnsureSecret(path)
			if err != nil || len(key) != 32 {
				t.Fatalf("secret retry failed: %v", err)
			}
		})
	}
}
