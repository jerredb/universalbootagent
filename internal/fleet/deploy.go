package fleet

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jerredb/universalbootagent/internal/bootctl"
)

func HostOnly(addr string) string { return hostOnly(addr) }

func hostOnly(addr string) string {
	h := addr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		h = addr[:i]
	}
	return strings.Trim(h, "[]")
}

func localBinary(goarch string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == goarch {
		return exe, nil
	}
	alt := filepath.Join(filepath.Dir(exe), "ubagent-linux-"+goarch)
	if _, err := os.Stat(alt); err == nil {
		return alt, nil
	}
	return "", fmt.Errorf("no linux/%s binary: place one named ubagent-linux-%s next to %s", goarch, goarch, exe)
}

// PlanDeploy copies this binary to a Linux host over SSH (key authentication,
// passwordless sudo or root), enables the agent service and verifies it answers.
// The host's fleet key is generated here and kept in the inventory.
func PlanDeploy(addr, user string) (bootctl.Plan, error) {
	addr, err := ValidAddr(addr)
	if err != nil {
		return bootctl.Plan{}, err
	}
	if !userRe.MatchString(user) {
		return bootctl.Plan{}, fmt.Errorf("invalid ssh user %q", user)
	}
	host := hostOnly(addr)
	target := user + "@" + host
	key := ""
	if h, err := Find(strings.NewReplacer(".", "-", ":", "-").Replace(addr)); err == nil {
		key = h.Key
	}
	if key == "" {
		key = NewKey()
	}
	port := addr[strings.LastIndex(addr, ":")+1:]
	var bin string
	arch := ""
	sshRun := func(script string) (string, error) {
		o, err := sshCmd(target, "ssh", []string{target, script}, "")
		if errors.Is(err, ErrPasswordRequired) {
			return o, err
		}
		if err != nil {
			return o, fmt.Errorf("ssh %s: %w: %s", target, err, strings.TrimSpace(o))
		}
		return o, nil
	}
	// With a cached password the first stdin line is it: prime sudo once, then use sudo -n.
	const sudo = `S=""; if [ "$(id -u)" != 0 ]; then S="sudo -n"; sudo -n true 2>/dev/null || sudo -S -p '' -v || exit 1; fi; `
	steps := []bootctl.Step{
		{Desc: "Check the remote platform (SSH key login, or the root password if that fails)", Cmd: []string{"ssh", target, "uname -sm"}, Do: func() error {
			o, err := sshRun("uname -sm")
			if err != nil {
				return err
			}
			f := strings.Fields(o)
			if len(f) < 2 || f[0] != "Linux" {
				return fmt.Errorf("remote is %q; only Linux hosts are supported", strings.TrimSpace(o))
			}
			arch = map[string]string{"x86_64": "amd64", "aarch64": "arm64", "i686": "386", "i386": "386"}[f[1]]
			bin, err = localBinary(arch)
			return err
		}},
		{Desc: "Copy the agent binary to " + host + ":/tmp/ubagent.new", Cmd: []string{"scp", "<ubagent binary>", target + ":/tmp/ubagent.new"}, Do: func() error {
			o, err := sshCmd(target, "scp", []string{bin, target + ":/tmp/ubagent.new"}, "")
			if errors.Is(err, ErrPasswordRequired) {
				return err
			}
			if err != nil {
				return fmt.Errorf("scp: %w: %s", err, strings.TrimSpace(o))
			}
			return nil
		}},
		{Desc: "Install to /usr/local/bin/ubagent", Cmd: []string{"ssh", target, "sudo install -m 0755 /tmp/ubagent.new /usr/local/bin/ubagent"}, Do: func() error {
			_, err := sshRun(sudo + `$S install -m 0755 /tmp/ubagent.new /usr/local/bin/ubagent && rm -f /tmp/ubagent.new`)
			return err
		}},
		{Desc: "Configure: listen on all interfaces, set the fleet key, enable the service", Cmd: []string{"ssh", target, "ubagent prefs set web.addr 0.0.0.0:" + port + "; ubagent prefs set fleet.key <generated>; ubagent service enable"}, Do: func() error {
			u := "$S /usr/local/bin/ubagent "
			_, err := sshRun(sudo + u + "prefs set web.addr 0.0.0.0:" + port + " && " + u + "prefs set fleet.key " + key + " && " + u + "service enable && $S systemctl restart ubagent-web")
			return err
		}},
		{Desc: "Verify the agent answers and record it in the inventory", Do: func() error {
			var last error
			for i := 0; i < 15; i++ {
				time.Sleep(time.Second)
				var h Hello
				if h, last = hello(addr, 2*time.Second); last == nil {
					_, err := Upsert(Host{Addr: addr, Key: key, SSHUser: user, Name: h.Name})
					if err == nil {
						_, err = Refresh([]string{strings.NewReplacer(".", "-", ":", "-").Replace(addr)})
					}
					return err
				}
			}
			return fmt.Errorf("agent did not answer on %s: %v (check the host firewall for port %s)", addr, last, port)
		}},
	}
	return bootctl.Plan{Title: "Deploy ubagent to " + target, Steps: steps,
		Warnings: []string{"uses SSH key login, falling back to a password (kept in memory until the service stops); needs root or sudo on the target; the agent will listen on 0.0.0.0:" + port + " protected by a generated fleet key"}}, nil
}
