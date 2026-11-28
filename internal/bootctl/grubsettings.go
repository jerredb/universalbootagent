package bootctl

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// GrubSetting describes one editable /etc/default/grub variable.
type GrubSetting struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Group   string   `json:"group"`
	Type    string   `json:"type"` // text | number | bool | enum | color | file
	Help    string   `json:"help,omitempty"`
	Options []string `json:"options,omitempty"`
	Value   string   `json:"value"`
	Managed bool     `json:"managed"` // overridden by ubagent's managed block
}

var grubSpec = []GrubSetting{
	{Key: "GRUB_TIMEOUT", Label: "Menu timeout (seconds)", Group: "Menu behaviour", Type: "number", Help: "0 boots immediately; -1 waits forever"},
	{Key: "GRUB_TIMEOUT_STYLE", Label: "Timeout style", Group: "Menu behaviour", Type: "enum", Options: []string{"menu", "countdown", "hidden"}, Help: "hidden shows the menu only while Shift/Esc is held"},
	{Key: "GRUB_SAVEDEFAULT", Label: "Remember last booted entry", Group: "Menu behaviour", Type: "bool", Help: "needs GRUB_DEFAULT=saved"},
	{Key: "GRUB_DISABLE_SUBMENU", Label: "Flatten kernel submenu", Group: "Menu behaviour", Type: "bool", Help: "true = list every kernel in the main menu"},
	{Key: "GRUB_DISABLE_RECOVERY", Label: "Hide recovery entries", Group: "Menu behaviour", Type: "bool"},
	{Key: "GRUB_DISABLE_OS_PROBER", Label: "Disable detection of other OSes", Group: "Menu behaviour", Type: "bool", Help: "set to false to list Windows and other Linux installs"},
	{Key: "GRUB_DISTRIBUTOR", Label: "Entry name prefix", Group: "Menu behaviour", Type: "text"},
	{Key: "GRUB_CMDLINE_LINUX_DEFAULT", Label: "Kernel options (normal boot)", Group: "Kernel", Type: "text", Help: "e.g. quiet splash"},
	{Key: "GRUB_CMDLINE_LINUX", Label: "Kernel options (all entries)", Group: "Kernel", Type: "text"},
	{Key: "GRUB_TERMINAL_OUTPUT", Label: "Output", Group: "Appearance", Type: "enum", Options: []string{"gfxterm", "console"}, Help: "gfxterm = graphical menu (needed for backgrounds, fonts, themes)"},
	{Key: "GRUB_GFXMODE", Label: "Resolution", Group: "Appearance", Type: "text", Help: "e.g. 1920x1080,auto"},
	{Key: "GRUB_GFXPAYLOAD_LINUX", Label: "Resolution handed to Linux", Group: "Appearance", Type: "enum", Options: []string{"keep", "text"}},
	{Key: "GRUB_COLOR_NORMAL", Label: "Text colour (normal)", Group: "Appearance", Type: "color", Help: "foreground / background; background black is transparent over an image"},
	{Key: "GRUB_COLOR_HIGHLIGHT", Label: "Text colour (selected)", Group: "Appearance", Type: "color"},
	{Key: "GRUB_FONT", Label: "Font", Group: "Appearance", Type: "file", Help: ".pf2 file, or a .ttf/.otf that is converted for you"},
	{Key: "GRUB_THEME", Label: "Theme (theme.txt)", Group: "Appearance", Type: "file", Help: "overrides background and colours"},
	{Key: "GRUB_INIT_TUNE", Label: "Start-up beep", Group: "Appearance", Type: "text", Help: "e.g. 480 440 1"},
}

// GrubColors are the colour names GRUB understands; only the first eight may be backgrounds.
var GrubColors = []string{"black", "blue", "green", "cyan", "red", "magenta", "brown", "light-gray",
	"dark-gray", "light-blue", "light-green", "light-cyan", "light-red", "light-magenta", "yellow", "white"}

var assignRe = regexp.MustCompile(`^\s*([A-Z_][A-Z0-9_]*)=(.*)$`)

// parseGrubDefaults returns the effective values (the last assignment wins).
func parseGrubDefaults(s string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		if k := assignRe.FindStringSubmatch(l); k != nil {
			v := strings.TrimSpace(k[2])
			if i := strings.Index(v, " #"); i >= 0 && !strings.ContainsAny(v[:i], `"'`) {
				v = strings.TrimSpace(v[:i])
			}
			m[k[1]] = strings.Trim(v, `"'`)
		}
	}
	return m
}

// GrubSettings reports the current value of every known setting.
func GrubSettings() ([]GrubSetting, error) {
	if runtime.GOOS == "windows" {
		return nil, fmt.Errorf("GRUB settings are only available on Linux")
	}
	b, err := os.ReadFile("/etc/default/grub")
	if err != nil {
		return nil, fmt.Errorf("GRUB is not configured here: %w", err)
	}
	eff, man := parseGrubDefaults(string(b)), parseManaged(string(b))
	out := make([]GrubSetting, len(grubSpec))
	for i, s := range grubSpec {
		s.Value = eff[s.Key]
		_, s.Managed = man[s.Key]
		out[i] = s
	}
	return out, nil
}

func validColor(v string) error {
	fg, bg, ok := strings.Cut(v, "/")
	idx := func(c string) int {
		for i, n := range GrubColors {
			if n == c {
				return i
			}
		}
		return -1
	}
	if !ok || idx(fg) < 0 || idx(bg) < 0 || idx(bg) > 7 {
		return fmt.Errorf("%q is not a valid colour pair (use foreground/background, background from the first 8 colours)", v)
	}
	return nil
}

func validateGrubValue(s GrubSetting, v string) error {
	if strings.ContainsAny(v, "\"`\\$\n\r") {
		return fmt.Errorf("%s: the characters \" ` \\ $ and newlines are not allowed", s.Key)
	}
	switch s.Type {
	case "number":
		if _, err := strconv.Atoi(v); err != nil {
			return fmt.Errorf("%s expects a whole number", s.Key)
		}
	case "bool":
		if v != "true" && v != "false" {
			return fmt.Errorf("%s expects true or false", s.Key)
		}
	case "enum":
		for _, o := range s.Options {
			if o == v {
				return nil
			}
		}
		return fmt.Errorf("%s must be one of %s", s.Key, strings.Join(s.Options, ", "))
	case "color":
		return validColor(v)
	case "file":
		if st, err := os.Stat(v); err != nil || st.IsDir() {
			return fmt.Errorf("%s: %q is not a file", s.Key, v)
		}
	}
	return nil
}

// PlanGrubSettings changes /etc/default/grub values (args are KEY=VALUE; an
// empty value removes ubagent's override) and regenerates grub.cfg.
// The pseudo key FONT_SIZE sets the size used when converting a TTF/OTF font.
func PlanGrubSettings(args []string) (Plan, error) {
	if runtime.GOOS == "windows" {
		return Plan{}, fmt.Errorf("GRUB settings are only available on Linux")
	}
	if len(args) == 0 {
		return Plan{}, fmt.Errorf("no settings given")
	}
	set, remove, fontSize := map[string]string{}, []string{}, 24
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if !ok {
			return Plan{}, fmt.Errorf("expected KEY=VALUE, got %q", a)
		}
		v = strings.TrimSpace(v)
		if k == "FONT_SIZE" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 6 || n > 96 {
				return Plan{}, fmt.Errorf("FONT_SIZE must be 6-96")
			}
			fontSize = n
			continue
		}
		var spec *GrubSetting
		for i := range grubSpec {
			if grubSpec[i].Key == k {
				spec = &grubSpec[i]
			}
		}
		if spec == nil {
			return Plan{}, fmt.Errorf("unknown or unsupported setting %q", k)
		}
		if v == "" {
			remove = append(remove, k)
			continue
		}
		if err := validateGrubValue(*spec, v); err != nil {
			return Plan{}, err
		}
		set[k] = v
	}
	reg, err := regenGrubStep()
	if err != nil {
		return Plan{}, err
	}
	steps := []Step{backupGrubDefaultsStep()}
	if f, ok := set["GRUB_FONT"]; ok {
		if ext := strings.ToLower(filepath.Ext(f)); ext == ".ttf" || ext == ".otf" {
			tool := firstTool("grub-mkfont", "grub2-mkfont")
			if tool == "" {
				return Plan{}, fmt.Errorf("grub-mkfont not found; install the GRUB tools or choose a .pf2 font")
			}
			dest := filepath.Join(grubDir(), "fonts", "ubagent.pf2")
			steps = append(steps, Step{Desc: fmt.Sprintf("Convert %s to a GRUB font (size %d)", filepath.Base(f), fontSize),
				Cmd: []string{filepath.Base(tool), "-s", strconv.Itoa(fontSize), "-o", dest, f},
				Do: func() error {
					if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
						return err
					}
					_, err := run(tool, "-s", strconv.Itoa(fontSize), "-o", dest, f)
					return err
				}})
			set["GRUB_FONT"] = dest
		}
	}
	keys := make([]string, 0, len(set)+len(remove))
	for k, v := range set {
		keys = append(keys, k+"="+v)
	}
	for _, k := range remove {
		keys = append(keys, k+" (back to the file's own value)")
	}
	sort.Strings(keys)
	steps = append(steps, Step{Desc: "Update /etc/default/grub: " + strings.Join(keys, ", "), Do: func() error {
		const path = "/etc/default/grub"
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		m := parseManaged(string(b))
		for _, k := range remove {
			delete(m, k)
		}
		for k, v := range set {
			m[k] = v
		}
		return os.WriteFile(path, []byte(renderManaged(string(b), m)), 0o644)
	}}, reg)
	return Plan{Title: "Change GRUB settings", Steps: steps,
		Warnings: []string{"a bad kernel command line or resolution can stop the system booting; a backup of /etc/default/grub is kept"}}, nil
}
