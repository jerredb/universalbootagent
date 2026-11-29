package web

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/jerredb/universalbootagent/internal/bootctl"
	"github.com/jerredb/universalbootagent/internal/config"
	"github.com/jerredb/universalbootagent/internal/fleet"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func helloHandler(w http.ResponseWriter, r *http.Request) {
	c, _ := config.Load()
	n, _ := os.Hostname()
	writeJSON(w, 200, fleet.Hello{Name: n, Version: fleet.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, KeyRequired: c.FleetKey != "", Manager: c.FleetManager})
}

func isLoopback(r *http.Request) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// keyGuard protects an agent from other machines. /api/hello (and /api/enroll) stay open so scans
// and adoption work. Once claimed, remote requests must carry the fleet key; an unclaimed
// non-manager agent refuses all remote requests until a manager adopts it.
func keyGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/hello" && r.URL.Path != "/api/enroll" && !isLoopback(r) {
			if c, err := config.Load(); err == nil && !c.FleetManager {
				if c.FleetKey != "" {
					if subtle.ConstantTimeCompare([]byte(r.Header.Get(fleet.KeyHeader)), []byte(c.FleetKey)) != 1 {
						if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
							w.Header().Set("Content-Type", "text/html; charset=utf-8")
							w.WriteHeader(http.StatusUnauthorized)
							fmt.Fprint(w, "<body style='font:16px sans-serif;background:#1b1b1b;color:#ddd;padding:2em'><h3>This agent is managed</h3><p>It was adopted by a fleet manager and only accepts requests from it. Open it from the manager's <b>Fleet</b> tab &rarr; <b>Open UI</b>.</p><p>To manage it directly instead, run <code>ubagent fleet retire</code> on this host.</p>")
							return
						}
						http.Error(w, "fleet key required", http.StatusUnauthorized)
						return
					}
				} else {
					http.Error(w, "this agent is not adopted yet: adopt it from a fleet manager", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

var enrollMu sync.Mutex

// enrollHandler lets a manager claim an unclaimed agent exactly once by installing a fleet key.
func enrollHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var b struct {
		Key string `json:"key"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b) != nil || len(b.Key) < 16 || len(b.Key) > 128 || strings.ContainsAny(b.Key, " \t\r\n'\"") {
		http.Error(w, "a key of 16-128 characters is required", http.StatusBadRequest)
		return
	}
	enrollMu.Lock()
	defer enrollMu.Unlock()
	c, err := config.Load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if c.FleetKey != "" {
		http.Error(w, "already adopted", http.StatusConflict)
		return
	}
	c.FleetKey = b.Key
	if err := c.Save(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// managerOnly answers 404 unless this agent is configured as a fleet manager.
func managerOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, err := config.Load(); err != nil || !c.FleetManager {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}
}

func hostView(hs []fleet.Host) []fleet.Host {
	out := make([]fleet.Host, len(hs))
	for i, h := range hs {
		h.Key = map[bool]string{true: "(set)", false: ""}[h.Key != ""]
		out[i] = h
	}
	return out
}

func registerFleet(mux *http.ServeMux) {
	mux.HandleFunc("/api/hello", helloHandler)
	mux.HandleFunc("/api/enroll", enrollHandler)
	mux.HandleFunc("/api/fleet/hosts", managerOnly(func(w http.ResponseWriter, r *http.Request) {
		hs, err := fleet.Hosts()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"hosts": hostView(hs), "version": fleet.Version, "subnet": fleet.DefaultSubnet()})
	}))
	post := func(f func(body map[string]any) (any, error)) http.HandlerFunc {
		return managerOnly(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body) != nil {
				writeJSON(w, 400, map[string]string{"error": "POST JSON only"})
				return
			}
			v, err := f(body)
			if err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, 200, v)
		})
	}
	str := func(b map[string]any, k string) string { s, _ := b[k].(string); return strings.TrimSpace(s) }
	ids := func(b map[string]any) (out []string) {
		l, _ := b["ids"].([]any)
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return
	}
	mux.HandleFunc("/api/fleet/scan", post(func(b map[string]any) (any, error) { return fleet.Scan(str(b, "cidr"), str(b, "port")) }))
	mux.HandleFunc("/api/fleet/add", post(func(b map[string]any) (any, error) {
		h, err := fleet.Upsert(fleet.Host{Addr: str(b, "addr"), Name: str(b, "name"), Key: str(b, "key"), SSHUser: str(b, "sshUser")})
		if err != nil {
			return nil, err
		}
		hs, err := fleet.Refresh([]string{h.ID})
		return hostView(hs), err
	}))
	mux.HandleFunc("/api/fleet/adopt", post(func(b map[string]any) (any, error) {
		addrs := ids(b)
		if a := str(b, "addr"); a != "" {
			addrs = append(addrs, a)
		}
		return fleet.Adopt(addrs), nil
	}))
	mux.HandleFunc("/api/fleet/remove", post(func(b map[string]any) (any, error) { return map[string]bool{"ok": true}, fleet.Remove(str(b, "id")) }))
	mux.HandleFunc("/api/fleet/refresh", post(func(b map[string]any) (any, error) {
		hs, err := fleet.Refresh(ids(b))
		return map[string]any{"hosts": hostView(hs), "version": fleet.Version}, err
	}))
	mux.HandleFunc("/api/fleet/deploy", post(func(b map[string]any) (any, error) {
		p, err := fleet.PlanDeploy(str(b, "addr"), str(b, "user"))
		if err != nil {
			return nil, err
		}
		if pw := str(b, "password"); pw != "" {
			fleet.SetPassword(str(b, "user")+"@"+fleet.HostOnly(str(b, "addr")), pw)
		}
		fleet.EnsureSecretsFile()
		res := bootctl.ActionResult{Plan: p}
		if apply, _ := b["apply"].(bool); apply {
			var sb strings.Builder
			err := p.ExecuteUnprivileged(&sb)
			res.Applied, res.Output = err == nil, sb.String()
			if err != nil {
				res.Error = err.Error()
				res.NeedPassword = errors.Is(err, fleet.ErrPasswordRequired)
			}
		}
		return res, nil
	}))
	// Run one action on several hosts: previews unless apply is true.
	mux.HandleFunc("/api/fleet/action", post(func(b map[string]any) (any, error) {
		args := []string{}
		if l, ok := b["args"].([]any); ok {
			for _, x := range l {
				if s, ok := x.(string); ok {
					args = append(args, s)
				}
			}
		}
		apply, _ := b["apply"].(bool)
		payload, _ := json.Marshal(map[string]any{"action": str(b, "action"), "args": args, "apply": apply})
		type result struct {
			ID     string          `json:"id"`
			Name   string          `json:"name"`
			Error  string          `json:"error,omitempty"`
			Result json.RawMessage `json:"result,omitempty"`
		}
		sel := ids(b)
		out := make([]result, len(sel))
		var wg sync.WaitGroup
		for i, id := range sel {
			wg.Add(1)
			go func() {
				defer wg.Done()
				h, err := fleet.Find(id)
				if err != nil {
					out[i] = result{ID: id, Error: err.Error()}
					return
				}
				out[i] = result{ID: id, Name: h.Name}
				req, _ := http.NewRequest("POST", "http://"+h.Addr+"/api/action", strings.NewReader(string(payload)))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-UBAgent", "1")
				req.Header.Set(fleet.KeyHeader, h.Key)
				resp, err := (&http.Client{Timeout: 120e9}).Do(req)
				if err != nil {
					out[i].Error = err.Error()
					return
				}
				defer resp.Body.Close()
				var raw json.RawMessage
				json.NewDecoder(resp.Body).Decode(&raw)
				if resp.StatusCode != 200 {
					out[i].Error = string(raw)
					return
				}
				out[i].Result = raw
			}()
		}
		wg.Wait()
		return out, nil
	}))
	mux.HandleFunc("/h/", managerOnly(proxyHandler))
}

// proxyHandler serves /h/<host-id>/... by reverse-proxying to that host's agent,
// adding its fleet key, so only the manager's port needs to be reachable.
func proxyHandler(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/h/")
	id, path, found := strings.Cut(rest, "/")
	if !found {
		http.Redirect(w, r, "/h/"+id+"/", http.StatusMovedPermanently)
		return
	}
	h, err := fleet.Find(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	target := &url.URL{Scheme: "http", Host: h.Addr}
	(&httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.URL.Path, pr.Out.URL.RawPath = target.Scheme, target.Host, "/"+path, ""
			pr.Out.Host = target.Host
			if pr.In.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", target.String())
			}
			pr.Out.Header.Del("X-Forwarded-Host")
			if h.Key != "" {
				pr.Out.Header.Set(fleet.KeyHeader, h.Key)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "host unreachable: "+err.Error(), http.StatusBadGateway)
		},
	}).ServeHTTP(w, r)
}
