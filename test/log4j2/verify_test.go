//go:build log4j2

package log4j2

import (
	"context"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The daemon under test runs with a configuration file that sets only
// usage_log.path: the default addresses and the default json_mapping.
const endpoint = "http://127.0.0.1:9515/mcp"

type agent struct {
	t  *testing.T
	cs *mcp.ClientSession
}

func (a *agent) call(tool string, args map[string]any) string {
	a.t.Helper()
	res, err := a.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		a.t.Fatalf("%s: %v", tool, err)
	}
	if len(res.Content) != 1 || res.StructuredContent != nil {
		a.t.Fatalf("%s: %d content blocks, structured %v", tool, len(res.Content), res.StructuredContent)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		a.t.Fatalf("%s(%v): %s", tool, args, text)
	}
	a.t.Logf("%s %v\n%s\n", tool, args, text)
	return text
}

func contains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("output lacks %q", w)
		}
	}
}

var idRE = regexp.MustCompile(`(?m)^#(\d+) `)

func firstID(t *testing.T, text string) int {
	t.Helper()
	m := idRE.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no entry line in:\n%s", text)
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// Every field the shipped template carries arrives correctly mapped with
// the default json_mapping, from JVMs running real Log4j2.
func TestRealLog4j2Sender(t *testing.T) {
	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-e2e", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	a := &agent{t, cs}

	// logcreel.project: one project. logcreel.run: unset on node-a and
	// node-b (one automatic run, closed now that both JVMs have exited),
	// set on node-c (ext:par1). logcreel.node: two nodes in r1.
	runs := a.call("list_runs", nil)
	lines := strings.Split(runs, "\n")
	if len(lines) != 3 || lines[0] != "project e2e" {
		t.Fatalf("list_runs:\n%s", runs)
	}
	r1 := strings.Split(lines[1], "  ")
	ext := strings.Split(lines[2], "  ")
	if len(r1) != 7 || r1[0] != "r1" || r1[2] != "closed" || r1[3] != "auto" || r1[4] != "10 entries" || r1[5] != "last #10" || r1[6] != "node-a,node-b" {
		t.Errorf("r1 = %q", r1)
	}
	if len(ext) != 7 || ext[0] != "ext:par1" || ext[2] != "closed" || ext[3] != "external" || ext[4] != "5 entries" || ext[6] != "node-c" {
		t.Errorf("ext run = %q", ext)
	}

	// The readiness check: how many nodes logged that they started, by
	// count per node.
	ready := map[string]any{"run_id": "r1", "min_level": "INFO", "pattern": "Started OrderService", "output": "count"}
	count := strings.Split(a.call("grep_logs", ready), "\n")
	if len(count) != 2 || !strings.HasPrefix(count[0], "run r1 project e2e ") ||
		(count[1] != "2 matches: node-a 1, node-b 1" && count[1] != "2 matches: node-b 1, node-a 1") {
		t.Errorf("readiness check on r1 = %q", count)
	}
	ready["run_id"] = "ext:par1"
	if out := a.call("grep_logs", ready); !strings.HasSuffix(out, "\n1 matches: node-c 1") {
		t.Errorf("readiness check on ext:par1:\n%s", out)
	}
	ready["pattern"] = "started orderservice" // case-sensitive
	if out := a.call("grep_logs", ready); !strings.HasSuffix(out, "\n0 matches") {
		t.Errorf("readiness check for a pattern never logged:\n%s", out)
	}
	failed := "  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused"

	// The two nodes are told apart by logcreel.node.
	for _, node := range []string{"node-a", "node-b"} {
		out := a.call("grep_logs", map[string]any{"run_id": "r1", "nodes": []string{node}})
		other := map[string]string{"node-a": "node-b", "node-b": "node-a"}[node]
		if strings.Contains(out, " "+other+"  ") {
			t.Errorf("nodes filter %s returned entries of %s", node, other)
		}
		contains(t, out,
			" INFO "+node+"  Started OrderService on "+node,
			" WARN "+node+"  Connection pool is low on "+node,
			" INFO "+node+"  Order 778 accepted  [+2 lines]",
			" ERROR "+node+"  Order 778 failed on "+node+failed+"\n",
			" INFO "+node+"  Finished on "+node+"\n5 matches, 5 shown")
		if n := len(idRE.FindAllString(out, -1)); n != 5 {
			t.Errorf("%s: %d entries, want 5 (the debug line is not sent)", node, n)
		}
	}

	// service.name.
	if out := a.call("grep_logs", map[string]any{"run_id": "r1", "service_name": "billing"}); strings.Contains(out, " node-a  ") || !strings.Contains(out, " node-b  ") {
		t.Errorf("service_name filter:\n%s", out)
	}
	// trace.id.
	if out := a.call("grep_logs", map[string]any{"run_id": "r1", "trace_id": "trace-node-a"}); strings.Contains(out, " node-b  ") || len(idRE.FindAllString(out, -1)) != 5 {
		t.Errorf("trace_id filter:\n%s", out)
	}

	// The error search: a logged exception with a Caused by chain is one
	// line with its exception and its root cause.
	errs := a.call("grep_logs", map[string]any{"run_id": "r1", "min_level": "ERROR", "nodes": []string{"node-a"}})
	contains(t, errs, " ERROR node-a  Order 778 failed on node-a"+failed+"\n1 matches, 1 shown")
	both := a.call("grep_logs", map[string]any{"run_id": "r1", "min_level": "ERROR"})
	contains(t, both, " ERROR node-a  Order 778 failed on node-a"+failed+"\n", " ERROR node-b  Order 778 failed on node-b"+failed+"\n", "\n2 matches, 2 shown")
	if strings.Contains(both, "note:") || len(strings.Split(both, "\n")) != 4 {
		t.Errorf("error search:\n%s", both)
	}
	if out := a.call("grep_logs", map[string]any{"run_id": "r1", "min_level": "WARN"}); len(idRE.FindAllString(out, -1)) != 4 {
		t.Errorf("min_level WARN: want 2 warnings and 2 errors:\n%s", out)
	}
	// The pattern reaches everything shown of an entry: the exception
	// type and message Log4j2 sent, the root cause, a stack frame and a
	// key=value line.
	for pattern, want := range map[string]string{
		"IllegalStateException": "2 matches: ", "pool exhausted": "2 matches: ", "Pool Exhausted": "0 matches",
		"ConnectException": "2 matches: ", "at com.example.OrderDemo.connect(": "2 matches: ",
		"labels.tenant=acme": "10 matches: ", "log.logger=com.example.OrderService": "10 matches: ",
	} {
		if out := a.call("grep_logs", map[string]any{"run_id": "r1", "pattern": pattern, "output": "count"}); !strings.Contains(out, "\n"+want) {
			t.Errorf("pattern %q: want %q:\n%s", pattern, want, out)
		}
	}
	// pattern ConnectException, the root cause, finds the run's errors.
	if out := a.call("grep_logs", map[string]any{"run_id": "r1", "pattern": "ConnectException"}); out != both {
		t.Errorf("pattern ConnectException:\n%s\nwant the run's errors:\n%s", out, both)
	}
	// A trap on the run catches the first of them on node-b, and
	// check_log_traps of that run shows it.
	trap := a.call("set_log_trap", map[string]any{"run_id": "r1", "pattern": "ConnectException", "nodes": []string{"node-b"}})
	contains(t, trap, `t1 [run r1, nodes node-b, pattern "ConnectException"] caught in r1: #`, " ERROR node-b  Order 778 failed on node-b"+failed)
	if strings.Contains(trap, "more)") || strings.Contains(trap, "\n") {
		t.Errorf("the trap line, want one line and no later match:\n%s", trap)
	}
	if out := a.call("check_log_traps", map[string]any{"run_id": "r1"}); out != "project e2e\n"+trap {
		t.Errorf("check_log_traps:\n%s\nwant the project and the trap line:\n%s", out, trap)
	}

	// The error entry in full: its text (§4.2), not the JSON it arrived as.
	id := firstID(t, errs)
	detail := a.call("get_log_detail", map[string]any{"run_id": "r1", "log_id": id})
	dl := strings.Split(detail, "\n")
	if len(dl) < 6 || !strings.HasPrefix(dl[0], "run r1 project e2e ") || dl[1] != "#"+strconv.Itoa(id) {
		t.Fatalf("get_log_detail:\n%s", detail)
	}
	// The first line: the template's @timestamp with its date, the
	// level, logcreel.node and service.name.
	if len(dl[2]) < 23 || dl[2][23:] != " ERROR node-a orders" {
		t.Errorf("first line of the text = %q", dl[2])
	} else {
		stamp, err := time.ParseInLocation("2006-01-02 15:04:05.000", dl[2][:23], time.Local)
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(stamp); d < 0 || d > 10*time.Minute {
			t.Errorf("the time shown, %v, is %v from now", stamp, d)
		}
		// The entry line carries the same time.
		contains(t, errs, "\n#"+strconv.Itoa(id)+" "+dl[2][11:23]+" ERROR node-a  ")
	}
	// The message, then the stack trace as Log4j2 wrote it.
	contains(t, detail,
		" ERROR node-a orders\nOrder 778 failed on node-a\njava.lang.IllegalStateException: pool exhausted\n\tat com.example.OrderDemo.place(",
		"\nCaused by: java.net.ConnectException: Connection refused\n\tat com.example.OrderDemo.connect(",
		"\n\t... 1 more\necs.version=1.2.0\n")
	// Then every other field as key=value, each once. What the lines
	// above show (@timestamp, log.level, logcreel.node, service.name,
	// the message, the stack trace, and the exception type and message
	// the trace begins with) is not repeated; trace.id is written;
	// logcreel.project and logcreel.run are not.
	fields := map[string]string{}
	trace := strings.Index(detail, "\n\t... 1 more\n") + len("\n\t... 1 more\n")
	for _, l := range strings.Split(detail[trace:], "\n") {
		k, v, ok := strings.Cut(l, "=")
		if _, twice := fields[k]; !ok || twice {
			t.Errorf("line %q after the stack trace is not a key=value line seen once", l)
		}
		fields[k] = v
	}
	want := map[string]string{
		"ecs.version": "1.2.0", "process.thread.name": "main", "log.logger": "com.example.OrderService",
		"labels.tenant": "acme", "labels.trace.id": "trace-node-a", "trace.id": "trace-node-a",
	}
	if !reflect.DeepEqual(fields, want) {
		t.Errorf("key=value lines = %q, want %q", fields, want)
	}
	// Nothing of the JSON is kept or shown.
	for _, gone := range []string{"raw:", `{"`, `"message"`, `":"`} {
		if strings.Contains(detail, gone) {
			t.Errorf("get_log_detail still shows %q of the received line", gone)
		}
	}

	// The multi-line message arrives whole.
	accepted := a.call("grep_logs", map[string]any{"run_id": "r1", "pattern": "accepted", "nodes": []string{"node-b"}})
	contains(t, a.call("get_log_detail", map[string]any{"run_id": "r1", "log_id": firstID(t, accepted)}),
		" INFO node-b billing\nOrder 778 accepted\nitems: 3\ntotal: 42.00\necs.version=1.2.0\n")

	// The context of node-a's error is node-a's own entries.
	around := a.call("get_surrounding_logs", map[string]any{"run_id": "r1", "around": id, "nodes": []string{"node-a"}})
	contains(t, around, "  Started OrderService on node-a", "  Connection pool is low on node-a", "  Finished on node-a")

	// logcreel.run set: the third JVM's logs are in ext:par1. It sets no
	// logcreel.service, so service.name arrives empty and counts as absent.
	par := a.call("grep_logs", map[string]any{"run_id": "ext:par1", "min_level": "ERROR"})
	contains(t, par, "run ext:par1 project e2e ", " ERROR node-c  Order 778 failed on node-c"+failed+"\n1 matches, 1 shown")
	parDetail := a.call("get_log_detail", map[string]any{"run_id": "ext:par1", "log_id": firstID(t, par)})
	contains(t, parDetail,
		"run ext:par1 project e2e ", " ERROR node-c -\nOrder 778 failed on node-c\n")
	if strings.Contains(parDetail, "logcreel.") {
		t.Errorf("get_log_detail of the ext:par1 entry has a logcreel. line:\n%s", parDetail)
	}

	// A trap on the closed run named explicitly: it catches the first
	// match and counts the other node's.
	contains(t, a.call("set_log_trap", map[string]any{"run_id": "r1", "pattern": `Finished on node-[ab]`, "regex": true}),
		"t2 [run r1, regex \"Finished on node-[ab]\"] caught in r1: #", "  (+1 more)")
	contains(t, a.call("check_log_traps", map[string]any{"project_id": "e2e", "run_id": "r1"}), "project e2e\nt1 [", "\nt2 [")
}
