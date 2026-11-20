// Command logcreel receives Log4j2 logs over TCP and serves them to AI
// agents over MCP. `logcreel skill …` installs its skill set into an
// agent runtime instead.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/sopranoworks/logcreel/internal/config"
	"github.com/sopranoworks/logcreel/internal/daemon"
)

func main() {
	// `logcreel skill …` distributes the skill set (§13.1); anything
	// else runs the daemon.
	if len(os.Args) > 1 && os.Args[1] == "skill" {
		os.Exit(runSkill(os.Args[2:], os.Stdout, os.Stderr))
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	os.Exit(run(os.Args[1:], os.Getenv, os.Stderr, stop, nil))
}

// run starts the daemon and blocks until a value arrives on stop. If
// started is not nil it receives the running daemon.
func run(args []string, getenv func(string) string, stderr io.Writer, stop <-chan os.Signal, started chan<- *daemon.Daemon) int {
	fs := flag.NewFlagSet("logcreel", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configFlag := fs.String("config", "", "path of the configuration file (default ~/.config/logcreel/config.yaml, or $"+config.EnvVar+")")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "logcreel: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	path, err := config.Path(*configFlag, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	d, err := daemon.StartWith(cfg, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	fmt.Fprintf(stderr, "logcreel: config %s; receiving logs on %s; MCP at %s\n", path, d.TCPAddr(), d.MCPURL())
	if started != nil {
		started <- d
	}
	<-stop
	d.Close()
	return 0
}
