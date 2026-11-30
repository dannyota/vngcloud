package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"danny.vn/vngcloud/iam"
)

func TestDuplicateInputJSON(t *testing.T) {
	cases := map[string]string{
		"statements": `{"Statements":[{"resources":["first"]},{"resources":["second"]}],"Statements":[{"effect":"allow"},{"effect":"deny"}]}`,
		"top":        `{"Name":"a","Name":"b"}`,
		"nested":     `{"Statements":[{"effect":"allow","effect":"deny"}]}`,
		"case":       `{"Statements":[{"effect":"allow","Effect":"deny"}]}`,
	}
	for name, body := range cases {
		for _, file := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/inline", true: "/file"}[file], func(t *testing.T) {
				input := body
				if file {
					path := filepath.Join(t.TempDir(), "input.json")
					if err := os.WriteFile(path, []byte(body), 0600); err != nil {
						t.Fatal(err)
					}
					input = "file://" + path
				}
				var target iam.CreatePolicyInput
				err := applyCLIInputJSON(input, &target)
				if err == nil || exitCode(err) != 2 {
					t.Fatalf("got %v, want usage error", err)
				}
			})
		}
	}
}

func TestDuplicatePolicyDocument(t *testing.T) {
	for _, body := range []string{
		`{"statements":[{"resources":["first"]},{"resources":["second"]}],"statements":[{"effect":"allow"},{"effect":"deny"}]}`,
		`{"statements":[{"effect":"allow","effect":"deny"}]}`,
		`{"statements":[{"effect":"allow","Effect":"deny"}]}`,
	} {
		path := filepath.Join(t.TempDir(), "policy.json")
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := readPolicyDocumentFile(path)
		if err == nil || exitCode(err) != 2 {
			t.Fatalf("%s: got %v, want usage error", body, err)
		}
	}
}

func TestRawJSONUnicodeOutput(t *testing.T) {
	cases := []struct{ name, raw, want string }{
		{"invalid byte", "\"\xff\"", "�"},
		{"high surrogate", `"\ud800"`, "�"},
		{"low surrogate", `"\udc00"`, "�"},
		{"valid pair", `"\ud83d\ude00"`, "😀"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(`{"text":` + tc.raw + `,"number":123456789012345678901234567890}`)
			var out bytes.Buffer
			if err := renderOutput(&out, outputJSON, "", raw, false); err != nil {
				t.Fatal(err)
			}
			if !utf8.Valid(out.Bytes()) || !json.Valid(out.Bytes()) {
				t.Fatalf("invalid JSON output %q", out.Bytes())
			}
			if tc.name == "valid pair" && !strings.Contains(out.String(), tc.raw) {
				t.Fatalf("valid pair changed: %q", out.String())
			}
			if strings.Contains(out.String(), `\ud800`) || strings.Contains(out.String(), `\udc00`) {
				t.Fatalf("unpaired surrogate in %q", out.String())
			}
			var parsed struct {
				Text   string
				Number json.Number
			}
			if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
				t.Fatal(err)
			}
			if parsed.Text != tc.want || parsed.Number != "123456789012345678901234567890" {
				t.Fatalf("got %+v", parsed)
			}
		})
	}
}
