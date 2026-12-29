// Command logcreel receives Log4j2 logs over TCP and serves them to AI
// agents over MCP. Its commands are start, stop, version, skill and help
// (§14.1); `logcreel` alone prints the usage.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/sopranoworks/logcreel/internal/config"
	"github.com/sopranoworks/logcreel/internal/daemon"
	"github.com/sopranoworks/logcreel/internal/version"
)

// usage is what `logcreel help` prints (§14.1).
const usage = `usage:
  logcreel start [--config PATH] [--daemon]   run the daemon: in the foreground, or detached with --daemon
  logcreel stop  [--config PATH]              stop the daemon that start --daemon started
  logcreel version                            print the version
  logcreel skill …                            install LogCreel's skill into an agent runtime (logcreel skill for its subcommands)
  logcreel help | -h | --help                 print this usage
`

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr, nil, nil))
}

// run is the command line: args are the arguments after the program's
// name. For `start` in the foreground it blocks until a value arrives on
// stop (SIGINT or SIGTERM when stop is nil); if started is not nil it
// receives the running daemon.
func run(args []string, getenv func(string) string, stdout, stderr io.Writer, stop <-chan os.Signal, started chan<- *daemon.Daemon) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "version":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "logcreel: unexpected argument %q\n%s", args[1], usage)
			return 2
		}
		fmt.Fprintln(stdout, version.String())
		return 0
	case "skill":
		return runSkill(args[1:], stdout, stderr)
	case "start":
		return start(args[1:], getenv, stdout, stderr, stop, started)
	case "stop":
		return stopCommand(args[1:], getenv, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "logcreel: unknown command %q\n%s", args[0], usage)
		return 2
	}
}

// commandFlags parses the flags of start or stop. It returns the
// configuration flag's value, and an exit code when the command is not
// to go on.
func commandFlags(name string, args []string, withDaemon bool, stdout, stderr io.Writer) (configFlag string, detach bool, code int, ok bool) {
	fs := flag.NewFlagSet("logcreel "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	cf := fs.String("config", "", "path of the configuration file (default ~/.config/logcreel/config.yaml, or $"+config.EnvVar+")")
	var d *bool
	if withDaemon {
		d = fs.Bool("daemon", false, "run detached, with the pid file and log file of the daemon keys (Linux and macOS)")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return "", false, 0, false
		}
		fmt.Fprint(stderr, usage)
		return "", false, 2, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "logcreel: unexpected argument %q\n%s", fs.Arg(0), usage)
		return "", false, 2, false
	}
	if d != nil {
		detach = *d
	}
	return *cf, detach, 0, true
}

// loadConfig resolves the configuration path as §3 says and loads it.
func loadConfig(configFlag string, getenv func(string) string) (string, *config.Config, error) {
	path, err := config.Path(configFlag, getenv)
	if err != nil {
		return "", nil, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return "", nil, err
	}
	return path, cfg, nil
}

// start is `logcreel start`: the daemon in the foreground, or detached
// with --daemon (§14.1).
func start(args []string, getenv func(string) string, stdout, stderr io.Writer, stop <-chan os.Signal, started chan<- *daemon.Daemon) int {
	configFlag, detach, code, ok := commandFlags("start", args, true, stdout, stderr)
	if !ok {
		return code
	}
	if detach {
		return startDetached(configFlag, getenv, stderr)
	}
	path, cfg, err := loadConfig(configFlag, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	if stop == nil {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		stop = ch
	}
	d, err := daemon.StartWith(cfg, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	line := fmt.Sprintf("logcreel: config %s; receiving logs on %s; MCP at %s\n", path, d.TCPAddr(), d.MCPURL())
	fmt.Fprint(stderr, line)
	reportReady(getenv, line)
	if started != nil {
		started <- d
	}
	<-stop
	d.Close()
	return 0
}

// startupAddrs takes the TCP address and the MCP URL out of a startup
// line: "logcreel: config <path>; receiving logs on <tcp>; MCP at <url>".
// They are read from the end, since the path may hold anything.
func startupAddrs(line string) (tcp, mcpURL string, ok bool) {
	line = strings.TrimRight(line, "\n")
	i := strings.LastIndex(line, "; MCP at ")
	if i < 0 {
		return "", "", false
	}
	mcpURL = line[i+len("; MCP at "):]
	j := strings.LastIndex(line[:i], "; receiving logs on ")
	if j < 0 {
		return "", "", false
	}
	tcp = line[j+len("; receiving logs on ") : i]
	return tcp, mcpURL, tcp != "" && mcpURL != ""
}
