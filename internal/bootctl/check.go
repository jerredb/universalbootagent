package bootctl

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/jerredb/universalbootagent/internal/bootchain"
	"github.com/jerredb/universalbootagent/internal/disk"
)

// CheckItem is one observation about an entry, optionally with a fix that runs through Action.
type CheckItem struct {
	Severity   string   `json:"severity"` // error | warning | info | ok
	Message    string   `json:"message"`
	Suggestion string   `json:"suggestion,omitempty"`
	FixAction  string   `json:"fixAction,omitempty"`
	FixArgs    []string `json:"fixArgs,omitempty"`
	FixLabel   string   `json:"fixLabel,omitempty"`
	// FixChoice marks one of several alternative fixes; the user picks, so bulk "fix all" skips it.
	FixChoice bool `json:"fixChoice,omitempty"`
}

type EntryCheck struct {
	ID     string      `json:"id"`
	Title  string      `json:"title"`
	Status string      `json:"status"` // ok | info | warning | error
	Items  []CheckItem `json:"items"`
}

var fsUUIDOnly = regexp.MustCompile(`(?i)^[0-9a-f-]{8,}$`)

var (
	uuidRe   = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	fsUUIDRe = regexp.MustCompile(`(?im)^\s*search(?:\.fs_uuid|\s+.*--fs-uuid.*?)\s+(?:--set=\w+\s+)?(?:--no-floppy\s+)?([0-9a-f-]{8,})`)
	prefixRe = regexp.MustCompile(`(?m)^\s*set\s+prefix=\(\$root\)['"]?([^'"\s]+)`)
)

func devByPartUUID(guid string) string {
	d, err := filepath.EvalSymlinks("/dev/disk/by-partuuid/" + strings.ToLower(guid))
	if err != nil {
		return ""
	}
	return d
}

func devByFsUUID(u string) string {
	d, err := filepath.EvalSymlinks("/dev/disk/by-uuid/" + u)
	if err != nil {
		return ""
	}
	return d
}

// withMounted runs fn with dev mounted read-only (or write when rw), reusing an existing mount.
func withMounted(dev string, rw bool, fn func(root string) error) error {
	if ps, err := disk.List(); err == nil {
		for _, d := range ps {
			for _, p := range d.Partitions {
				if p.Name == dev && p.MountPoint != "" {
					return fn(p.MountPoint)
				}
			}
		}
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("root is needed to read the unmounted partition %s", dev)
	}
	tmp, err := os.MkdirTemp("", "ubagent-mnt-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	opt := "ro,noexec,nosuid,nodev"
	if rw {
		opt = "rw,noexec,nosuid,nodev"
	}
	if _, err := run("mount", "-o", opt, dev, tmp); err != nil {
		return err
	}
	defer run("umount", tmp)
	return fn(tmp)
}

// findCI resolves a path case-insensitively below root (FAT).
func findCI(root, rel string) string {
	cur := root
	for _, seg := range strings.Split(strings.Trim(strings.ReplaceAll(rel, `\`, "/"), "/"), "/") {
		if seg == "" {
			continue
		}
		ents, err := os.ReadDir(cur)
		if err != nil {
			return ""
		}
		found := ""
		for _, e := range ents {
			if strings.EqualFold(e.Name(), seg) {
				found = e.Name()
				break
			}
		}
		if found == "" {
			return ""
		}
		cur = filepath.Join(cur, found)
	}
	return cur
}

// linuxRootCandidates lists filesystems whose os-release matches the distro name.
func linuxRootCandidates(distro string) (out []string) {
	ents, _ := os.ReadDir("/dev/disk/by-uuid")
	for _, e := range ents {
		dev := devByFsUUID(e.Name())
		if dev == "" {
			continue
		}
		withMounted(dev, false, func(root string) error {
			b, err := os.ReadFile(filepath.Join(root, "etc/os-release"))
			if err == nil && strings.Contains(strings.ToLower(string(b)), strings.ToLower(distro)) {
				out = append(out, e.Name())
			}
			return nil
		})
	}
	return
}

// CheckEntries inspects firmware entries (all when ids is empty) and suggests fixes.
func CheckEntries(ids []string) ([]EntryCheck, error) {
	if runtime.GOOS == "windows" {
		return nil, fmt.Errorf("entry checks are not implemented on Windows yet")
	}
	c, err := bootchain.Collect()
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[normID(id)] = true
	}
	seen := map[string]string{}
	for _, s := range c.Stages {
		if s.Firmware && s.Loader != "" {
			k := strings.ToLower(s.PartGUID + s.Loader)
			if _, ok := seen[k]; !ok {
				seen[k] = normID(s.ID)
			}
		}
	}
	var out []EntryCheck
	for _, s := range c.Stages {
		if !s.Firmware || (len(want) > 0 && !want[normID(s.ID)]) {
			continue
		}
		ec := EntryCheck{ID: normID(s.ID), Title: s.Title}
		add := func(sev, msg, sug string) *CheckItem {
			ec.Items = append(ec.Items, CheckItem{Severity: sev, Message: msg, Suggestion: sug})
			return &ec.Items[len(ec.Items)-1]
		}
		if first := seen[strings.ToLower(s.PartGUID+s.Loader)]; s.Loader != "" && first != ec.ID {
			add("warning", "Duplicate of entry "+first+" (same loader on the same partition)", "Delete one of them from the firmware.")
			for _, id := range []string{ec.ID, first} {
				ec.Items = append(ec.Items, CheckItem{Severity: "info", Message: "Remove duplicate entry " + id, FixAction: "delete-entry", FixArgs: []string{id}, FixLabel: "Remove " + id + "…", FixChoice: true})
			}
		}
		if s.Inactive {
			add("warning", "Entry is inactive; the firmware skips it", "Activate it in the firmware.")
			it := &ec.Items[len(ec.Items)-1]
			it.FixAction, it.FixArgs, it.FixLabel = "activate-entry", []string{ec.ID}, "Preview fix…"
		}
		if s.Unordered {
			add("info", "Not in BootOrder; only reachable from the firmware boot menu", "Use Move up / Make default if you want it in the sequence.")
		}
		if s.MissingPart {
			add("error", "Its partition ("+s.PartGUID+") is not present", "Plug the disk in, or delete the entry if the disk is gone (Repair tab).")
			closeCheck(&ec, &out)
			continue
		}
		if s.Mount == "" && s.PartGUID != "" {
			dev := devByPartUUID(s.PartGUID)
			if dev == "" {
				add("error", "Partition "+s.PartGUID+" has no device node", "")
				closeCheck(&ec, &out)
				continue
			}
			err := withMounted(dev, false, func(root string) error { checkLoader(&ec, s, root); return nil })
			if err != nil {
				add("info", "Could not inspect the loader: "+err.Error(), "Run ubagent as root.")
			}
		} else if s.Mount != "" {
			checkLoader(&ec, s, s.Mount)
		}
		closeCheck(&ec, &out)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no matching firmware entries")
	}
	return out, nil
}

func closeCheck(ec *EntryCheck, out *[]EntryCheck) {
	ec.Status = "ok"
	rank := map[string]int{"ok": 0, "info": 1, "warning": 2, "error": 3}
	for _, i := range ec.Items {
		if rank[i.Severity] > rank[ec.Status] {
			ec.Status = i.Severity
		}
	}
	if len(ec.Items) == 0 {
		ec.Items = []CheckItem{{Severity: "ok", Message: "No problems found"}}
	}
	*out = append(*out, *ec)
}

// checkLoader inspects the loader on a mounted ESP; GRUB stubs are checked deeply
// because a stub that names a missing filesystem UUID drops to the grub prompt.
func checkLoader(ec *EntryCheck, s bootchain.Stage, esp string) {
	add := func(sev, msg, sug string) {
		ec.Items = append(ec.Items, CheckItem{Severity: sev, Message: msg, Suggestion: sug})
	}
	file := findCI(esp, s.Loader)
	if file == "" {
		add("error", "Loader file "+s.Loader+" is missing on the ESP", "Reinstall the boot loader from that OS (grub-install / bcdboot).")
		return
	}
	if !strings.Contains(s.Kind, "grub") && !strings.Contains(s.Kind, "shim") {
		return
	}
	dir := filepath.Dir(file)
	rel := strings.TrimPrefix(dir, esp)
	if strings.Contains(s.Kind, "shim") {
		if findCI(dir, "grubx64.efi") == "" && findCI(dir, "grubaa64.efi") == "" {
			add("error", "shim has no grub*.efi next to it", "Reinstall GRUB for this OS.")
		}
		if findCI(dir, "mmx64.efi") == "" {
			add("info", "No MokManager (mmx64.efi) next to shim", "Secure Boot key enrolment will not work from this entry.")
		}
	}
	cfg := findCI(dir, "grub.cfg")
	if cfg == "" {
		it := CheckItem{Severity: "error", Message: "No grub.cfg next to the loader; unless the loader embeds its config, GRUB stops at its command line"}
		distro := strings.ToLower(filepath.Base(rel))
		cands := linuxRootCandidates(distro)
		it.Suggestion = "Create the default " + distro + " stub config, which finds /boot/grub/grub.cfg and loads it."
		switch len(cands) {
		case 1:
			it.Suggestion = "A " + distro + " installation was found (UUID " + cands[0] + "); create the stub config pointing at it."
			it.FixAction, it.FixArgs, it.FixLabel = "fix-grub-stub", []string{s.PartGUID, rel, "", cands[0]}, "Preview fix…"
		case 0:
			it.Suggestion += " No " + distro + " installation is present right now, so it only works once that disk is connected."
			it.FixAction, it.FixArgs, it.FixLabel, it.FixChoice = "fix-grub-stub", []string{s.PartGUID, rel, "", "any"}, "Create default stub…", true
		default:
			it.Suggestion = "Several " + distro + " roots found; choose which one this entry should boot."
			ec.Items = append(ec.Items, it)
			for _, c := range cands {
				ec.Items = append(ec.Items, CheckItem{Severity: "info", Message: "Use " + distro + " root " + c, FixAction: "fix-grub-stub", FixArgs: []string{s.PartGUID, rel, "", c}, FixLabel: "Use " + c[:8] + "…", FixChoice: true})
			}
			return
		}
		ec.Items = append(ec.Items, it)
		return
	}
	b, err := os.ReadFile(cfg)
	if err != nil {
		return
	}
	m := fsUUIDRe.FindStringSubmatch(string(b))
	if m == nil {
		return
	}
	uuid := m[1]
	dev := devByFsUUID(uuid)
	if dev == "" {
		distro := strings.ToLower(filepath.Base(rel))
		it := CheckItem{Severity: "error", Message: fmt.Sprintf("grub.cfg looks for filesystem UUID %s, which does not exist, so GRUB drops to its command line", uuid)}
		cands := linuxRootCandidates(distro)
		switch len(cands) {
		case 1:
			it.Suggestion = "A " + distro + " installation was found with UUID " + cands[0] + "; point the stub at it."
			it.FixAction, it.FixArgs, it.FixLabel = "fix-grub-stub", []string{s.PartGUID, rel, uuid, cands[0]}, "Preview fix…"
		case 0:
			it.Suggestion = "No " + distro + " installation was found on the disks present. Replace the stub with the default one (finds /boot/grub/grub.cfg on any disk), or reconnect its disk."
			it.FixAction, it.FixArgs, it.FixLabel, it.FixChoice = "fix-grub-stub", []string{s.PartGUID, rel, uuid, "any"}, "Use default stub…", true
		default:
			it.Suggestion = "Several " + distro + " roots found; choose which one this entry should boot."
			ec.Items = append(ec.Items, it)
			for _, c := range cands {
				ec.Items = append(ec.Items, CheckItem{Severity: "info", Message: "Use " + distro + " root " + c, FixAction: "fix-grub-stub", FixArgs: []string{s.PartGUID, rel, uuid, c}, FixLabel: "Use " + c[:8] + "…", FixChoice: true})
			}
			return
		}
		ec.Items = append(ec.Items, it)
		return
	}
	if p := prefixRe.FindStringSubmatch(string(b)); p != nil {
		_ = withMounted(dev, false, func(root string) error {
			if _, err := os.Stat(filepath.Join(root, p[1], "grub.cfg")); err != nil {
				add("error", "Root filesystem found but "+p[1]+"/grub.cfg is missing on it", "Boot that OS and run update-grub.")
			}
			return nil
		})
	}
}

// PlanFixGrubStub repoints an ESP grub.cfg stub from an old filesystem UUID to a new one.
// args: partition GUID, directory below the ESP, old UUID, new UUID.
func PlanFixGrubStub(args []string) (Plan, error) {
	if len(args) != 4 || !uuidRe.MatchString(args[0]) || (args[3] != "any" && !fsUUIDOnly.MatchString(args[3])) || (args[2] != "" && !fsUUIDOnly.MatchString(args[2])) || strings.Contains(args[1], "..") {
		return Plan{}, fmt.Errorf("usage: fix-grub-stub <part-guid> <dir> <old-uuid> <new-uuid>")
	}
	guid, rel, oldU, newU := args[0], args[1], args[2], args[3]
	if newU == "any" {
		return Plan{Title: "Write the default GRUB stub to " + rel + "/grub.cfg", Steps: []Step{{
			Desc: "Write a GRUB stub that finds /boot/grub/grub.cfg on any disk and loads it (an existing file is backed up first)",
			Do: func() error {
				dev := devByPartUUID(guid)
				if dev == "" {
					return fmt.Errorf("ESP not found")
				}
				return withMounted(dev, true, func(root string) error {
					d := findCI(root, rel)
					if d == "" {
						return fmt.Errorf("directory missing")
					}
					if old := findCI(d, "grub.cfg"); old != "" {
						b, err := os.ReadFile(old)
						if err != nil {
							return err
						}
						if err := writeBackup("grub-stub.cfg", b); err != nil {
							return err
						}
					}
					return os.WriteFile(filepath.Join(d, "grub.cfg"), []byte("search.file /boot/grub/grub.cfg root\nset prefix=($root)'/boot/grub'\nconfigfile $prefix/grub.cfg\n"), 0o644)
				})
			}}}}, nil
	}
	if oldU == "" {
		return Plan{Title: "Create " + rel + "/grub.cfg pointing at " + newU, Steps: []Step{{
			Desc: "Write a GRUB stub config that searches for filesystem " + newU + " and loads /boot/grub/grub.cfg",
			Do: func() error {
				dev := devByPartUUID(guid)
				if dev == "" {
					return fmt.Errorf("ESP not found")
				}
				return withMounted(dev, true, func(root string) error {
					d := findCI(root, rel)
					if d == "" || findCI(d, "grub.cfg") != "" {
						return fmt.Errorf("directory missing or grub.cfg already exists")
					}
					return os.WriteFile(filepath.Join(d, "grub.cfg"), []byte("search.fs_uuid "+newU+" root\nset prefix=($root)'/boot/grub'\nconfigfile $prefix/grub.cfg\n"), 0o644)
				})
			}}}}, nil
	}
	return Plan{Title: "Repoint " + rel + "/grub.cfg to " + newU, Steps: []Step{{
		Desc: fmt.Sprintf("Replace %s with %s in the GRUB stub (a backup copy is saved first)", oldU, newU),
		Do: func() error {
			dev := devByPartUUID(guid)
			if dev == "" {
				return fmt.Errorf("ESP not found")
			}
			return withMounted(dev, true, func(root string) error {
				cfg := findCI(findCI(root, rel), "grub.cfg")
				if cfg == "" {
					return fmt.Errorf("grub.cfg not found")
				}
				b, err := os.ReadFile(cfg)
				if err != nil {
					return err
				}
				if !strings.Contains(string(b), oldU) {
					return fmt.Errorf("old UUID no longer present; nothing to do")
				}
				if err := writeBackup("grub-stub.cfg", b); err != nil {
					return err
				}
				return os.WriteFile(cfg, []byte(strings.ReplaceAll(string(b), oldU, newU)), 0o644)
			})
		}}}}, nil
}

// PlanActivateEntry marks a firmware entry active.
func PlanActivateEntry(id string) (Plan, error) {
	if !hexID.MatchString(strings.ToUpper(id)) {
		return Plan{}, fmt.Errorf("bad entry id %q", id)
	}
	return Plan{Title: "Activate entry " + id, Steps: []Step{backupStep(),
		{Desc: "Mark entry " + id + " active", Cmd: []string{"efibootmgr", "-a", "-b", strings.ToUpper(id)}}}}, nil
}

// PlanDeleteEntry removes one firmware boot entry (and its BootOrder slot).
func PlanDeleteEntry(id string) (Plan, error) {
	if !hexID.MatchString(strings.ToUpper(id)) {
		return Plan{}, fmt.Errorf("bad entry id %q", id)
	}
	return Plan{Title: "Remove entry " + id, Destructive: true, Steps: []Step{backupStep(),
		{Desc: "Delete firmware entry " + id, Cmd: []string{"efibootmgr", "-B", "-b", strings.ToUpper(id)}}}}, nil
}

// PlanCheckFix combines every automatic fix found by CheckEntries(ids) into one plan.
func PlanCheckFix(ids []string) (Plan, error) {
	res, err := CheckEntries(ids)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Title: "Apply all suggested fixes"}
	if len(ids) > 0 {
		p.Title = "Apply suggested fixes for the selected entries"
	}
	seen := map[string]bool{}
	for _, e := range res {
		for _, i := range e.Items {
			if i.FixAction == "" || i.FixChoice {
				continue
			}
			key := i.FixAction + strings.Join(i.FixArgs, "|")
			if seen[key] {
				continue
			}
			seen[key] = true
			var sub Plan
			switch i.FixAction {
			case "fix-grub-stub":
				sub, err = PlanFixGrubStub(i.FixArgs)
			case "activate-entry":
				sub, err = PlanActivateEntry(i.FixArgs[0])
			default:
				continue
			}
			if err != nil {
				return Plan{}, err
			}
			for _, st := range sub.Steps {
				st.Desc = e.ID + " " + e.Title + ": " + st.Desc
				p.Steps = append(p.Steps, st)
			}
			p.Destructive = p.Destructive || sub.Destructive
		}
	}
	if len(p.Steps) == 0 {
		return Plan{}, fmt.Errorf("nothing to fix automatically")
	}
	return p, nil
}
