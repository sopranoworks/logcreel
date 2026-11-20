// Package usagelog records every MCP tool call as one JSON line (§11).
// It is for the operator: no tool reads it.
package usagelog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// timeLayout is the form of a record's time: local, with milliseconds
// and the zone offset.
const timeLayout = "2006-01-02T15:04:05.000Z07:00"

// Record is one tool call. Its fields are written in this order.
type Record struct {
	Time     string          `json:"time"`
	Session  string          `json:"session"`
	Client   string          `json:"client"`
	Tool     string          `json:"tool"`
	Args     json.RawMessage `json:"args"`
	Project  *string         `json:"project"`
	Run      *string         `json:"run"`
	Error    bool            `json:"error"`
	OutBytes int             `json:"out_bytes"`
	OutLines int             `json:"out_lines"`
	MS       int64           `json:"ms"`
}

// Log appends records to the usage log file. A nil *Log records nothing.
type Log struct {
	path   string
	max    int64
	stderr io.Writer

	mu       sync.Mutex
	f        *os.File
	size     int64
	reported bool
}

// New returns the usage log of a configuration, or nil when
// usage_log.enabled is false, whatever its path. Nothing is created
// until the first record. A failure to write is reported once on stderr.
func New(cfg config.UsageLog, stderr io.Writer) *Log {
	if !cfg.Enabled {
		return nil
	}
	l := &Log{max: cfg.MaxBytes, stderr: stderr}
	path, err := Expand(cfg.Path, os.UserHomeDir)
	if err != nil {
		l.report(err)
		return nil
	}
	l.path = path
	return l
}

// Expand replaces a leading ~ of path by the user's home directory.
func Expand(path string, home func() (string, error)) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	h, err := home()
	if err != nil {
		return "", fmt.Errorf("cannot locate the home directory: %w", err)
	}
	return filepath.Join(h, path[1:]), nil
}

// Path is the file records are appended to, with ~ expanded.
func (l *Log) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Write appends one record as a JSON line. It never fails the caller: a
// failure is reported once on standard error.
func (l *Log) Write(r Record) {
	if l == nil {
		return
	}
	if len(bytes.TrimSpace(r.Args)) == 0 {
		r.Args = json.RawMessage("null")
	}
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := enc.Encode(r); err != nil {
		l.report(err)
		return
	}
	if err := l.append(line.Bytes()); err != nil {
		l.report(err)
	}
}

// append writes one line, first rotating the file to <path>.1 if the
// line would take it past max bytes.
func (l *Log) append(line []byte) error {
	if l.f == nil {
		if err := l.open(); err != nil {
			return err
		}
	}
	if l.size > 0 && l.size+int64(len(line)) > l.max {
		l.f.Close()
		l.f = nil
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return err
		}
		if err := l.open(); err != nil {
			return err
		}
	}
	n, err := l.f.Write(line)
	l.size += int64(n)
	if err != nil {
		l.f.Close()
		l.f = nil
	}
	return err
}

// open opens the file for appending, creating it and its directory if
// missing.
func (l *Log) open() error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *Log) report(err error) {
	if l.reported {
		return
	}
	l.reported = true
	fmt.Fprintf(l.stderr, "logcreel: usage log: %v\n", err)
}

// Close closes the file.
func (l *Log) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

// Stamp formats a record's time.
func Stamp(t time.Time) string { return t.Local().Format(timeLayout) }
