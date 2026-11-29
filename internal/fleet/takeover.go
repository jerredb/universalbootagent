package fleet

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jerredb/universalbootagent/internal/config"
)

func localIPs() map[string]bool {
	m := map[string]bool{}
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok {
			m[n.IP.String()] = true
		}
	}
	return m
}

// Retire demotes this host: its inventory is moved aside, it stops being a fleet manager and its
// fleet key is cleared so the new manager can adopt it as a plain agent.
func Retire(out io.Writer) error {
	c, err := config.Load()
	if err != nil {
		return err
	}
	if p, err := storePath(); err == nil {
		if _, err := os.Stat(p); err == nil {
			if err := os.Rename(p, p+".migrated"); err != nil {
				return err
			}
			fmt.Fprintln(out, "inventory moved to", filepath.Base(p)+".migrated")
		}
	}
	c.FleetManager, c.FleetKey = false, ""
	if err := c.Save(); err != nil {
		return err
	}
	fmt.Fprintln(out, "no longer a fleet manager")
	return nil
}

// Takeover makes this host the only fleet manager: every other manager found on the subnet has
// its inventory (hosts and keys) merged into ours over SSH, is demoted, and is then adopted
// back as an ordinary agent. Without apply it only reports what it would do.
func Takeover(cidr, port string, apply bool, out io.Writer) error {
	found, err := Scan(cidr, port)
	if err != nil {
		return err
	}
	self := localIPs()
	var others []Found
	for _, f := range found {
		if f.Agent && f.Hello != nil && f.Hello.Manager && !self[f.IP] {
			others = append(others, f)
		}
	}
	if !apply {
		fmt.Fprintln(out, "dry run: this host would become the fleet manager")
		for _, f := range others {
			fmt.Fprintf(out, "  would import the inventory of %s and demote it\n", f.IP)
		}
		fmt.Fprintln(out, "re-run with --apply to do it")
		return nil
	}
	c, err := config.Load()
	if err != nil {
		return err
	}
	c.FleetManager = true
	if err := c.Save(); err != nil {
		return err
	}
	fmt.Fprintln(out, "this host is now a fleet manager")
	failed := 0
	for _, f := range others {
		if err := takeFrom(f, port, out); err != nil {
			failed++
			fmt.Fprintf(out, "%s: FAILED: %v\n", f.IP, err)
		}
	}
	if len(others) == 0 {
		fmt.Fprintln(out, "no other fleet managers found")
	}
	if failed > 0 {
		return fmt.Errorf("%d manager(s) could not be taken over", failed)
	}
	return nil
}

func takeFrom(f Found, port string, out io.Writer) error {
	target := "root@" + f.IP
	const bin = `B=$(command -v ubagent || echo /usr/local/bin/ubagent); `
	ssh := func(script string) (string, error) {
		o, err := sshCmd(target, "ssh", []string{target, script}, "")
		if err != nil {
			return o, fmt.Errorf("ssh %s: %w: %s", target, err, strings.TrimSpace(o))
		}
		return o, nil
	}
	o, err := ssh(bin + `"$B" fleet export`)
	if err != nil {
		return err
	}
	var hs []Host
	if err := json.Unmarshal([]byte(o[strings.Index(o, "["):]), &hs); err != nil {
		return fmt.Errorf("could not read the inventory: %v", err)
	}
	self, n := localIPs(), 0
	for _, h := range hs {
		if self[hostOnly(h.Addr)] {
			continue
		}
		h.Status = ""
		if _, err := Upsert(h); err == nil {
			n++
		}
	}
	fmt.Fprintf(out, "%s: imported %d host(s)\n", f.IP, n)
	if _, err := ssh(bin + `"$B" fleet retire && { systemctl restart ubagent-web 2>/dev/null || true; }`); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: demoted\n", f.IP)
	addr := net.JoinHostPort(f.IP, port)
	for i := 0; i < 10; i++ {
		if err = adoptOne(addr); err == nil {
			fmt.Fprintf(out, "%s: adopted as a plain agent\n", f.IP)
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("demoted, but re-adopting failed: %v", err)
}
