// Package config stores user preferences (including the web UI / service toggles).
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	WebEnabled bool   `json:"webEnabled"` // start the web UI whenever the client runs
	WebAddr    string `json:"webAddr"`    // listen address
	WebService bool   `json:"webService"` // web UI runs as an OS service/startup task
	BgPath     string `json:"bgPath"`     // last chosen background image/folder
	BgRes      string `json:"bgRes"`
	LoginPath  string `json:"loginPath"` // last chosen login screen background image/folder
	LoginRes   string `json:"loginRes"`

	BgRotate     bool   `json:"bgRotate"`    // pick a different image from BgPath (a folder) on every boot
	LoginRotate  bool   `json:"loginRotate"` // same for the login screen
	BgLast       string `json:"bgLast"`      // image currently installed by rotation
	LoginLast    string `json:"loginLast"`
	FleetManager bool   `json:"fleetManager"` // show the Fleet tab: scan, deploy to and manage other hosts
	FleetKey     string `json:"fleetKey"`     // when set, non-loopback requests must send it (X-UBAgent-Key)
	RepairAuto   bool   `json:"repairAuto"`   // re-apply safe repairs automatically at every boot  // last chosen background resolution (WxH or empty = auto)
}

func Default() Config {
	return Config{WebEnabled: true, WebAddr: "127.0.0.1:8742"}
}

// Dir returns the preference directory; UBAGENT_CONFIG_DIR overrides it
// (useful so a system service shares the file).
func Dir() (string, error) {
	if d := os.Getenv("UBAGENT_CONFIG_DIR"); d != "" {
		return d, nil
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "ubagent"), nil
}

func path() (string, error) {
	d, err := Dir()
	return filepath.Join(d, "config.json"), err
}

func Load() (Config, error) {
	c := Default()
	p, err := path()
	if err != nil {
		return c, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

func (c Config) Save() error {
	p, err := path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

var keys = []string{"web.enabled", "web.addr", "web.service", "background.path", "background.res", "login.path", "login.res", "background.rotate", "login.rotate", "repair.auto", "fleet.manager", "fleet.key"}

func (c Config) Get(k string) (string, error) {
	switch k {
	case "web.enabled":
		return strconv.FormatBool(c.WebEnabled), nil
	case "web.addr":
		return c.WebAddr, nil
	case "web.service":
		return strconv.FormatBool(c.WebService), nil
	case "background.path":
		return c.BgPath, nil
	case "background.res":
		return c.BgRes, nil
	case "login.path":
		return c.LoginPath, nil
	case "login.res":
		return c.LoginRes, nil
	case "background.rotate":
		return strconv.FormatBool(c.BgRotate), nil
	case "login.rotate":
		return strconv.FormatBool(c.LoginRotate), nil
	case "repair.auto":
		return strconv.FormatBool(c.RepairAuto), nil
	case "fleet.manager":
		return strconv.FormatBool(c.FleetManager), nil
	case "fleet.key":
		if c.FleetKey != "" {
			return "(set)", nil
		}
		return "", nil
	}
	return "", fmt.Errorf("unknown preference %q (keys: %v)", k, keys)
}

func (c *Config) Set(k, v string) error {
	switch k {
	case "web.enabled", "web.service", "background.rotate", "login.rotate", "repair.auto", "fleet.manager":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("%s expects true/false", k)
		}
		switch k {
		case "web.enabled":
			c.WebEnabled = b
		case "web.service":
			c.WebService = b
		case "background.rotate":
			c.BgRotate = b
		case "login.rotate":
			c.LoginRotate = b
		case "repair.auto":
			c.RepairAuto = b
		case "fleet.manager":
			c.FleetManager = b
		}
	case "fleet.key":
		if len(v) > 128 || strings.ContainsAny(v, " \t\r\n'\"") {
			return fmt.Errorf("fleet.key must be at most 128 characters without spaces or quotes")
		}
		c.FleetKey = v
	case "web.addr":
		c.WebAddr = v
	case "background.path":
		c.BgPath = v
	case "background.res":
		c.BgRes = v
	case "login.path":
		c.LoginPath = v
	case "login.res":
		c.LoginRes = v
	default:
		return fmt.Errorf("unknown preference %q (keys: %v)", k, keys)
	}
	return nil
}

// Run implements `ubagent prefs [get <key> | set <key> <value>]`.
// After saving a changed preference, apply (if non-nil) syncs the OS service.
func Run(apply func(Config) error) func([]string, io.Writer) error {
	return func(args []string, out io.Writer) error {
		c, err := Load()
		if err != nil {
			return err
		}
		switch {
		case len(args) == 0:
			for _, k := range keys {
				v, _ := c.Get(k)
				fmt.Fprintf(out, "%-12s %s\n", k, v)
			}
			return nil
		case args[0] == "get" && len(args) == 2:
			v, err := c.Get(args[1])
			if err == nil {
				fmt.Fprintln(out, v)
			}
			return err
		case args[0] == "set" && len(args) == 3:
			if err := c.Set(args[1], args[2]); err != nil {
				return err
			}
			if err := c.Save(); err != nil {
				return err
			}
			if apply != nil && (args[1] == "web.service" || (args[1] == "web.addr" && c.WebService)) {
				if err := apply(c); err != nil {
					return err
				}
			}
			fmt.Fprintf(out, "%s = %s\n", args[1], args[2])
			return nil
		}
		return errors.New("usage: ubagent prefs [get <key> | set <key> <value>]")
	}
}
