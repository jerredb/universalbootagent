//go:build windows

package boot

import "strings"

func detect() (Info, error) {
	i := Info{FirmwareMode: "unknown", SecureBoot: "unknown"}
	if out, err := tryOutput("powershell", "-NoProfile", "-NonInteractive", "-Command",
		"try { if (Confirm-SecureBootUEFI) {'enabled'} else {'disabled'}; exit 0 } catch { 'bios' }"); err == nil {
		switch s := strings.TrimSpace(out); s {
		case "bios":
			i.FirmwareMode = "bios"
		default:
			i.FirmwareMode, i.SecureBoot = "uefi", s
		}
	}
	if raw, err := tryOutput("bcdedit", "/enum", "all"); err == nil {
		i.Raw, i.RawSource = raw, "bcdedit /enum all"
	} else {
		i.Note = "bcdedit failed; run from an elevated prompt"
	}
	return i, nil
}
