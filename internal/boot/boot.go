// Package boot reports firmware mode and configured boot entries.
package boot

import (
	"fmt"
	"io"
	"os/exec"
)

type Info struct {
	FirmwareMode string `json:"firmwareMode"`  // "uefi", "bios" or "unknown"
	SecureBoot   string `json:"secureBoot"`    // "enabled", "disabled" or "unknown"
	Raw          string `json:"raw,omitempty"` // raw output of the platform boot-entry tool
	RawSource    string `json:"rawSource,omitempty"`
	Note         string `json:"note,omitempty"`
}

// Detect gathers boot information for the current platform.
func Detect() (Info, error) { return detect() }

func tryOutput(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}

// Run implements `ubagent boot`.
func Run(_ []string, out io.Writer) error {
	i, err := Detect()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Firmware mode: %s\nSecure Boot:   %s\n", i.FirmwareMode, i.SecureBoot)
	if i.Note != "" {
		fmt.Fprintf(out, "Note: %s\n", i.Note)
	}
	if i.Raw != "" {
		fmt.Fprintf(out, "\nBoot entries (%s):\n%s\n", i.RawSource, i.Raw)
	}
	return nil
}
