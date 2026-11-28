//go:build windows

package disk

import (
	"encoding/json"
	"fmt"
	"strings"
)

const psScript = `$ErrorActionPreference='Stop'
@(Get-Disk | ForEach-Object {
  $d=$_
  [pscustomobject]@{
    Number=$d.Number; Model=$d.FriendlyName; Size=$d.Size; Style=[string]$d.PartitionStyle
    Bus=[string]$d.BusType
    Parts=@(Get-Partition -DiskNumber $d.Number -ErrorAction SilentlyContinue | ForEach-Object {
      $v=$_ | Get-Volume -ErrorAction SilentlyContinue
      [pscustomobject]@{N=$_.PartitionNumber; Size=$_.Size; GptType=[string]$_.GptType; Letter=[string]$_.DriveLetter
        FS=[string]$v.FileSystemType; Label=[string]$v.FileSystemLabel}
    })
  }
}) | ConvertTo-Json -Depth 4 -Compress`

type psDisk struct {
	Number int
	Model  string
	Size   uint64
	Style  string
	Bus    string
	Parts  []struct {
		N       int
		Size    uint64
		GptType string
		Letter  string
		FS      string
		Label   string
	}
}

func list() ([]Disk, error) {
	out, err := runOutput("powershell", "-NoProfile", "-NonInteractive", "-Command", psScript)
	if err != nil {
		return nil, err
	}
	// PowerShell emits a bare object (not an array) for a single disk.
	trimmed := strings.TrimSpace(string(out))
	if strings.HasPrefix(trimmed, "{") {
		trimmed = "[" + trimmed + "]"
	}
	var raw []psDisk
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return nil, err
	}
	var disks []Disk
	for _, r := range raw {
		d := Disk{Name: fmt.Sprintf(`\\.\PHYSICALDRIVE%d`, r.Number), Model: r.Model, SizeBytes: r.Size,
			Scheme: strings.ToLower(r.Style), Removable: r.Bus == "USB"}
		for _, p := range r.Parts {
			mp := ""
			if p.Letter != "" {
				mp = p.Letter + ":"
			}
			d.Partitions = append(d.Partitions, Partition{
				Name: fmt.Sprintf("Disk%dPartition%d", r.Number, p.N), SizeBytes: p.Size,
				FSType: p.FS, Label: p.Label, PartType: p.GptType, MountPoint: mp,
				IsESP: strings.EqualFold(strings.Trim(p.GptType, "{}"), espGUID),
			})
		}
		disks = append(disks, d)
	}
	return disks, nil
}
