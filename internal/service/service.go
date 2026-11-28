// Package service installs/removes the web UI as an OS background service.
// Linux uses systemd; Windows uses a startup scheduled task running as SYSTEM.
package service

import (
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/jerredb/universalbootagent/internal/config"
)

const Name = "ubagent-web"

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %w\n%s", name, args, err, out)
	}
	return nil
}

// Apply makes the OS service match the WebService preference.
func Apply(c config.Config) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := config.Dir()
	if err != nil {
		return err
	}
	if c.WebService {
		return install(exe, dir)
	}
	return uninstall()
}

// Run implements `ubagent service [enable|disable|status]`; enable/disable
// also update the web.service preference.
func Run(args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	c, err := config.Load()
	if err != nil {
		return err
	}
	switch args[0] {
	case "status":
		s, err := status()
		fmt.Fprintf(out, "preference web.service=%t\nservice: %s\n", c.WebService, s)
		return err
	case "enable", "disable":
		c.WebService = args[0] == "enable"
		c.EnsureToken()
		if err := c.Save(); err != nil {
			return err
		}
		if err := Apply(c); err != nil {
			return err
		}
		fmt.Fprintf(out, "service %sd\n", args[0])
		return nil
	}
	return fmt.Errorf("usage: ubagent service [enable|disable|status]")
}

// Status describes the installed service state.
func Status() (string, error) { return status() }
