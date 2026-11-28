package bootctl

import (
	"bufio"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/jerredb/universalbootagent/internal/config"
)

// LoginManager describes a detected display/login manager.
type LoginManager struct {
	Name  string `json:"name"` // sddm, lightdm
	Theme string `json:"theme,omitempty"`
}

// DetectLoginManager finds the active display manager (Linux only).
func DetectLoginManager() (LoginManager, error) {
	if runtime.GOOS != "linux" {
		return LoginManager{}, fmt.Errorf("login screen backgrounds are only supported on Linux")
	}
	name := ""
	if b, err := os.ReadFile("/etc/X11/default-display-manager"); err == nil {
		name = strings.ToLower(filepath.Base(strings.TrimSpace(string(b))))
	}
	if name == "" {
		for _, n := range []string{"sddm", "lightdm", "gdm3", "gdm"} {
			if firstTool(n) != "" {
				name = n
				break
			}
		}
	}
	switch name {
	case "sddm":
		return LoginManager{Name: "sddm", Theme: sddmTheme()}, nil
	case "lightdm":
		return LoginManager{Name: "lightdm"}, nil
	case "":
		return LoginManager{}, fmt.Errorf("no display manager found")
	}
	return LoginManager{Name: name}, fmt.Errorf("%s is not supported yet (its login background lives in a compiled gresource); supported: sddm, lightdm", name)
}

// sddmTheme returns the configured SDDM theme (later files override earlier ones).
func sddmTheme() string {
	var files []string
	for _, d := range []string{"/usr/lib/sddm/sddm.conf.d", "/etc/sddm.conf.d"} {
		m, _ := filepath.Glob(filepath.Join(d, "*.conf"))
		sort.Strings(m)
		files = append(files, m...)
	}
	files = append(files, "/etc/sddm.conf")
	theme := "breeze"
	for _, f := range files {
		if v := iniGet(f, "Theme", "Current"); v != "" {
			theme = v
		}
	}
	return theme
}

func iniGet(file, section, key string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	cur, val := "", ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			cur = l[1 : len(l)-1]
		} else if k, v, ok := strings.Cut(l, "="); ok && cur == section && strings.TrimSpace(k) == key {
			val = strings.TrimSpace(v)
		}
	}
	return val
}

// iniSet returns text with key=value set in [section], preserving everything else.
func iniSet(text, section, key, value string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if text == "" {
		lines = nil
	}
	cur, secEnd, done := "", -1, false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			cur = t[1 : len(t)-1]
		}
		if cur == section {
			secEnd = i + 1
			if k, _, ok := strings.Cut(t, "="); ok && strings.TrimSpace(k) == key {
				lines[i], done = key+"="+value, true
			}
		}
	}
	if !done {
		if secEnd < 0 {
			lines = append(lines, "["+section+"]", key+"="+value)
		} else {
			lines = append(lines[:secEnd], append([]string{key + "=" + value}, lines[secEnd:]...)...)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// PlanLoginBackground sets the login screen (SDDM / LightDM) background from an
// image or the best image in a folder, scaled to the display resolution.
func PlanLoginBackground(o BackgroundOptions) (Plan, BackgroundInfo, error) {
	var info BackgroundInfo
	lm, err := DetectLoginManager()
	if err != nil {
		return Plan{}, info, err
	}
	res, img, path, err := pickImage(o, &info)
	if err != nil {
		return Plan{}, info, err
	}
	write := func(dest string) Step {
		return Step{Desc: fmt.Sprintf("Scale image to %s and write %s", res, dest), Do: func() error {
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			f, err := os.Create(dest)
			if err != nil {
				return err
			}
			defer f.Close()
			if err := png.Encode(f, ScaleCover(img, res)); err != nil {
				return err
			}
			return os.Chmod(dest, 0o644) // the greeter runs as an unprivileged user
		}}
	}
	edit := func(desc, file, section, key, value string) Step {
		return Step{Desc: desc, Do: func() error {
			old, err := os.ReadFile(file)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if len(old) > 0 {
				dir, err := config.Dir()
				if err != nil {
					return err
				}
				dir = filepath.Join(dir, "backups")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					return err
				}
				bak := filepath.Join(dir, time.Now().Format("20060102-150405")+"-"+filepath.Base(file))
				if err := os.WriteFile(bak, old, 0o600); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				return err
			}
			return os.WriteFile(file, []byte(iniSet(string(old), section, key, value)), 0o644)
		}}
	}
	p := Plan{Title: fmt.Sprintf("Set %s login background to %s", lm.Name, filepath.Base(path))}
	switch lm.Name {
	case "sddm":
		dir := filepath.Join("/usr/share/sddm/themes", lm.Theme)
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return Plan{}, info, fmt.Errorf("SDDM theme %q not found in /usr/share/sddm/themes", lm.Theme)
		}
		dest := filepath.Join(dir, "ubagent-background.png")
		p.Steps = []Step{write(dest),
			edit(fmt.Sprintf("Set background in %s/theme.conf.user (theme %s)", dir, lm.Theme), filepath.Join(dir, "theme.conf.user"), "General", "background", dest)}
		p.Steps = append(p.Steps, Step{Desc: "Make sure the image is shown rather than a flat colour", Do: func() error {
			f := filepath.Join(dir, "theme.conf.user")
			b, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			return os.WriteFile(f, []byte(iniSet(string(b), "General", "type", "image")), 0o644)
		}})
		p.Warnings = append(p.Warnings, "takes effect at the next login screen (log out); theme updates never overwrite theme.conf.user")
	case "lightdm":
		dest := "/usr/share/backgrounds/ubagent-login.png"
		p.Steps = []Step{write(dest),
			edit("Set background in /etc/lightdm/lightdm-gtk-greeter.conf.d/50-ubagent.conf", "/etc/lightdm/lightdm-gtk-greeter.conf.d/50-ubagent.conf", "greeter", "background", dest)}
		p.Warnings = append(p.Warnings, "applies to lightdm-gtk-greeter; other LightDM greeters may ignore it")
	}
	return p, info, nil
}
