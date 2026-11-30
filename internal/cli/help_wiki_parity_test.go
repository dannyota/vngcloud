package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceHelpWikiParity(t *testing.T) {
	dir := t.TempDir()
	if err := runGenDocs(dir); err != nil {
		t.Fatal(err)
	}
	root := newRootCmd(nil, &bytes.Buffer{}, &bytes.Buffer{})
	seen := map[string]bool{}
	for _, svc := range root.Commands() {
		path := filepath.Join(dir, "CLI-"+serviceTitle(svc.Name())+".md")
		page, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		sections := strings.Split(string(page), "\n## ")
		wiki := map[string]string{}
		for _, section := range sections[1:] {
			name, body, ok := strings.Cut(section, "\n\nKind: ")
			if !ok {
				t.Fatalf("invalid section %q", section)
			}
			_, body, ok = strings.Cut(body, "\n\n")
			if !ok {
				t.Fatal(name)
			}
			end := strings.Index("\n"+body, "\n| Flag |")
			if end < 0 {
				end = strings.Index("\n"+body, "\nNo fields.")
			}
			if end < 0 {
				t.Fatal(name)
			}
			wiki[name] = strings.TrimSpace(body[:max(0, end-1)])
		}
		for _, cmd := range svc.Commands() {
			name := cmd.Name()
			note, ok := wiki[name]
			if !ok {
				t.Errorf("%s %s missing wiki section", svc.Name(), name)
				continue
			}
			delete(wiki, name)
			if svc.Name() == "iam" && name == "get-user" {
				note = strings.ReplaceAll(note, "See [IAM](IAM.md#google-mfa).", "See the IAM wiki page.")
			}
			var out bytes.Buffer
			fresh := newRootCmd(nil, &out, &out)
			fresh.SetArgs([]string{svc.Name(), name, "--help"})
			if err := fresh.ExecuteContext(context.Background()); err != nil {
				t.Errorf("%s %s: %v", svc.Name(), name, err)
				continue
			}
			help, _, ok := strings.Cut(out.String(), "Usage:")
			if !ok {
				t.Errorf("%s %s no usage", svc.Name(), name)
				continue
			}
			help = strings.TrimSpace(help)
			if help != note {
				if i := strings.Index(help, "\n\n"); i >= 0 && !strings.Contains(help[:i], "\n") {
					help = help[i+2:]
				}
			}
			if help != note {
				t.Errorf("%s %s help and wiki differ", svc.Name(), name)
			}
		}
		for name := range wiki {
			t.Errorf("%s %s missing command", svc.Name(), name)
		}
		seen[svc.Name()] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "CLI-") {
			found := false
			for name := range seen {
				if e.Name() == "CLI-"+serviceTitle(name)+".md" {
					found = true
				}
			}
			if !found {
				t.Errorf("missing service for %s", e.Name())
			}
		}
	}
}
