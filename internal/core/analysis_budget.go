package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
)

// Referenced scripts retain full hashes up to 32 MiB. The larger aggregate
// limit accommodates normal interpreter binaries (including Node) without
// letting many scripts or repeatedly changed binaries consume unbounded I/O.
const (
	maxReferencedFileHashBytes int64 = 32 * 1024 * 1024
	maxAnalysisHashedBytes     int64 = 256 * 1024 * 1024
	maxBinaryVerifyAttempts          = 3
)

var (
	errAnalysisBudget       = errors.New("analysis budget exhausted")
	errAnalysisInputChanged = errors.New("referenced input changed during inspection")
)

// analysisRun bounds cumulative legacy extraction and inspected inputs,
// including repeated reads and recursive normalized branches.
type analysisRun struct {
	inputDigests                []InputDigest
	rawCommand                  string
	rawEvidence                 AnalysisEvidence
	textBytes, reads, roleNodes int
	hashBytes                   int64
	limited                     bool
}

func (r *analysisRun) exhausted(ctx context.Context) bool {
	return r.limited || ctx.Err() != nil
}

func (r *analysisRun) consumeText(ctx context.Context, text string) bool {
	if r.exhausted(ctx) {
		return false
	}
	r.textBytes += len(text)
	r.limited = r.textBytes > maxShellExtractedBytes
	return !r.limited
}

func (r *analysisRun) consumeRead(ctx context.Context) bool {
	if r.exhausted(ctx) {
		return false
	}
	r.reads++
	r.limited = r.reads > maxShellReferencedInputs
	return !r.limited
}

func (r *analysisRun) canHashSize(ctx context.Context, size, perFileLimit int64) bool {
	if r.exhausted(ctx) {
		return false
	}
	if size < 0 || size > perFileLimit || size > maxAnalysisHashedBytes-r.hashBytes {
		r.limited = true
		return false
	}
	return true
}

type budgetHashReader struct {
	reader *io.LimitedReader
	run    *analysisRun
}

func (r budgetHashReader) read(ctx context.Context, p []byte) (int, error) {
	if r.reader.N == 0 {
		return 0, io.EOF
	}
	if r.run.exhausted(ctx) {
		return 0, errAnalysisBudget
	}
	remaining := maxAnalysisHashedBytes - r.run.hashBytes
	if remaining <= 0 {
		r.run.limited = true
		return 0, errAnalysisBudget
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := r.reader.Read(p)
	r.run.hashBytes += int64(n)
	return n, err
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func sameObservedFile(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime()) && after.Mode().IsRegular()
}

// A digest certifies all observed file bytes or nothing. The scan buffer is
// separately capped; the rest of the known-size file is streamed into the hash.
// No hash is returned when cancellation, the byte budget, or metadata checks fail.
func hashBoundedFile(ctx context.Context, path string, info os.FileInfo, scanLimit int64, run *analysisRun) ([]byte, string, error) {
	if run.exhausted(ctx) {
		return nil, "", errAnalysisBudget
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	if !sameObservedFile(info, opened) {
		return nil, "", errAnalysisInputChanged
	}
	limited := &io.LimitedReader{R: f, N: info.Size()}
	budgetReader := budgetHashReader{reader: limited, run: run}
	reader := readFunc(func(p []byte) (int, error) { return budgetReader.read(ctx, p) })
	hasher := sha256.New()
	content, err := io.ReadAll(io.LimitReader(io.TeeReader(reader, hasher), scanLimit))
	if err != nil {
		return nil, "", err
	}
	if limited.N > 0 {
		if _, err = io.Copy(hasher, reader); err != nil {
			return nil, "", err
		}
	}
	if run.exhausted(ctx) {
		return nil, "", errAnalysisBudget
	}
	latest, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	if limited.N != 0 || !sameObservedFile(opened, latest) {
		return nil, "", errAnalysisInputChanged
	}
	return content, hex.EncodeToString(hasher.Sum(nil)), nil
}

func (r *analysisRun) recordInputDigest(digest string) {
	r.inputDigests = append(r.inputDigests, InputDigest{Digest: digest})
}

// Full SHA-256 digests are hex; the unavailable marker and colon separator
// cannot be confused with a digest. A single verified digest retains the
// legacy direct-file key encoding.
func combineInputDigests(inputs []InputDigest) string {
	parts := make([]string, len(inputs))
	for i, input := range inputs {
		parts[i] = input.Digest
		if input.Digest == "" {
			parts[i] = "unverified"
		}
	}
	return strings.Join(parts, ":")
}
