// Package fleet lets one ubagent act as a manager of many: discover hosts on a
// subnet, report agent health, deploy the agent over SSH and run actions remotely.
package fleet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jerredb/universalbootagent/internal/config"
)

// Version is compared between manager and agents to flag outdated hosts.
const Version = "0.3.0"

const (
	DefaultPort = "8742"
	KeyHeader   = "X-UBAgent-Key"
)

type Hello struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	KeyRequired bool   `json:"keyRequired"`
	Manager     bool   `json:"manager"`
}

type Host struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Addr     string    `json:"addr"` // host:port of the agent web UI
	Key      string    `json:"key,omitempty"`
	SSHUser  string    `json:"sshUser,omitempty"`
	Status   string    `json:"status"` // healthy | outdated | auth-failed | offline | unknown
	Detail   string    `json:"detail,omitempty"`
	Version  string    `json:"version,omitempty"`
	OS       string    `json:"os,omitempty"`
	Arch     string    `json:"arch,omitempty"`
	LastSeen time.Time `json:"lastSeen,omitempty"`
	Latency  int64     `json:"latencyMs,omitempty"`
}

var (
	hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.\-]*[A-Za-z0-9])?$`)
	userRe = regexp.MustCompile(`^[a-z_][a-z0-9_\-]{0,31}$`)
	mu     sync.Mutex
)

// ValidAddr checks host[:port] and returns it with the default port applied.
func ValidAddr(a string) (string, error) {
	h, p, err := net.SplitHostPort(a)
	if err != nil {
		h, p = a, DefaultPort
	}
	if !hostRe.MatchString(h) && net.ParseIP(h) == nil {
		return "", fmt.Errorf("invalid host %q", h)
	}
	if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("invalid port %q", p)
	}
	return net.JoinHostPort(h, p), nil
}

func storePath() (string, error) {
	d, err := config.Dir()
	return filepath.Join(d, "fleet.json"), err
}

func Hosts() ([]Host, error) {
	mu.Lock()
	defer mu.Unlock()
	return load()
}

func load() ([]Host, error) {
	p, err := storePath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var hs []Host
	return hs, json.Unmarshal(b, &hs)
}

func save(hs []Host) error {
	p, err := storePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	sort.Slice(hs, func(i, j int) bool { return hs[i].Name < hs[j].Name })
	b, _ := json.MarshalIndent(hs, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

// Upsert adds or updates a host (matched by address).
func Upsert(h Host) (Host, error) {
	addr, err := ValidAddr(h.Addr)
	if err != nil {
		return h, err
	}
	if h.SSHUser != "" && !userRe.MatchString(h.SSHUser) {
		return h, fmt.Errorf("invalid ssh user %q", h.SSHUser)
	}
	h.Addr, h.ID = addr, strings.NewReplacer(".", "-", ":", "-").Replace(addr)
	if h.Name == "" {
		h.Name = addr
	}
	mu.Lock()
	defer mu.Unlock()
	hs, err := load()
	if err != nil {
		return h, err
	}
	for i := range hs {
		if hs[i].ID == h.ID {
			if h.Key == "" {
				h.Key = hs[i].Key
			}
			if h.SSHUser == "" {
				h.SSHUser = hs[i].SSHUser
			}
			if h.Name == addr {
				h.Name = hs[i].Name
			}
			hs[i] = h
			return h, save(hs)
		}
	}
	h.Status = "unknown"
	return h, save(append(hs, h))
}

func Remove(id string) error {
	mu.Lock()
	defer mu.Unlock()
	hs, err := load()
	if err != nil {
		return err
	}
	var out []Host
	for _, h := range hs {
		if h.ID != id {
			out = append(out, h)
		}
	}
	return save(out)
}

func Find(id string) (Host, error) {
	hs, err := Hosts()
	if err != nil {
		return Host{}, err
	}
	for _, h := range hs {
		if h.ID == id {
			return h, nil
		}
	}
	return Host{}, fmt.Errorf("unknown host %q", id)
}

func NewKey() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var client = &http.Client{Timeout: 4 * time.Second}

func get(addr, path, key string, to time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), to)
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+path, nil)
	if key != "" {
		req.Header.Set(KeyHeader, key)
	}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelBody{resp.Body, cancel}
	return resp, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelBody) Close() error { c.cancel(); return c.ReadCloser.Close() }

func hello(addr string, to time.Duration) (Hello, error) {
	var h Hello
	resp, err := get(addr, "/api/hello", "", to)
	if err != nil {
		return h, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return h, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&h); err != nil || h.Version == "" {
		return h, fmt.Errorf("not a ubagent")
	}
	return h, nil
}

// Check probes one host and fills in its status.
func Check(h Host) Host {
	t := time.Now()
	hi, err := hello(h.Addr, 2*time.Second)
	if err != nil {
		h.Status, h.Detail = "offline", err.Error()
		return h
	}
	h.Latency = time.Since(t).Milliseconds()
	h.Version, h.OS, h.Arch, h.LastSeen = hi.Version, hi.OS, hi.Arch, time.Now()
	if hi.Name != "" && (h.Name == "" || h.Name == h.Addr) {
		h.Name = hi.Name
	}
	resp, err := get(h.Addr, "/api/service", h.Key, 3*time.Second)
	switch {
	case err != nil:
		h.Status, h.Detail = "offline", err.Error()
	case resp.StatusCode == 401:
		resp.Body.Close()
		h.Status, h.Detail = "auth-failed", "the agent requires a fleet key that does not match"
	case resp.StatusCode != 200:
		resp.Body.Close()
		h.Status, h.Detail = "unhealthy", fmt.Sprintf("HTTP %d from the agent", resp.StatusCode)
	case hi.Version != Version:
		resp.Body.Close()
		h.Status, h.Detail = "outdated", "agent "+hi.Version+", manager "+Version
	default:
		resp.Body.Close()
		h.Status, h.Detail = "healthy", ""
	}
	return h
}

// Refresh checks the given hosts (all when ids is empty) concurrently and stores the result.
func Refresh(ids []string) ([]Host, error) {
	hs, err := Hosts()
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, i := range ids {
		want[i] = true
	}
	var wg sync.WaitGroup
	for i := range hs {
		if len(want) > 0 && !want[hs[i].ID] {
			continue
		}
		wg.Add(1)
		go func(i int) { defer wg.Done(); hs[i] = Check(hs[i]) }(i)
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	cur, err := load()
	if err != nil {
		return nil, err
	}
	byID := map[string]Host{}
	for _, h := range hs {
		byID[h.ID] = h
	}
	for i := range cur {
		if h, ok := byID[cur[i].ID]; ok {
			cur[i] = h
		}
	}
	return cur, save(cur)
}

// Found is one result of a subnet scan.
type Found struct {
	IP      string `json:"ip"`
	Agent   bool   `json:"agent"`
	Hello   *Hello `json:"hello,omitempty"`
	SSH     bool   `json:"ssh"`
	Managed bool   `json:"managed"` // already in the inventory
}

// DefaultSubnet returns the subnet of the host's first private IPv4 interface address.
func DefaultSubnet() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.To4() == nil || !n.IP.IsPrivate() {
			continue
		}
		if ones, bits := n.Mask.Size(); bits == 32 {
			if ones < 24 {
				ones = 24 // don't scan huge ranges by default
			}
			if pfx, err := netip.ParsePrefix(fmt.Sprintf("%s/%d", n.IP, ones)); err == nil {
				return pfx.Masked().String()
			}
		}
	}
	return ""
}

// Scan probes every address in a private CIDR for an agent and for SSH.
// An empty cidr means the host's own subnet.
func Scan(cidr, port string) ([]Found, error) {
	if strings.TrimSpace(cidr) == "" {
		if cidr = DefaultSubnet(); cidr == "" {
			return nil, fmt.Errorf("no private IPv4 address found; give a CIDR")
		}
	}
	pfx, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil || !pfx.Addr().Is4() {
		return nil, fmt.Errorf("expected an IPv4 CIDR such as 192.168.1.0/24")
	}
	pfx = pfx.Masked()
	if !pfx.Addr().IsPrivate() && !pfx.Addr().IsLinkLocalUnicast() && !pfx.Addr().IsLoopback() {
		return nil, fmt.Errorf("only private address ranges can be scanned")
	}
	if pfx.Bits() < 20 {
		return nil, fmt.Errorf("range too large; use /20 or smaller")
	}
	if port == "" {
		port = DefaultPort
	}
	if _, err := ValidAddr("x:" + port); err != nil {
		return nil, err
	}
	hs, _ := Hosts()
	managed := map[string]bool{}
	for _, h := range hs {
		managed[h.Addr] = true
	}
	var (
		out []Found
		wg  sync.WaitGroup
		rm  sync.Mutex
		sem = make(chan struct{}, 200)
	)
	for a := pfx.Addr(); pfx.Contains(a); a = a.Next() {
		ip := a.String()
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			f := Found{IP: ip}
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, port), 600*time.Millisecond); err == nil {
				c.Close()
				if h, err := hello(net.JoinHostPort(ip, port), 1500*time.Millisecond); err == nil {
					f.Agent, f.Hello = true, &h
				}
			}
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "22"), 600*time.Millisecond); err == nil {
				c.Close()
				f.SSH = true
			}
			if f.Agent || f.SSH {
				f.Managed = managed[net.JoinHostPort(ip, port)]
				rm.Lock()
				out = append(out, f)
				rm.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool {
		return netip.MustParseAddr(out[i].IP).Less(netip.MustParseAddr(out[j].IP))
	})
	return out, nil
}
