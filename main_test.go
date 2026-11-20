package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/daemon"
)

func writeConfig(t *testing.T, endpoint string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "server:\n  tcp_listen_addr: \"127.0.0.1:0\"\n  mcp_http_addr: \"127.0.0.1:0\"\n  mcp_endpoint: \"" + endpoint + "\"\n" +
		"json_mapping:\n  message: [\"text\"]\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// launch runs the daemon as main does and returns it once it is serving.
func launch(t *testing.T, args []string, env map[string]string) *daemon.Daemon {
	t.Helper()
	stop := make(chan os.Signal, 1)
	started := make(chan *daemon.Daemon, 1)
	exit := make(chan int, 1)
	var stderr bytes.Buffer
	go func() {
		exit <- run(args, func(k string) string { return env[k] }, &stderr, stop, started)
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
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "wait_for_log",
		Arguments: map[string]any{"project_id": "p", "pattern": "configured", "timeout_seconds": 10}})
	for i := 0; err == nil && res.IsError && i < 100; i++ { // the project appears with its first log
		time.Sleep(20 * time.Millisecond)
		res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "wait_for_log",
			Arguments: map[string]any{"project_id": "p", "pattern": "configured", "timeout_seconds": 10}})
	}
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "matched run r1") || !strings.Contains(text, "  from the configured key") {
		t.Errorf("wait_for_log = %q", text)
	}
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
	os.WriteFile(path, []byte("server:\n  tcp_listen_addr: \"0.0.0.0:0\"\n"), 0o600)
	var stderr bytes.Buffer
	if code := run([]string{"--config", path}, func(string) string { return "" }, &stderr, nil, nil); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "not a loopback address") {
		t.Errorf("stderr = %q", stderr.String())
	}
}
