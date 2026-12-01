//go:build unix

package livetest_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEvidenceOpenOutputRequiresOwnedPrivateDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // the test needs a directory mode above 0600
		t.Fatal(err)
	}
	path := filepath.Join(dir, "out.txt")
	out, err := evidenceOpenOutput(path)
	if err != nil {
		t.Fatalf("private directory refused: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, %v", info, err)
	}
	if _, err := evidenceOpenOutput(path); err == nil {
		t.Fatal("existing file accepted")
	}
	out.Close(false)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file not removed")
	}
	out, err = evidenceOpenOutput(path)
	if err != nil {
		t.Fatal(err)
	}
	out.Close(true)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("kept file removed")
	}
	if err := os.Chmod(dir, 0o750); err != nil { //nolint:gosec // the test needs a directory mode above 0600
		t.Fatal(err)
	}
	if _, err := evidenceOpenOutput(filepath.Join(dir, "other.txt")); err == nil {
		t.Fatal("group-readable directory accepted")
	}
	for _, raw := range []string{"", "relative/out.txt", string(filepath.Separator), filepath.Join(dir, "..")} {
		if _, err := evidenceOpenOutput(raw); err == nil {
			t.Fatalf("path %q accepted", raw)
		}
	}
}
