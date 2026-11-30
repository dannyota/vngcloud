package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"danny.vn/vngcloud"
)

func TestInvalidArgumentsDoNotEchoValues(t *testing.T) {
	withCleanEnv(t)
	const canary = "distinctiveSecretCanary"
	cases := []struct {
		name string
		args []string
	}{
		{"boolean", []string{"--yes=" + canary}},
		{"command", []string{canary}},
		{"argument", []string{"version", canary}},
		{"output", []string{"compute", "list-servers", "--output", canary}},
		{"query", []string{"portal", "get-user-info", "--query", "[" + canary + " " + canary}},
		{"query lexer", []string{"portal", "get-user-info", "--query", "☃"}},
		{"configure output", []string{"configure", "set", "output", canary}},
		{"configure key", []string{"configure", "set", canary, "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := Main(context.Background(), tc.args, strings.NewReader(""), &stdout, &stderr)
			if code != 2 || strings.Contains(stderr.String(), canary) || (tc.name == "query lexer" && strings.Contains(stderr.String(), `\u2603`)) || (strings.HasPrefix(tc.name, "query") && !strings.Contains(stderr.String(), "--query")) {
				t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
			}
		})
	}
}

func TestInvalidInputFilesDoNotEchoValues(t *testing.T) {
	const canary = "distinctiveSecretCanary"
	path := filepath.Join(t.TempDir(), canary)
	if err := os.WriteFile(path, []byte(`{"`+canary+`":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		run  func() error
	}{
		{"secret path", func() error { return checkSecretFilePath(path) }},
		{"document contents", func() error { _, err := readPolicyDocumentFile(path); return err }},
		{"document path", func() error { _, err := readPolicyDocumentFile(path + "-missing"); return err }},
		{"input path", func() error { _, err := readInputFile("certificate-file", path+"-missing"); return err }},
		{"json file path", func() error { _, err := cliInputJSONBytes("file://" + path + "-missing"); return err }},
		{"json field", func() error { return applyCLIInputJSON(`{"`+canary+`":true}`, &struct{ Name string }{}) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if err == nil || exitCode(err) != 2 || strings.Contains(err.Error(), canary) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestReadOnlyErrorsDoNotEchoValues(t *testing.T) {
	const canary = "distinctiveSecretCanary"
	t.Setenv(envReadOnly, canary)
	_, _, err := readOnlyPreConfig(&globalFlags{})
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("environment error = %v", err)
	}
	_, _, err = readOnlyProfileValue(canary, canary)
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("profile error = %v", err)
	}
}

func TestConfigureFileErrorsDoNotEchoPaths(t *testing.T) {
	const canary = "distinctiveSecretCanary"
	path := filepath.Join(t.TempDir(), canary, "config")
	err := ensureParentDir(path, true)
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("error = %v", err)
	}
}

func TestSecretFileWriteFailuresDoNotEchoError(t *testing.T) {
	const canary = "distinctiveSecretCanary"
	cause := errors.New(canary)
	for _, err := range []error{newSecretFileWriteFailed("user", "id", cause), newSecretFileResetFailed("user", "id", "reset", cause)} {
		if strings.Contains(err.Error(), canary) {
			t.Fatalf("error = %v", err)
		}
	}
}

func TestTokenCacheErrorDoesNotEchoHome(t *testing.T) {
	const canary = "distinctiveSecretCanary"
	home := filepath.Join(t.TempDir(), canary)
	if err := os.MkdirAll(filepath.Join(home, ".vngcloud"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".vngcloud", "cache"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	_, err := tokenCacheDir()
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("error = %v", err)
	}
}

func TestConfigLockErrorDoesNotEchoPath(t *testing.T) {
	const canary = "distinctiveSecretCanary"
	err := safeConfigLockError(&os.PathError{Op: "stat", Path: canary, Err: os.ErrPermission})
	if !errors.Is(err, vngcloud.ErrInvalidConfig) || strings.Contains(err.Error(), canary) {
		t.Fatalf("error = %v", err)
	}
	if !errors.Is(safeConfigLockError(context.Canceled), context.Canceled) {
		t.Fatal("lost cancellation")
	}
}
