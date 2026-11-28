package bootctl

import (
	"bytes"
	"fmt"
	"strconv"
)

// ActionResult is returned to API callers: the plan, and on apply the output.
type ActionResult struct {
	Plan    Plan   `json:"plan"`
	Applied bool   `json:"applied"`
	Output  string `json:"output,omitempty"`
	Error   string `json:"error,omitempty"`
	// NeedPassword asks the UI to prompt for an SSH password and retry.
	NeedPassword bool            `json:"needPassword,omitempty"`
	BG           *BackgroundInfo `json:"background,omitempty"`
}

// Action builds the plan for a named operation and, when apply is true, runs it.
// Actions: order, default, bootonce, bootonce-reboot, grub-default, grub-once,
// netboot, netboot-reboot, netboot-default (PXE/HTTP), grub-regen, repair-fix (args[0] = finding id), background and login-background (args: image|dir, resolution).
func Action(name string, args []string, apply bool) (ActionResult, error) {
	var (
		p   Plan
		err error
		bg  *BackgroundInfo
	)
	need := func(n int) error {
		if len(args) < n {
			return fmt.Errorf("action %q needs %d argument(s)", name, n)
		}
		return nil
	}
	switch name {
	case "order":
		p, err = PlanSetOrder(args)
	case "default":
		if err = need(1); err == nil {
			p, err = PlanSetDefault(args[0])
		}
	case "bootonce", "bootonce-reboot":
		if err = need(1); err == nil {
			p, err = PlanBootOnce(args[0], name == "bootonce-reboot")
		}
	case "netboot", "netboot-reboot", "netboot-default":
		p, err = PlanNetBoot(name == "netboot-default", name == "netboot-reboot")
	case "fix-grub-stub":
		p, err = PlanFixGrubStub(args)
	case "activate-entry":
		if err = need(1); err == nil {
			p, err = PlanActivateEntry(args[0])
		}
	case "delete-entry":
		if err = need(1); err == nil {
			p, err = PlanDeleteEntry(args[0])
		}
	case "remove-entries":
		if err = need(2); err == nil {
			p, err = PlanRemoveEntries(args[0], args[1:])
		}
	case "check-fix":
		p, err = PlanCheckFix(args)
	case "grub-default":
		if err = need(1); err == nil {
			p, err = PlanGrubDefault(args[0])
		}
	case "grub-once", "grub-once-reboot":
		if err = need(1); err == nil {
			p, err = PlanGrubOnce(args[0], name == "grub-once-reboot")
		}
	case "grub-settings":
		p, err = PlanGrubSettings(args)
	case "rotate":
		if err = need(1); err == nil {
			p, err = PlanRotate(args[0])
		}
	case "grub-regen":
		p, err = PlanGrubRegen()
	case "repair-fix":
		if err = need(1); err != nil {
			break
		}
		var id int
		if id, err = strconv.Atoi(args[0]); err != nil {
			break
		}
		var fs []Finding
		if fs, err = ScanRepair(); err != nil {
			break
		}
		err = fmt.Errorf("no such finding %d", id)
		for _, f := range fs {
			if f.ID == id {
				if f.Fix == nil {
					err = fmt.Errorf("finding %d has no automatic fix", id)
				} else {
					p, err = *f.Fix, nil
				}
			}
		}
	case "background", "login-background":
		if err = need(1); err != nil {
			break
		}
		o := BackgroundOptions{}
		if isDir(args[0]) {
			o.Dir = args[0]
		} else {
			o.Image = args[0]
		}
		if len(args) > 1 {
			o.Resolution = args[1]
		}
		var info BackgroundInfo
		if name == "login-background" {
			p, info, err = PlanLoginBackground(o)
		} else {
			p, info, err = PlanBackground(o)
		}
		bg = &info
	default:
		err = fmt.Errorf("unknown action %q", name)
	}
	if err != nil {
		return ActionResult{}, err
	}
	res := ActionResult{Plan: p, BG: bg}
	if apply {
		var buf bytes.Buffer
		err := p.Execute(&buf)
		res.Applied, res.Output = err == nil, buf.String()
		if err != nil {
			res.Error = err.Error()
		} else if name == "repair-fix" {
			res.Output += verifyRepair(p.Title)
		}
	}
	return res, nil
}

// verifyRepair re-scans after a repair so a fix that did not stick is reported
// instead of silently reappearing later.
func verifyRepair(fixTitle string) string {
	fs, err := ScanRepair()
	if err != nil {
		return "\nCould not re-scan to verify: " + err.Error() + "\n"
	}
	for _, f := range fs {
		if f.Fix != nil && f.Fix.Title == fixTitle {
			return "\nVERIFY: the problem is still reported after the fix (" + f.Title + ").\n" +
				"Some firmware discards or rewrites its boot entries at reboot. Enable \"Re-apply safe repairs at every boot\" in Preferences (background service) to keep them in place.\n"
		}
	}
	return "\nVerified: the problem no longer appears.\n" +
		"If it comes back after a reboot, the firmware or another OS is resetting it; enable \"Re-apply safe repairs at every boot\" in Preferences.\n"
}
