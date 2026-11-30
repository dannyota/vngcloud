package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"danny.vn/vngcloud/monitor"
)

func TestSyntheticGuardUsesValidatedInputPresence(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		wantError           bool
	}{
		{"absent then duplicate", `{}`, `{"MaxPrice":0,"MaxPrice":0}`, true},
		{"present then absent", `{"MaxPrice":0}`, `{}`, false},
		{"null then present", `{"MaxPrice":null}`, `{"MaxPrice":0}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "input.json")
			if err := os.WriteFile(path, []byte(tc.first), 0600); err != nil {
				t.Fatal(err)
			}
			var input monitor.CreateSyntheticQuotaInput
			presence := map[string]bool{}
			if err := applyCLIInputJSON("file://"+path, &input, presence); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.second), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := &cobra.Command{}
			cmd.Flags().String("query", "", "")
			cmd.Flags().String("cli-input-json", "file://"+path, "")
			cmd.Flags().Float64("max-price", 0, "")
			cmd.SetContext(context.WithValue(context.Background(), inputPresenceKey{}, presence))
			err := monitorSyntheticMutationOp(Op[monitor.Client]{}).guard(cmd, &input)
			if (err != nil) != tc.wantError {
				t.Fatalf("guard error = %v, want error %v", err, tc.wantError)
			}
		})
	}
}

func TestRawJSONMixedSurrogates(t *testing.T) {
	for _, raw := range []string{
		`{"\ud83d\ude00\ud800":"\ud83d\ude00\udc00"}`,
		`{"\ud800\ud83d\ude00":"\udc00\ud83d\ude00"}`,
	} {
		data, err := encodeJSON(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(data), `\ud83d\ude00`) != 2 {
			t.Fatalf("valid escapes changed: %s", data)
		}
		if strings.Contains(string(data), `\ud800`) || strings.Contains(string(data), `\udc00`) {
			t.Fatalf("invalid surrogate remains: %s", data)
		}
	}
}
