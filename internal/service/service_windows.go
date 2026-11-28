//go:build windows

package service

import (
	"fmt"
	"os/exec"
	"strings"
)

func install(exe, cfgDir string) error {
	tr := fmt.Sprintf(`"%s" serve --config-dir "%s"`, exe, cfgDir)
	if err := run("schtasks", "/Create", "/F", "/TN", Name, "/TR", tr, "/SC", "ONSTART", "/RU", "SYSTEM", "/RL", "HIGHEST"); err != nil {
		return fmt.Errorf("%w (run from an elevated prompt)", err)
	}
	return run("schtasks", "/Run", "/TN", Name)
}

func uninstall() error {
	if _, err := exec.Command("schtasks", "/Query", "/TN", Name).Output(); err != nil {
		return nil
	}
	_ = run("schtasks", "/End", "/TN", Name)
	return run("schtasks", "/Delete", "/F", "/TN", Name)
}

func status() (string, error) {
	out, err := exec.Command("schtasks", "/Query", "/TN", Name, "/FO", "LIST").Output()
	if err != nil {
		return "not installed", nil
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "Status:") {
			return "installed, " + strings.TrimSpace(strings.TrimPrefix(l, "Status:")), nil
		}
	}
	return "installed", nil
}
