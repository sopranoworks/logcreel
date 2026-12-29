package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// §3: a missing file means all defaults.
func TestDefaultsWithNoFile(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "no-such-dir", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := &Config{
		Server: Server{TCPListenAddr: "127.0.0.1:9514", MCPHTTPAddr: "127.0.0.1:9515", MCPEndpoint: "/mcp"},
		Storage: Storage{
			GeneralBucketBytes: 67108864, ErrorBucketBytes: 16777216, GlobalLimitBytes: 536870912,
			GeneralTTL: Duration(time.Hour), ErrorTTL: Duration(6 * time.Hour),
			EmptyProjectRelease: Duration(30 * time.Minute), ContextBefore: 30, ContextAfter: 5,
		},
		Traps:    Traps{MaxPerRun: 32},
		UsageLog: UsageLog{Enabled: true, Path: "~/.local/state/logcreel/usage.jsonl", MaxBytes: 10485760},
		Daemon:   Daemon{PidFile: "~/.local/state/logcreel/logcreel.pid", LogFile: "~/.local/state/logcreel/logcreel.log"},
		Mapping: Mapping{
			Timestamp:    []string{"@timestamp", "timestamp", "time"},
			Level:        []string{"log.level", "level", "severity"},
			Message:      []string{"message", "msg"},
			Logger:       []string{"log.logger", "logger", "loggerName", "logger_name"},
			Thread:       []string{"process.thread.name", "thread", "threadName", "thread_name"},
			ServiceName:  []string{"service.name", "serviceName", "app"},
			ProjectID:    []string{"logcreel.project", "projectId", "project.id"},
			NodeID:       []string{"logcreel.node", "nodeId", "node.id"},
			RunID:        []string{"logcreel.run", "runId", "run.id"},
			TraceID:      []string{"trace.id", "traceId", "correlationId"},
			ErrorType:    []string{"error.type", "exception.class"},
			ErrorMessage: []string{"error.message", "exception.message"},
			StackTrace:   []string{"error.stack_trace", "stackTrace", "exception.stacktrace", "stack_trace"},
		},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("defaults:\n got %+v\nwant %+v", cfg, want)
	}
}

// §3: the path is ~/.config/logcreel/config.yaml, overridden by --config
// or LOGCREEL_CONFIG.
func TestPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "LOGCREEL_CONFIG" {
				return v
			}
			return ""
		}
	}
	for _, c := range []struct{ flag, env, want string }{
		{"", "", filepath.Join(home, ".config", "logcreel", "config.yaml")},
		{"", "/from/env.yaml", "/from/env.yaml"},
		{"/from/flag.yaml", "", "/from/flag.yaml"},
		{"/from/flag.yaml", "/from/env.yaml", "/from/flag.yaml"},
	} {
		got, err := Path(c.flag, env(c.env))
		if err != nil || got != c.want {
			t.Errorf("Path(%q, env %q) = %q, %v; want %q", c.flag, c.env, got, err, c.want)
		}
	}
}

// The sample in §3 of the specification, verbatim, loads to the defaults.
const specSample = `server:
  tcp_listen_addr: "127.0.0.1:9514"
  mcp_http_addr: "127.0.0.1:9515"
  mcp_endpoint: "/mcp"

storage:
  general_bucket_bytes: 67108864      # per project, all levels (64 MiB)
  error_bucket_bytes: 16777216        # per project, WARN and above + context (16 MiB)
  global_limit_bytes: 536870912       # whole daemon (512 MiB)
  general_ttl: "1h"                   # per entry, from arrival
  error_ttl: "6h"                     # per error entry, from arrival
  empty_project_release: "30m"        # an empty project is released after this
  context_before: 30                  # entries kept before each error, same node
  context_after: 5                    # entries kept after each error, same node

traps:
  max_per_run: 32                     # traps on one run (revision 12)

usage_log:
  enabled: true                                  # default true until 1.0.0 (the rc versions included), false from 1.0.0
  path: "~/.local/state/logcreel/usage.jsonl"
  max_bytes: 10485760                            # rotate past this size (10 MiB)

daemon:                                          # only for --daemon and stop (§14.1)
  pid_file: "~/.local/state/logcreel/logcreel.pid"
  log_file: "~/.local/state/logcreel/logcreel.log"

json_mapping:
  timestamp:     ["@timestamp", "timestamp", "time"]
  level:         ["log.level", "level", "severity"]
  message:       ["message", "msg"]
  logger:        ["log.logger", "logger", "loggerName", "logger_name"]
  thread:        ["process.thread.name", "thread", "threadName", "thread_name"]
  service_name:  ["service.name", "serviceName", "app"]
  project_id:    ["logcreel.project", "projectId", "project.id"]
  node_id:       ["logcreel.node", "nodeId", "node.id"]
  run_id:        ["logcreel.run", "runId", "run.id"]
  trace_id:      ["trace.id", "traceId", "correlationId"]
  error_type:    ["error.type", "exception.class"]
  error_message: ["error.message", "exception.message"]
  stack_trace:   ["error.stack_trace", "stackTrace", "exception.stacktrace", "stack_trace"]
`

func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadSpecificationSample(t *testing.T) {
	cfg, err := Load(write(t, specSample))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("got %+v", cfg)
	}
}

// §3: every key of the file is read; keys left out keep their defaults.
func TestLoadFile(t *testing.T) {
	cfg, err := Load(write(t, `server:
  tcp_listen_addr: "127.0.0.1:19514"
  mcp_http_addr: "localhost:19515"
  mcp_endpoint: "/logs"
storage:
  general_bucket_bytes: 1000
  error_bucket_bytes: 500
  global_limit_bytes: 4000
  general_ttl: "90s"
  error_ttl: "2h30m"
  empty_project_release: "5m"
  context_before: 7
  context_after: 0
json_mapping:
  level: ["lvl"]
  node_id: ["host.name", "node"]
`))
	if err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Server = Server{"127.0.0.1:19514", "localhost:19515", "/logs"}
	want.Storage = Storage{1000, 500, 4000, Duration(90 * time.Second), Duration(150 * time.Minute), Duration(5 * time.Minute), 7, 0}
	want.Mapping.Level = []string{"lvl"}
	want.Mapping.NodeID = []string{"host.name", "node"}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("\n got %+v\nwant %+v", cfg, want)
	}

	cfg, err = Load(write(t, "storage:\n  context_after: 9\n"))
	if err != nil {
		t.Fatal(err)
	}
	want = Default()
	want.Storage.ContextAfter = 9
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("partial file:\n got %+v\nwant %+v", cfg, want)
	}

	if cfg, err = Load(write(t, "")); err != nil || !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("empty file: %+v, %v", cfg, err)
	}
}

func TestLoadRejects(t *testing.T) {
	for name, content := range map[string]string{
		"unknown key":        "storage:\n  no_such_option: 1\n",
		"removed key":        "output:\n  summary_stacktrace_lines: 5\n",
		"bad duration":       "storage:\n  general_ttl: \"soon\"\n",
		"zero bucket":        "storage:\n  general_bucket_bytes: 0\n",
		"negative context":   "storage:\n  context_before: -1\n",
		"endpoint without /": "server:\n  mcp_endpoint: \"mcp\"\n",
		"not yaml":           "server: [1, 2\n",
	} {
		if _, err := Load(write(t, content)); err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), "config.yaml") {
			t.Errorf("%s: error %q does not name the file", name, err)
		}
	}
}

// §3: summary_stacktrace_lines is no longer a key; it is refused as any
// unknown key is. Its section, output, has no key left and is refused
// with it.
func TestSummaryStacktraceLinesIsRefused(t *testing.T) {
	_, err := Load(write(t, "output:\n  summary_stacktrace_lines: 5\n"))
	if err == nil || !strings.Contains(err.Error(), "field output not found") {
		t.Errorf("error = %v, want one naming output", err)
	}
}

// §3: output.wait_timeout_max_seconds no longer exists; a configuration
// that still has it is refused at load like any unknown key.
func TestWaitTimeoutMaxSecondsIsRefused(t *testing.T) {
	for name, content := range map[string]string{
		"alone":                "output:\n  wait_timeout_max_seconds: 300\n",
		"among the other keys": "storage:\n  context_before: 7\noutput:\n  wait_timeout_max_seconds: 60\n",
	} {
		path := write(t, content)
		cfg, err := Load(path)
		if err == nil || cfg != nil || !strings.Contains(err.Error(), "field output not found") || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: config %v, error = %v, want a refusal naming output and the file", name, cfg, err)
		}
	}
}

// §3: traps.ttl no longer exists: a configuration that still has it, or
// any other unknown key under traps, is refused at load like any unknown
// key. traps is a section again (traps.max_per_run, revision 12): with
// no key it loads to the defaults.
func TestTrapsIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ content, key string }{
		"traps.ttl":            {"traps:\n  ttl: \"1h\"\n", "ttl"},
		"traps with another":   {"traps:\n  wait_timeout_max_seconds: 300\n", "wait_timeout_max_seconds"},
		"among the other keys": {"storage:\n  context_before: 7\ntraps:\n  ttl: \"10m\"\nusage_log:\n  enabled: false\n", "ttl"},
		"beside max_per_run":   {"traps:\n  max_per_run: 8\n  ttl: \"10m\"\n", "ttl"},
	} {
		path := write(t, c.content)
		cfg, err := Load(path)
		if err == nil || cfg != nil || !strings.Contains(err.Error(), "field "+c.key+" not found") || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: config %v, error = %v, want a refusal naming %s and the file", name, cfg, err, c.key)
		}
	}
	cfg, err := Load(write(t, "traps: {}\n"))
	if err != nil || !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("traps with no key: %+v, %v, want the defaults", cfg, err)
	}
}

// §3, §8.6: traps.max_per_run is 32 by default and at least 1; 0 or less
// is refused at load.
func TestTrapsMaxPerRun(t *testing.T) {
	if got := Default().Traps.MaxPerRun; got != 32 {
		t.Errorf("the default of traps.max_per_run is %d, want 32", got)
	}
	for content, want := range map[string]int{
		"traps:\n  max_per_run: 1\n":     1,
		"traps:\n  max_per_run: 500\n":   500,
		"storage:\n  context_after: 9\n": 32,
		"traps:\n  # nothing set here\n": 32,
	} {
		cfg, err := Load(write(t, content))
		if err != nil {
			t.Errorf("%q: %v", content, err)
		} else if cfg.Traps.MaxPerRun != want {
			t.Errorf("%q: traps.max_per_run = %d, want %d", content, cfg.Traps.MaxPerRun, want)
		}
	}
	for _, content := range []string{"traps:\n  max_per_run: 0\n", "traps:\n  max_per_run: -1\n"} {
		path := write(t, content)
		cfg, err := Load(path)
		if err == nil || cfg != nil || !strings.Contains(err.Error(), "traps.max_per_run: must be at least 1") || !strings.Contains(err.Error(), path) {
			t.Errorf("%q: config %v, error = %v, want a refusal naming traps.max_per_run and the file", content, cfg, err)
		}
	}
}

// §2, §3: a listen address may be any address; loopback is the default,
// not a restriction.
func TestLoadAcceptsAnyListenAddress(t *testing.T) {
	for name, c := range map[string]struct {
		content string
		addr    func(*Config) string
		want    string
	}{
		"not loopback":       {"server:\n  tcp_listen_addr: \"0.0.0.0:9514\"\n", func(c *Config) string { return c.Server.TCPListenAddr }, "0.0.0.0:9514"},
		"not loopback (mcp)": {"server:\n  mcp_http_addr: \"192.168.1.10:9515\"\n", func(c *Config) string { return c.Server.MCPHTTPAddr }, "192.168.1.10:9515"},
	} {
		cfg, err := Load(write(t, c.content))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if got := c.addr(cfg); got != c.want {
			t.Errorf("%s: loaded %q, want %q", name, got, c.want)
		}
	}
}

// §3: the usage_log keys. A file may set any of them; enabled: false
// turns the log off.
func TestLoadUsageLog(t *testing.T) {
	cfg, err := Load(write(t, "usage_log:\n  path: \"/var/tmp/usage.jsonl\"\n  max_bytes: 4096\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := (UsageLog{Enabled: true, Path: "/var/tmp/usage.jsonl", MaxBytes: 4096}); cfg.UsageLog != want {
		t.Errorf("usage_log = %+v, want %+v", cfg.UsageLog, want)
	}
	cfg, err = Load(write(t, "usage_log:\n  enabled: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := (UsageLog{Enabled: false, Path: "~/.local/state/logcreel/usage.jsonl", MaxBytes: 10485760}); cfg.UsageLog != want {
		t.Errorf("usage_log = %+v, want %+v", cfg.UsageLog, want)
	}
	if _, err := Load(write(t, "usage_log:\n  no_such_option: 1\n")); err == nil {
		t.Error("an unknown usage_log key was accepted")
	}
	if _, err := Load(write(t, "usage_log:\n  max_bytes: 0\n")); err == nil || !strings.Contains(err.Error(), "usage_log.max_bytes") {
		t.Errorf("max_bytes 0: error = %v", err)
	}
}

// §3, §11: usage_log.enabled is true by default, also in a file that
// does not name it.
func TestUsageLogEnabledByDefault(t *testing.T) {
	if !Default().UsageLog.Enabled {
		t.Error("the default of usage_log.enabled is false")
	}
	for name, content := range map[string]string{
		"an empty file":        "",
		"an empty section":     "usage_log:\n",
		"only path":            "usage_log:\n  path: \"/var/tmp/usage.jsonl\"\n",
		"only max_bytes":       "usage_log:\n  max_bytes: 4096\n",
		"another section only": "storage:\n  context_after: 9\n",
	} {
		cfg, err := Load(write(t, content))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if !cfg.UsageLog.Enabled {
			t.Errorf("%s: usage_log.enabled is false", name)
		}
	}
}

// §11: when enabled, path must not be empty; when not enabled, path is
// not looked at.
func TestLoadRefusesEnabledUsageLogWithoutPath(t *testing.T) {
	for name, content := range map[string]string{
		"enabled by default":  "usage_log:\n  path: \"\"\n",
		"enabled in the file": "usage_log:\n  enabled: true\n  path: \"\"\n",
	} {
		_, err := Load(write(t, content))
		if err == nil || !strings.Contains(err.Error(), "usage_log.path: must not be empty when usage_log.enabled is true") {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	cfg, err := Load(write(t, "usage_log:\n  enabled: false\n  path: \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := (UsageLog{Enabled: false, Path: "", MaxBytes: 10485760}); cfg.UsageLog != want {
		t.Errorf("usage_log = %+v, want %+v", cfg.UsageLog, want)
	}
}

// §3: the daemon keys of --daemon and stop (§14.1). A file may set
// either; one it leaves out keeps its default.
func TestLoadDaemon(t *testing.T) {
	for name, c := range map[string]struct {
		content string
		want    Daemon
	}{
		"no section":    {"", Daemon{PidFile: "~/.local/state/logcreel/logcreel.pid", LogFile: "~/.local/state/logcreel/logcreel.log"}},
		"empty section": {"daemon:\n", Daemon{PidFile: "~/.local/state/logcreel/logcreel.pid", LogFile: "~/.local/state/logcreel/logcreel.log"}},
		"both":          {"daemon:\n  pid_file: \"/run/me/l.pid\"\n  log_file: \"~/l.log\"\n", Daemon{PidFile: "/run/me/l.pid", LogFile: "~/l.log"}},
		"only pid_file": {"daemon:\n  pid_file: \"/run/me/l.pid\"\n", Daemon{PidFile: "/run/me/l.pid", LogFile: "~/.local/state/logcreel/logcreel.log"}},
		"only log_file": {"daemon:\n  log_file: \"/var/tmp/l.log\"\n", Daemon{PidFile: "~/.local/state/logcreel/logcreel.pid", LogFile: "/var/tmp/l.log"}},
	} {
		cfg, err := Load(write(t, c.content))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if cfg.Daemon != c.want {
			t.Errorf("%s: daemon = %+v, want %+v", name, cfg.Daemon, c.want)
		}
	}
}

// §3: an unknown key under daemon is refused, and the error names it.
func TestUnknownDaemonKeyIsRefused(t *testing.T) {
	_, err := Load(write(t, "daemon:\n  pid_file: \"/run/me/l.pid\"\n  pidfile: \"/run/me/x.pid\"\n"))
	if err == nil || !strings.Contains(err.Error(), "pidfile") {
		t.Errorf("error = %v, want one naming pidfile", err)
	}
}
