package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// buildBinary builds logcreel into dir, with the version set as the
// packaging script sets it when version is not empty (§2, §14.5).
func buildBinary(t *testing.T, dir, version string) string {
	t.Helper()
	bin := filepath.Join(dir, "logcreel")
	args := []string{"build", "-o", bin}
	if version != "" {
		args = append(args, "-ldflags", "-X github.com/sopranoworks/logcreel/internal/version.value="+version)
	}
	if out, err := exec.Command("go", append(args, ".")...).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// runBinary runs the built binary to its end and returns what it wrote
// and its exit code.
func runBinary(t *testing.T, bin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		cmd.Process.Kill()
		<-done
		t.Fatalf("logcreel %s did not exit", strings.Join(args, " "))
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		code = exit.ExitCode()
	default:
		t.Fatal(err)
	}
	return out.String(), errOut.String(), code
}

// usageLines are the commands §14.1 lists, as the usage shows them.
var usageLines = []string{
	"logcreel start [--config PATH] [--daemon]",
	"logcreel stop  [--config PATH]",
	"logcreel version",
	"logcreel skill …",
	"logcreel help | -h | --help",
}

// §14.1: logcreel alone prints the usage on standard error and exits 2;
// help, -h and --help print it on standard output and exit 0; an
// unknown command exits 2 with its line and the usage. Nothing of these
// starts a daemon.
func TestUsageAndUnknownCommand(t *testing.T) {
	bin := buildBinary(t, t.TempDir(), "")

	stdout, stderr, code := runBinary(t, bin)
	if code != 2 || stdout != "" || stderr != usage {
		t.Errorf("logcreel: exit code %d\nstdout %q\nstderr %q", code, stdout, stderr)
	}
	for _, l := range usageLines {
		if !strings.Contains(usage, l) {
			t.Errorf("the usage lacks %q:\n%s", l, usage)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(usage), "\n")[1:] {
		// One line on what each command does, after the command.
		if f := strings.SplitN(strings.TrimSpace(line), "   ", 2); len(f) != 2 || strings.TrimSpace(f[1]) == "" {
			t.Errorf("usage line %q says nothing of what the command does", line)
		}
	}

	for _, arg := range []string{"help", "-h", "--help"} {
		stdout, stderr, code := runBinary(t, bin, arg)
		if code != 0 || stdout != usage || stderr != "" {
			t.Errorf("logcreel %s: exit code %d\nstdout %q\nstderr %q", arg, code, stdout, stderr)
		}
	}

	for _, args := range [][]string{{"frobnicate"}, {"run"}, {"--config", "x.yaml"}} {
		stdout, stderr, code := runBinary(t, bin, args...)
		want := `logcreel: unknown command "` + args[0] + `"` + "\n" + usage
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("logcreel %s: exit code %d\nstdout %q\nstderr %q", strings.Join(args, " "), code, stdout, stderr)
		}
	}

	// An unknown flag of start: the flag package's message and the usage.
	stdout, stderr, code = runBinary(t, bin, "start", "--no-such-flag")
	if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "flag provided but not defined: -no-such-flag\n") || !strings.HasSuffix(stderr, usage) {
		t.Errorf("logcreel start --no-such-flag: exit code %d\nstdout %q\nstderr %q", code, stdout, stderr)
	}
}

// foreground starts `logcreel start --config <cfg>` and returns its MCP
// URL once its startup line has come. The process is ended with SIGTERM
// at the end of the test and must exit 0.
func foreground(t *testing.T, bin, cfg string) (tcp, mcpURL string) {
	t.Helper()
	cmd := exec.Command(bin, "start", "--config", cfg)
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(errPipe)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
		done <- cmd.Wait()
	}()
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("logcreel start: %v", err)
			}
		case <-time.After(10 * time.Second):
			cmd.Process.Kill()
			t.Error("logcreel start did not exit on SIGTERM")
		}
	})
	timeout := time.After(10 * time.Second)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatal("logcreel start exited before its startup line")
			}
			if tcp, mcpURL, ok := startupAddrs(l); ok {
				go func() {
					for range lines {
					}
				}()
				return tcp, mcpURL
			}
		case <-timeout:
			t.Fatal("no startup line")
		}
	}
}

// serverVersion is the version the server reports in its initialize
// result.
func serverVersion(t *testing.T, mcpURL string) string {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: mcpURL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	return cs.InitializeResult().ServerInfo.Version
}

// §2, §14.1: logcreel version prints the version built in — devel for a
// plain build, the one the packaging script sets otherwise — and MCP
// clients are given the same in the initialize result.
func TestVersion(t *testing.T) {
	for _, want := range []string{"devel", "1.0.0-rc1"} {
		v := want
		if v == "devel" {
			v = ""
		}
		bin := buildBinary(t, t.TempDir(), v)
		stdout, stderr, code := runBinary(t, bin, "version")
		if code != 0 || stdout != want+"\n" || stderr != "" {
			t.Errorf("%s: logcreel version: exit code %d, stdout %q, stderr %q", want, code, stdout, stderr)
		}
		_, mcpURL := foreground(t, bin, writeConfig(t, "/mcp"))
		if got := serverVersion(t, mcpURL); got != want {
			t.Errorf("%s: the MCP server reports version %q", want, got)
		}
	}
}

// writeFile writes content at path, its directory created.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
