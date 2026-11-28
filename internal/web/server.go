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
	"net/url"
	"strings"
	"time"

	"github.com/jerredb/universalbootagent/internal/boot"
	"github.com/jerredb/universalbootagent/internal/bootchain"
	"github.com/jerredb/universalbootagent/internal/bootctl"
	"github.com/jerredb/universalbootagent/internal/config"
	"github.com/jerredb/universalbootagent/internal/disk"
	"github.com/jerredb/universalbootagent/internal/service"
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
func Handler(token, runningAddr string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/disks", jsonHandler(func() (any, error) { return disk.List() }))
	mux.Handle("/api/boot", jsonHandler(func() (any, error) { return boot.Detect() }))
	mux.Handle("/api/chain", jsonHandler(func() (any, error) { return bootchain.Collect() }))
	mux.Handle("/api/repair", jsonHandler(func() (any, error) { return bootctl.ScanRepair() }))
	mux.HandleFunc("/api/action", actionHandler)
	mux.HandleFunc("/api/fs", fsHandler)
	mux.HandleFunc("/api/stat", statHandler)
	mux.HandleFunc("/api/preview", previewHandler)
	mux.HandleFunc("/api/prefs", prefsHandler(runningAddr))
	mux.Handle("/api/service", jsonHandler(func() (any, error) {
		st, err := service.Status()
		return map[string]string{"status": st}, err
	}))
	sub, _ := fs.Sub(staticFS, "static")
	mux.Handle("/", http.FileServer(http.FS(sub)))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if token == "" && !hostAllowed(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden) // DNS-rebinding guard
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOriginJSON(r) {
			http.Error(w, "forbidden: same-origin JSON requests only", http.StatusForbidden)
			return
		}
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

func hostAllowed(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// sameOriginJSON is the CSRF guard for state-changing requests: a custom
// header plus JSON content type cannot be sent cross-origin without CORS
// preflight, and Origin (when present) must match Host.
func sameOriginJSON(r *http.Request) bool {
	if r.Header.Get("X-UBAgent") != "1" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		return err == nil && u.Host == r.Host
	}
	return true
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
	u := "http://" + ln.Addr().String() + "/"
	if token != "" {
		u += "?token=" + token
	}
	return ln, Handler(token, c.WebAddr), u, nil
}

// Serve starts the web UI and blocks.
func Serve(c config.Config, logf func(format string, a ...any)) error {
	ln, h, u, err := Listen(c)
	if err != nil {
		return err
	}
	logf("Web UI: %s\n", u)
	return (&http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}).Serve(ln)
}

func prefsView(c config.Config, running string) map[string]any {
	return map[string]any{"web.enabled": c.WebEnabled, "web.addr": c.WebAddr, "web.service": c.WebService,
		"restartRequired": c.WebAddr != running, "tokenSet": c.WebToken != ""}
}

// prefsHandler: GET returns preferences; POST {"key":..,"value":..} updates one
// (web.service also installs/removes the OS service); POST {"rotateToken":true}
// issues a new access token.
func prefsHandler(running string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fail := func(code int, err error) {
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		}
		c, err := config.Load()
		if err != nil {
			fail(500, err)
			return
		}
		rotated := false
		if r.Method == http.MethodPost {
			var req struct {
				Key         string `json:"key"`
				Value       string `json:"value"`
				RotateToken bool   `json:"rotateToken"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
				fail(400, err)
				return
			}
			rotated = req.RotateToken
			if req.RotateToken {
				c.WebToken = ""
				c.EnsureToken()
			} else if err := c.Set(req.Key, req.Value); err != nil {
				fail(400, err)
				return
			}
			c.EnsureToken()
			if err := c.Save(); err != nil {
				fail(500, err)
				return
			}
			if req.Key == "web.service" || (req.Key == "web.addr" && c.WebService) {
				if c.WebService {
					if err := service.Apply(c); err != nil {
						c.WebService = false // roll back the preference
						_ = c.Save()
						fail(500, err)
						return
					}
				} else {
					// Removal may stop this very process, so reply first.
					go func() { time.Sleep(300 * time.Millisecond); _ = service.Apply(c) }()
				}
			}
		}
		v := prefsView(c, running)
		if rotated {
			v["restartRequired"] = true
			v["token"] = c.WebToken
		}
		json.NewEncoder(w).Encode(v)
	}
}

func actionHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]string{"error": "POST only"})
		return
	}
	var req struct {
		Action string   `json:"action"`
		Args   []string `json:"args"`
		Apply  bool     `json:"apply"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	res, err := bootctl.Action(req.Action, req.Args, req.Apply)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(res)
}
