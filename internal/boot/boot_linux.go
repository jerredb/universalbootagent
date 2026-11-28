//go:build linux

package boot

import (
	"os"
	"path/filepath"
)

func detect() (Info, error) {
	i := Info{FirmwareMode: "bios", SecureBoot: "unknown"}
	if _, err := os.Stat("/sys/firmware/efi"); err == nil {
		i.FirmwareMode = "uefi"
		i.SecureBoot = secureBoot()
		if raw, err := tryOutput("efibootmgr", "-v"); err == nil {
			i.Raw, i.RawSource = raw, "efibootmgr -v"
		} else {
			i.Note = "efibootmgr unavailable or needs root; boot entries not listed"
		}
	}
	return i, nil
}

// secureBoot reads the SecureBoot EFI variable (4 attribute bytes + 1 value byte).
func secureBoot() string {
	m, _ := filepath.Glob("/sys/firmware/efi/efivars/SecureBoot-*")
	if len(m) == 0 {
		return "unknown"
	}
	b, err := os.ReadFile(m[0])
	if err != nil || len(b) < 5 {
		return "unknown"
	}
	if b[4] == 1 {
		return "enabled"
	}
	return "disabled"
}
