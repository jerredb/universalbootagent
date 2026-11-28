package fleet

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// The last password entered for a user is reused for every other host (key "user@*").
func userKey(target string) string {
	if i := strings.Index(target, "@"); i >= 0 {
		return target[:i+1] + "*"
	}
	return "*"
}

func SetPassword(target, pw string) {
	pwMu.Lock()
	defer pwMu.Unlock()
	pwCache[target] = pw
	if pw != "" {
		pwCache[userKey(target)] = pw
	}
}

func getPassword(target string) string {
	pwMu.Lock()
	defer pwMu.Unlock()
	if pw := pwCache[target]; pw != "" {
		return pw
	}
	return pwCache[userKey(target)]
}

// dropPassword forgets a rejected password for the host and, if shared, for the user.
func dropPassword(target, pw string) {
	pwMu.Lock()
	defer pwMu.Unlock()
	delete(pwCache, target)
	if pwCache[userKey(target)] == pw {
		delete(pwCache, userKey(target))
	}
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
			dropPassword(target, pw)
			return o, ErrPasswordRequired
		}
		if err == nil {
			installKey(target, pw, exe)
		}
		return o, err
	}
	o, err := run([]string{"-o", "BatchMode=yes"}, nil, stdin)
	if err != nil && strings.Contains(o, "Permission denied") {
		return o, ErrPasswordRequired
	}
	return o, err
}

var keyTried sync.Map

// installKey makes the next login passwordless: it uses (or creates) a local
// ed25519 key and copies it to the target with ssh-copy-id. Failures are non-fatal.
func installKey(target, pw, exe string) {
	if _, done := keyTried.LoadOrStore(target, true); done {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	var pub string
	for _, n := range []string{"id_ed25519", "id_rsa", "id_ecdsa"} {
		if _, err := os.Stat(filepath.Join(home, ".ssh", n+".pub")); err == nil {
			pub = filepath.Join(home, ".ssh", n+".pub")
			break
		}
	}
	if pub == "" {
		key := filepath.Join(home, ".ssh", "id_ed25519")
		_ = os.MkdirAll(filepath.Dir(key), 0o700)
		if exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "ubagent", "-f", key).Run() != nil {
			return
		}
		pub = key + ".pub"
	}
	c := exec.Command("ssh-copy-id", "-i", pub, "-o", "StrictHostKeyChecking=accept-new", "-o", "PreferredAuthentications=password,keyboard-interactive", target)
	c.Env = append(os.Environ(), "SSH_ASKPASS="+exe, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "UBAGENT_ASKPASS_PW="+pw)
	c.Stdin = nil
	_ = c.Run()
}
