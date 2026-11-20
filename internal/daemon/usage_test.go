package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/config"
	"github.com/sopranoworks/logcreel/internal/daemon"
)

// Specification revision 8, §11: every MCP tool call is recorded as one
// JSON line in the usage log.

// usageLine is the form of a line: exactly these fields, in this order.
var usageLine = regexp.MustCompile(`^\{"time":"[^"]+","session":"[^"]*","client":"[^"]*","tool":"[a-z_]+","args":.+,"project":(null|"[^"]*"),"run":(null|"[^"]*"),"error":(true|false),"out_bytes":\d+,"out_lines":\d+,"ms":\d+\}$`)

// usageRec is a line decoded.
type usageRec struct {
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

func (r usageRec) project() string {
	if r.Project == nil {
		return "null"
	}
	return *r.Project
}

func (r usageRec) run() string {
	if r.Run == nil {
		return "null"
	}
	return *r.Run
}

// usage is a daemon whose usage log is in the test's temporary
// directory, with what it wrote on standard error.
type usage struct {
	*env
	path   string
	stderr *lockedBuffer
	read   int // lines of the log already taken by next
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// startUsage starts a daemon as start does, with its standard error
// captured. No client is connected yet.
func startUsage(t *testing.T, mutate func(*config.Config)) *usage {
	t.Helper()
	cfg := config.Default()
	cfg.Server.TCPListenAddr = "127.0.0.1:0"
	cfg.Server.MCPHTTPAddr = "127.0.0.1:0"
	cfg.UsageLog.Path = filepath.Join(t.TempDir(), "usage.jsonl")
	if mutate != nil {
		mutate(cfg)
	}
	u := &usage{path: cfg.UsageLog.Path, stderr: &lockedBuffer{}}
	d, err := daemon.StartWith(cfg, u.stderr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	u.env = &env{t: t, d: d}
	return u
}

func connectAs(t *testing.T, url, name, version string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: name, Version: version}, nil)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// fileLines reads a file's lines; a missing file has none.
func fileLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		return nil
	}
	if b[len(b)-1] != '\n' {
		t.Fatalf("%s does not end with a newline", path)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func decodeUsage(t *testing.T, line string) usageRec {
	t.Helper()
	if !usageLine.MatchString(line) {
		t.Errorf("line is not the fields of §11 in order:\n%s", line)
	}
	var r usageRec
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		t.Fatalf("%v:\n%s", err, line)
	}
	return r
}

// next returns the lines appended since the last call and requires
// there to be exactly n of them.
func (u *usage) next(n int) []usageRec {
	u.t.Helper()
	all := fileLines(u.t, u.path)
	fresh := all[u.read:]
	u.read = len(all)
	if len(fresh) != n {
		u.t.Fatalf("%d new lines in the usage log, want %d:\n%s", len(fresh), n, strings.Join(fresh, "\n"))
	}
	out := make([]usageRec, n)
	for i, l := range fresh {
		out[i] = decodeUsage(u.t, l)
	}
	return out
}

// sameJSON reports whether a recorded args is the arguments sent.
func sameJSON(t *testing.T, got json.RawMessage, want any) bool {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("args %s: %v", got, err)
	}
	b, _ := json.Marshal(want)
	json.Unmarshal(b, &w)
	return reflect.DeepEqual(g, w)
}

// did calls a tool on a client and requires exactly one line for it,
// with the values of this call.
func (u *usage) did(cs *mcp.ClientSession, client, tool string, args M, project, run string) (string, usageRec) {
	u.t.Helper()
	before := time.Now().Truncate(time.Millisecond)
	text, isErr := u.callOn(cs, tool, args)
	after := time.Now()
	r := u.next(1)[0]
	if r.Tool != tool || !sameJSON(u.t, r.Args, args) {
		u.t.Errorf("recorded %s %s, want %s %v", r.Tool, r.Args, tool, args)
	}
	if r.Session != cs.ID() || r.Session == "" || r.Client != client {
		u.t.Errorf("%s: session %q client %q, want %q %q", tool, r.Session, r.Client, cs.ID(), client)
	}
	if r.project() != project || r.run() != run {
		u.t.Errorf("%s %v: project %s run %s, want %s %s", tool, args, r.project(), r.run(), project, run)
	}
	if r.Error != isErr || isErr != strings.HasPrefix(text, "error: ") {
		u.t.Errorf("%s %v: error %v, the result was %q", tool, args, r.Error, text)
	}
	if r.OutBytes != len(text) || r.OutLines != len(lines(text)) {
		u.t.Errorf("%s: out_bytes %d out_lines %d, the text returned has %d and %d:\n%s", tool, r.OutBytes, r.OutLines, len(text), len(lines(text)), text)
	}
	when, err := time.Parse("2006-01-02T15:04:05.000Z07:00", r.Time)
	if err != nil || when.Before(before) || when.After(after) {
		u.t.Errorf("%s: time %q (%v), want one between %v and %v", tool, r.Time, err, before, after)
	} else if _, offset := when.Zone(); offset != zoneOffset(when) {
		u.t.Errorf("%s: time %q is not in the daemon's local zone", tool, r.Time)
	}
	if max := after.Sub(before).Milliseconds() + 1; r.MS < 0 || r.MS > max {
		u.t.Errorf("%s: ms %d, the call took at most %d", tool, r.MS, max)
	}
	return text, r
}

func zoneOffset(t time.Time) int {
	_, offset := t.Local().Zone()
	return offset
}

// arrive sends lines for project shop and waits, without a tool call,
// until the store holds n entries of it.
func (u *usage) arrive(s *sender, n int, lines ...string) {
	u.t.Helper()
	s.send(lines...)
	await(u.t, "the entries to arrive", func() bool {
		runs, err := u.d.Store.ListRuns("shop")
		if err != nil || len(runs) != 1 {
			return false
		}
		total := 0
		for _, r := range runs[0] {
			total += int(r.LastID)
		}
		return total == n
	})
}

// §11: each of the six tools produces exactly one line, with the fields
// in order and the values of the call; the text returned is not
// recorded.
func TestUsageLogOneLinePerToolCall(t *testing.T) {
	u := startUsage(t, nil)
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	if got := fileLines(t, u.path); got != nil {
		t.Errorf("lines before any call: %q", got)
	}
	u.arrive(u.dial(), 3,
		ev("shop", "node-a", "INFO", "Server ready"),
		ev("shop", "node-a", "ERROR", "Order 778 failed <at once> & \"quoted\"", "error.type", "java.lang.IllegalStateException", "error.message", "pool exhausted"),
		ev("shop", "node-b", "INFO", "Server ready"),
	)
	const client = "agent-a 1.2.3"

	u.did(a, client, "list_runs", M{}, "null", "null")
	u.did(a, client, "list_runs", M{"project_id": "shop"}, "shop", "null")
	text, _ := u.did(a, client, "grep_logs", M{"min_level": "ERROR", "pattern": "pool exhausted"}, "shop", "r1")
	u.wantIDs(text, "2")
	if len(lines(text)) != 3 {
		t.Errorf("grep_logs:\n%s", text)
	}
	u.did(a, client, "grep_logs", M{"project_id": "shop", "run_id": "r1", "nodes": []string{"node-a", "node-b"}, "pattern": "Server ready", "output": "count", "regex": false, "newer_than": 0, "count": 5}, "shop", "r1")
	u.did(a, client, "get_surrounding_logs", M{"around": 2, "before": 1, "after": 1}, "shop", "r1")
	detail, r := u.did(a, client, "get_log_detail", M{"log_id": 2}, "shop", "r1")
	if r.OutLines < 4 {
		t.Errorf("get_log_detail: out_lines %d for:\n%s", r.OutLines, detail)
	}
	u.did(a, client, "wait_for_log", M{"pattern": "Server ready", "nodes": []string{"node-b"}, "timeout_seconds": 5}, "shop", "r1")
	u.did(a, client, "start_new_run", M{"label": "after <fix> 2"}, "shop", "r2")

	// Nothing of what a tool returned is in the log, only its size.
	whole := strings.Join(fileLines(t, u.path), "\n")
	for _, gone := range []string{"Order 778 failed", "matches", "started 20", "node-a  "} {
		if strings.Contains(whole, gone) {
			t.Errorf("the usage log has %q of a tool's output", gone)
		}
	}
	if n := len(fileLines(t, u.path)); n != 8 {
		t.Errorf("%d lines for 8 calls", n)
	}
}

// §11: two clients calling at once give lines with their own session
// and client.
func TestUsageLogTwoClientsAtOnce(t *testing.T) {
	u := startUsage(t, nil)
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	b := connectAs(t, u.d.MCPURL(), "other agent", "0.9-beta")
	if a.ID() == b.ID() {
		t.Fatalf("both sessions have the id %q", a.ID())
	}
	// Both calls block on the same wait, so neither returns before the
	// other has begun.
	var wg sync.WaitGroup
	for cs, pattern := range map[*mcp.ClientSession]string{a: "from a", b: "from b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u.callOn(cs, "wait_for_log", M{"project_id": "shop", "pattern": pattern, "timeout_seconds": 1})
		}()
	}
	wg.Wait()
	got := map[string]usageRec{}
	for _, r := range u.next(2) {
		got[r.Session] = r
	}
	for cs, want := range map[*mcp.ClientSession][2]string{a: {"agent-a 1.2.3", "from a"}, b: {"other agent 0.9-beta", "from b"}} {
		r, ok := got[cs.ID()]
		if !ok {
			t.Fatalf("no line for session %q: %+v", cs.ID(), got)
		}
		if r.Client != want[0] || !sameJSON(t, r.Args, M{"project_id": "shop", "pattern": want[1], "timeout_seconds": 1}) || r.Tool != "wait_for_log" {
			t.Errorf("session %q: client %q args %s, want %q with pattern %q", cs.ID(), r.Client, r.Args, want[0], want[1])
		}
		if r.MS < 1000 {
			t.Errorf("session %q: ms %d for a wait of 1s", cs.ID(), r.MS)
		}
	}
}

// §11: a refused call is recorded with error true and its args as sent,
// refused ones included.
func TestUsageLogRecordsRefusedCalls(t *testing.T) {
	u := startUsage(t, nil)
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	u.arrive(u.dial(), 1, ev("shop", "node-a", "INFO", "Server ready"))
	const client = "agent-a 1.2.3"
	refused := func(tool string, args M, project, run, wantText string) {
		t.Helper()
		text, r := u.did(a, client, tool, args, project, run)
		if !r.Error || !strings.Contains(text, wantText) || r.OutLines != 1 {
			t.Errorf("%s %v: error %v out_lines %d, text %q, want an error with %q", tool, args, r.Error, r.OutLines, text, wantText)
		}
	}
	// Refused before anything was resolved.
	refused("grep_logs", M{"min_level": "ERROR", "no_such_parameter": M{"deep": []int{1, 2}}}, "null", "null", "no_such_parameter")
	refused("grep_logs", M{"pattern": "([unclosed", "regex": true}, "null", "null", "invalid regex")
	refused("wait_for_log", M{"pattern": "*", "regex": true, "timeout_seconds": 1}, "null", "null", "invalid regex")
	refused("get_surrounding_logs", M{}, "null", "null", "around is required")
	refused("list_runs", M{"project_id": "nowhere"}, "null", "null", "is not held")
	refused("grep_logs", M{"project_id": "nowhere"}, "null", "null", "is not held")
	// Refused after the project, or the project and the run, were
	// resolved.
	refused("grep_logs", M{"run_id": "r9"}, "shop", "null", `run "r9" is not held`)
	refused("get_log_detail", M{"run_id": "r9", "log_id": 1}, "shop", "null", `run "r9" is not held`)
	refused("get_log_detail", M{"log_id": 99}, "shop", "r1", "#99 does not exist")
}

// §11: project and run are the ones the call resolved to by default
// selection (§5.3), and null when it resolved to none.
func TestUsageLogProjectAndRunAsResolved(t *testing.T) {
	u := startUsage(t, nil)
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	const client = "agent-a 1.2.3"

	// Nothing is held: nothing to resolve to.
	u.did(a, client, "list_runs", M{}, "null", "null")
	u.did(a, client, "grep_logs", M{}, "null", "null")

	s := u.dial()
	u.arrive(s, 1, ev("shop", "node-a", "INFO", "Server ready"))
	// The only project and its latest run, with neither named.
	u.did(a, client, "grep_logs", M{}, "shop", "r1")
	u.did(a, client, "get_surrounding_logs", M{"around": 1}, "shop", "r1")
	u.did(a, client, "get_log_detail", M{"log_id": 1}, "shop", "r1")
	u.did(a, client, "start_new_run", M{}, "shop", "r2")
	u.did(a, client, "grep_logs", M{}, "shop", "r2")
	u.did(a, client, "grep_logs", M{"run_id": "r1"}, "shop", "r1")
	// The run is closed once its connection is: wait_for_log then
	// targets the next run to start, and resolves to no run if none
	// does.
	u.arrive(s, 2, ev("shop", "node-a", "INFO", "into r2"))
	s.close()
	await(t, "r2 to close", func() bool {
		runs, _ := u.d.Store.ListRuns("shop")
		return len(runs) == 1 && len(runs[0]) == 2 && runs[0][1].Closed
	})
	u.did(a, client, "wait_for_log", M{"pattern": "into r2", "timeout_seconds": 0}, "shop", "null")
	u.did(a, client, "wait_for_log", M{"pattern": "into r2", "run_id": "r2", "timeout_seconds": 0}, "shop", "r2")
	// A project created by wait_for_log has no run.
	u.did(a, client, "wait_for_log", M{"project_id": "billing", "pattern": "x", "timeout_seconds": 0}, "billing", "null")
	u.did(a, client, "list_runs", M{"project_id": "billing"}, "billing", "null")
	u.did(a, client, "grep_logs", M{"project_id": "billing"}, "billing", "null")
	// Two projects are held: with none named, none is resolved.
	u.did(a, client, "grep_logs", M{}, "null", "null")
	u.did(a, client, "list_runs", M{}, "null", "null")
	u.did(a, client, "start_new_run", M{"project_id": "billing", "label": "first"}, "billing", "r1")
}

// §11: ms is the wall time of the call; for wait_for_log it includes
// the wait, whether it times out or matches.
func TestUsageLogMillisecondsCoverTheWait(t *testing.T) {
	u := startUsage(t, nil)
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	const client = "agent-a 1.2.3"

	text, r := u.did(a, client, "wait_for_log", M{"project_id": "shop", "pattern": "Server ready", "timeout_seconds": 1}, "shop", "null")
	if !strings.HasPrefix(text, "timeout after 1s elapsed ") || r.MS < 1000 || r.MS > 10000 {
		t.Errorf("a wait that timed out after 1s: ms %d, %q", r.MS, text)
	}

	const delay = 400 * time.Millisecond
	s := u.dial()
	go func() {
		time.Sleep(delay)
		s.send(ev("shop", "node-a", "INFO", "Server ready"))
	}()
	text, r = u.did(a, client, "wait_for_log", M{"project_id": "shop", "pattern": "Server ready", "timeout_seconds": 30}, "shop", "r1")
	if !strings.HasPrefix(text, "matched run r1 elapsed ") || r.MS < delay.Milliseconds() || r.MS > 10000 {
		t.Errorf("a wait that matched after %v: ms %d, %q", delay, r.MS, text)
	}

	// A call that does not wait takes no such time.
	if _, r = u.did(a, client, "grep_logs", M{}, "shop", "r1"); r.MS > 300 {
		t.Errorf("grep_logs: ms %d", r.MS)
	}
}

// §11: when the file would exceed max_bytes it is renamed to <path>.1,
// replacing any earlier one, and a new file is started.
func TestUsageLogRotation(t *testing.T) {
	const max = 1000
	u := startUsage(t, func(cfg *config.Config) { cfg.UsageLog.MaxBytes = max })
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	old := u.path + ".1"

	// seq lists the "n" each line of a file was called with.
	seq := func(path string) []int {
		t.Helper()
		var out []int
		for _, l := range fileLines(t, path) {
			var args struct{ N int }
			if err := json.Unmarshal(decodeUsage(t, l).Args, &args); err != nil {
				t.Fatal(err)
			}
			out = append(out, args.N)
		}
		return out
	}
	size := func(path string) int64 {
		st, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return -1
		}
		if err != nil {
			t.Fatal(err)
		}
		return st.Size()
	}

	rotations := 0
	var before []int // the current file's lines before the call
	for n := 1; rotations < 3; n++ {
		if n > 200 {
			t.Fatal("the file was not rotated")
		}
		sizeBefore := size(u.path)
		// An unknown parameter: the call is refused, and recorded.
		u.callOn(a, "list_runs", M{"n": n})
		now := seq(u.path)
		lineLen := size(u.path) - sizeBefore
		if size(u.path) > max {
			t.Fatalf("call %d: the file is %d bytes, more than max_bytes %d", n, size(u.path), max)
		}
		switch {
		case reflect.DeepEqual(now, append(append([]int(nil), before...), n)):
			// Appended: it fitted.
			if sizeBefore > 0 && sizeBefore+lineLen > max {
				t.Errorf("call %d: appended to a file of %d bytes a line of %d", n, sizeBefore, lineLen)
			}
		case reflect.DeepEqual(now, []int{n}):
			// Rotated: the line starts a new file, the file as it was
			// is <path>.1 and whatever <path>.1 held is gone.
			rotations++
			if got := seq(old); !reflect.DeepEqual(got, before) {
				t.Errorf("call %d: %s holds calls %v, want the file as it was, %v", n, old, got, before)
			}
			if sizeBefore+size(u.path) <= max {
				t.Errorf("call %d: rotated a file of %d bytes for a line of %d", n, sizeBefore, size(u.path))
			}
		default:
			t.Fatalf("call %d: the file holds calls %v; before the call, %v", n, now, before)
		}
		before = now
	}
	entries, err := os.ReadDir(filepath.Dir(u.path))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{"usage.jsonl", "usage.jsonl.1"}) {
		t.Errorf("files: %v, want only the log and its .1", names)
	}
	if u.stderr.String() != "" {
		t.Errorf("standard error: %s", u.stderr.String())
	}
}

// §11: usage_log.enabled false turns the log off, whatever path says:
// calls are answered, nothing is recorded and nothing is created.
func TestUsageLogOff(t *testing.T) {
	var dir string
	u := startUsage(t, func(cfg *config.Config) {
		dir = filepath.Join(filepath.Dir(cfg.UsageLog.Path), "state", "logcreel")
		cfg.UsageLog.Path = filepath.Join(dir, "usage.jsonl")
		cfg.UsageLog.Enabled = false
	})
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	u.arrive(u.dial(), 1, ev("shop", "node-a", "INFO", "Server ready"))
	if text, isErr := u.callOn(a, "grep_logs", M{"pattern": "Server ready"}); isErr || !strings.Contains(text, "1 matches, 1 shown") {
		t.Errorf("grep_logs: %q", text)
	}
	u.callOn(a, "list_runs", M{"no_such_parameter": 1})
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the directory of path was created: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Dir(filepath.Dir(dir))); err != nil || len(entries) != 0 {
		t.Errorf("the directory above it: %v, %v", entries, err)
	}
	for _, name := range []string{"usage.jsonl", "usage.jsonl.1", ".1"} {
		if _, err := os.Stat(name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s in the working directory: %v", name, err)
		}
	}
	if u.stderr.String() != "" {
		t.Errorf("standard error: %s", u.stderr.String())
	}
}

// §11: the directory is created if missing.
func TestUsageLogCreatesItsDirectory(t *testing.T) {
	var dir string
	u := startUsage(t, func(cfg *config.Config) {
		dir = filepath.Join(filepath.Dir(cfg.UsageLog.Path), "state", "logcreel")
		cfg.UsageLog.Path = filepath.Join(dir, "usage.jsonl")
	})
	u.path = filepath.Join(dir, "usage.jsonl")
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	u.did(a, "agent-a 1.2.3", "list_runs", M{}, "null", "null")
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Errorf("%s: %v", dir, err)
	}
	if u.stderr.String() != "" {
		t.Errorf("standard error: %s", u.stderr.String())
	}
}

// §11: a failure to write the log never fails a call, and is reported
// once on the daemon's standard error.
func TestUsageLogUnwritablePath(t *testing.T) {
	var blocker string
	u := startUsage(t, func(cfg *config.Config) {
		// The log's directory cannot be created: a file is in its place.
		blocker = filepath.Join(filepath.Dir(cfg.UsageLog.Path), "not-a-directory")
		if err := os.WriteFile(blocker, []byte("in the way\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.UsageLog.Path = filepath.Join(blocker, "usage.jsonl")
	})
	a := connectAs(t, u.d.MCPURL(), "agent-a", "1.2.3")
	u.arrive(u.dial(), 1, ev("shop", "node-a", "INFO", "Server ready"))
	for i := 0; i < 5; i++ {
		if text, isErr := u.callOn(a, "grep_logs", M{"pattern": "Server ready"}); isErr || !strings.Contains(text, "1 matches, 1 shown") {
			t.Errorf("call %d: %q", i, text)
		}
		u.callOn(a, "list_runs", M{"no_such_parameter": 1})
	}
	text, isErr := u.callOn(a, "wait_for_log", M{"pattern": "Server ready", "timeout_seconds": 1})
	if isErr || !strings.HasPrefix(text, "matched run r1 ") {
		t.Errorf("wait_for_log: %q", text)
	}
	got := u.stderr.String()
	if strings.Count(got, "\n") != 1 || !strings.HasPrefix(got, "logcreel: usage log: ") || !strings.Contains(got, "not-a-directory") {
		t.Errorf("standard error, want one message naming the path:\n%s", got)
	}
	if b, err := os.ReadFile(blocker); err != nil || string(b) != "in the way\n" {
		t.Errorf("the file in the way: %q, %v", b, err)
	}
}
