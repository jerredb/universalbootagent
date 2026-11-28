// Package web serves the browser front end and its JSON API.
package web

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jerredb/universalbootagent/internal/boot"
	"github.com/jerredb/universalbootagent/internal/bootchain"
	"github.com/jerredb/universalbootagent/internal/config"
	"github.com/jerredb/universalbootagent/internal/disk"
)

//go:embed static
var staticFS embed.FS

func isLoopback(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func jsonHandler(f func() (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := f()
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			v = map[string]string{"error": err.Error()}
		}
		json.NewEncoder(w).Encode(v)
	}
}

// Handler builds the HTTP handler. When token is non-empty every request must
// present it (Authorization: Bearer, ?token=, or the ubagent_token cookie).
func Handler(token string, prefs func() config.Config) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/disks", jsonHandler(func() (any, error) { return disk.List() }))
	mux.Handle("/api/boot", jsonHandler(func() (any, error) { return boot.Detect() }))
	mux.Handle("/api/chain", jsonHandler(func() (any, error) { return bootchain.Collect() }))
	mux.Handle("/api/prefs", jsonHandler(func() (any, error) {
		c := prefs()
		return map[string]any{"web.enabled": c.WebEnabled, "web.addr": c.WebAddr, "web.service": c.WebService}, nil
	}))
	sub, _ := fs.Sub(staticFS, "static")
	mux.Handle("/", http.FileServer(http.FS(sub)))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if token != "" && !authorized(r, token) {
			http.Error(w, "unauthorized: supply the token (?token=...)", http.StatusUnauthorized)
			return
		}
		if t := r.URL.Query().Get("token"); token != "" && t != "" {
			http.SetCookie(w, &http.Cookie{Name: "ubagent_token", Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		}
		mux.ServeHTTP(w, r)
	})
}

func authorized(r *http.Request, token string) bool {
	cands := []string{r.URL.Query().Get("token"), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
	if c, err := r.Cookie("ubagent_token"); err == nil {
		cands = append(cands, c.Value)
	}
	for _, c := range cands {
		if c != "" && subtle.ConstantTimeCompare([]byte(c), []byte(token)) == 1 {
			return true
		}
	}
	return false
}

// Listen binds the configured address and returns the URL to open.
// A token is demanded only when the listener is reachable from other hosts.
func Listen(c config.Config) (net.Listener, http.Handler, string, error) {
	token := ""
	if !isLoopback(c.WebAddr) {
		token = c.WebToken
		if token == "" {
			return nil, nil, "", fmt.Errorf("refusing to listen on %s without a token; run `ubagent prefs set web.addr %s` to generate one", c.WebAddr, c.WebAddr)
		}
	}
	ln, err := net.Listen("tcp", c.WebAddr)
	if err != nil {
		return nil, nil, "", err
	}
	url := "http://" + ln.Addr().String() + "/"
	if token != "" {
		url += "?token=" + token
	}
	return ln, Handler(token, func() config.Config { return c }), url, nil
}

// Serve starts the web UI and blocks.
func Serve(c config.Config, logf func(format string, a ...any)) error {
	ln, h, url, err := Listen(c)
	if err != nil {
		return err
	}
	logf("Web UI: %s\n", url)
	return (&http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}).Serve(ln)
}
