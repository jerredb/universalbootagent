// Package web serves the browser front end and its JSON API.
package web

import (
	"embed"
	"encoding/json"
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

// Handler builds the HTTP handler. Authentication is delegated to a fronting
// reverse proxy (e.g. Pangolin); state-changing requests still need same-origin JSON.
func Handler(runningAddr string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/disks", jsonHandler(func() (any, error) { return disk.List() }))
	mux.Handle("/api/boot", jsonHandler(func() (any, error) { return boot.Detect() }))
	mux.Handle("/api/chain", jsonHandler(func() (any, error) { return bootchain.Collect() }))
	mux.Handle("/api/repair", jsonHandler(func() (any, error) { return bootctl.ScanRepair() }))
	mux.Handle("/api/grub", jsonHandler(func() (any, error) {
		st, err := bootctl.GrubSettings()
		return map[string]any{"settings": st, "colors": bootctl.GrubColors}, err
	}))
	mux.HandleFunc("/api/check", func(w http.ResponseWriter, r *http.Request) {
		var ids []string
		if q := r.URL.Query().Get("ids"); q != "" {
			ids = strings.Split(q, ",")
		}
		jsonHandler(func() (any, error) { return bootctl.CheckEntries(ids) })(w, r)
	})
	mux.HandleFunc("/api/action", actionHandler)
	mux.HandleFunc("/api/fs", fsHandler)
	mux.HandleFunc("/api/stat", statHandler)
	mux.HandleFunc("/api/netmount", netMountHandler)
	mux.HandleFunc("/api/preview", previewHandler)
	mux.HandleFunc("/api/prefs", prefsHandler(runningAddr))
	mux.Handle("/api/service", jsonHandler(func() (any, error) {
		st, err := service.Status()
		return map[string]string{"status": st}, err
	}))
	registerFleet(mux)
	sub, _ := fs.Sub(staticFS, "static")
	mux.Handle("/", http.FileServer(http.FS(sub)))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOriginJSON(r) {
			http.Error(w, "forbidden: same-origin JSON requests only", http.StatusForbidden)
			return
		}
		keyGuard(mux).ServeHTTP(w, r)
	})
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
		return err == nil && (u.Host == r.Host || u.Host == r.Header.Get("X-Forwarded-Host"))
	}
	return true
}

// Listen binds the configured address and returns the URL to open.
func Listen(c config.Config) (net.Listener, http.Handler, string, error) {
	ln, err := net.Listen("tcp", c.WebAddr)
	if err != nil {
		return nil, nil, "", err
	}
	return ln, Handler(c.WebAddr), "http://" + BrowsableAddr(ln.Addr().String()) + "/", nil
}

// BrowsableAddr replaces a wildcard bind address (0.0.0.0, ::) with the host's first private
// IPv4 address (or loopback) so the printed URL actually opens in a browser.
func BrowsableAddr(addr string) string {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := net.ParseIP(h); h != "" && (ip == nil || !ip.IsUnspecified()) {
		return addr
	}
	h = "127.0.0.1"
	if as, _ := net.InterfaceAddrs(); as != nil {
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				h = n.IP.String()
				break
			}
		}
	}
	return net.JoinHostPort(h, p)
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
		"restartRequired": c.WebAddr != running, "background.path": c.BgPath, "background.res": c.BgRes,
		"login.path": c.LoginPath, "login.res": c.LoginRes,
		"background.rotate": c.BgRotate, "login.rotate": c.LoginRotate, "repair.auto": c.RepairAuto,
		"fleet.manager": c.FleetManager, "fleet.key.set": c.FleetKey != ""}
}

// prefsHandler: GET returns preferences; POST {"key":..,"value":..} updates one
// (web.service also installs/removes the OS service).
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
		if r.Method == http.MethodPost {
			var req struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
				fail(400, err)
				return
			}
			if err := c.Set(req.Key, req.Value); err != nil {
				fail(400, err)
				return
			}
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
