package main

import (
	"fmt"
	"os"

	"github.com/jerredb/universalbootagent/internal/boot"
	"github.com/jerredb/universalbootagent/internal/command"
	"github.com/jerredb/universalbootagent/internal/disk"
)

func main() {
	r := command.NewRegistry()
	r.Register(command.Command{Name: "disks", Short: "List disks and partitions (--json for JSON)", Run: disk.Run})
	r.Register(command.Command{Name: "boot", Short: "Show firmware mode, Secure Boot and boot entries", Run: boot.Run})
	if err := r.Dispatch(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
