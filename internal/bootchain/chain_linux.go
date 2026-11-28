//go:build linux

package bootchain

import (
	"bytes"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"

	"github.com/jerredb/universalbootagent/internal/disk"
)

func collect() (Chain, error) {
	if _, err := os.Stat("/sys/firmware/efi"); err != nil {
		return collectBIOS()
	}
	b, err := osexec.Command("efibootmgr", "-v").CombinedOutput()
	if err != nil {
		return Chain{}, fmt.Errorf("efibootmgr failed (is it installed / are you root?): %w", err)
	}
	info := ParseEfibootmgr(string(b))
	c := Chain{Source: "UEFI firmware BootOrder (efibootmgr)"}
	if len(info.Order) == 0 {
		c.Notes = append(c.Notes, "BootOrder is empty; firmware will fall back to the removable-media path")
	}

	parts := map[string]partInfo{}
	if disks, err := disk.List(); err == nil {
		for _, d := range disks {
			for _, p := range d.Partitions {
				if p.PartUUID != "" {
					parts[strings.ToLower(p.PartUUID)] = partInfo{p, d.Name}
				}
			}
		}
	}

	for _, e := range info.Ordered() {
		s := Stage{ID: "Boot" + e.ID, Title: e.Title, Loader: e.Loader, Kind: Classify(e.Loader),
			Current: e.ID == info.Current, Next: e.ID == info.Next, Firmware: true, Inactive: !e.Active, PartNum: e.PartNum, PartGUID: e.PartGUID}
		if !e.Active {
			s.Notes = append(s.Notes, "entry is inactive")
		}
		if _, inOrder := indexOf(info.Order, e.ID); !inOrder {
			s.Unordered = true
			s.Notes = append(s.Notes, "not in BootOrder (only reachable via the firmware boot menu)")
		}
		mount := ""
		if p, ok := parts[e.PartGUID]; ok {
			s.Location = fmt.Sprintf("%s (%s, partition %d)", p.part.Name, p.disk, e.PartNum)
			mount = p.part.MountPoint
			s.Mount, s.DiskName = mount, p.disk
		} else if e.PartGUID != "" {
			s.MissingPart = true
			s.Location = fmt.Sprintf("partition %d GUID %s (not found locally; removable/absent?)", e.PartNum, e.PartGUID)
			s.Notes = append(s.Notes, "target partition not present - this entry cannot boot right now")
		}
		if mount != "" && e.Loader != "" {
			file := filepath.Join(mount, strings.ReplaceAll(e.Loader, `\`, "/"))
			if _, err := os.Stat(file); err != nil {
				if !fileExistsFold(file) {
					s.MissingLoader = true
					s.Notes = append(s.Notes, "loader file missing on ESP: "+file)
				}
			} else {
				inspectLoader(&s, mount, e.Loader)
			}
		}
		c.Stages = append(c.Stages, s)
	}
	return c, nil
}

type partInfo struct {
	part disk.Partition
	disk string
}

func indexOf(l []string, s string) (int, bool) {
	for i, v := range l {
		if v == s {
			return i, true
		}
	}
	return -1, false
}

// fileExistsFold handles FAT's case-insensitive paths.
func fileExistsFold(path string) bool {
	cur := string(filepath.Separator)
	for _, seg := range strings.Split(strings.TrimPrefix(path, cur), cur) {
		ents, err := os.ReadDir(cur)
		if err != nil {
			return false
		}
		found := false
		for _, e := range ents {
			if strings.EqualFold(e.Name(), seg) {
				cur = filepath.Join(cur, e.Name())
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func inspectLoader(s *Stage, esp, loader string) {
	dir := strings.ToLower(filepath.Base(filepath.Dir(strings.ReplaceAll(loader, `\`, "/"))))
	switch {
	case strings.Contains(s.Kind, "grub") || strings.Contains(s.Kind, "shim"):
		attachGrub(s, esp, dir)
	case s.Kind == "windows-bootmgr":
		s.Notes = append(s.Notes, "Windows BCD store is binary; inspect with `bcdedit` from Windows or `hivexsh` on EFI/Microsoft/Boot/BCD")
	}
}

func attachGrub(s *Stage, esp, dir string) {
	saved := ""
	for _, g := range []string{"/boot/grub/grubenv", "/boot/grub2/grubenv", filepath.Join(esp, "EFI", dir, "grubenv")} {
		if b, err := os.ReadFile(g); err == nil {
			saved = ParseGrubenvSavedEntry(string(b))
			break
		}
	}
	try := []struct{ path, note string }{
		{filepath.Join(esp, "EFI", dir, "grub.cfg"), ""},
		{"/boot/grub/grub.cfg", "using this system's /boot/grub/grub.cfg (loader's own config may be on another partition)"},
		{"/boot/grub2/grub.cfg", "using this system's /boot/grub2/grub.cfg"},
	}
	for _, t := range try {
		b, err := os.ReadFile(t.path)
		if err != nil {
			continue
		}
		es := ParseGrubCfg(string(b), saved)
		if len(es) == 0 {
			s.Notes = append(s.Notes, "ESP "+t.path+" is a stub without menu entries")
			continue
		}
		for i := range es {
			annotate(&es[i])
		}
		s.Entries = es
		s.Notes = append(s.Notes, "grub config: "+t.path)
		if t.note != "" {
			s.Notes = append(s.Notes, t.note)
		}
		return
	}
	s.Notes = append(s.Notes, "no readable grub.cfg found (try running as root)")
}

// annotate tags well-known chain-loaded OS entries.
func annotate(e *Entry) {
	l := strings.ToLower(e.Title)
	if strings.Contains(l, "windows") {
		e.Detail = "chainloads Windows Boot Manager"
	}
	for i := range e.Sub {
		annotate(&e.Sub[i])
	}
}

func collectBIOS() (Chain, error) {
	c := Chain{Source: "legacy BIOS (MBR boot code)",
		Notes: []string{"BIOS boot order lives in firmware setup and cannot be read from the OS; showing each disk's MBR boot code"}}
	disks, err := disk.List()
	if err != nil {
		return c, err
	}
	for _, d := range disks {
		s := Stage{ID: d.Name, Title: d.Model, Kind: "mbr"}
		f, err := os.Open(d.Name)
		if err != nil {
			s.Notes = append(s.Notes, "cannot read MBR: "+err.Error())
			c.Stages = append(c.Stages, s)
			continue
		}
		buf := make([]byte, 512)
		_, _ = f.Read(buf)
		f.Close()
		switch {
		case bytes.Contains(buf[:446], []byte("GRUB")):
			s.Kind = "grub (mbr)"
		case bytes.Contains(buf[:446], []byte("Invalid partition table")):
			s.Kind = "windows/dos mbr"
		case bytes.Equal(buf[:446], make([]byte, 446)):
			s.Kind = "empty (not bootable)"
		}
		if buf[510] != 0x55 || buf[511] != 0xAA {
			s.Notes = append(s.Notes, "missing 0x55AA boot signature")
		}
		c.Stages = append(c.Stages, s)
	}
	return c, nil
}
