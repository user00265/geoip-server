package updater

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxDatabaseBytes caps how much data a single download or decompression
	// may write to disk. Upstream databases are well under 100 MB; the cap
	// bounds the damage from a decompression bomb served by a compromised or
	// hostile mirror.
	MaxDatabaseBytes = 1 << 30 // 1 GiB

	// DatabaseFileMode is the mode of published database files. They hold
	// public data that this server hands to every client that can reach the
	// port, so they stay world-readable — matching the permissions they had
	// before writes became atomic, in case anything reads the directory
	// directly from a bind mount.
	DatabaseFileMode = 0o644

	// timestampFileMode applies to the update-tracking files. Nothing outside
	// this process reads them.
	timestampFileMode = 0o600
)

// ErrTooLarge reports that a transfer exceeded MaxDatabaseBytes.
var ErrTooLarge = errors.New("data exceeds maximum allowed size")

// CopyLimited copies src into dst, stopping with ErrTooLarge once the transfer
// would exceed MaxDatabaseBytes.
func CopyLimited(dst io.Writer, src io.Reader) (int64, error) {
	n, err := io.Copy(dst, io.LimitReader(src, MaxDatabaseBytes+1))
	if err != nil {
		return n, err
	}
	if n > MaxDatabaseBytes {
		return n, ErrTooLarge
	}
	return n, nil
}

// WriteFileAtomic writes src to path through a temporary file in the same
// directory, renaming it into place only once the copy has fully succeeded.
//
// Writing the destination directly would publish a half-written database: this
// server keeps serving files while it updates them, so a client fetching
// mid-write would get a truncated file with a 200 status, and an aborted
// download would leave that truncated file in place indefinitely.
func WriteFileAtomic(path string, src io.Reader) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName) // no-op once the rename below has succeeded
	}()

	if _, err := CopyLimited(tmp, src); err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	if err := tmp.Chmod(DatabaseFileMode); err != nil {
		return fmt.Errorf("failed to set permissions on %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("failed to flush %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("failed to publish %s: %w", path, err)
	}
	return nil
}

// ReadTimestamp reads the Unix timestamp recorded in path, returning the zero
// time when the file is missing or unreadable — which makes the next download
// unconditional rather than failing the run.
func ReadTimestamp(path string) time.Time {
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

// WriteTimestamp records ts in path as a Unix timestamp.
func WriteTimestamp(path string, ts time.Time) error {
	return os.WriteFile(path, []byte(strconv.FormatInt(ts.Unix(), 10)), timestampFileMode)
}
