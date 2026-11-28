//go:build windows

package bootchain

import (
	"fmt"
	"os/exec"
	"strings"
)

func collect() (Chain, error) {
	out, err := exec.Command("bcdedit", "/enum", "all").CombinedOutput()
	if err != nil {
		return Chain{}, fmt.Errorf("bcdedit failed (run elevated): %w\n%s", err, out)
	}
	return FromBcdedit(string(out)), nil
}

// FromBcdedit builds a chain from `bcdedit /enum all` output: the boot
// manager's displayorder defines the sequence, and `default` is moved first.
func FromBcdedit(s string) Chain {
	blocks := ParseBcdedit(s)
	c := Chain{Source: "Windows Boot Manager BCD (bcdedit)"}
	byID := map[string]BCDBlock{}
	var mgr *BCDBlock
	for i, b := range blocks {
		if id := first(b.Fields["identifier"]); id != "" {
			byID[strings.ToLower(id)] = b
		}
		if strings.HasPrefix(b.Header, "Windows Boot Manager") && mgr == nil {
			mgr = &blocks[i]
		}
	}
	if mgr == nil {
		c.Notes = append(c.Notes, "no Windows Boot Manager block found")
		return c
	}
	if p := first(mgr.Fields["path"]); p != "" {
		c.Stages = append(c.Stages, Stage{ID: "{bootmgr}", Title: "Windows Boot Manager", Loader: p,
			Kind: Classify(p), Location: first(mgr.Fields["device"])})
	}
	def := strings.ToLower(first(mgr.Fields["default"]))
	order := mgr.Fields["displayorder"]
	if def != "" {
		rest := []string{first(mgr.Fields["default"])}
		for _, o := range order {
			if strings.ToLower(o) != def {
				rest = append(rest, o)
			}
		}
		order = rest
	}
	for _, id := range order {
		b := byID[strings.ToLower(id)]
		st := Stage{ID: id, Title: first(b.Fields["description"]), Loader: first(b.Fields["path"]),
			Location: first(b.Fields["device"]), Kind: b.Header}
		if st.Title == "" {
			st.Title = b.Header
		}
		if r := first(b.Fields["osdevice"]); r != "" {
			st.Notes = append(st.Notes, "OS device: "+r)
		}
		c.Stages = append(c.Stages, st)
	}
	for _, b := range blocks {
		if strings.HasPrefix(b.Header, "Firmware Application") {
			st := Stage{ID: first(b.Fields["identifier"]), Title: first(b.Fields["description"]),
				Loader: first(b.Fields["path"]), Kind: Classify(first(b.Fields["path"])), Firmware: true}
			st.Notes = append(st.Notes, "firmware boot option")
			c.Stages = append(c.Stages, st)
		}
	}
	if t := first(mgr.Fields["timeout"]); t != "" {
		c.Notes = append(c.Notes, "menu timeout: "+t+"s")
	}
	return c
}

func first(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return l[0]
}
