package web

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

const maxPreviewBytes = 64 << 20

var imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true}

func isImage(name string) bool { return imageExts[strings.ToLower(filepath.Ext(name))] }

type fsEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Image bool   `json:"image,omitempty"`
	Size  int64  `json:"size,omitempty"`
}

type fsListing struct {
	Path    string    `json:"path"`
	Parent  string    `json:"parent"`
	Entries []fsEntry `json:"entries"`
	Images  int       `json:"images"`
}

func writeErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// fsHandler lists a directory for the file picker (read-only).
// An empty path means the user's home (or the drive list on Windows).
func fsHandler(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	hidden := r.URL.Query().Get("hidden") == "1"
	out := fsListing{Entries: []fsEntry{}}
	if p == "" && runtime.GOOS == "windows" {
		for c := 'A'; c <= 'Z'; c++ {
			if _, err := os.Stat(string(c) + `:\`); err == nil {
				out.Entries = append(out.Entries, fsEntry{Name: string(c) + `:\`, Dir: true})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
		return
	}
	if p == "" {
		p, _ = os.UserHomeDir()
		if p == "" {
			p = string(filepath.Separator)
		}
	}
	p, err := filepath.Abs(p)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		p = filepath.Dir(p)
	}
	ents, err := os.ReadDir(p)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	out.Path = p
	if par := filepath.Dir(p); par != p {
		out.Parent = par
	}
	for _, e := range ents {
		if !hidden && strings.HasPrefix(e.Name(), ".") {
			continue
		}
		fe := fsEntry{Name: e.Name()}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.IsDir() || (info.Mode()&os.ModeSymlink != 0 && isDirLink(filepath.Join(p, e.Name()))) {
			fe.Dir = true
		} else {
			fe.Size = info.Size()
			fe.Image = isImage(e.Name())
			if fe.Image {
				out.Images++
			}
		}
		out.Entries = append(out.Entries, fe)
		if len(out.Entries) >= 5000 {
			break
		}
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func isDirLink(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

func openImage(p string) (image.Image, os.FileInfo, error) {
	if !isImage(p) {
		return nil, nil, fmt.Errorf("not an image file")
	}
	st, err := os.Stat(p)
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxPreviewBytes {
		return nil, nil, fmt.Errorf("file not previewable")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return img, st, err
}

// statHandler describes a path: image dimensions for files, image count for folders.
func statHandler(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	st, err := os.Stat(p)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	res := map[string]any{"path": p, "dir": st.IsDir(), "size": st.Size()}
	if st.IsDir() {
		n := 0
		ents, _ := os.ReadDir(p)
		for _, e := range ents {
			if !e.IsDir() && isImage(e.Name()) {
				n++
			}
		}
		res["images"] = n
	} else if isImage(p) {
		if f, err := os.Open(p); err == nil {
			if cfg, _, err := image.DecodeConfig(f); err == nil {
				res["width"], res["height"] = cfg.Width, cfg.Height
			}
			f.Close()
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(res)
}

// previewHandler serves a downscaled PNG thumbnail of an image file.
func previewHandler(w http.ResponseWriter, r *http.Request) {
	maxW, _ := strconv.Atoi(r.URL.Query().Get("w"))
	if maxW < 16 || maxW > 1024 {
		maxW = 320
	}
	img, st, err := openImage(r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	b := img.Bounds()
	tw, th := b.Dx(), b.Dy()
	if tw > maxW {
		th, tw = th*maxW/tw, maxW
	}
	if tw < 1 || th < 1 {
		writeErr(w, 400, fmt.Errorf("empty image"))
		return
	}
	out := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		for x := 0; x < tw; x++ {
			c := img.At(b.Min.X+x*b.Dx()/tw, b.Min.Y+y*b.Dy()/th)
			out.Set(x, y, color.RGBAModel.Convert(c))
		}
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.Header().Set("ETag", fmt.Sprintf(`"%d-%d-%d"`, st.ModTime().UnixNano(), st.Size(), maxW))
	png.Encode(w, out)
}
