// Package bootchain shows the effective boot sequence in order: firmware boot
// order -> boot loaders (GRUB, shim, Windows Boot Manager, ...) -> loader menu
// entries, marking the default at each level.
package bootchain

import (
	"fmt"
	"io"
	"strings"
)

type Entry struct {
	Title   string  `json:"title"`
	Default bool    `json:"default,omitempty"`
	Detail  string  `json:"detail,omitempty"`
	Sub     []Entry `json:"sub,omitempty"`
}

// Stage is one ordered boot option (a firmware entry or a Windows BCD item).
type Stage struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Loader   string   `json:"loader,omitempty"` // e.g. \EFI\ubuntu\shimx64.efi
	Kind     string   `json:"kind,omitempty"`   // grub, shim+grub, windows-bootmgr, ...
	Location string   `json:"location,omitempty"`
	Current  bool     `json:"current,omitempty"` // booted this session
	Next     bool     `json:"next,omitempty"`    // BootNext override
	Entries  []Entry  `json:"entries,omitempty"`
	Notes    []string `json:"notes,omitempty"`

	Firmware  bool `json:"firmware,omitempty"`  // firmware (NVRAM) entry rather than a BCD OS entry
	Unordered bool `json:"unordered,omitempty"` // exists but is not in the firmware BootOrder
	Inactive  bool `json:"inactive,omitempty"`

	// Repair inputs (not exposed to the UI).
	PartGUID      string `json:"-"`
	MissingPart   bool   `json:"-"`
	MissingLoader bool   `json:"-"`
	Mount         string `json:"-"` // ESP mount point
	DiskName      string `json:"-"`
	PartNum       int    `json:"-"`
}

type Chain struct {
	Source string   `json:"source"`
	Stages []Stage  `json:"stages"`
	Notes  []string `json:"notes,omitempty"`
}

// Classify guesses the boot-loader kind from its path.
func Classify(path string) string {
	l := strings.ToLower(strings.ReplaceAll(path, "/", `\`))
	switch {
	case strings.Contains(l, "shim") && strings.Contains(l, "grub"):
		return "shim+grub"
	case strings.Contains(l, "shim"):
		return "shim (-> grub)"
	case strings.Contains(l, "grub"):
		return "grub"
	case strings.Contains(l, "bootmgfw") || strings.Contains(l, `\microsoft\boot`):
		return "windows-bootmgr"
	case strings.Contains(l, "systemd"):
		return "systemd-boot"
	case strings.Contains(l, "refind"):
		return "refind"
	case strings.Contains(l, "limine"):
		return "limine"
	case strings.Contains(l, "fwup"):
		return "firmware-updater"
	case strings.HasSuffix(l, `\boot\bootx64.efi`), strings.HasSuffix(l, `\boot\bootia32.efi`), strings.HasSuffix(l, `\boot\bootaa64.efi`):
		return "uefi-fallback"
	}
	return "unknown"
}

// Collect gathers the boot chain for the current platform.
func Collect() (Chain, error) { return collect() }

// Run implements `ubagent chain`.
func Run(_ []string, out io.Writer) error {
	c, err := collect()
	if err != nil {
		return err
	}
	Print(out, c)
	return nil
}

func Print(out io.Writer, c Chain) {
	fmt.Fprintf(out, "Boot sequence (%s)\n", c.Source)
	for _, n := range c.Notes {
		fmt.Fprintf(out, "  note: %s\n", n)
	}
	for i, s := range c.Stages {
		var flags []string
		if i == 0 {
			flags = append(flags, "DEFAULT")
		}
		if s.Next {
			flags = append(flags, "BootNext")
		}
		if s.Current {
			flags = append(flags, "booted-now")
		}
		f := ""
		if len(flags) > 0 {
			f = "  <" + strings.Join(flags, ", ") + ">"
		}
		fmt.Fprintf(out, "\n%d. [%s] %s%s\n", i+1, s.ID, s.Title, f)
		if s.Loader != "" {
			fmt.Fprintf(out, "     loader: %s (%s)\n", s.Loader, s.Kind)
		}
		if s.Location != "" {
			fmt.Fprintf(out, "     on:     %s\n", s.Location)
		}
		for _, n := range s.Notes {
			fmt.Fprintf(out, "     note:   %s\n", n)
		}
		printEntries(out, s.Entries, "     ")
	}
}

func printEntries(out io.Writer, es []Entry, indent string) {
	for i, e := range es {
		mark := " "
		if e.Default {
			mark = "*"
		}
		d := ""
		if e.Detail != "" {
			d = "  (" + e.Detail + ")"
		}
		fmt.Fprintf(out, "%s%s %d. %s%s\n", indent, mark, i+1, e.Title, d)
		printEntries(out, e.Sub, indent+"     ")
	}
}
