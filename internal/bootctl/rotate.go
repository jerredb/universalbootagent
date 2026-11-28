package bootctl

import (
	"fmt"
	"image"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"github.com/jerredb/universalbootagent/internal/config"
)

// loginDest is where the login background image is installed.
func loginDest() (string, error) {
	lm, err := DetectLoginManager()
	if err != nil {
		return "", err
	}
	if lm.Name == "sddm" {
		return filepath.Join("/usr/share/sddm/themes", lm.Theme, "ubagent-background.png"), nil
	}
	return "/usr/share/backgrounds/ubagent-login.png", nil
}

func grubDest() string { return filepath.Join(grubDir(), "ubagent-background.png") }

// pickRotation chooses the next image from dir: not the one currently shown,
// well scored for this display, and with the same light/dark tone as the
// installed image so the text colours chosen earlier stay readable.
func pickRotation(dir, last, dest string, res Resolution) (string, image.Image, error) {
	files, err := ImagesIn(dir)
	if err != nil {
		return "", nil, err
	}
	ranked := Rank(files, res)
	if len(ranked) == 0 {
		return "", nil, fmt.Errorf("no usable images in %s", dir)
	}
	curDark, haveCur := false, false
	if cur, err := loadImage(dest); err == nil {
		curDark, haveCur = ChoosePalette(cur).Dark, true
	}
	var pool, fallback []Candidate
	for _, c := range ranked {
		if c.Path == last && len(ranked) > 1 {
			continue
		}
		fallback = append(fallback, c)
		if c.Score < ranked[0].Score*0.6 {
			continue
		}
		if img, err := loadImage(c.Path); err == nil && (!haveCur || ChoosePalette(img).Dark == curDark) {
			pool = append(pool, c)
		}
	}
	if len(pool) == 0 {
		pool = fallback
	}
	for len(pool) > 0 {
		i := rand.New(rand.NewSource(time.Now().UnixNano())).Intn(len(pool))
		if img, err := loadImage(pool[i].Path); err == nil {
			return pool[i].Path, img, nil
		}
		pool = append(pool[:i], pool[i+1:]...)
	}
	return "", nil, fmt.Errorf("no readable images in %s", dir)
}

// PlanRotate swaps the installed boot menu ("background") or login screen
// ("login") image for another one from the configured folder.
func PlanRotate(kind string) (Plan, error) {
	c, err := config.Load()
	if err != nil {
		return Plan{}, err
	}
	dir, resArg, dest := c.BgPath, c.BgRes, grubDest()
	if kind == "login" {
		dir, resArg = c.LoginPath, c.LoginRes
		if dest, err = loginDest(); err != nil {
			return Plan{}, err
		}
	} else if kind != "background" {
		return Plan{}, fmt.Errorf("unknown rotation target %q", kind)
	}
	if !isDir(dir) {
		return Plan{}, fmt.Errorf("rotation needs a folder of images; %q is not a folder (choose one in the %s settings)", dir, kind)
	}
	if _, err := os.Stat(dest); err != nil {
		return Plan{}, fmt.Errorf("apply the %s background once first (%s does not exist yet)", kind, dest)
	}
	res, _ := DetectResolution()
	if resArg != "" {
		if res, err = ParseResolution(resArg); err != nil {
			return Plan{}, err
		}
	}
	return Plan{Title: fmt.Sprintf("Rotate %s background", kind), Steps: []Step{{
		Desc: fmt.Sprintf("Pick another image from %s with the same tone and write %s", dir, dest),
		Do: func() error {
			c, err := config.Load()
			if err != nil {
				return err
			}
			last := c.BgLast
			if kind == "login" {
				last = c.LoginLast
			}
			path, img, err := pickRotation(dir, last, dest, res)
			if err != nil {
				return err
			}
			tmp := dest + ".new"
			f, err := os.Create(tmp)
			if err != nil {
				return err
			}
			err = png.Encode(f, ScaleCover(img, res))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				os.Remove(tmp)
				return err
			}
			if err := os.Chmod(tmp, 0o644); err != nil {
				return err
			}
			if err := os.Rename(tmp, dest); err != nil {
				return err
			}
			if kind == "login" {
				c.LoginLast = path
			} else {
				c.BgLast = path
			}
			return c.Save()
		}}}}, nil
}

// RunBootTasks is run by the background service shortly after startup: it
// re-applies safe repairs and rotates backgrounds when those are enabled.
func RunBootTasks(c config.Config, logf func(format string, a ...any)) {
	time.Sleep(20 * time.Second) // let mounts and the network settle
	if err := Enforce(logf); err != nil {
		logf("enforce removals: %v\n", err)
	}
	if c.RepairAuto {
		autoRepair(logf)
	}
	for _, t := range []struct {
		kind string
		on   bool
	}{{"background", c.BgRotate}, {"login", c.LoginRotate}} {
		if !t.on {
			continue
		}
		p, err := PlanRotate(t.kind)
		if err == nil {
			err = p.Execute(discard{})
		}
		if err != nil {
			logf("rotate %s: %v\n", t.kind, err)
		} else {
			logf("rotated %s background\n", t.kind)
		}
	}
}

// autoRepair applies every safe fix, re-scanning after each because finding
// numbers change.
func autoRepair(logf func(format string, a ...any)) {
	for i := 0; i < 8; i++ {
		fs, err := ScanRepair()
		if err != nil {
			logf("auto-repair scan: %v\n", err)
			return
		}
		var f *Finding
		for j := range fs {
			if fs[j].Safe && fs[j].Fix != nil {
				f = &fs[j]
				break
			}
		}
		if f == nil {
			return
		}
		logf("auto-repair: %s\n", f.Title)
		if err := f.Fix.Execute(discard{}); err != nil {
			logf("auto-repair failed: %v\n", err)
			return
		}
	}
}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }
