package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/jerredb/universalbootagent/internal/boot"
	"github.com/jerredb/universalbootagent/internal/bootchain"
	"github.com/jerredb/universalbootagent/internal/bootctl"
	"github.com/jerredb/universalbootagent/internal/command"
	"github.com/jerredb/universalbootagent/internal/config"
	"github.com/jerredb/universalbootagent/internal/disk"
	"github.com/jerredb/universalbootagent/internal/fleet"
	"github.com/jerredb/universalbootagent/internal/service"
	"github.com/jerredb/universalbootagent/internal/web"
)

func main() {
	if fleet.AskpassMain() {
		return
	}
	r := command.NewRegistry()
	r.Register(command.Command{Name: "disks", Short: "List disks and partitions (--json for JSON)", Run: disk.Run})
	r.Register(command.Command{Name: "boot", Short: "Show firmware mode, Secure Boot and boot entries", Run: boot.Run})
	r.Register(command.Command{Name: "chain", Short: "Show the full boot sequence: firmware order, loaders, GRUB/BCD entries", Run: bootchain.Run})
	r.Register(command.Command{Name: "serve", Short: "Run the web UI in the foreground (used by the service)", Run: serve})
	r.Register(command.Command{Name: "ui", Short: "Open the web UI while this client runs", Run: ui})
	r.Register(command.Command{Name: "prefs", Short: "View/change preferences (prefs set web.service true)", Run: config.Run(service.Apply)})
	for _, c := range bootctl.Commands() {
		r.Register(c)
	}
	r.Register(fleet.Command())
	r.Register(command.Command{Name: "service", Short: "Enable/disable the web UI background service", Run: service.Run})
	if err := r.Dispatch(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func loadConfig(args []string) (config.Config, error) {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	dir := fs.String("config-dir", "", "preference directory")
	addr := fs.String("addr", "", "override listen address")
	if err := fs.Parse(args); err != nil {
		return config.Config{}, err
	}
	if *dir != "" {
		os.Setenv("UBAGENT_CONFIG_DIR", *dir)
	}
	c, err := config.Load()
	if *addr != "" {
		c.WebAddr = *addr
	}
	return c, err
}

func serve(args []string, out io.Writer) error {
	c, err := loadConfig(args)
	if err != nil {
		return err
	}
	logf := func(f string, a ...any) { fmt.Fprintf(out, f, a...) }
	go bootctl.RunBootTasks(c, logf)
	return web.Serve(c, logf)
}

// ui is the interactive client: it serves the web UI for as long as it runs
// (unless the background service already does) and opens the browser.
func ui(args []string, out io.Writer) error {
	c, err := loadConfig(args)
	if err != nil {
		return err
	}
	if !c.WebEnabled {
		return fmt.Errorf("web UI disabled; enable with: ubagent prefs set web.enabled true")
	}
	if conn, err := net.DialTimeout("tcp", c.WebAddr, time.Second); err == nil {
		conn.Close()
		u := "http://" + web.BrowsableAddr(c.WebAddr) + "/"
		fmt.Fprintf(out, "Web UI already running at %s (background service?)\n", u)
		openBrowser(u)
		return nil
	}
	ln, h, url, err := web.Listen(c)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Web UI: %s  (Ctrl+C to quit)\n", url)
	openBrowser(url)
	return http.Serve(ln, h)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
