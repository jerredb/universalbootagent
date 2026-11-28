package bootctl

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestManagedBlockRoundTrip(t *testing.T) {
	base := "GRUB_TIMEOUT=5\n"
	out := renderManaged(base, map[string]string{"GRUB_DEFAULT": "saved"})
	out = renderManaged(out, map[string]string{"GRUB_DEFAULT": "saved", "GRUB_GFXMODE": "1920x1080,auto"})
	if strings.Count(out, beginMark) != 1 || !strings.HasPrefix(out, base) {
		t.Fatalf("bad render:\n%s", out)
	}
	m := parseManaged(out)
	if m["GRUB_GFXMODE"] != "1920x1080,auto" || m["GRUB_DEFAULT"] != "saved" {
		t.Fatalf("bad parse: %v", m)
	}
}

func TestValidate(t *testing.T) {
	have := []entryRef{{ID: "0001"}, {ID: "0002"}}
	if _, err := validate([]string{"0001", "0002"}, have); err != nil {
		t.Fatal(err)
	}
	if _, err := validate([]string{"0001", "0001"}, have); err == nil {
		t.Error("duplicate accepted")
	}
	if _, err := validate([]string{"0009"}, have); err == nil {
		t.Error("unknown accepted")
	}
}

func solid(w, h int, c color.RGBA) image.Image {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			im.SetRGBA(x, y, c)
		}
	}
	return im
}

func TestScaleCoverSize(t *testing.T) {
	out := ScaleCover(solid(100, 100, color.RGBA{10, 20, 30, 255}), Resolution{192, 108})
	if out.Bounds().Dx() != 192 || out.Bounds().Dy() != 108 {
		t.Fatal(out.Bounds())
	}
}

func TestScorePrefersMatchingFlat(t *testing.T) {
	res := Resolution{1920, 1080}
	good, _ := Score(solid(1920, 1080, color.RGBA{0, 0, 90, 255}), res)
	bad, _ := Score(solid(500, 1000, color.RGBA{0, 0, 90, 255}), res)
	if good <= bad {
		t.Fatalf("good %v <= bad %v", good, bad)
	}
}

func TestPaletteContrast(t *testing.T) {
	if p := ChoosePalette(solid(64, 36, color.RGBA{0, 0, 120, 255})); !p.Dark || !strings.HasPrefix(p.Normal, "white") {
		t.Errorf("dark: %+v", p)
	}
	if p := ChoosePalette(solid(64, 36, color.RGBA{240, 240, 240, 255})); p.Dark || !strings.HasPrefix(p.Normal, "black") {
		t.Errorf("light: %+v", p)
	}
}

func TestIniSet(t *testing.T) {
	got := iniSet("[General]\ntype=color\nbackground=/old\n\n[Other]\nx=1\n", "General", "background", "/new")
	if want := "[General]\ntype=color\nbackground=/new\n\n[Other]\nx=1\n"; got != want {
		t.Fatalf("got %q", got)
	}
	if got := iniSet("", "greeter", "background", "/a"); got != "[greeter]\nbackground=/a\n" {
		t.Fatalf("got %q", got)
	}
	if got := iniSet("[General]\na=1\n[X]\nb=2\n", "General", "type", "image"); got != "[General]\na=1\ntype=image\n[X]\nb=2\n" {
		t.Fatalf("got %q", got)
	}
}
