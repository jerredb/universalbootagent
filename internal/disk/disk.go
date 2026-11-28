// Package disk discovers physical disks and their partitions.
package disk

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
)

type Partition struct {
	Name       string `json:"name"`
	SizeBytes  uint64 `json:"sizeBytes"`
	FSType     string `json:"fsType,omitempty"`
	Label      string `json:"label,omitempty"`
	PartType   string `json:"partType,omitempty"` // GPT type GUID / MBR type
	PartUUID   string `json:"partUuid,omitempty"`
	MountPoint string `json:"mountPoint,omitempty"`
	IsESP      bool   `json:"isEsp,omitempty"`
}

type Disk struct {
	Name       string      `json:"name"`
	Model      string      `json:"model,omitempty"`
	SizeBytes  uint64      `json:"sizeBytes"`
	Scheme     string      `json:"scheme,omitempty"` // gpt | mbr
	Removable  bool        `json:"removable,omitempty"`
	Partitions []Partition `json:"partitions"`
}

const espGUID = "c12a7328-f81f-11d2-ba4b-00a0c93ec93b"

// List returns all disks on the current platform.
func List() ([]Disk, error) { return list() }

func runOutput(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// Command implements `ubagent disks [--json]`.
func Run(args []string, out io.Writer) error {
	disks, err := List()
	if err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "--json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(disks)
	}
	for _, d := range disks {
		fmt.Fprintf(out, "%s  %s  %s  scheme=%s removable=%t\n", d.Name, human(d.SizeBytes), d.Model, d.Scheme, d.Removable)
		for _, p := range d.Partitions {
			esp := ""
			if p.IsESP {
				esp = " [ESP]"
			}
			fmt.Fprintf(out, "  - %-14s %10s fs=%-8s label=%q mount=%q%s\n", p.Name, human(p.SizeBytes), p.FSType, p.Label, p.MountPoint, esp)
		}
	}
	return nil
}

func human(b uint64) string {
	const u = 1024.0
	f := float64(b)
	for _, s := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if f < u {
			return fmt.Sprintf("%.1f%s", f, s)
		}
		f /= u
	}
	return fmt.Sprintf("%.1fPiB", f)
}
