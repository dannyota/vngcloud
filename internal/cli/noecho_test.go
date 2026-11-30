package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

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
	t.Setenv("USERPROFILE", home)
	_, err := tokenCacheDir()
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("error = %v", err)
	}
}

func TestConfigLockErrorDoesNotEchoPath(t *testing.T) {
	const canary = "distinctiveSecretCanary"
	err := safeConfigLockError(&os.PathError{Op: "stat", Path: canary, Err: os.ErrPermission})
	if exitCode(err) != 1 || strings.Contains(err.Error(), canary) {
		t.Fatalf("error = %v", err)
	}
	if !errors.Is(safeConfigLockError(context.Canceled), context.Canceled) {
		t.Fatal("lost cancellation")
	}
}

func TestNoEchoFollowup(t *testing.T) {
	withCleanEnv(t)
	for _, tc := range []struct {
		name   string
		args   []string
		want   string
		absent string
	}{
		{"json syntax", []string{"portal", "get-user-info", "--cli-input-json", "@"}, "byte 1", "@"},
		{"missing flag", []string{"--output"}, "--output", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr strings.Builder
			code := Main(context.Background(), tc.args, strings.NewReader(""), &out, &stderr)
			if code != 2 || !strings.Contains(stderr.String(), tc.want) || (tc.absent != "" && strings.Contains(stderr.String(), tc.absent)) {
				t.Fatalf("exit=%d stderr=%s", code, stderr.String())
			}
		})
	}
}

func TestCompletionProcessNoEcho(t *testing.T) {
	if os.Getenv("NOECHO_COMPLETION_CHILD") == "1" {
		os.Exit(Main(context.Background(), os.Args[3:], os.Stdin, os.Stdout, os.Stderr))
	}
	for _, name := range []string{"__complete", "__completeNoDesc"} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestCompletionProcessNoEcho$", "--", name, "--yes=distinctiveSecretCanary", "") //nolint:gosec // The executable and arguments are controlled by this test.
			cmd.Env = append(os.Environ(), "NOECHO_COMPLETION_CHILD=1")
			var stderr strings.Builder
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 2 || strings.Contains(stderr.String(), "distinctiveSecretCanary") {
				t.Fatalf("stderr=%s", stderr.String())
			}
		})
	}
}

func TestDocumentLimitReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", maxPolicyDocumentFileSize+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readPolicyDocumentFile(path)
	if err == nil || !strings.Contains(err.Error(), "65536") {
		t.Fatalf("error=%v", err)
	}
}

func TestLockFailureKeepsExitCode(t *testing.T) {
	withCleanEnv(t)
	path := filepath.Join(t.TempDir(), "distinctiveSecretCanary")
	t.Setenv(envConfigFileVar, path)
	if err := os.Mkdir(path+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	var out, stderr strings.Builder
	code := Main(context.Background(), []string{"configure", "set", "region", "hcm-3"}, strings.NewReader(""), &out, &stderr)
	if code != 1 || strings.Contains(stderr.String(), "distinctiveSecretCanary") {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
}

func TestCanceledRenameKeepsCLIExit(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func() context.Context
		want error
	}{
		{"canceled", func() context.Context { c, cancel := context.WithCancel(context.Background()); cancel(); return c }, context.Canceled},
		{"deadline", func() context.Context {
			c, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			defer cancel()
			return c
		}, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			err := writeAtomic(tc.ctx(), writeTarget{dir: dir, renamePath: filepath.Join(dir, "config")}, []byte("data"), func() error { return nil })
			var stderr strings.Builder
			printError(&stderr, err)
			if !errors.Is(err, tc.want) || exitCode(err) != 1 || !strings.Contains(stderr.String(), "InvalidConfig") || !errors.Is(err, vngcloud.ErrInvalidConfig) {
				t.Fatalf("err=%v exit=%d stderr=%s", err, exitCode(err), stderr.String())
			}
		})
	}
}

func TestCompletionNameAsValueIsNotCommand(t *testing.T) {
	withCleanEnv(t)
	var out, stderr strings.Builder
	code := Main(context.Background(), []string{"configure", "set", "region", "__complete"}, strings.NewReader(""), &out, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "region must") {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
}

func TestConfigureLstatFailureKeepsClass(t *testing.T) {
	withCleanEnv(t)
	path := filepath.Join(t.TempDir(), "distinctiveSecretCanary"+strings.Repeat("x", 300))
	t.Setenv(envConfigFileVar, path)
	_, _, err := configureTarget(envConfigFileVar, "config")
	var stderr strings.Builder
	printError(&stderr, err)
	if exitCode(err) != 1 || !strings.Contains(stderr.String(), "RequestFailed") || strings.Contains(stderr.String(), "distinctiveSecretCanary") {
		t.Fatalf("error=%v exit=%d stderr=%s", err, exitCode(err), stderr.String())
	}
}

func TestMaskedConfigPathErrorMapping(t *testing.T) {
	withCleanEnv(t)
	const canary = "distinctiveSecretCanary"
	root := t.TempDir()
	longPath := filepath.Join(root, canary+strings.Repeat("x", 300))
	t.Setenv(envConfigFileVar, longPath)
	cases := []struct {
		name    string
		run     func() error
		code    int
		class   string
		cause   error
		invalid bool
	}{
		{"lstat", func() error { _, _, err := configureTarget(envConfigFileVar, "config"); return err }, 1, "RequestFailed", syscall.ENAMETOOLONG, false},
		{"read", func() error { _, err := loadResolvedForEdit(longPath); return err }, 2, "InvalidConfig", syscall.ENAMETOOLONG, true},
		{"create", func() error {
			return writeAtomic(context.Background(), writeTarget{dir: filepath.Join(root, canary), renamePath: "config"}, nil, func() error { return nil })
		}, 2, "InvalidConfig", os.ErrNotExist, true},
		{"lock", func() error {
			return safeConfigLockError(&os.PathError{Op: "open", Path: canary, Err: os.ErrPermission})
		}, 1, "RequestFailed", os.ErrPermission, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			var stderr strings.Builder
			printError(&stderr, err)
			if !errors.Is(err, tc.cause) || errors.Is(err, vngcloud.ErrInvalidConfig) != tc.invalid || exitCode(err) != tc.code || !strings.Contains(stderr.String(), tc.class) || strings.Contains(stderr.String(), canary) {
				t.Fatalf("err=%v exit=%d stderr=%s", err, exitCode(err), stderr.String())
			}
		})
	}
}
