package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestServiceAccountFlagDoesNotEcho(t *testing.T) {
	cmd := &cobra.Command{}
	registerCreateS3KeyFlags(cmd)
	if err := cmd.Flags().Set(secretFileFlagName, filepath.Join(t.TempDir(), "secret")); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set(serviceAccountIDFlagName, "private/value"); err != nil {
		t.Fatal(err)
	}
	err := guardCreateS3Key(cmd, nil)
	if err == nil || strings.Contains(err.Error(), "private/value") {
		t.Fatalf("error: %v", err)
	}
}
