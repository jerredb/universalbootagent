package bootctl

import (
	"strings"
	"testing"
)

func TestFixPlansValidate(t *testing.T) {
	const guid = "11111111-2222-3333-4444-555555555555"
	if _, err := PlanFixGrubStub([]string{guid, "/EFI/kali", "", "any"}); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanFixGrubStub([]string{guid, "/EFI/../x", "", "any"}); err == nil {
		t.Fatal("path traversal accepted")
	}
	if p, err := PlanDeleteEntry("0001"); err != nil || !p.Destructive {
		t.Fatal("delete plan", err)
	}
	if _, err := PlanDeleteEntry("0001;rm"); err == nil {
		t.Fatal("bad id accepted")
	}
}

func TestStripGrubEntries(t *testing.T) {
	cfg := "set default=0\nmenuentry 'Keep' {\n  linux /a\n}\nsubmenu 'Adv' {\n  menuentry 'Windows 10 (on /dev/sdb1)' --class windows {\n    chainloader +1\n  }\n  menuentry 'Other' {\n    x\n  }\n}\nmenuentry 'Windows 10 (on /dev/sdb1)' { insmod a }\n"
	got, n := stripGrubEntries(cfg, map[string]bool{"Windows 10 (on /dev/sdb1)": true})
	if n != 2 || strings.Contains(got, "chainloader") || strings.Contains(got, "insmod a") || !strings.Contains(got, "'Other'") || !strings.Contains(got, "'Keep'") {
		t.Fatalf("n=%d\n%s", n, got)
	}
	if strings.Count(got, "{") != strings.Count(got, "}") {
		t.Fatal("unbalanced braces")
	}
}
