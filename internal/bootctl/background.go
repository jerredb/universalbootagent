package bootctl

import (
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Resolution is a display size in pixels.
type Resolution struct{ W, H int }

func (r Resolution) String() string { return fmt.Sprintf("%dx%d", r.W, r.H) }

func ParseResolution(s string) (Resolution, error) {
	var r Resolution
	if _, err := fmt.Sscanf(strings.ToLower(s), "%dx%d", &r.W, &r.H); err != nil || r.W < 320 || r.H < 200 {
		return r, fmt.Errorf("invalid resolution %q (want WxH, e.g. 1920x1080)", s)
	}
	return r, nil
}

// DetectResolution returns the native (preferred) mode of the first connected
// display, falling back to 1920x1080.
func DetectResolution() (Resolution, string) {
	cards, _ := filepath.Glob("/sys/class/drm/card*-*")
	sort.Strings(cards)
	for _, c := range cards {
		st, err := os.ReadFile(filepath.Join(c, "status"))
		if err != nil || strings.TrimSpace(string(st)) != "connected" {
			continue
		}
		modes, err := os.ReadFile(filepath.Join(c, "modes")) // first line is the preferred mode
		if err != nil {
			continue
		}
		if line := strings.SplitN(string(modes), "\n", 2)[0]; line != "" {
			if r, err := ParseResolution(line); err == nil {
				return r, "display " + filepath.Base(c)
			}
		}
	}
	return Resolution{1920, 1080}, "default (no display detected)"
}

// Candidate is a scored background image.
type Candidate struct {
	Path    string   `json:"path"`
	W       int      `json:"width"`
	H       int      `json:"height"`
	Score   float64  `json:"score"`
	Reasons []string `json:"reasons"`
}

func loadImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return img, err
}

func luma(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	return (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 65535
}

// busyness is the mean luminance gradient on a small thumbnail (0 = flat, 1 = noisy):
// busy images make menu text hard to read.
func busyness(img image.Image) float64 {
	t := thumb(img, 48, 27)
	b := t.Bounds()
	var sum float64
	var n int
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			l := luma(t.At(x, y))
			if x+1 < b.Dx() {
				sum += math.Abs(l - luma(t.At(x+1, y)))
				n++
			}
			if y+1 < b.Dy() {
				sum += math.Abs(l - luma(t.At(x, y+1)))
				n++
			}
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func thumb(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out.Set(x, y, img.At(b.Min.X+(x*2+1)*b.Dx()/(w*2), b.Min.Y+(y*2+1)*b.Dy()/(h*2)))
		}
	}
	return out
}

// Score rates an image for use as a boot menu background at res.
func Score(img image.Image, res Resolution) (float64, []string) {
	b := img.Bounds()
	ar, art := float64(b.Dx())/float64(b.Dy()), float64(res.W)/float64(res.H)
	aspect := 1 - math.Min(1, math.Abs(math.Log(ar/art))*3)
	size := math.Min(1, math.Sqrt(float64(b.Dx()*b.Dy())/float64(res.W*res.H)))
	flat := 1 - math.Min(1, busyness(img)*8)
	score := 100 * (0.3*aspect + 0.25*size + 0.45*flat)
	var why []string
	if aspect < 0.8 {
		why = append(why, "aspect ratio differs from display (will be cropped)")
	}
	if size < 1 {
		why = append(why, fmt.Sprintf("smaller than %s (will be upscaled)", res))
	}
	if flat < 0.5 {
		why = append(why, "busy image; menu text may be hard to read")
	}
	return score, why
}

// Rank scores every decodable image path, best first.
func Rank(paths []string, res Resolution) []Candidate {
	var out []Candidate
	for _, p := range paths {
		img, err := loadImage(p)
		if err != nil {
			continue
		}
		s, why := Score(img, res)
		b := img.Bounds()
		out = append(out, Candidate{Path: p, W: b.Dx(), H: b.Dy(), Score: math.Round(s*10) / 10, Reasons: why})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

func isDir(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

// ImagesIn lists png/jpg/gif files in dir.
func ImagesIn(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".png", ".jpg", ".jpeg", ".gif":
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}

// ScaleCover scales and centre-crops img to exactly res (bilinear).
func ScaleCover(img image.Image, res Resolution) *image.RGBA {
	b := img.Bounds()
	scale := math.Max(float64(res.W)/float64(b.Dx()), float64(res.H)/float64(b.Dy()))
	cw, ch := float64(res.W)/scale, float64(res.H)/scale
	ox, oy := float64(b.Min.X)+(float64(b.Dx())-cw)/2, float64(b.Min.Y)+(float64(b.Dy())-ch)/2
	out := image.NewRGBA(image.Rect(0, 0, res.W, res.H))
	at := func(x, y int) (float64, float64, float64) {
		x = clamp(x, b.Min.X, b.Max.X-1)
		y = clamp(y, b.Min.Y, b.Max.Y-1)
		r, g, bl, _ := img.At(x, y).RGBA()
		return float64(r >> 8), float64(g >> 8), float64(bl >> 8)
	}
	for y := 0; y < res.H; y++ {
		sy := oy + (float64(y)+0.5)/scale - 0.5
		y0 := int(math.Floor(sy))
		fy := sy - float64(y0)
		for x := 0; x < res.W; x++ {
			sx := ox + (float64(x)+0.5)/scale - 0.5
			x0 := int(math.Floor(sx))
			fx := sx - float64(x0)
			var c [3]float64
			for k, w := range [4]float64{(1 - fx) * (1 - fy), fx * (1 - fy), (1 - fx) * fy, fx * fy} {
				r, g, bl := at(x0+k%2, y0+k/2)
				c[0] += r * w
				c[1] += g * w
				c[2] += bl * w
			}
			out.SetRGBA(x, y, color.RGBA{uint8(c[0] + 0.5), uint8(c[1] + 0.5), uint8(c[2] + 0.5), 255})
		}
	}
	return out
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// GRUB only understands these 16 colour names.
var grubColors = []struct {
	name    string
	r, g, b float64
}{
	{"black", 0, 0, 0}, {"blue", 0, 0, 170}, {"green", 0, 170, 0}, {"cyan", 0, 170, 170},
	{"red", 170, 0, 0}, {"magenta", 170, 0, 170}, {"brown", 170, 85, 0}, {"light-gray", 170, 170, 170},
	{"dark-gray", 85, 85, 85}, {"light-blue", 85, 85, 255}, {"light-green", 85, 255, 85}, {"light-cyan", 85, 255, 255},
	{"light-red", 255, 85, 85}, {"light-magenta", 255, 85, 255}, {"yellow", 255, 255, 85}, {"white", 255, 255, 255},
}

func nearestGrub(r, g, b float64, exclude string) string {
	best, bd := "", math.MaxFloat64
	for _, c := range grubColors {
		if c.name == exclude || c.name == "black" {
			continue
		}
		d := (c.r-r)*(c.r-r) + (c.g-g)*(c.g-g) + (c.b-b)*(c.b-b)
		if d < bd {
			best, bd = c.name, d
		}
	}
	return best
}

// Palette is the GRUB colour scheme derived from a background.
type Palette struct {
	Normal    string `json:"normal"`    // fg/bg for ordinary entries
	Highlight string `json:"highlight"` // fg/bg for the selected entry
	Accent    string `json:"accent"`
	Dark      bool   `json:"dark"`
}

// ChoosePalette picks readable GRUB colours: text contrasting with the average
// background, and a highlight based on the image's dominant saturated colour.
// "black" as a background is transparent in GRUB, so the image shows through.
func ChoosePalette(img image.Image) Palette {
	t := thumb(img, 32, 18)
	var ar, ag, ab float64
	type bucket struct{ n, r, g, b float64 }
	buckets := map[int]*bucket{}
	b := t.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, _ := t.At(x, y).RGBA()
			fr, fg, fb := float64(r>>8), float64(g>>8), float64(bl>>8)
			ar, ag, ab = ar+fr, ag+fg, ab+fb
			k := int(r>>12)<<8 | int(g>>12)<<4 | int(bl>>12)
			bk := buckets[k]
			if bk == nil {
				bk = &bucket{}
				buckets[k] = bk
			}
			bk.n++
			bk.r, bk.g, bk.b = bk.r+fr, bk.g+fg, bk.b+fb
		}
	}
	n := float64(b.Dx() * b.Dy())
	ar, ag, ab = ar/n, ag/n, ab/n
	dark := (0.2126*ar+0.7152*ag+0.0722*ab)/255 < 0.5

	// accent: bucket maximising population * saturation
	var accR, accG, accB, best float64 = ar, ag, ab, -1
	for _, bk := range buckets {
		r, g, bl := bk.r/bk.n, bk.g/bk.n, bk.b/bk.n
		mx, mn := math.Max(r, math.Max(g, bl)), math.Min(r, math.Min(g, bl))
		sat := 0.0
		if mx > 0 {
			sat = (mx - mn) / mx
		}
		if s := bk.n * sat * (mx / 255); s > best {
			best, accR, accG, accB = s, r, g, bl
		}
	}
	text := "white"
	if !dark {
		text = "black"
	}
	// On light backgrounds "black" text needs a non-black bg to stay valid; use light-gray... but
	// keep transparency: GRUB treats a black *background* as transparent, so normal = text/black.
	accent := nearestGrub(accR, accG, accB, text)
	hlFG := "white"
	for _, c := range grubColors {
		if c.name == accent && (c.r+c.g+c.b)/3 > 140 {
			hlFG = "black"
		}
	}
	return Palette{Normal: text + "/black", Highlight: hlFG + "/" + accent, Accent: accent, Dark: dark}
}

// BackgroundOptions selects what PlanBackground does.
type BackgroundOptions struct {
	Image      string // explicit image, or
	Dir        string // choose the best-scoring image in this directory
	Resolution string // "" = detect
}

type BackgroundInfo struct {
	Resolution string      `json:"resolution"`
	Source     string      `json:"source"`
	Ranking    []Candidate `json:"ranking,omitempty"`
	Chosen     string      `json:"chosen"`
	Palette    Palette     `json:"palette"`
}

// pickImage resolves the resolution, chooses (or validates) the image and fills
// info (resolution, ranking, chosen image, palette).
func pickImage(o BackgroundOptions, info *BackgroundInfo) (Resolution, image.Image, string, error) {
	res, src := DetectResolution()
	if o.Resolution != "" {
		r, err := ParseResolution(o.Resolution)
		if err != nil {
			return Resolution{}, nil, "", err
		}
		res, src = r, "specified"
	}
	info.Resolution, info.Source = res.String(), src

	path := o.Image
	if path == "" {
		if o.Dir == "" {
			return Resolution{}, nil, "", fmt.Errorf("give an image or a directory of candidate images")
		}
		files, err := ImagesIn(o.Dir)
		if err != nil {
			return Resolution{}, nil, "", err
		}
		info.Ranking = Rank(files, res)
		if len(info.Ranking) == 0 {
			return Resolution{}, nil, "", fmt.Errorf("no usable images (png/jpg/gif) in %s", o.Dir)
		}
		path = info.Ranking[0].Path
	}
	img, err := loadImage(path)
	if err != nil {
		return Resolution{}, nil, "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	info.Chosen = path
	info.Palette = ChoosePalette(img)

	return res, img, path, nil
}

// PlanBackground picks (or validates) an image, scales it to the display's
// resolution and configures GRUB's background, graphics mode and colours.
func PlanBackground(o BackgroundOptions) (Plan, BackgroundInfo, error) {
	var info BackgroundInfo
	if runtime.GOOS == "windows" {
		return Plan{}, info, fmt.Errorf("boot menu backgrounds are only supported for GRUB (Linux)")
	}
	res, img, path, err := pickImage(o, &info)
	if err != nil {
		return Plan{}, info, err
	}
	pal := info.Palette

	reg, err := regenGrubStep()
	if err != nil {
		return Plan{}, info, err
	}
	dest := filepath.Join(grubDir(), "ubagent-background.png")
	p := Plan{Title: fmt.Sprintf("Set GRUB background to %s at %s", filepath.Base(path), res),
		Steps: []Step{
			backupGrubDefaultsStep(),
			{Desc: fmt.Sprintf("Scale image to %s and write %s", res, dest), Do: func() error {
				f, err := os.Create(dest)
				if err != nil {
					return err
				}
				defer f.Close()
				return png.Encode(f, ScaleCover(img, res))
			}},
			{Desc: fmt.Sprintf("Update /etc/default/grub (GRUB_GFXMODE=%s, colours %s, %s)", res, pal.Normal, pal.Highlight), Do: func() error {
				return updateManaged(map[string]string{
					"GRUB_BACKGROUND":       dest,
					"GRUB_GFXMODE":          res.String() + ",auto",
					"GRUB_GFXPAYLOAD_LINUX": "keep",
					"GRUB_COLOR_NORMAL":     pal.Normal,
					"GRUB_COLOR_HIGHLIGHT":  pal.Highlight,
					"GRUB_TERMINAL_OUTPUT":  "gfxterm",
				})
			}},
			reg,
		}}
	if res.W*res.H > 3840*2160 {
		p.Warnings = append(p.Warnings, "very high resolution; GRUB may be slow to draw it")
	}
	return p, info, nil
}
