//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// daemonEnv is a built binary and a configuration of the test's own:
// both listeners on 127.0.0.1:0 (or the TCP address given), the usage
// log, the pid file and the log file in the test's directory. Nothing
// of it is the operator's daemon's.
type daemonEnv struct {
	t       *testing.T
	bin     string
	dir     string
	cfg     string
	pidFile string
	logFile string
}

func newDaemonEnv(t *testing.T, bin, tcpAddr string) *daemonEnv {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &daemonEnv{t: t, bin: bin, dir: dir,
		cfg:     filepath.Join(dir, "config.yaml"),
		pidFile: filepath.Join(dir, "state", "logcreel.pid"),
		logFile: filepath.Join(dir, "state", "logcreel.log"),
	}
	writeFile(t, e.cfg, "server:\n  tcp_listen_addr: \""+tcpAddr+"\"\n  mcp_http_addr: \"127.0.0.1:0\"\n"+
		usageLogKey(dir)+
		"daemon:\n  pid_file: \""+e.pidFile+"\"\n  log_file: \""+e.logFile+"\"\n")
	// Whatever a test leaves, the daemon its pid file names is ended.
	t.Cleanup(func() {
		if rec, ok, _ := readPidFile(e.pidFile); ok && rec.pid > 0 && rec.pid != os.Getpid() && processExists(rec.pid) && running(rec) {
			syscall.Kill(rec.pid, syscall.SIGTERM)
			e.gone(rec.pid)
		}
	})
	return e
}

// run runs logcreel with args and the test's --config.
func (e *daemonEnv) run(args ...string) (stdout, stderr string, code int) {
	e.t.Helper()
	return runBinary(e.t, e.bin, append(args, "--config", e.cfg)...)
}

// record reads the pid file, which must exist.
func (e *daemonEnv) record() pidRecord {
	e.t.Helper()
	data, err := os.ReadFile(e.pidFile)
	if err != nil {
		e.t.Fatal(err)
	}
	f := strings.Fields(string(data))
	if len(f) != 3 || strings.Count(string(data), "\n") != 1 || !strings.HasSuffix(string(data), "\n") {
		e.t.Fatalf("pid file %q is not one line <pid> <MCP URL> <TCP address>", data)
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil {
		e.t.Fatalf("pid file %q: %v", data, err)
	}
	return pidRecord{pid: pid, mcpURL: f[1], tcp: f[2]}
}

// gone waits until no process has pid.
func (e *daemonEnv) gone(pid int) bool {
	for i := 0; i < 200; i++ {
		if !processExists(pid) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func (e *daemonEnv) noPidFile() {
	e.t.Helper()
	if _, err := os.Stat(e.pidFile); !errors.Is(err, os.ErrNotExist) {
		e.t.Errorf("the pid file is there: %v", err)
	}
}

// processesWithConfig lists the processes whose command line names the
// test's configuration file.
func (e *daemonEnv) processesWithConfig() []string {
	e.t.Helper()
	out, err := exec.Command("ps", "-ax", "-o", "pid=,command=").Output()
	if err != nil {
		e.t.Fatal(err)
	}
	var found []string
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, e.cfg) {
			found = append(found, strings.TrimSpace(l))
		}
	}
	return found
}

// startDaemon runs start --daemon, which must exit 0 with the startup
// line, and returns the pid file's record.
func (e *daemonEnv) startDaemon() pidRecord {
	e.t.Helper()
	stdout, stderr, code := e.run("start", "--daemon")
	if code != 0 || stdout != "" {
		e.t.Fatalf("start --daemon: exit code %d\nstdout %q\nstderr %q", code, stdout, stderr)
	}
	tcp, mcpURL, ok := startupAddrs(stderr)
	if !ok || !strings.HasPrefix(stderr, "logcreel: config "+e.cfg+"; receiving logs on ") || strings.Count(stderr, "\n") != 1 {
		e.t.Fatalf("start --daemon: stderr %q is not the startup line", stderr)
	}
	rec := e.record()
	if rec.tcp != tcp || rec.mcpURL != mcpURL {
		e.t.Errorf("pid file %+v, startup line %q", rec, stderr)
	}
	for _, a := range []string{rec.tcp, strings.TrimSuffix(strings.TrimPrefix(rec.mcpURL, "http://"), "/mcp")} {
		if _, port, err := net.SplitHostPort(a); err != nil || port == "0" {
			e.t.Errorf("pid file address %q is not the address bound", a)
		}
	}
	return rec
}

// roundTripAt sends a line to tcp and reads it back through mcpURL.
func roundTripAt(t *testing.T, tcp, mcpURL, message string) {
	t.Helper()
	c, err := net.Dial("tcp", tcp)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := fmt.Fprintf(c, `{"logcreel.project":"p","message":%q}`+"\n", message); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: mcpURL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if text := trapped(t, cs, message); !strings.Contains(text, " caught in r1: ") || !strings.Contains(text, message) {
		t.Errorf("set_log_trap = %q", text)
	}
}

// §14.1: start --daemon returns 0 with the startup line once the daemon
// listens; the pid file holds its pid and the addresses bound; the
// daemon goes on after the parent has exited and serves; a second start
// is refused; stop ends it and removes the pid file; a second stop finds
// none.
func TestStartDaemonAndStop(t *testing.T) {
	e := newDaemonEnv(t, buildBinary(t, t.TempDir(), ""), "127.0.0.1:0")
	rec := e.startDaemon() // runBinary has waited for the parent to exit
	if !processExists(rec.pid) {
		t.Fatalf("pid %d of the pid file does not exist", rec.pid)
	}
	roundTripAt(t, rec.tcp, rec.mcpURL, "held by the detached daemon")
	if log, err := os.ReadFile(e.logFile); err != nil || !strings.Contains(string(log), "receiving logs on "+rec.tcp) {
		t.Errorf("log file %q: %v", log, err)
	}

	stdout, stderr, code := e.run("start", "--daemon")
	if want := fmt.Sprintf("logcreel: already running (pid %d, MCP at %s)\n", rec.pid, rec.mcpURL); code != 1 || stdout != "" || stderr != want {
		t.Errorf("second start --daemon: exit code %d\nstdout %q\nstderr %q\nwant %q", code, stdout, stderr, want)
	}
	if again := e.record(); again != rec || !running(rec) {
		t.Errorf("after the refused start: pid file %+v (was %+v), running %v", again, rec, running(rec))
	}

	stdout, stderr, code = e.run("stop")
	if want := fmt.Sprintf("logcreel: stopped (pid %d)\n", rec.pid); code != 0 || stdout != "" || stderr != want {
		t.Errorf("stop: exit code %d\nstdout %q\nstderr %q", code, stdout, stderr)
	}
	if !e.gone(rec.pid) {
		t.Errorf("pid %d still exists after stop", rec.pid)
	}
	e.noPidFile()

	stdout, stderr, code = e.run("stop")
	if want := "logcreel: no daemon started with --daemon (no pid file at " + e.pidFile + ")\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("second stop: exit code %d\nstdout %q\nstderr %q", code, stdout, stderr)
	}
}

// closedURL is an MCP URL on a port nothing listens on.
func closedURL(t *testing.T) (url, tcp string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return "http://" + addr + "/mcp", addr
}

// deadPid is the pid of a process that has exited.
func deadPid(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if processExists(cmd.Process.Pid) {
		t.Skipf("pid %d was taken again", cmd.Process.Pid)
	}
	return cmd.Process.Pid
}

// §14.1: a pid file whose pid does not exist, and one whose pid exists
// but is not LogCreel (the test's own process, whose MCP URL does not
// answer), are stale: stop reports and removes it, exit 1, and signals
// nothing; start --daemon replaces it and starts.
func TestStalePidFile(t *testing.T) {
	bin := buildBinary(t, t.TempDir(), "")
	for name, pid := range map[string]int{"no such process": deadPid(t), "not LogCreel": os.Getpid()} {
		e := newDaemonEnv(t, bin, "127.0.0.1:0")
		url, tcp := closedURL(t)
		stale := fmt.Sprintf("%d %s %s\n", pid, url, tcp)

		writeFile(t, e.pidFile, stale)
		stdout, stderr, code := e.run("stop")
		if want := "logcreel: not running (stale pid file " + e.pidFile + " removed)\n"; code != 1 || stdout != "" || stderr != want {
			t.Errorf("%s: stop: exit code %d\nstdout %q\nstderr %q", name, code, stdout, stderr)
		}
		e.noPidFile()
		// The test process was not signalled: it is still here to look.

		writeFile(t, e.pidFile, stale)
		rec := e.startDaemon()
		if rec.pid == pid {
			t.Errorf("%s: the pid file still names pid %d", name, pid)
		}
		roundTripAt(t, rec.tcp, rec.mcpURL, "after a stale pid file")
		if _, stderr, code := e.run("stop"); code != 0 {
			t.Errorf("%s: stop: exit code %d, stderr %q", name, code, stderr)
		}
		e.gone(rec.pid)
	}
}

// §14.1: a child that cannot start (its TCP port is taken): start
// --daemon exits 1 with the message and the child's lines from the log
// file; no pid file and no process are left.
func TestStartDaemonChildCannotStart(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	e := newDaemonEnv(t, buildBinary(t, t.TempDir(), ""), taken.Addr().String())
	// Lines of an earlier daemon in the log file are not the child's.
	writeFile(t, e.logFile, "an earlier line\n")

	stdout, stderr, code := e.run("start", "--daemon")
	if code != 1 || stdout != "" {
		t.Errorf("start --daemon: exit code %d, stdout %q", code, stdout)
	}
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if lines[0] != "logcreel: the daemon did not start; its log: "+e.logFile {
		t.Errorf("first line %q", lines[0])
	}
	if len(lines) < 2 || len(lines) > 21 || !strings.Contains(stderr, taken.Addr().String()) || strings.Contains(stderr, "an earlier line") {
		t.Errorf("the child's lines are not what follows:\n%s", stderr)
	}
	e.noPidFile()
	if ps := e.processesWithConfig(); len(ps) != 0 {
		t.Errorf("processes left: %q", ps)
	}
}
