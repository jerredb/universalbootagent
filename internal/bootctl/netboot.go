package bootctl

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jerredb/universalbootagent/internal/bootchain"
)

var netRe = regexp.MustCompile(`(?i)\b(pxe|network|ipv4|ipv6|http boot|https boot|netboot|lan)\b|mac\(|ipv[46]\(|uri\(`)

// FindNetworkEntry returns the firmware entry used for PXE / HTTP boot.
// IPv4 entries are preferred because most PXE servers (iVentoy, dnsmasq, ...) serve IPv4.
func FindNetworkEntry() (string, string, error) {
	c, err := bootchain.Collect()
	if err != nil {
		return "", "", err
	}
	var first, v4 *bootchain.Stage
	for i := range c.Stages {
		s := &c.Stages[i]
		if !s.Firmware || !netRe.MatchString(s.Title+" "+s.Location+" "+s.Loader) {
			continue
		}
		if first == nil {
			first = s
		}
		if v4 == nil && strings.Contains(strings.ToLower(s.Title+s.Location), "ipv4") {
			v4 = s
		}
	}
	if v4 != nil {
		first = v4
	}
	if first == nil {
		return "", "", fmt.Errorf("no network (PXE/HTTP) boot entry in the firmware; enable network boot in the firmware setup (and disable Secure Boot if the PXE server needs it), then reboot once so the firmware creates it")
	}
	return normID(first.ID), first.Title, nil
}

// PlanNetBoot boots from the network once (default) or makes it the firmware default.
func PlanNetBoot(def, reboot bool) (Plan, error) {
	id, title, err := FindNetworkEntry()
	if err != nil {
		return Plan{}, err
	}
	var p Plan
	if def {
		p, err = PlanSetDefault(id)
	} else {
		p, err = PlanBootOnce(id, reboot)
	}
	if err != nil {
		return p, err
	}
	p.Title = "Network boot (PXE/HTTP): " + title + " [" + id + "]"
	if def {
		p.Warnings = append(p.Warnings, "if no PXE server answers, the firmware falls through to the next entry in the boot order")
	}
	return p, nil
}
