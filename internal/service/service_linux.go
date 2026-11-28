//go:build linux

package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const unitPath = "/etc/systemd/system/" + Name + ".service"

func install(exe, cfgDir string) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("installing the service requires root (try: sudo %s service enable)", exe)
	}
	unit := fmt.Sprintf(`[Unit]
Description=Universal Boot Agent web UI
After=network.target

[Service]
ExecStart=%s serve --config-dir %s
ExecStop=-%s enforce
Environment=UBAGENT_CONFIG_DIR=%s
Restart=on-failure

[Install]
WantedBy=multi-user.target
`, quote(exe), quote(cfgDir), quote(exe), quote(cfgDir))
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
		return err
	}
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	return run("systemctl", "enable", "--now", Name+".service")
}

func uninstall() error {
	if _, err := os.Stat(unitPath); err != nil {
		return nil
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("removing the service requires root")
	}
	_ = run("systemctl", "disable", "--now", Name+".service")
	if err := os.Remove(unitPath); err != nil {
		return err
	}
	return run("systemctl", "daemon-reload")
}

func status() (string, error) {
	if _, err := os.Stat(unitPath); err != nil {
		return "not installed", nil
	}
	out, _ := exec.Command("systemctl", "is-active", Name+".service").Output()
	return "installed, " + strings.TrimSpace(string(out)), nil
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }
