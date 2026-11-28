//go:build linux

package disk

import (
	"encoding/json"
	"strings"
)

type lsblkNode struct {
	Name       string      `json:"name"`
	Model      string      `json:"model"`
	Size       uint64      `json:"size"`
	Type       string      `json:"type"`
	PTType     string      `json:"pttype"`
	RM         bool        `json:"rm"`
	FSType     string      `json:"fstype"`
	Label      string      `json:"label"`
	PartType   string      `json:"parttype"`
	PartUUID   string      `json:"partuuid"`
	MountPoint string      `json:"mountpoint"`
	Children   []lsblkNode `json:"children"`
}

func list() ([]Disk, error) {
	out, err := runOutput("lsblk", "-J", "-b", "-o",
		"NAME,MODEL,SIZE,TYPE,PTTYPE,RM,FSTYPE,LABEL,PARTTYPE,PARTUUID,MOUNTPOINT")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Blockdevices []lsblkNode `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, err
	}
	var disks []Disk
	for _, n := range doc.Blockdevices {
		if n.Type != "disk" {
			continue
		}
		d := Disk{Name: "/dev/" + n.Name, Model: strings.TrimSpace(n.Model), SizeBytes: n.Size,
			Scheme: map[string]string{"gpt": "gpt", "dos": "mbr"}[n.PTType], Removable: n.RM}
		for _, c := range n.Children {
			d.Partitions = append(d.Partitions, Partition{
				Name: "/dev/" + c.Name, SizeBytes: c.Size, FSType: c.FSType, Label: c.Label,
				PartType: c.PartType, PartUUID: c.PartUUID, MountPoint: c.MountPoint,
				IsESP: strings.EqualFold(c.PartType, espGUID),
			})
		}
		disks = append(disks, d)
	}
	return disks, nil
}
