// Package command provides a tiny subcommand registry so new capabilities
// (analyse, fix, recover, create, ...) can be added by registering a Command.
package command

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

type Command struct {
	Name  string
	Short string
	Run   func(args []string, out io.Writer) error
}

type Registry struct {
	cmds map[string]Command
}

func NewRegistry() *Registry { return &Registry{cmds: map[string]Command{}} }

func (r *Registry) Register(c Command) { r.cmds[c.Name] = c }

// Dispatch runs the named command, or prints usage when none/unknown.
func (r *Registry) Dispatch(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		r.usage(out)
		return nil
	}
	c, ok := r.cmds[args[0]]
	if !ok {
		r.usage(out)
		return fmt.Errorf("unknown command %q", args[0])
	}
	return c.Run(args[1:], out)
}

func (r *Registry) usage(out io.Writer) {
	names := make([]string, 0, len(r.cmds))
	for n := range r.cmds {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("ubagent - universal boot agent\n\nUsage: ubagent <command> [flags]\n\nCommands:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "  %-10s %s\n", n, r.cmds[n].Short)
	}
	io.WriteString(out, b.String())
}
