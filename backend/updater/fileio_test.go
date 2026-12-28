package updater

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteFileAtomicPublishesContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "GeoIP.dat")
	if err := WriteFileAtomic(path, strings.NewReader("database")); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading result: %v", err)
	}
	if string(got) != "database" {
		t.Errorf("content = %q, want %q", got, "database")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != DatabaseFileMode {
		t.Errorf("mode = %v, want %v", info.Mode().Perm(), os.FileMode(DatabaseFileMode))
	}
}

func TestWriteFileAtomicLeavesExistingFileIntactOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GeoIP.dat")
	if err := os.WriteFile(path, []byte("previous good copy"), DatabaseFileMode); err != nil {
		t.Fatalf("seeding file: %v", err)
	}

	failing := io.MultiReader(strings.NewReader("partial"), errReader{errors.New("connection reset")})
	if err := WriteFileAtomic(path, failing); err == nil {
		t.Fatal("WriteFileAtomic succeeded, want an error")
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading result: %v", err)
	}
	if string(got) != "previous good copy" {
		t.Errorf("content = %q, want the previous copy to survive a failed write", got)
	}

	// The temporary file must not be left behind for the next run to trip over.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading dir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("directory holds %d entries, want only the published file", len(entries))
	}
}

func TestCopyLimitedRejectsOversizedInput(t *testing.T) {
	// A gzip bomb decompresses to far more than it costs to serve; the copy
	// has to stop rather than fill the disk.
	oversized := io.LimitReader(zeroes{}, MaxDatabaseBytes+1)
	if _, err := CopyLimited(io.Discard, oversized); !errors.Is(err, ErrTooLarge) {
		t.Errorf("error = %v, want ErrTooLarge", err)
	}

	if _, err := CopyLimited(io.Discard, bytes.NewReader([]byte("small"))); err != nil {
		t.Errorf("CopyLimited on a small input: %v", err)
	}
}

func TestTimestampRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v1.txt")
	want := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	if err := WriteTimestamp(path, want); err != nil {
		t.Fatalf("WriteTimestamp: %v", err)
	}
	if got := ReadTimestamp(path); !got.Equal(want) {
		t.Errorf("ReadTimestamp = %s, want %s", got, want)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != timestampFileMode {
		t.Errorf("mode = %v, want %v", info.Mode().Perm(), os.FileMode(timestampFileMode))
	}
}

func TestReadTimestampToleratesMissingAndCorruptFiles(t *testing.T) {
	dir := t.TempDir()

	if got := ReadTimestamp(filepath.Join(dir, "absent.txt")); !got.IsZero() {
		t.Errorf("ReadTimestamp on a missing file = %s, want the zero time", got)
	}

	corrupt := filepath.Join(dir, "corrupt.txt")
	if err := os.WriteFile(corrupt, []byte("not a timestamp"), timestampFileMode); err != nil {
		t.Fatalf("seeding file: %v", err)
	}
	if got := ReadTimestamp(corrupt); !got.IsZero() {
		t.Errorf("ReadTimestamp on a corrupt file = %s, want the zero time", got)
	}
}

// errReader fails every read, standing in for a connection dropping mid-transfer.
type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// zeroes is an endless source of NUL bytes.
type zeroes struct{}

func (zeroes) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
