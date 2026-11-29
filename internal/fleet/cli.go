package fleet

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jerredb/universalbootagent/internal/command"
)

// Command implements `ubagent fleet scan|list|add|remove|deploy`.
func Command() command.Command {
	return command.Command{Name: "fleet", Short: "Manage other hosts: fleet scan [cidr] | adopt <host>... | takeover [cidr] [--apply] | export | retire | list | add <host[:port]> [--key K] | remove <id> | deploy <host> --user U [--apply]", Run: run}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: fleet scan [cidr] | list | add <host> | remove <id> | deploy <host> --user U [--apply]")
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet("fleet "+cmd, flag.ContinueOnError)
	user := fs.String("user", "", "SSH user")
	key := fs.String("key", "", "fleet key of an existing agent")
	port := fs.String("port", DefaultPort, "agent port to scan")
	apply := fs.Bool("apply", false, "perform the deployment")
	// flags may follow the positional argument
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
	switch cmd {
	case "scan":
		cidr := ""
		if len(pos) > 1 {
			return fmt.Errorf("usage: fleet scan [cidr]")
		} else if len(pos) == 1 {
			cidr = pos[0]
		}
		fnd, err := Scan(cidr, *port)
		if err != nil {
			return err
		}
		for _, f := range fnd {
			state := "ssh only"
			if f.Agent {
				state = fmt.Sprintf("agent %s on %s/%s (%s)", f.Hello.Version, f.Hello.OS, f.Hello.Arch, f.Hello.Name)
			}
			fmt.Fprintf(out, "%-15s %s\n", f.IP, state)
		}
		fmt.Fprintf(out, "%d host(s) found\n", len(fnd))
	case "adopt":
		if len(pos) == 0 {
			return fmt.Errorf("usage: fleet adopt <host[:port]>...")
		}
		for _, r := range Adopt(pos) {
			if r.OK {
				fmt.Fprintf(out, "%s adopted\n", r.Addr)
			} else {
				fmt.Fprintf(out, "%s FAILED: %s\n", r.Addr, r.Error)
			}
		}
	case "export":
		hs, err := Hosts()
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(hs)
	case "retire":
		return Retire(out)
	case "takeover":
		cidr := ""
		if len(pos) == 1 {
			cidr = pos[0]
		}
		return Takeover(cidr, *port, *apply, out)
	case "list":
		hs, err := Refresh(nil)
		if err != nil {
			return err
		}
		for _, h := range hs {
			fmt.Fprintf(out, "%-22s %-12s %-10s %s\n", h.Addr, h.Status, h.Version, h.Name)
		}
	case "add":
		if len(pos) != 1 {
			return fmt.Errorf("usage: fleet add <host[:port]> [--key K] [--user U]")
		}
		h, err := Upsert(Host{Addr: pos[0], Key: *key, SSHUser: *user})
		if err == nil {
			fmt.Fprintln(out, "added", h.ID)
		}
		return err
	case "remove":
		if len(pos) != 1 {
			return fmt.Errorf("usage: fleet remove <id>")
		}
		return Remove(pos[0])
	case "deploy":
		if len(pos) != 1 || *user == "" {
			return fmt.Errorf("usage: fleet deploy <host[:port]> --user <ssh user> [--apply]")
		}
		if pw := os.Getenv("UBAGENT_SSH_PASSWORD"); pw != "" {
			SetPassword(*user+"@"+hostOnly(pos[0]), pw)
		}
		EnsureSecretsFile()
		p, err := PlanDeploy(pos[0], *user)
		if err != nil {
			return err
		}
		p.Describe(out)
		if !*apply {
			fmt.Fprintln(out, "\n(dry run; add --apply to deploy)")
			return nil
		}
		return p.ExecuteUnprivileged(out)
	default:
		return fmt.Errorf("unknown fleet command %q", cmd)
	}
	return nil
}
