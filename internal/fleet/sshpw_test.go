package fleet

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSecrets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sec")
	t.Setenv("UBAGENT_SEC", p)
	os.WriteFile(p, []byte("# c\nroot-pw=a=b\nuser=bob\nuser-pw=x y\n"), 0o600)
	sc := loadSecrets()
	if sc.rootPw != "a=b" || sc.user != "bob" || sc.userPw != "x y" {
		t.Fatalf("%+v", sc)
	}
	os.Chmod(p, 0o644)
	if sc := loadSecrets(); sc.rootPw != "" || sc.note == "" {
		t.Fatal("group/other-readable file must be ignored")
	}
}
