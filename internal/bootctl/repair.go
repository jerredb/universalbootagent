package bootctl

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/jerredb/universalbootagent/internal/bootchain"
	"github.com/jerredb/universalbootagent/internal/disk"
)

type Finding struct {
	ID       int    `json:"id"`
	Severity string `json:"severity"` // error | warning | info
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Safe     bool   `json:"safe"`          // adds/repairs only; never deletes entries or reinstalls loaders
	Fix      *Plan  `json:"fix,omitempty"` // nil when no automatic fix is offered
}

// ScanRepair inspects the boot setup and proposes fixes. Nothing is changed.
func ScanRepair() ([]Finding, error) {
	if runtime.GOOS == "windows" {
		return nil, fmt.Errorf("automatic repair is not implemented on Windows yet; use `bcdboot C:\\Windows /s <ESP>: /f UEFI` from an elevated prompt or Windows recovery media")
	}
	if _, err := os.Stat("/sys/firmware/efi"); err != nil {
		return scanBIOS()
	}
	c, err := bootchain.Collect()
	if err != nil {
		return nil, err
	}
	raw, err := exec.Command("efibootmgr", "-v").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("efibootmgr: %w", err)
	}
	info := bootchain.ParseEfibootmgr(string(raw))
	var fs []Finding
	add := func(f Finding) { f.ID = len(fs) + 1; fs = append(fs, f) }

	// BootOrder pointing at entries that no longer exist.
	var dangling, cleaned []string
	for _, id := range info.Order {
		if _, ok := info.Entries[id]; ok {
			cleaned = append(cleaned, id)
		} else {
			dangling = append(dangling, id)
		}
	}
	if len(dangling) > 0 {
		p := Plan{Title: "Remove dangling IDs from BootOrder", Steps: []Step{backupStep(),
			{Desc: "Rewrite BootOrder", Cmd: []string{"efibootmgr", "-o", strings.Join(cleaned, ",")}}}}
		add(Finding{Severity: "warning", Title: "BootOrder lists entries that do not exist", Detail: strings.Join(dangling, ", "), Safe: true, Fix: &p})
	}

	for _, s := range c.Stages {
		id := strings.TrimPrefix(s.ID, "Boot")
		switch {
		case s.MissingPart:
			p := Plan{Title: "Delete firmware entry " + id, Destructive: true, Steps: []Step{backupStep(),
				{Desc: "Delete entry " + s.Title, Cmd: []string{"efibootmgr", "-B", "-b", id}}}}
			add(Finding{Severity: "info", Title: fmt.Sprintf("Entry %s (%s) points to a partition that is not present", id, s.Title),
				Detail: "Harmless for removable drives that are simply unplugged; delete only if the disk is gone for good.", Fix: &p})
		case s.MissingLoader:
			f := Finding{Severity: "error", Title: fmt.Sprintf("Entry %s (%s): loader file %s is missing", id, s.Title, s.Loader)}
			if strings.Contains(s.Kind, "grub") || strings.Contains(s.Kind, "shim") {
				if p, err := grubInstallPlan(s); err == nil {
					f.Fix = &p
				}
			} else if s.Kind == "windows-bootmgr" {
				f.Detail = "Rebuild from Windows or recovery media: bcdboot C:\\Windows /s <ESP>: /f UEFI"
			}
			add(f)
		}
	}

	orphans, err := findOrphans(c)
	if err == nil {
		for _, o := range orphans {
			add(o.finding(info))
		}
	}

	hasGrub := false
	for _, s := range c.Stages {
		if strings.Contains(s.Kind, "grub") || strings.Contains(s.Kind, "shim") {
			hasGrub = true
		}
	}
	if _, err := os.Stat(filepath.Join(grubDir(), "grub.cfg")); err != nil && hasGrub {
		if p, err := PlanGrubRegen(); err == nil {
			add(Finding{Severity: "warning", Title: "GRUB is configured in firmware but " + filepath.Join(grubDir(), "grub.cfg") + " is missing", Safe: true, Fix: &p})
		}
	}
	return fs, nil
}

func grubInstallPlan(s bootchain.Stage) (Plan, error) {
	tool := firstTool("grub-install", "grub2-install")
	if tool == "" || s.Mount == "" {
		return Plan{}, fmt.Errorf("unavailable")
	}
	target := map[string]string{"amd64": "x86_64-efi", "arm64": "arm64-efi", "386": "i386-efi"}[runtime.GOARCH]
	if target == "" {
		return Plan{}, fmt.Errorf("unsupported arch")
	}
	dir := filepath.Base(filepath.Dir(strings.ReplaceAll(s.Loader, `\`, "/")))
	reg, err := regenGrubStep()
	if err != nil {
		return Plan{}, err
	}
	return Plan{Title: "Reinstall GRUB for " + dir, Destructive: true, Steps: []Step{backupStep(),
		{Desc: "Reinstall GRUB to the EFI system partition", Cmd: []string{filepath.Base(tool), "--target=" + target, "--efi-directory=" + s.Mount, "--bootloader-id=" + dir}},
		reg}}, nil
}

type orphan struct {
	dir, file, part, disk string
	num                   int
}

var loaderNames = []string{"shimx64.efi", "shimaa64.efi", "grubx64.efi", "grubaa64.efi", "bootmgfw.efi", "systemd-bootx64.efi", "refind_x64.efi", "limine_x64.efi"}

var partNumRe = regexp.MustCompile(`(\d+)$`)

// findOrphans lists bootloaders present on mounted ESPs that no firmware entry references.
func findOrphans(c bootchain.Chain) ([]orphan, error) {
	disks, err := disk.List()
	if err != nil {
		return nil, err
	}
	var out []orphan
	for _, d := range disks {
		for _, p := range d.Partitions {
			if !p.IsESP || p.MountPoint == "" {
				continue
			}
			efi := ""
			ents, err := os.ReadDir(p.MountPoint)
			if err != nil {
				continue
			}
			for _, e := range ents {
				if strings.EqualFold(e.Name(), "EFI") {
					efi = filepath.Join(p.MountPoint, e.Name())
				}
			}
			if efi == "" {
				continue
			}
			dirs, _ := os.ReadDir(efi)
			for _, de := range dirs {
				if !de.IsDir() || strings.EqualFold(de.Name(), "BOOT") {
					continue
				}
				if referenced(c, p.Name, de.Name()) {
					continue
				}
				files, _ := os.ReadDir(filepath.Join(efi, de.Name()))
				for _, want := range loaderNames {
					found := ""
					for _, f := range files {
						if strings.EqualFold(f.Name(), want) {
							found = f.Name()
						}
					}
					if found != "" {
						n := 1
						if m := partNumRe.FindStringSubmatch(p.Name); m != nil {
							fmt.Sscanf(m[1], "%d", &n)
						}
						out = append(out, orphan{dir: de.Name(), file: found, part: p.Name, disk: d.Name, num: n})
						break
					}
				}
			}
		}
	}
	return out, nil
}

func referenced(c bootchain.Chain, part, dir string) bool {
	needle := `\efi\` + strings.ToLower(dir) + `\`
	for _, s := range c.Stages {
		if strings.Contains(strings.ToLower(s.Loader), needle) && strings.HasPrefix(s.Location, part+" ") {
			return true
		}
	}
	return false
}

func (o orphan) finding(before bootchain.EfiInfo) Finding {
	loader := `\EFI\` + o.dir + `\` + o.file
	old := strings.Join(before.Order, ",")
	p := Plan{Title: "Create firmware entry for " + o.dir, Steps: []Step{backupStep(), {
		Desc: "Create entry (appended after existing ones)",
		Cmd:  []string{"efibootmgr", "-c", "-d", o.disk, "-p", fmt.Sprint(o.num), "-L", o.dir, "-l", loader},
		Do: func() error {
			if _, err := run("efibootmgr", "-c", "-d", o.disk, "-p", fmt.Sprint(o.num), "-L", o.dir, "-l", loader); err != nil {
				return err
			}
			// efibootmgr puts new entries first; keep the previous order and append.
			out, err := run("efibootmgr")
			if err != nil {
				return err
			}
			now := bootchain.ParseEfibootmgr(out)
			order := []string{}
			if old != "" {
				order = strings.Split(old, ",")
			}
			seen := map[string]bool{}
			for _, id := range order {
				seen[id] = true
			}
			for _, id := range now.Order {
				if !seen[id] {
					order = append(order, id)
				}
			}
			_, err = run("efibootmgr", "-o", strings.Join(order, ","))
			return err
		}}}}
	return Finding{Severity: "warning", Safe: true, Fix: &p,
		Title:  fmt.Sprintf("Bootloader %s on %s has no firmware entry", loader, o.part),
		Detail: "The loader exists on the ESP but the firmware doesn't know about it."}
}

func scanBIOS() ([]Finding, error) {
	c, err := bootchain.Collect()
	if err != nil {
		return nil, err
	}
	var fs []Finding
	for _, s := range c.Stages {
		for _, n := range s.Notes {
			if strings.Contains(n, "boot signature") || strings.Contains(s.Kind, "empty") {
				f := Finding{ID: len(fs) + 1, Severity: "error", Title: s.ID + ": MBR has no valid boot code/signature", Detail: n}
				if tool := firstTool("grub-install", "grub2-install"); tool != "" {
					p := Plan{Title: "Install GRUB to " + s.ID, Destructive: true, Steps: []Step{
						{Desc: "Install GRUB boot code to the MBR", Cmd: []string{filepath.Base(tool), "--target=i386-pc", s.ID}}}}
					f.Fix = &p
				}
				fs = append(fs, f)
				break
			}
		}
	}
	return fs, nil
}
