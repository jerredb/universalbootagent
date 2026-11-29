package fleet

import (
	"errors"
	"fmt"
	"log"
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

// SecretsPath is the root-only file holding the SSH passwords (see loadSecrets).
func SecretsPath() string {
	if p := os.Getenv("UBAGENT_SEC"); p != "" {
		return p
	}
	return "/root/ubagent.sec"
}

const secTemplate = `# ubagent SSH credentials - keep this file chmod 600, owned by root.
# Tried in order when key login fails: root with root-pw, then user with user-pw
# (the remote steps then run through sudo using user-pw).
root-pw=
user=
user-pw=
`

// EnsureSecretsFile creates an empty template if the file does not exist (needs root).
func EnsureSecretsFile() {
	if _, err := os.Stat(SecretsPath()); os.IsNotExist(err) {
		_ = os.WriteFile(SecretsPath(), []byte(secTemplate), 0o600)
	}
}

type secrets struct{ rootPw, user, userPw, note string }

func loadSecrets() secrets {
	var sc secrets
	fi, err := os.Stat(SecretsPath())
	if err != nil {
		sc.note = fmt.Sprintf("%s unreadable by this process (uid %d): %v", SecretsPath(), os.Geteuid(), err)
		return sc
	}
	if fi.Mode().Perm()&0o077 != 0 {
		sc.note = SecretsPath() + " ignored: permissions must be 600 (chmod 600)"
		return sc
	}
	b, _ := os.ReadFile(SecretsPath())
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "root-pw":
			sc.rootPw = v
		case "user":
			sc.user = strings.TrimSpace(v)
		case "user-pw":
			sc.userPw = v
		}
	}
	return sc
}

// sshCmd runs ssh or scp against user@host: key login first, then passwords
// (typed, then ubagent.sec: root, then the sudo user) via SSH_ASKPASS.
// It returns ErrPasswordRequired when nothing works.
func sshCmd(target, tool string, args []string, stdin string) (string, error) {
	base := []string{"-o", "StrictHostKeyChecking=accept-new", "-o", "ConnectTimeout=8"}
	host := target[strings.Index(target, "@")+1:]
	run := func(tgt string, extra []string, env []string, in string) (string, error) {
		a := make([]string, len(args))
		for i, x := range args {
			if strings.HasPrefix(x, target) {
				x = tgt + strings.TrimPrefix(x, target)
			}
			a[i] = x
		}
		c := exec.Command(tool, append(append(append([]string{}, base...), extra...), a...)...)
		c.Env = append(os.Environ(), env...)
		if in != "" {
			c.Stdin = strings.NewReader(in)
		}
		b, err := c.CombinedOutput()
		return string(b), err
	}
	o, err := run(target, []string{"-o", "BatchMode=yes"}, nil, stdin)
	if err == nil || !strings.Contains(o, "Permission denied") {
		return o, err
	}

	type cand struct{ tgt, pw string }
	var cands []cand
	add := func(tgt, pw string) {
		if pw == "" {
			return
		}
		for _, c := range cands {
			if c.tgt == tgt && c.pw == pw {
				return
			}
		}
		cands = append(cands, cand{tgt, pw})
	}
	add(target, getPassword(target))
	sc := loadSecrets()
	add("root@"+host, sc.rootPw)
	if sc.user != "" {
		add(sc.user+"@"+host, sc.userPw)
	}
	exe, _ := os.Executable()
	var tried []string
	if sc.note != "" {
		tried = append(tried, sc.note)
	} else if sc.rootPw == "" && sc.user == "" {
		tried = append(tried, SecretsPath()+" has no root-pw or user set")
	} else if sc.user != "" && sc.userPw == "" {
		tried = append(tried, "user "+sc.user+" has no user-pw")
	}
	for _, c := range cands {
		tried = append(tried, c.tgt)
		// stdin's first line is the password for sudo -S in the remote script
		o, err = run(c.tgt, []string{"-o", "PreferredAuthentications=password,keyboard-interactive", "-o", "NumberOfPasswordPrompts=1"},
			[]string{"SSH_ASKPASS=" + exe, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "UBAGENT_ASKPASS_PW=" + c.pw}, c.pw+"\n"+stdin)
		if err == nil {
			installKey(c.tgt, c.pw, exe)
			return o, nil
		}
		if !strings.Contains(o, "Permission denied") {
			return o, err
		}
		dropPassword(c.tgt, c.pw)
	}
	log.Printf("ssh %s: key login failed; password logins tried: %s", target, strings.Join(tried, "; "))
	return o, fmt.Errorf("%w - key login failed; also tried: %s", ErrPasswordRequired, strings.Join(tried, "; "))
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
