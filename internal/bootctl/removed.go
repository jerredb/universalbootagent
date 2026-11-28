package bootctl

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/jerredb/universalbootagent/internal/bootchain"
	"github.com/jerredb/universalbootagent/internal/config"
)

// Removal is a remembered "remove this entry" decision. It is enforced again
// whenever the entry reappears (firmware entries re-created by grub-install or
// an OS update, menu entries re-detected by os-prober).
type Removal struct {
	Kind     string `json:"kind"` // firmware | grub
	Title    string `json:"title"`
	Loader   string `json:"loader,omitempty"`
	PartGUID string `json:"partGuid,omitempty"`
}

func removalsPath() (string, error) {
	d, err := config.Dir()
	return filepath.Join(d, "removed.json"), err
}

func LoadRemovals() ([]Removal, error) {
	p, err := removalsPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r []Removal
	return r, json.Unmarshal(b, &r)
}

func saveRemovals(r []Removal) error {
	p, err := removalsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", " ")
	return os.WriteFile(p, b, 0o600)
}

func (r Removal) matchesStage(s bootchain.Stage) bool {
	if r.Kind != "firmware" || !s.Firmware {
		return false
	}
	if r.Loader != "" && r.PartGUID != "" {
		return strings.EqualFold(r.Loader, s.Loader) && strings.EqualFold(r.PartGUID, s.PartGUID)
	}
	return r.Title == s.Title
}

func remember(r Removal) error {
	all, err := LoadRemovals()
	if err != nil {
		return err
	}
	for _, x := range all {
		if x == r {
			return nil
		}
	}
	return saveRemovals(append(all, r))
}

// ForgetRemoval stops enforcing the n-th (1-based) remembered removal.
func ForgetRemoval(n int) error {
	all, err := LoadRemovals()
	if err != nil {
		return err
	}
	if n < 1 || n > len(all) {
		return fmt.Errorf("no removal #%d", n)
	}
	return saveRemovals(append(all[:n-1], all[n:]...))
}

var cfgTitleRe = regexp.MustCompile(`^\s*(?:menuentry|submenu)\s+(?:'([^']*)'|"([^"]*)")`)

// stripGrubEntries removes menuentry/submenu blocks with the given titles.
func stripGrubEntries(cfg string, titles map[string]bool) (string, int) {
	var out []string
	n, skip := 0, 0
	for _, line := range strings.Split(cfg, "\n") {
		t := strings.TrimSpace(line)
		delta := strings.Count(t, "{") - strings.Count(t, "}")
		if skip > 0 {
			skip += delta
			continue
		}
		if m := cfgTitleRe.FindStringSubmatch(line); m != nil {
			title := m[1]
			if title == "" {
				title = m[2]
			}
			if titles[title] {
				n++
				if skip = delta; skip < 0 {
					skip = 0
				}
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), n
}

// applyGrubRemovals strips remembered menu entries from grub.cfg (backing it up first).
func applyGrubRemovals() (int, error) {
	all, err := LoadRemovals()
	if err != nil || runtime.GOOS == "windows" {
		return 0, err
	}
	titles := map[string]bool{}
	for _, r := range all {
		if r.Kind == "grub" {
			titles[r.Title] = true
		}
	}
	if len(titles) == 0 {
		return 0, nil
	}
	cfg := filepath.Join(grubDir(), "grub.cfg")
	b, err := os.ReadFile(cfg)
	if err != nil {
		return 0, nil
	}
	s, n := stripGrubEntries(string(b), titles)
	if n == 0 {
		return 0, nil
	}
	if err := writeBackup("grub.cfg", b); err != nil {
		return 0, err
	}
	return n, os.WriteFile(cfg, []byte(s), 0o644)
}

// PlanRemoveEntries deletes entries and remembers them so they stay gone.
// kind "firmware": args are entry IDs. kind "grub": args are menu titles.
func PlanRemoveEntries(kind string, args []string) (Plan, error) {
	if len(args) == 0 {
		return Plan{}, fmt.Errorf("nothing selected")
	}
	p := Plan{Title: "Remove " + kind + " entries permanently", Destructive: true}
	switch kind {
	case "firmware":
		c, err := bootchain.Collect()
		if err != nil {
			return Plan{}, err
		}
		p.Steps = append(p.Steps, backupStep())
		for _, id := range args {
			var st *bootchain.Stage
			for i := range c.Stages {
				if c.Stages[i].Firmware && normID(c.Stages[i].ID) == normID(id) {
					st = &c.Stages[i]
				}
			}
			if st == nil || !hexID.MatchString(normID(id)) {
				return Plan{}, fmt.Errorf("firmware entry %q not found", id)
			}
			rm := Removal{Kind: "firmware", Title: st.Title, Loader: st.Loader, PartGUID: st.PartGUID}
			p.Steps = append(p.Steps,
				Step{Desc: "Delete firmware entry " + normID(id) + " " + st.Title, Cmd: []string{"efibootmgr", "-B", "-b", normID(id)}},
				Step{Desc: "Remember the removal so the entry is deleted again if it reappears", Do: func() error { return remember(rm) }})
		}
	case "grub":
		if _, err := os.Stat(filepath.Join(grubDir(), "grub.cfg")); err != nil {
			return Plan{}, fmt.Errorf("no grub.cfg found")
		}
		for _, t := range args {
			rm := Removal{Kind: "grub", Title: t}
			p.Steps = append(p.Steps, Step{Desc: "Remember removal of GRUB menu entry " + t, Do: func() error { return remember(rm) }})
		}
		p.Steps = append(p.Steps, Step{Desc: "Remove the entries from grub.cfg now (a backup is saved); they are stripped again after every regeneration, e.g. when os-prober finds them again",
			Do: func() error { _, err := applyGrubRemovals(); return err }})
	default:
		return Plan{}, fmt.Errorf("unknown entry kind %q", kind)
	}
	return p, nil
}

// Enforce re-applies every remembered removal. It is safe to run repeatedly.
func Enforce(logf func(format string, a ...any)) error {
	all, err := LoadRemovals()
	if err != nil || len(all) == 0 {
		return err
	}
	if n, err := applyGrubRemovals(); err != nil {
		logf("enforce grub: %v\n", err)
	} else if n > 0 {
		logf("removed %d GRUB menu entr%s again\n", n, map[bool]string{true: "y", false: "ies"}[n == 1])
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if _, err := os.Stat("/sys/firmware/efi"); err != nil {
		return nil
	}
	c, err := bootchain.Collect()
	if err != nil {
		return err
	}
	for _, s := range c.Stages {
		for _, r := range all {
			if r.matchesStage(s) && hexID.MatchString(normID(s.ID)) {
				if b, err := exec.Command("efibootmgr", "-B", "-b", normID(s.ID)).CombinedOutput(); err != nil {
					logf("enforce %s: %v %s\n", s.ID, err, strings.TrimSpace(string(b)))
				} else {
					logf("removed firmware entry %s %q again\n", normID(s.ID), s.Title)
				}
				break
			}
		}
	}
	return nil
}

func removedCommandRun(args []string, out io.Writer) error {
	if len(args) == 2 && args[0] == "forget" {
		var n int
		if _, err := fmt.Sscanf(args[1], "%d", &n); err != nil {
			return fmt.Errorf("usage: removed [forget <n>]")
		}
		return ForgetRemoval(n)
	}
	all, err := LoadRemovals()
	if err != nil {
		return err
	}
	for i, r := range all {
		fmt.Fprintf(out, "%d. %-8s %s %s\n", i+1, r.Kind, r.Title, r.Loader)
	}
	if len(all) == 0 {
		fmt.Fprintln(out, "no remembered removals")
	}
	return nil
}
