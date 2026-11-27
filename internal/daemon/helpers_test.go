package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/config"
	"github.com/sopranoworks/logcreel/internal/daemon"
)

// M is a tool's arguments.
type M = map[string]any

// env is a running daemon on ephemeral ports with two MCP clients
// connected over Streamable HTTP.
type env struct {
	t    *testing.T
	d    *daemon.Daemon
	a, b *mcp.ClientSession
}

func start(t *testing.T, mutate func(*config.Config)) *env {
	t.Helper()
	cfg := config.Default()
	cfg.Server.TCPListenAddr = "127.0.0.1:0"
	cfg.Server.MCPHTTPAddr = "127.0.0.1:0"
	// The default usage log is in the user's state directory; a test
	// never writes there.
	cfg.UsageLog.Path = filepath.Join(t.TempDir(), "usage.jsonl")
	if mutate != nil {
		mutate(cfg)
	}
	d, err := daemon.Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	e := &env{t: t, d: d}
	e.a = connect(t, d.MCPURL())
	e.b = connect(t, d.MCPURL())
	return e
}

func connect(t *testing.T, url string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "logcreel-test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// callOn calls a tool and returns its text. It checks §7: exactly one
// text content block and no structured content.
func (e *env) callOn(cs *mcp.ClientSession, name string, args M) (string, bool) {
	if args == nil {
		args = M{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		e.t.Errorf("%s: %v", name, err)
		return "", true
	}
	if len(res.Content) != 1 {
		e.t.Errorf("%s: %d content blocks, want 1", name, len(res.Content))
		return "", true
	}
	if res.StructuredContent != nil {
		e.t.Errorf("%s: structuredContent present", name)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		e.t.Errorf("%s: content is %T, want text", name, res.Content[0])
		return "", true
	}
	return tc.Text, res.IsError
}

// call uses the first client and requires success.
func (e *env) call(name string, args M) string {
	e.t.Helper()
	text, isErr := e.callOn(e.a, name, args)
	if isErr {
		e.t.Errorf("%s(%v) failed: %s", name, args, text)
	}
	return text
}

// fail uses the first client and requires an error result: a single line
// beginning "error:".
func (e *env) fail(name string, args M) string {
	e.t.Helper()
	text, isErr := e.callOn(e.a, name, args)
	if !isErr || !strings.HasPrefix(text, "error: ") || strings.Contains(text, "\n") {
		e.t.Errorf("%s(%v) = %q (isError %v), want a single error: line", name, args, text, isErr)
	}
	return text
}

type sender struct {
	t *testing.T
	c net.Conn
}

func (e *env) dial() *sender {
	e.t.Helper()
	c, err := net.Dial("tcp", e.d.TCPAddr())
	if err != nil {
		e.t.Fatal(err)
	}
	s := &sender{e.t, c}
	e.t.Cleanup(func() { c.Close() })
	return s
}

func (s *sender) raw(text string) {
	if _, err := s.c.Write([]byte(text)); err != nil {
		s.t.Errorf("write: %v", err)
	}
}

func (s *sender) send(lines ...string) {
	s.raw(strings.Join(lines, "\n") + "\n")
}

func (s *sender) close() { s.c.Close() }

func kv(pairs []any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(pairs); i += 2 {
		m[pairs[i].(string)] = pairs[i+1]
	}
	return m
}

// js builds a JSON line from key/value pairs.
func js(pairs ...any) string {
	b, err := json.Marshal(kv(pairs))
	if err != nil {
		panic(err)
	}
	return string(b)
}

// ev builds a log line in the shape the recommended template sends.
func ev(project, node, level, msg string, extra ...any) string {
	return js(append([]any{"logcreel.project", project, "logcreel.node", node, "log.level", level, "message", msg}, extra...)...)
}

// sized builds a line whose entry is exactly n bytes, measured as §4.2
// says: the length of its text plus the length of its headline.
func sized(n int, pairs ...any) string {
	m := kv(pairs)
	m["pad"] = ""
	base := entrySize(m)
	if base > n {
		panic(fmt.Sprintf("entry needs %d bytes, more than %d", base, n))
	}
	m["pad"] = strings.Repeat("x", n-base)
	b, _ := json.Marshal(m)
	return string(b)
}

// entrySize is the size of the entry made from a line of these string
// fields, sent by the first connection of a daemon: the first line of
// the text (date and time, level, node, service), the message, one
// key=value line per other field, and the headline (time, level, node,
// message).
func entrySize(m map[string]any) int {
	str := func(k string) string {
		v, _ := m[k].(string)
		return v
	}
	level := "-"
	if l := str("log.level"); l != "" {
		switch level = strings.ToUpper(l); level {
		case "WARNING":
			level = "WARN"
		case "TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL":
		default:
			level = l
		}
	}
	service := str("service.name")
	node := str("logcreel.node")
	if node == "" {
		node = service
	}
	if node == "" {
		node = "conn-1"
	}
	if service == "" {
		service = "-"
	}
	msg := str("message")
	text := len("2006-01-02 15:04:05.000 ") + len(level) + 1 + len(node) + 1 + len(service)
	head := len("15:04:05.000 ") + len(level) + 1 + len(node)
	if msg != "" {
		if strings.Contains(msg, "\n") {
			panic("entrySize: a multi-line message")
		}
		text += 1 + len(msg)
		head += 2 + len(msg)
	}
	for k, v := range m {
		switch k {
		case "log.level", "message", "service.name", "logcreel.node", "logcreel.project": // shown above, or not written
		case "trace.id", "pad":
			text += 1 + len(k) + 1 + len(v.(string))
		default:
			panic("entrySize: field " + k)
		}
	}
	return text + head
}

func await(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Columns of a list_runs line.
const (
	colID = iota
	colStarted
	colState
	colBoundary
	colEntries
	colLast
	colNodes
	colLabel
)

// runs reads list_runs for one project: run id to columns.
func (e *env) runs(project string) map[string][]string {
	text, isErr := e.callOn(e.a, "list_runs", M{"project_id": project})
	out := map[string][]string{}
	if isErr {
		return out
	}
	for _, l := range strings.Split(text, "\n")[1:] {
		f := strings.Split(l, "  ")
		out[f[0]] = f
	}
	return out
}

// awaitLast waits until the run's last log_id is n.
func (e *env) awaitLast(project, run string, n int) {
	e.t.Helper()
	want := "last #" + strconv.Itoa(n)
	await(e.t, fmt.Sprintf("%s %s %s", project, run, want), func() bool {
		r := e.runs(project)[run]
		return r != nil && r[colLast] == want
	})
}

func (e *env) awaitState(project, run, state string) {
	e.t.Helper()
	await(e.t, fmt.Sprintf("%s %s %s", project, run, state), func() bool {
		r := e.runs(project)[run]
		return r != nil && r[colState] == state
	})
}

var idRE = regexp.MustCompile(`(?m)^#(\d+) `)

// ids lists the log_ids of the entry lines in a tool's output, in order.
func ids(text string) []int {
	var out []int
	for _, m := range idRE.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(m[1])
		out = append(out, n)
	}
	return out
}

func idString(text string) string {
	return strings.Trim(fmt.Sprint(ids(text)), "[]")
}

func (e *env) wantIDs(text, want string) {
	e.t.Helper()
	if got := idString(text); got != want {
		e.t.Errorf("log_ids = %q, want %q\n%s", got, want, text)
	}
}

func lines(text string) []string { return strings.Split(text, "\n") }

func (e *env) contains(text string, wants ...string) {
	e.t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			e.t.Errorf("output lacks %q:\n%s", w, text)
		}
	}
}

func (e *env) lacks(text string, not ...string) {
	e.t.Helper()
	for _, w := range not {
		if strings.Contains(text, w) {
			e.t.Errorf("output has %q:\n%s", w, text)
		}
	}
}

// flowedOut requires that the given log_ids have flowed out: assigned in
// the run named by args, and no longer held.
func (e *env) flowedOut(args M, logIDs ...int) {
	e.t.Helper()
	for _, id := range logIDs {
		a := M{"log_id": id}
		for k, v := range args {
			a[k] = v
		}
		if got := e.fail("get_log_detail", a); got != fmt.Sprintf("error: #%d has flowed out", id) {
			e.t.Errorf("get_log_detail #%d: %q, want it to have flowed out", id, got)
		}
	}
}

// trap sets a trap with the first client and returns its trap line.
func (e *env) trap(args M) string {
	e.t.Helper()
	return e.call("set_log_trap", args)
}

// trapID is the id a trap line begins with.
func trapID(line string) string {
	id, _, _ := strings.Cut(line, " ")
	return id
}

// trapLine reads check_log_traps for one project, without run_id, and
// returns the line of the trap with the given id, or "" if it is not
// among the traps of the project's latest run and those waiting for the
// next run.
func (e *env) trapLine(project, id string) string {
	e.t.Helper()
	return trapWithID(e.call("check_log_traps", M{"project_id": project}), id)
}

// trapLineOn reads check_log_traps for one run and returns the line of
// the trap with the given id, or "" if the run has no such trap.
func (e *env) trapLineOn(project, run, id string) string {
	e.t.Helper()
	return trapWithID(e.call("check_log_traps", M{"project_id": project, "run_id": run}), id)
}

func trapWithID(out, id string) string {
	for _, l := range lines(out) {
		if strings.HasPrefix(l, id+" [") {
			return l
		}
	}
	return ""
}
