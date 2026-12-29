package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/daemon"
)

// usageLogKey is the usage_log section of a test's configuration file:
// the default path is in the user's state directory, and a test never
// writes there.
func usageLogKey(dir string) string {
	return "usage_log:\n  path: \"" + filepath.Join(dir, "usage.jsonl") + "\"\n"
}

func writeConfig(t *testing.T, endpoint string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "server:\n  tcp_listen_addr: \"127.0.0.1:0\"\n  mcp_http_addr: \"127.0.0.1:0\"\n  mcp_endpoint: \"" + endpoint + "\"\n" +
		usageLogKey(dir) +
		"json_mapping:\n  message: [\"text\"]\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// launch runs `logcreel start` with args as main does and returns the
// daemon once it is serving.
func launch(t *testing.T, args []string, env map[string]string) *daemon.Daemon {
	t.Helper()
	stop := make(chan os.Signal, 1)
	started := make(chan *daemon.Daemon, 1)
	exit := make(chan int, 1)
	var stderr bytes.Buffer
	go func() {
		exit <- run(append([]string{"start"}, args...), func(k string) string { return env[k] }, io.Discard, &stderr, stop, started)
	}()
	t.Cleanup(func() {
		stop <- os.Interrupt
		select {
		case code := <-exit:
			if code != 0 {
				t.Errorf("exit code %d: %s", code, stderr.String())
			}
		case <-time.After(10 * time.Second):
			t.Error("the daemon did not stop")
		}
	})
	select {
	case d := <-started:
		return d
	case code := <-exit:
		exit <- code
		t.Fatalf("exit code %d: %s", code, stderr.String())
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon did not start")
	}
	return nil
}

// roundTrip sends one line over TCP and reads it back over MCP, using the
// "text" message key that only the test's configuration file maps.
func roundTrip(t *testing.T, d *daemon.Daemon) {
	t.Helper()
	c, err := net.Dial("tcp", d.TCPAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte(`{"logcreel.project":"p","text":"from the configured key"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: d.MCPURL()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if text := trapped(t, cs, "configured"); !strings.Contains(text, "caught in r1: #1 ") || !strings.Contains(text, "  from the configured key") {
		t.Errorf("set_log_trap = %q", text)
	}
}

// trapped sets a trap for pattern in project p and returns its trap line
// once it has caught. Setting the same trap again returns the trap
// already held, so the call is repeated until the line has arrived; no
// call waits.
func trapped(t *testing.T, cs *mcp.ClientSession, pattern string) string {
	t.Helper()
	var text string
	for i := 0; i < 500; i++ {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "set_log_trap",
			Arguments: map[string]any{"project_id": "p", "pattern": pattern}})
		if err != nil {
			t.Fatal(err)
		}
		text = res.Content[0].(*mcp.TextContent).Text
		if res.IsError || strings.Contains(text, " caught in ") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return text
}

// §3: --config names the configuration file.
func TestConfigFlag(t *testing.T) {
	d := launch(t, []string{"--config", writeConfig(t, "/from-flag")}, nil)
	if !strings.HasSuffix(d.MCPURL(), "/from-flag") {
		t.Errorf("MCP URL %q does not use the file's endpoint", d.MCPURL())
	}
	roundTrip(t, d)
}

// §3: LOGCREEL_CONFIG names the configuration file.
func TestConfigEnvironment(t *testing.T) {
	d := launch(t, nil, map[string]string{"LOGCREEL_CONFIG": writeConfig(t, "/from-env")})
	if !strings.HasSuffix(d.MCPURL(), "/from-env") {
		t.Errorf("MCP URL %q does not use the file's endpoint", d.MCPURL())
	}
	roundTrip(t, d)
}

// §3: --config wins over LOGCREEL_CONFIG.
func TestConfigFlagOverEnvironment(t *testing.T) {
	d := launch(t, []string{"-config=" + writeConfig(t, "/from-flag")},
		map[string]string{"LOGCREEL_CONFIG": writeConfig(t, "/from-env")})
	if !strings.HasSuffix(d.MCPURL(), "/from-flag") {
		t.Errorf("MCP URL %q", d.MCPURL())
	}
}

// §2: both listeners bind to loopback only.
func TestListenersBindLoopback(t *testing.T) {
	d := launch(t, []string{"--config", writeConfig(t, "/mcp")}, nil)
	for _, addr := range []string{d.TCPAddr(), strings.TrimSuffix(strings.TrimPrefix(d.MCPURL(), "http://"), "/mcp")} {
		host, _, err := net.SplitHostPort(addr)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			t.Errorf("listener %q is not on loopback", addr)
		}
	}
}

func TestBadConfigurationExits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(path, []byte("server:\n  mcp_endpoint: \"mcp\"\n"), 0o600)
	var stderr bytes.Buffer
	if code := run([]string{"start", "--config", path}, func(string) string { return "" }, io.Discard, &stderr, nil, nil); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "must begin with /") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

// startWith runs the daemon as main does on the two listen addresses
// given and returns it with what it had written on standard error once
// it was serving.
func startWith(t *testing.T, tcpAddr, mcpAddr string) (*daemon.Daemon, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "server:\n  tcp_listen_addr: \"" + tcpAddr + "\"\n  mcp_http_addr: \"" + mcpAddr + "\"\n" + usageLogKey(dir)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan os.Signal, 1)
	started := make(chan *daemon.Daemon, 1)
	exit := make(chan int, 1)
	var stderr bytes.Buffer
	go func() {
		exit <- run([]string{"start", "--config", path}, func(string) string { return "" }, io.Discard, &stderr, stop, started)
	}()
	select {
	case d := <-started:
		// run writes nothing more until it is stopped.
		written := stderr.String()
		t.Cleanup(func() {
			stop <- os.Interrupt
			select {
			case code := <-exit:
				if code != 0 {
					t.Errorf("exit code %d", code)
				}
			case <-time.After(10 * time.Second):
				t.Error("the daemon did not stop")
			}
		})
		return d, written
	case code := <-exit:
		t.Fatalf("exit code %d: %s", code, stderr.String())
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon did not start")
	}
	return nil, ""
}

// §2: a listen address that is not loopback is not refused. The daemon
// starts on it and warns once on standard error, for that address only,
// that there is no authentication and no encryption.
func TestNonLoopbackAddressStartsWithOneWarning(t *testing.T) {
	d, stderr := startWith(t, "0.0.0.0:0", "127.0.0.1:0")
	var warnings []string
	for _, l := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if strings.Contains(l, "warning") {
			warnings = append(warnings, l)
		}
	}
	if len(warnings) != 1 {
		t.Fatalf("%d warnings, want 1:\n%s", len(warnings), stderr)
	}
	for _, want := range []string{`server.tcp_listen_addr "0.0.0.0:0"`, "not a loopback address", "no authentication", "no encryption"} {
		if !strings.Contains(warnings[0], want) {
			t.Errorf("warning %q lacks %q", warnings[0], want)
		}
	}
	if strings.Contains(stderr, "mcp_http_addr") {
		t.Errorf("the loopback address is warned about:\n%s", stderr)
	}

	// It is listening on the unspecified address: a log sent to the
	// machine's loopback address arrives and is read back over MCP.
	host, p, err := net.SplitHostPort(d.TCPAddr())
	if err != nil {
		t.Fatal(err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsUnspecified() {
		t.Errorf("the receiver is bound to %q, want the unspecified address", d.TCPAddr())
	}
	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", p))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte(`{"logcreel.project":"p","message":"over the unspecified address"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: d.MCPURL()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if text := trapped(t, cs, "unspecified"); !strings.Contains(text, "caught in r1: #1 ") {
		t.Errorf("set_log_trap = %q", text)
	}
}

// §2: both addresses not loopback: one warning each.
func TestEachNonLoopbackAddressIsWarnedAbout(t *testing.T) {
	_, stderr := startWith(t, "0.0.0.0:0", "0.0.0.0:0")
	if n := strings.Count(stderr, "warning"); n != 2 ||
		!strings.Contains(stderr, `server.tcp_listen_addr "0.0.0.0:0"`) || !strings.Contains(stderr, `server.mcp_http_addr "0.0.0.0:0"`) {
		t.Errorf("%d warnings, want one for each address:\n%s", n, stderr)
	}
}

// §2: loopback addresses give no warning.
func TestLoopbackAddressGivesNoWarning(t *testing.T) {
	for _, addrs := range [][2]string{{"127.0.0.1:0", "127.0.0.1:0"}, {"localhost:0", "localhost:0"}} {
		_, stderr := startWith(t, addrs[0], addrs[1])
		if strings.Contains(stderr, "warning") || strings.Count(strings.TrimSpace(stderr), "\n") != 0 {
			t.Errorf("%v: standard error:\n%s", addrs, stderr)
		}
	}
}
