// Package config loads LogCreel's configuration file.
package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// EnvVar names the environment variable that overrides the default path.
const EnvVar = "LOGCREEL_CONFIG"

// Duration is a time.Duration written in YAML as a string such as "1h".
type Duration time.Duration

// UnmarshalYAML parses a duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	*d = Duration(v)
	return nil
}

// Config is the whole configuration file.
type Config struct {
	Server  Server  `yaml:"server"`
	Storage Storage `yaml:"storage"`
	Output  Output  `yaml:"output"`
	Mapping Mapping `yaml:"json_mapping"`
}

// Server holds the listener settings.
type Server struct {
	TCPListenAddr string `yaml:"tcp_listen_addr"`
	MCPHTTPAddr   string `yaml:"mcp_http_addr"`
	MCPEndpoint   string `yaml:"mcp_endpoint"`
}

// Storage holds the bucket limits and retention settings.
type Storage struct {
	GeneralBucketBytes  int64    `yaml:"general_bucket_bytes"`
	ErrorBucketBytes    int64    `yaml:"error_bucket_bytes"`
	GlobalLimitBytes    int64    `yaml:"global_limit_bytes"`
	GeneralTTL          Duration `yaml:"general_ttl"`
	ErrorTTL            Duration `yaml:"error_ttl"`
	EmptyProjectRelease Duration `yaml:"empty_project_release"`
	ContextBefore       int      `yaml:"context_before"`
	ContextAfter        int      `yaml:"context_after"`
}

// Output holds the output settings.
type Output struct {
	WaitTimeoutMaxSeconds int `yaml:"wait_timeout_max_seconds"`
}

// Mapping lists, per field, the JSON keys tried in order.
type Mapping struct {
	Timestamp    []string `yaml:"timestamp"`
	Level        []string `yaml:"level"`
	Message      []string `yaml:"message"`
	Logger       []string `yaml:"logger"`
	Thread       []string `yaml:"thread"`
	ServiceName  []string `yaml:"service_name"`
	ProjectID    []string `yaml:"project_id"`
	NodeID       []string `yaml:"node_id"`
	RunID        []string `yaml:"run_id"`
	TraceID      []string `yaml:"trace_id"`
	ErrorType    []string `yaml:"error_type"`
	ErrorMessage []string `yaml:"error_message"`
	StackTrace   []string `yaml:"stack_trace"`
}

// DefaultMapping returns the default json_mapping.
func DefaultMapping() Mapping {
	return Mapping{
		Timestamp:    []string{"@timestamp", "timestamp", "time"},
		Level:        []string{"log.level", "level", "severity"},
		Message:      []string{"message", "msg"},
		Logger:       []string{"log.logger", "logger", "loggerName"},
		Thread:       []string{"process.thread.name", "thread", "threadName"},
		ServiceName:  []string{"service.name", "serviceName", "app"},
		ProjectID:    []string{"logcreel.project", "projectId", "project.id"},
		NodeID:       []string{"logcreel.node", "nodeId", "node.id"},
		RunID:        []string{"logcreel.run", "runId", "run.id"},
		TraceID:      []string{"trace.id", "traceId", "correlationId"},
		ErrorType:    []string{"error.type", "exception.class"},
		ErrorMessage: []string{"error.message", "exception.message"},
		StackTrace:   []string{"error.stack_trace", "stackTrace", "exception.stacktrace"},
	}
}

// Default returns the configuration used when no file exists.
func Default() *Config {
	return &Config{
		Server: Server{
			TCPListenAddr: "127.0.0.1:9514",
			MCPHTTPAddr:   "127.0.0.1:9515",
			MCPEndpoint:   "/mcp",
		},
		Storage: Storage{
			GeneralBucketBytes:  64 << 20,
			ErrorBucketBytes:    16 << 20,
			GlobalLimitBytes:    512 << 20,
			GeneralTTL:          Duration(time.Hour),
			ErrorTTL:            Duration(6 * time.Hour),
			EmptyProjectRelease: Duration(30 * time.Minute),
			ContextBefore:       30,
			ContextAfter:        5,
		},
		Output: Output{
			WaitTimeoutMaxSeconds: 300,
		},
		Mapping: DefaultMapping(),
	}
}

// Path returns the configuration path: the --config value if given, else
// LOGCREEL_CONFIG, else ~/.config/logcreel/config.yaml.
func Path(flagValue string, getenv func(string) string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if v := getenv(EnvVar); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot locate the home directory: %w", err)
	}
	return filepath.Join(home, ".config", "logcreel", "config.yaml"), nil
}

// Load reads the file at path. A missing file means all defaults.
func Load(path string) (*Config, error) {
	cfg := Default()
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Validate reports the first setting that cannot be used.
func (c *Config) Validate() error {
	for _, a := range []struct{ name, addr string }{
		{"server.tcp_listen_addr", c.Server.TCPListenAddr},
		{"server.mcp_http_addr", c.Server.MCPHTTPAddr},
	} {
		if err := checkLoopback(a.addr); err != nil {
			return fmt.Errorf("%s: %w", a.name, err)
		}
	}
	if !strings.HasPrefix(c.Server.MCPEndpoint, "/") {
		return errors.New("server.mcp_endpoint: must begin with /")
	}
	s := c.Storage
	for _, v := range []struct {
		name string
		n    int64
	}{
		{"storage.general_bucket_bytes", s.GeneralBucketBytes},
		{"storage.error_bucket_bytes", s.ErrorBucketBytes},
		{"storage.global_limit_bytes", s.GlobalLimitBytes},
		{"storage.general_ttl", int64(s.GeneralTTL)},
		{"storage.error_ttl", int64(s.ErrorTTL)},
		{"storage.empty_project_release", int64(s.EmptyProjectRelease)},
		{"output.wait_timeout_max_seconds", int64(c.Output.WaitTimeoutMaxSeconds)},
	} {
		if v.n <= 0 {
			return fmt.Errorf("%s: must be greater than zero", v.name)
		}
	}
	for _, v := range []struct {
		name string
		n    int
	}{
		{"storage.context_before", s.ContextBefore},
		{"storage.context_after", s.ContextAfter},
	} {
		if v.n < 0 {
			return fmt.Errorf("%s: must not be negative", v.name)
		}
	}
	return nil
}

// checkLoopback accepts only addresses that bind to the loopback interface.
func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%q is not a loopback address", addr)
	}
	return nil
}
