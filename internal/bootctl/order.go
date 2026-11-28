package bootctl

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/jerredb/universalbootagent/internal/bootchain"
)

// entryRef is a normalised view of one firmware/BCD entry.
type entryRef struct {
	ID        string // efibootmgr hex id (Linux) or BCD identifier (Windows)
	Firmware  bool
	Unordered bool
}

func loadEntries() ([]entryRef, error) {
	c, err := bootchain.Collect()
	if err != nil {
		return nil, err
	}
	var out []entryRef
	for _, s := range c.Stages {
		if s.ID == "{bootmgr}" {
			continue
		}
		out = append(out, entryRef{ID: normID(s.ID), Firmware: s.Firmware, Unordered: s.Unordered})
	}
	return out, nil
}

func normID(id string) string {
	if runtime.GOOS != "windows" {
		return strings.ToUpper(strings.TrimPrefix(strings.TrimPrefix(id, "Boot"), "boot"))
	}
	return strings.ToLower(id)
}

var hexID = regexp.MustCompile(`^[0-9A-F]{4}$`)

func validate(ids []string, have []entryRef) ([]entryRef, error) {
	m := map[string]entryRef{}
	for _, e := range have {
		m[e.ID] = e
	}
	var out []entryRef
	seen := map[string]bool{}
	for _, id := range ids {
		id = normID(strings.TrimSpace(id))
		e, ok := m[id]
		if !ok {
			return nil, fmt.Errorf("unknown boot entry %q (see `ubagent chain`)", id)
		}
		if runtime.GOOS != "windows" && !hexID.MatchString(id) {
			return nil, fmt.Errorf("invalid entry id %q", id)
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate entry %q", id)
		}
		seen[id] = true
		out = append(out, e)
	}
	return out, nil
}

func ids(es []entryRef) []string {
	var o []string
	for _, e := range es {
		o = append(o, e.ID)
	}
	return o
}

func orderStep(sel []entryRef) (Step, error) {
	list := ids(sel)
	if runtime.GOOS != "windows" {
		return Step{Desc: "Set firmware BootOrder", Cmd: []string{"efibootmgr", "-o", strings.Join(list, ",")}}, nil
	}
	fw := sel[0].Firmware
	for _, e := range sel {
		if e.Firmware != fw {
			return Step{}, fmt.Errorf("cannot mix firmware entries and Windows BCD entries in one order")
		}
	}
	if fw {
		return Step{Desc: "Set firmware display order", Cmd: append([]string{"bcdedit", "/set", "{fwbootmgr}", "displayorder"}, list...)}, nil
	}
	return Step{Desc: "Set Boot Manager display order", Cmd: append([]string{"bcdedit", "/displayorder"}, list...)}, nil
}

// PlanSetOrder makes the given entries the boot order, in sequence.
func PlanSetOrder(order []string) (Plan, error) {
	have, err := loadEntries()
	if err != nil {
		return Plan{}, err
	}
	if len(order) == 0 {
		return Plan{}, fmt.Errorf("no entries given")
	}
	sel, err := validate(order, have)
	if err != nil {
		return Plan{}, err
	}
	st, err := orderStep(sel)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Title: "Reorder boot entries: " + strings.Join(ids(sel), " > "), Steps: []Step{backupStep(), st}}
	listed := map[string]bool{}
	for _, e := range sel {
		listed[e.ID] = true
	}
	for _, e := range have {
		if !listed[e.ID] && !e.Unordered && e.Firmware == sel[0].Firmware {
			p.Warnings = append(p.Warnings, fmt.Sprintf("entry %s is not listed and will drop out of the boot order", e.ID))
		}
	}
	return p, nil
}

// PlanSetDefault moves one entry to the front of the boot order.
func PlanSetDefault(id string) (Plan, error) {
	have, err := loadEntries()
	if err != nil {
		return Plan{}, err
	}
	sel, err := validate([]string{id}, have)
	if err != nil {
		return Plan{}, err
	}
	target := sel[0]
	if runtime.GOOS == "windows" && !target.Firmware {
		return Plan{Title: "Make " + target.ID + " the default boot entry", Steps: []Step{
			backupStep(),
			{Desc: "Set default entry", Cmd: []string{"bcdedit", "/default", target.ID}},
			{Desc: "Move it first in the menu", Cmd: []string{"bcdedit", "/displayorder", target.ID, "/addfirst"}},
		}}, nil
	}
	order := []string{target.ID}
	for _, e := range have {
		if e.ID != target.ID && !e.Unordered && e.Firmware == target.Firmware {
			order = append(order, e.ID)
		}
	}
	p, err := PlanSetOrder(order)
	if err != nil {
		return p, err
	}
	p.Title = "Make " + target.ID + " the default boot entry"
	return p, nil
}

// PlanBootOnce boots the entry once on the next restart, optionally rebooting now.
func PlanBootOnce(id string, reboot bool) (Plan, error) {
	have, err := loadEntries()
	if err != nil {
		return Plan{}, err
	}
	sel, err := validate([]string{id}, have)
	if err != nil {
		return Plan{}, err
	}
	t := sel[0]
	var st Step
	switch {
	case runtime.GOOS != "windows":
		st = Step{Desc: "Set BootNext (one-time override)", Cmd: []string{"efibootmgr", "-n", t.ID}}
	case t.Firmware:
		st = Step{Desc: "Set one-time firmware boot sequence", Cmd: []string{"bcdedit", "/set", "{fwbootmgr}", "bootsequence", t.ID}}
	default:
		st = Step{Desc: "Set one-time boot sequence", Cmd: []string{"bcdedit", "/bootsequence", t.ID}}
	}
	p := Plan{Title: "Boot " + t.ID + " once on next restart", Steps: []Step{st}}
	if reboot {
		p.Steps = append(p.Steps, rebootStep())
		p.Destructive = true
		p.Warnings = append(p.Warnings, "the machine will reboot immediately; save your work")
	}
	return p, nil
}

// ---- GRUB ----

func grubDir() string {
	if _, err := os.Stat("/boot/grub"); err != nil {
		if _, err := os.Stat("/boot/grub2"); err == nil {
			return "/boot/grub2"
		}
	}
	return "/boot/grub"
}

func regenGrubStep() (Step, error) {
	// After regenerating, remembered removals are stripped again (os-prober re-detects them).
	withRemovals := func(cmd []string) Step {
		return Step{Desc: "Regenerate GRUB configuration (then re-apply remembered entry removals)", Cmd: cmd, Do: func() error {
			if out, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput(); err != nil {
				return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
			}
			_, err := applyGrubRemovals()
			return err
		}}
	}
	if t := firstTool("update-grub"); t != "" {
		return withRemovals([]string{"update-grub"}), nil
	}
	if t := firstTool("grub-mkconfig", "grub2-mkconfig"); t != "" {
		return withRemovals([]string{filepath.Base(t), "-o", filepath.Join(grubDir(), "grub.cfg")}), nil
	}
	return Step{}, fmt.Errorf("GRUB tools (update-grub / grub-mkconfig) not found")
}

// PlanGrubRegen rebuilds grub.cfg (re-detecting kernels and other OSes).
func PlanGrubRegen() (Plan, error) {
	st, err := regenGrubStep()
	if err != nil {
		return Plan{}, err
	}
	return Plan{Title: "Regenerate GRUB menu", Steps: []Step{st}}, nil
}

func grubNeedsSaved() bool {
	b, err := os.ReadFile("/etc/default/grub")
	if err != nil {
		return true
	}
	m := parseManaged(string(b))
	if v, ok := m["GRUB_DEFAULT"]; ok {
		return v != "saved"
	}
	re := regexp.MustCompile(`(?m)^\s*GRUB_DEFAULT\s*=\s*"?([^"\s]*)`)
	all := re.FindAllStringSubmatch(string(b), -1)
	return len(all) == 0 || all[len(all)-1][1] != "saved"
}

func checkGrubEntry(entry string) error {
	if entry == "" {
		return fmt.Errorf("no GRUB entry given")
	}
	if regexp.MustCompile(`^\d+(>\d+)*$`).MatchString(entry) {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(grubDir(), "grub.cfg"))
	if err != nil {
		return nil // can't verify; let grub tools decide
	}
	var find func([]bootchain.Entry) bool
	find = func(es []bootchain.Entry) bool {
		for _, e := range es {
			if e.Title == entry || find(e.Sub) {
				return true
			}
		}
		return false
	}
	if !find(bootchain.ParseGrubCfg(string(b), "")) {
		return fmt.Errorf("GRUB entry %q not found in grub.cfg", entry)
	}
	return nil
}

func savedSteps(p *Plan) error {
	if !grubNeedsSaved() {
		return nil
	}
	reg, err := regenGrubStep()
	if err != nil {
		return err
	}
	p.Steps = append(p.Steps,
		Step{Desc: "Set GRUB_DEFAULT=saved in /etc/default/grub", Do: func() error {
			return updateManaged(map[string]string{"GRUB_DEFAULT": "saved"})
		}}, reg)
	return nil
}

// PlanGrubDefault sets GRUB's own default menu entry (title or index path like "1>2").
func PlanGrubDefault(entry string) (Plan, error) {
	if err := checkGrubEntry(entry); err != nil {
		return Plan{}, err
	}
	tool := firstTool("grub-set-default", "grub2-set-default")
	if tool == "" {
		return Plan{}, fmt.Errorf("grub-set-default not found")
	}
	p := Plan{Title: "Set GRUB default entry to " + entry, Steps: []Step{backupGrubDefaultsStep()}}
	if err := savedSteps(&p); err != nil {
		return p, err
	}
	p.Steps = append(p.Steps, Step{Desc: "Save default entry", Cmd: []string{filepath.Base(tool), entry}})
	return p, nil
}

// PlanGrubOnce boots a GRUB entry once, optionally rebooting now.
func PlanGrubOnce(entry string, reboot bool) (Plan, error) {
	if err := checkGrubEntry(entry); err != nil {
		return Plan{}, err
	}
	tool := firstTool("grub-reboot", "grub2-reboot")
	if tool == "" {
		return Plan{}, fmt.Errorf("grub-reboot not found")
	}
	p := Plan{Title: "Boot GRUB entry " + entry + " once", Steps: []Step{backupGrubDefaultsStep()}}
	if err := savedSteps(&p); err != nil {
		return p, err
	}
	p.Steps = append(p.Steps, Step{Desc: "Set one-time GRUB entry", Cmd: []string{filepath.Base(tool), entry}})
	if reboot {
		p.Steps = append(p.Steps, rebootStep())
		p.Destructive = true
		p.Warnings = append(p.Warnings, "the machine will reboot immediately; save your work")
	}
	return p, nil
}

// ---- managed block in /etc/default/grub ----

const (
	beginMark = "# BEGIN ubagent managed"
	endMark   = "# END ubagent managed"
)

var kvRe = regexp.MustCompile(`^([A-Z_]+)=(.*)$`)

func parseManaged(s string) map[string]string {
	m := map[string]string{}
	in := false
	for _, l := range strings.Split(s, "\n") {
		switch {
		case strings.TrimSpace(l) == beginMark:
			in = true
		case strings.TrimSpace(l) == endMark:
			in = false
		case in:
			if k := kvRe.FindStringSubmatch(strings.TrimSpace(l)); k != nil {
				m[k[1]] = strings.Trim(k[2], `"`)
			}
		}
	}
	return m
}

// renderManaged replaces (or appends) the managed block; later assignments
// win when /etc/default/grub is sourced, so the block overrides earlier values.
func renderManaged(s string, kv map[string]string) string {
	var keep []string
	skip := false
	for _, l := range strings.Split(s, "\n") {
		switch {
		case strings.TrimSpace(l) == beginMark:
			skip = true
		case strings.TrimSpace(l) == endMark:
			skip = false
		case !skip:
			keep = append(keep, l)
		}
	}
	base := strings.TrimRight(strings.Join(keep, "\n"), "\n")
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(base + "\n\n" + beginMark + "\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=\"%s\"\n", k, kv[k])
	}
	b.WriteString(endMark + "\n")
	return b.String()
}

func updateManaged(add map[string]string) error {
	const path = "/etc/default/grub"
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	m := parseManaged(string(b))
	for k, v := range add {
		m[k] = v
	}
	return os.WriteFile(path, []byte(renderManaged(string(b), m)), 0o644)
}

func backupGrubDefaultsStep() Step {
	return Step{Desc: "Back up /etc/default/grub", Do: func() error {
		b, err := os.ReadFile("/etc/default/grub")
		if err != nil {
			return err
		}
		return writeBackup("grub-defaults", b)
	}}
}
