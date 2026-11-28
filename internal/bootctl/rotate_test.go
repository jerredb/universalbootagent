package bootctl

import "testing"

func TestGrubValidateAndParse(t *testing.T) {
	m := parseGrubDefaults("A=1\n#B=2\nGRUB_TIMEOUT=\"5\" # c\nGRUB_TIMEOUT=7\n")
	if m["GRUB_TIMEOUT"] != "7" || m["B"] != "" {
		t.Fatal(m)
	}
	if validColor("white/black") != nil || validColor("white/white") == nil || validColor("x") == nil {
		t.Fatal("color validation")
	}
	if _, err := PlanGrubSettings([]string{"GRUB_TIMEOUT=abc"}); err == nil {
		t.Fatal("expected error")
	}
}
