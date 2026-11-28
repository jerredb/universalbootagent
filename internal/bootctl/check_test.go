package bootctl

import "testing"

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
