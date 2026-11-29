package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const mountRoot = "/run/ubagent/mnt"

var (
	mHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.\-]*[A-Za-z0-9])?$|^[0-9A-Fa-f:]+$`)
	mPathRe = regexp.MustCompile(`^[A-Za-z0-9._ \-/]*$`)
	mUserRe = regexp.MustCompile(`^[A-Za-z0-9._\-\\@]{0,64}$`)
)

// netMountHandler mounts an SMB, NFS or SSH (sshfs) location read-only under /run/ubagent/mnt
// so the file picker can browse it. On Windows, UNC paths (\\host\share) work directly.
func netMountHandler(w http.ResponseWriter, r *http.Request) {
	var b struct{ Kind, Host, Path, User, Password string }
	if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&b) != nil {
		writeErr(w, 400, fmt.Errorf("bad request"))
		return
	}
	if runtime.GOOS == "windows" {
		writeErr(w, 400, fmt.Errorf(`on Windows type a UNC path such as \\host\share in the path box`))
		return
	}
	if os.Geteuid() != 0 {
		writeErr(w, 403, fmt.Errorf("mounting needs root"))
		return
	}
	b.Path = strings.TrimSpace(b.Path)
	if !mHostRe.MatchString(b.Host) || !mPathRe.MatchString(b.Path) || strings.Contains(b.Path, "..") || !mUserRe.MatchString(b.User) || strings.ContainsAny(b.Password, "\r\n\x00") {
		writeErr(w, 400, fmt.Errorf("invalid host, path or user"))
		return
	}
	p := strings.Trim(b.Path, "/")
	name := strings.NewReplacer("/", "_", " ", "_").Replace(b.Kind + "-" + b.Host + "-" + p)
	mp := filepath.Join(mountRoot, name)
	if err := os.MkdirAll(mp, 0o755); err != nil {
		writeErr(w, 500, err)
		return
	}
	if exec.Command("mountpoint", "-q", mp).Run() == nil {
		writeJSON(w, 200, map[string]string{"path": mp})
		return
	}
	var cmd *exec.Cmd
	switch b.Kind {
	case "smb":
		opts := "ro,iocharset=utf8"
		if b.User == "" {
			opts += ",guest"
		} else {
			f, err := os.CreateTemp("", "ubcred")
			if err != nil {
				writeErr(w, 500, err)
				return
			}
			defer os.Remove(f.Name())
			dom := ""
			user := b.User
			if i := strings.IndexAny(user, `\`); i > 0 {
				dom, user = user[:i], user[i+1:]
			}
			fmt.Fprintf(f, "username=%s\npassword=%s\n", user, b.Password)
			if dom != "" {
				fmt.Fprintf(f, "domain=%s\n", dom)
			}
			f.Close()
			opts += ",credentials=" + f.Name()
		}
		cmd = exec.Command("mount", "-t", "cifs", "//"+b.Host+"/"+p, mp, "-o", opts)
	case "nfs":
		cmd = exec.Command("mount", "-t", "nfs", "-o", "ro,soft,timeo=50", b.Host+":/"+p, mp)
	case "ssh":
		user := b.User
		if user != "" {
			user += "@"
		}
		args := []string{user + b.Host + ":/" + p, mp, "-o", "ro,allow_other,StrictHostKeyChecking=accept-new,ConnectTimeout=8"}
		if b.Password != "" {
			args = append(args, "-o", "password_stdin")
			cmd = exec.Command("sshfs", args...)
			cmd.Stdin = strings.NewReader(b.Password + "\n")
		} else {
			args = append(args, "-o", "BatchMode=yes")
			cmd = exec.Command("sshfs", args...)
		}
	default:
		writeErr(w, 400, fmt.Errorf("kind must be smb, nfs or ssh"))
		return
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		os.Remove(mp)
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		if ee, ok := err.(*exec.Error); ok {
			msg = ee.Name + " is not installed (smb: cifs-utils, nfs: nfs-common, ssh: sshfs)"
		}
		writeErr(w, 502, fmt.Errorf("%s", msg))
		return
	}
	writeJSON(w, 200, map[string]string{"path": mp})
}
