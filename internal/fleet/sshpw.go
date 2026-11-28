package fleet

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// ErrPasswordRequired means key login failed and no password is cached for the target.
var ErrPasswordRequired = errors.New("password required: SSH key login failed")

// Passwords typed by the user live only in memory, until the service stops.
var (
	pwMu    sync.Mutex
	pwCache = map[string]string{}
)

func SetPassword(target, pw string) { pwMu.Lock(); pwCache[target] = pw; pwMu.Unlock() }
func getPassword(target string) string {
	pwMu.Lock()
	defer pwMu.Unlock()
	return pwCache[target]
}

// AskpassMain is used when ssh re-runs this binary as its SSH_ASKPASS helper.
func AskpassMain() bool {
	if pw, ok := os.LookupEnv("UBAGENT_ASKPASS_PW"); ok {
		fmt.Println(pw)
		return true
	}
	return false
}

// sshCmd runs ssh or scp: key login first, then the cached password via SSH_ASKPASS.
// It returns ErrPasswordRequired when key login is refused and no password is known.
func sshCmd(target, tool string, args []string, stdin string) (string, error) {
	base := []string{"-o", "StrictHostKeyChecking=accept-new", "-o", "ConnectTimeout=8"}
	run := func(extra []string, env []string, in string) (string, error) {
		c := exec.Command(tool, append(append(append([]string{}, base...), extra...), args...)...)
		c.Env = append(os.Environ(), env...)
		if in != "" {
			c.Stdin = strings.NewReader(in)
		}
		b, err := c.CombinedOutput()
		return string(b), err
	}
	pw := getPassword(target)
	if pw != "" {
		// stdin carries the password for sudo -S in the remote script
		exe, _ := os.Executable()
		o, err := run([]string{"-o", "PreferredAuthentications=password,keyboard-interactive,publickey", "-o", "NumberOfPasswordPrompts=1"},
			[]string{"SSH_ASKPASS=" + exe, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "UBAGENT_ASKPASS_PW=" + pw}, pw+"\n"+stdin)
		if err != nil && strings.Contains(o, "Permission denied") {
			SetPassword(target, "")
			return o, ErrPasswordRequired
		}
		return o, err
	}
	o, err := run([]string{"-o", "BatchMode=yes"}, nil, stdin)
	if err != nil && strings.Contains(o, "Permission denied") {
		return o, ErrPasswordRequired
	}
	return o, err
}
