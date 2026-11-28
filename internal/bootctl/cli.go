package bootctl

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/jerredb/universalbootagent/internal/command"
)

// Commands returns the CLI commands for boot control. All are dry runs unless --apply is given.
func Commands() []command.Command {
	return []command.Command{
		{Name: "order", Short: "Set firmware boot order: order 0001,0003 [--apply]", Run: wrap("order", func(a []string, fs *flag.FlagSet) (Plan, error) {
			if len(a) != 1 {
				return Plan{}, fmt.Errorf("usage: order <id,id,...>")
			}
			return PlanSetOrder(strings.Split(a[0], ","))
		})},
		{Name: "default", Short: "Make an entry the firmware default: default 0003 [--apply]", Run: wrap("default", func(a []string, fs *flag.FlagSet) (Plan, error) {
			if len(a) != 1 {
				return Plan{}, fmt.Errorf("usage: default <id>")
			}
			return PlanSetDefault(a[0])
		})},
		{Name: "bootonce", Short: "Boot an entry once on next start: bootonce 0003 [--reboot] [--apply]", Run: wrapFlags("bootonce", func(fs *flag.FlagSet) { fs.Bool("reboot", false, "reboot immediately") }, func(a []string, fs *flag.FlagSet) (Plan, error) {
			if len(a) != 1 {
				return Plan{}, fmt.Errorf("usage: bootonce <id>")
			}
			return PlanBootOnce(a[0], fs.Lookup("reboot").Value.String() == "true")
		})},
		{Name: "netboot", Short: "Boot from network (PXE/HTTP) once: netboot [--default] [--reboot] [--apply]", Run: wrapFlags("netboot", func(fs *flag.FlagSet) {
			fs.Bool("reboot", false, "reboot immediately")
			fs.Bool("default", false, "make network boot the firmware default instead")
		}, func(a []string, fs *flag.FlagSet) (Plan, error) {
			return PlanNetBoot(fs.Lookup("default").Value.String() == "true", fs.Lookup("reboot").Value.String() == "true")
		})},
		{Name: "remove", Short: "Remove entries for good (re-removed if they reappear): remove [--grub] <entry id or menu title> [--apply]", Run: wrapFlags("remove", func(fs *flag.FlagSet) {
			fs.Bool("grub", false, "arguments are GRUB menu titles instead of firmware entry IDs")
		}, func(a []string, fs *flag.FlagSet) (Plan, error) {
			if fs.Lookup("grub").Value.String() == "true" {
				return PlanRemoveEntries("grub", []string{strings.Join(a, " ")})
			}
			return PlanRemoveEntries("firmware", a)
		})},
		{Name: "removed", Short: "List remembered removals: removed [forget <n>]", Run: removedCommandRun},
		{Name: "enforce", Short: "Re-apply remembered entry removals now (also runs at service start and stop)", Run: func(a []string, out io.Writer) error {
			return Enforce(func(f string, v ...any) { fmt.Fprintf(out, f, v...) })
		}},
		{Name: "check", Short: "Check firmware boot entries and suggest fixes: check [id ...]", Run: func(a []string, out io.Writer) error {
			r, err := CheckEntries(a)
			if err != nil {
				return err
			}
			for _, e := range r {
				fmt.Fprintf(out, "%s %s [%s]\n", e.ID, e.Title, e.Status)
				for _, i := range e.Items {
					fmt.Fprintf(out, "  %-7s %s\n", i.Severity, i.Message)
					if i.Suggestion != "" {
						fmt.Fprintf(out, "          -> %s\n", i.Suggestion)
					}
				}
			}
			return nil
		}},
		{Name: "grub", Short: "GRUB menu: grub default|once <entry> [--reboot], grub regen [--apply]", Run: wrapFlags("grub", func(fs *flag.FlagSet) { fs.Bool("reboot", false, "reboot immediately") }, func(a []string, fs *flag.FlagSet) (Plan, error) {
			if len(a) == 0 {
				return Plan{}, fmt.Errorf("usage: grub default <entry> | once <entry> | regen")
			}
			switch a[0] {
			case "regen":
				return PlanGrubRegen()
			case "default", "once":
				if len(a) < 2 {
					return Plan{}, fmt.Errorf("usage: grub %s <entry title or index>", a[0])
				}
				entry := strings.Join(a[1:], " ")
				if a[0] == "default" {
					return PlanGrubDefault(entry)
				}
				return PlanGrubOnce(entry, fs.Lookup("reboot").Value.String() == "true")
			}
			return Plan{}, fmt.Errorf("unknown grub action %q", a[0])
		})},
		{Name: "repair", Short: "Find boot problems and fix them: repair [--safe | --fix 1,2] [--apply]", Run: runRepair},
		{Name: "background", Short: "Pick/scale a GRUB background and colours: background --dir D [--resolution WxH] [--apply]", Run: backgroundCmd("background", PlanBackground)},
		{Name: "rotate", Short: "Swap the boot menu/login background for another image from the saved folder: rotate background|login [--apply]", Run: wrap("rotate", func(a []string, fs *flag.FlagSet) (Plan, error) {
			if len(a) != 1 {
				return Plan{}, fmt.Errorf("usage: rotate background|login")
			}
			return PlanRotate(a[0])
		})},
		{Name: "loginbackground", Short: "Set the SDDM/LightDM login screen background: loginbackground --dir D [--resolution WxH] [--apply]", Run: backgroundCmd("loginbackground", PlanLoginBackground)},
	}
}

func wrap(name string, f func([]string, *flag.FlagSet) (Plan, error)) func([]string, io.Writer) error {
	return wrapFlags(name, nil, f)
}

func wrapFlags(name string, def func(*flag.FlagSet), f func([]string, *flag.FlagSet) (Plan, error)) func([]string, io.Writer) error {
	return func(args []string, out io.Writer) error {
		fs := flag.NewFlagSet(name, flag.ContinueOnError)
		fs.SetOutput(out)
		apply := fs.Bool("apply", false, "make the change (default: dry run)")
		if def != nil {
			def(fs)
		}
		if err := fs.Parse(reorder(args)); err != nil {
			return err
		}
		p, err := f(fs.Args(), fs)
		if err != nil {
			return err
		}
		return finish(p, *apply, out)
	}
}

// reorder moves flags before positionals so "default 0003 --apply" works.
func reorder(args []string) []string {
	var fl, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			fl = append(fl, a)
			if !strings.Contains(a, "=") && (a == "-fix" || a == "--fix" || a == "-dir" || a == "--dir" || a == "-image" || a == "--image" || a == "-resolution" || a == "--resolution") && i+1 < len(args) {
				i++
				fl = append(fl, args[i])
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(fl, pos...)
}

func finish(p Plan, apply bool, out io.Writer) error {
	p.Describe(out)
	if !apply {
		fmt.Fprintln(out, "\nDry run only. Re-run with --apply to make these changes.")
		return nil
	}
	fmt.Fprintln(out)
	if err := p.Execute(out); err != nil {
		return err
	}
	fmt.Fprintln(out, "Done.")
	return nil
}

func runRepair(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("repair", flag.ContinueOnError)
	fs.SetOutput(out)
	apply := fs.Bool("apply", false, "apply selected fixes")
	safe := fs.Bool("safe", false, "select all safe (non-destructive) fixes")
	fix := fs.String("fix", "", "comma-separated finding numbers to fix")
	if err := fs.Parse(reorder(args)); err != nil {
		return err
	}
	fnds, err := ScanRepair()
	if err != nil {
		return err
	}
	if len(fnds) == 0 {
		fmt.Fprintln(out, "No problems found.")
		return nil
	}
	sel := map[int]bool{}
	if *safe {
		for _, f := range fnds {
			if f.Safe && f.Fix != nil {
				sel[f.ID] = true
			}
		}
	}
	for _, s := range strings.Split(*fix, ",") {
		if s = strings.TrimSpace(s); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil {
				return fmt.Errorf("bad finding number %q", s)
			}
			sel[n] = true
		}
	}
	if len(sel) == 0 {
		for _, f := range fnds {
			tag := "manual"
			if f.Fix != nil {
				tag = "fixable"
				if f.Safe {
					tag = "safe fix"
				}
			}
			fmt.Fprintf(out, "%d. [%s] %s (%s)\n", f.ID, f.Severity, f.Title, tag)
			if f.Detail != "" {
				fmt.Fprintf(out, "     %s\n", f.Detail)
			}
		}
		fmt.Fprintln(out, "\nUse --safe or --fix N,M to preview fixes; add --apply to run them.")
		return nil
	}
	for _, f := range fnds {
		if !sel[f.ID] {
			continue
		}
		if f.Fix == nil {
			fmt.Fprintf(out, "%d. %s: no automatic fix available\n", f.ID, f.Title)
			continue
		}
		fmt.Fprintf(out, "== Finding %d: %s\n", f.ID, f.Title)
		if err := finish(*f.Fix, *apply, out); err != nil {
			return err
		}
	}
	return nil
}

func backgroundCmd(name string, plan func(BackgroundOptions) (Plan, BackgroundInfo, error)) func([]string, io.Writer) error {
	return func(args []string, out io.Writer) error { return runBackground(name, plan, args, out) }
}

func runBackground(name string, plan func(BackgroundOptions) (Plan, BackgroundInfo, error), args []string, out io.Writer) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(out)
	apply := fs.Bool("apply", false, "make the change")
	dir := fs.String("dir", "", "directory of candidate images")
	img := fs.String("image", "", "use this image")
	res := fs.String("resolution", "", "override detected resolution (WxH)")
	if err := fs.Parse(reorder(args)); err != nil {
		return err
	}
	p, info, err := plan(BackgroundOptions{Image: *img, Dir: *dir, Resolution: *res})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Resolution: %s (%s)\n", info.Resolution, info.Source)
	for i, c := range info.Ranking {
		fmt.Fprintf(out, "  #%d %5.1f  %s (%dx%d) %s\n", i+1, c.Score, c.Path, c.W, c.H, strings.Join(c.Reasons, "; "))
	}
	fmt.Fprintf(out, "Chosen: %s\nColours: normal %s, highlight %s\n\n", info.Chosen, info.Palette.Normal, info.Palette.Highlight)
	return finish(p, *apply, out)
}
