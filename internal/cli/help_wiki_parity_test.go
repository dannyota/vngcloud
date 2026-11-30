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
	outOfScope := map[string]bool{"configure": true, "gen-docs": true, "version": true}
	preambles := map[string]string{
		"compute get-server-console-log":          "Read the server console log. Logs can hold passwords and keys.",
		"database create-database-instance":       "Create a private single-node MySQL 8.0 instance with backups off; it spends credits.",
		"globalloadbalancer create-listener":      "Create a TCP listener bound to the pool, limited to the allowed source CIDRs.",
		"globalloadbalancer create-load-balancer": "Create using credits-only automated payment; a prepaid three-day hold and later connection and traffic charges apply.",
		"globalloadbalancer create-pool":          "Create a TCP pool with one private member group and one vServer backend.",
		"globalloadbalancer delete-listener":      "Delete the listener only; the pool and its member group stay.",
		"globalloadbalancer delete-pool":          "Delete a pool that has no listener, with its member group and backend row; the vServer stays.",
		"monitor create-notification-quota":       "Order Email or SMS quota with a finite --max-price (default 0); pay: true may debit the balance; MaxPrice is a local guard, not a server cap",
		"monitor create-synthetic-quota":          "Send one free Synthetic quota mutation; explicit identity and --max-price consent required; pay: true may debit the balance",
		"monitor delete-synthetic-quota":          "Deleting this quota permanently deletes every synthetic check. Requires --yes and --expected-quota-id",
		"monitor ensure-synthetic-quota":          "Renew a due ACTIVE free Synthetic quota or recover it when expired in trash; --max-days-left defaults to 7; explicit --max-price required",
		"monitor list-synthetic-packages":         "List class options, class unit packages, and separate v1 packages; v1 auto-renew eligibility stays unknown",
		"monitor quota-status":                    "Read sequential quota status; --kind selects synthetic, email, or sms; suggested writes require explicit guards from a fresh read",
		"monitor recover-synthetic-quota":         "Send one free Synthetic quota mutation; explicit identity and --max-price consent required; pay: true may debit the balance",
		"monitor renew-synthetic-quota":           "Send one free Synthetic quota mutation; explicit identity and --max-price consent required; pay: true may debit the balance",
		"network list-nat-instances":              "List one page of Public NAT instances in hcm-3 and han-1",
		"network list-vpn-connections":            "List one page of VPN connections in hcm-3 and han-1",
		"pricing estimate":                        "Estimate specified monthly setup costs without buying resources.",
	}
	for _, svc := range root.Commands() {
		if outOfScope[svc.Name()] {
			continue
		}
		path := filepath.Join(dir, "CLI-"+serviceTitle(svc.Name())+".md")
		page, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			t.Errorf("%s missing wiki page", svc.Name())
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
			want := note
			if preamble := preambles[svc.Name()+" "+name]; preamble != "" {
				want = preamble + "\n\n" + note
			}
			if help != want {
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
