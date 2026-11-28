// Package bootctl changes boot configuration: ordering, default entry,
// one-time boot, repair and GRUB appearance. Every operation first builds a
// Plan (shown as a dry run) and only changes the system when executed.
package bootctl

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jerredb/universalbootagent/internal/config"
)

type Step struct {
	Desc string       `json:"desc"`
	Cmd  []string     `json:"cmd,omitempty"` // shown to the user; executed unless Do is set
	Do   func() error `json:"-"`
}

type Plan struct {
	Title       string   `json:"title"`
	Steps       []Step   `json:"steps"`
	Warnings    []string `json:"warnings,omitempty"`
	Destructive bool     `json:"destructive,omitempty"` // reboots or removes data/entries
}

// Describe prints the plan without changing anything.
func (p Plan) Describe(out io.Writer) {
	fmt.Fprintf(out, "%s\n", p.Title)
	for _, w := range p.Warnings {
		fmt.Fprintf(out, "  WARNING: %s\n", w)
	}
	for i, s := range p.Steps {
		fmt.Fprintf(out, "  %d. %s\n", i+1, s.Desc)
		if len(s.Cmd) > 0 {
			fmt.Fprintf(out, "     $ %s\n", strings.Join(s.Cmd, " "))
		}
	}
}

// Execute runs every step in order, stopping at the first failure.
func (p Plan) Execute(out io.Writer) error {
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		return fmt.Errorf("changing boot configuration requires root (re-run with sudo)")
	}
	return p.ExecuteUnprivileged(out)
}

// ExecuteUnprivileged runs the steps without the root check (e.g. remote deployment over SSH).
func (p Plan) ExecuteUnprivileged(out io.Writer) error {
	for i, s := range p.Steps {
		fmt.Fprintf(out, "[%d/%d] %s\n", i+1, len(p.Steps), s.Desc)
		var err error
		if s.Do != nil {
			err = s.Do()
		} else if len(s.Cmd) > 0 {
			var b []byte
			b, err = exec.Command(s.Cmd[0], s.Cmd[1:]...).CombinedOutput()
			if len(b) > 0 {
				fmt.Fprintf(out, "%s", b)
			}
		}
		if err != nil {
			return fmt.Errorf("step %d (%s) failed: %w", i+1, s.Desc, err)
		}
	}
	return nil
}

func run(name string, args ...string) (string, error) {
	b, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return string(b), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(b)))
	}
	return string(b), nil
}

func firstTool(names ...string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

// backupStep saves the current boot configuration so it can be restored by hand.
func backupStep() Step {
	return Step{Desc: "Back up current boot configuration", Do: func() error {
		dir, err := config.Dir()
		if err != nil {
			return err
		}
		dir = filepath.Join(dir, "backups")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		stamp := time.Now().Format("20060102-150405")
		if runtime.GOOS == "windows" {
			f := filepath.Join(dir, stamp+".bcd")
			_, err = run("bcdedit", "/export", f)
			return err
		}
		out, err := run("efibootmgr", "-v")
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, stamp+"-efibootmgr.txt"), []byte(out), 0o600)
	}}
}

func rebootStep() Step {
	if runtime.GOOS == "windows" {
		return Step{Desc: "Reboot now", Cmd: []string{"shutdown", "/r", "/t", "0"}}
	}
	if firstTool("systemctl") != "" {
		return Step{Desc: "Reboot now", Cmd: []string{"systemctl", "reboot"}}
	}
	return Step{Desc: "Reboot now", Cmd: []string{"reboot"}}
}

func writeBackup(name string, data []byte) error {
	dir, err := config.Dir()
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, time.Now().Format("20060102-150405")+"-"+name), data, 0o600)
}
