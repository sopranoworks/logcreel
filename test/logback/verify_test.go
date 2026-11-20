//go:build logback

package logback

import (
	"context"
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

// What LogstashEncoder sends from JVMs running real Logback arrives
// correctly mapped with the default json_mapping (§9.1).
func TestRealLogbackSender(t *testing.T) {
	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-e2e", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	a := &agent{t, cs}

	// customFields: logcreel.project names the project and logcreel.node
	// the two nodes of its one automatic run, closed now that both JVMs
	// have exited.
	runs := a.call("list_runs", nil)
	lines := strings.Split(runs, "\n")
	if len(lines) != 2 || lines[0] != "project e2e" {
		t.Fatalf("list_runs:\n%s", runs)
	}
	r1 := strings.Split(lines[1], "  ")
	if len(r1) != 7 || r1[0] != "r1" || r1[2] != "closed" || r1[3] != "auto" || r1[4] != "10 entries" || r1[5] != "last #10" || r1[6] != "node-a,node-b" {
		t.Errorf("r1 = %q", r1)
	}

	// Level, message and node: the entry lines of each node.
	failed := "  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused"
	for _, node := range []string{"node-a", "node-b"} {
		out := a.call("grep_logs", map[string]any{"nodes": []string{node}})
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
	if out := a.call("grep_logs", map[string]any{"min_level": "WARN"}); len(idRE.FindAllString(out, -1)) != 4 {
		t.Errorf("min_level WARN: want 2 warnings and 2 errors:\n%s", out)
	}
	if out := a.call("grep_logs", map[string]any{"min_level": "INFO", "pattern": "Started OrderService", "output": "count"}); !strings.HasSuffix(out, "\n2 matches: node-a 1, node-b 1") && !strings.HasSuffix(out, "\n2 matches: node-b 1, node-a 1") {
		t.Errorf("readiness check:\n%s", out)
	}

	// An exception with a Caused by chain: LogstashEncoder sends only
	// stack_trace, so the entry line takes "! ..." from the trace's
	// first line and "<- ..." from its root cause.
	errs := a.call("grep_logs", map[string]any{"min_level": "ERROR", "nodes": []string{"node-a"}})
	contains(t, errs, " ERROR node-a  Order 778 failed on node-a"+failed+"\n1 matches, 1 shown")
	both := a.call("grep_logs", map[string]any{"min_level": "ERROR"})
	contains(t, both, " ERROR node-a  Order 778 failed on node-a"+failed+"\n", " ERROR node-b  Order 778 failed on node-b"+failed+"\n", "\n2 matches, 2 shown")
	// grep_logs finds it by the root cause.
	if out := a.call("grep_logs", map[string]any{"pattern": "ConnectException"}); out != both {
		t.Errorf("pattern ConnectException:\n%s\nwant the run's errors:\n%s", out, both)
	}
	if out := a.call("grep_logs", map[string]any{"pattern": "Connection refused", "output": "count"}); !strings.Contains(out, "\n2 matches: ") {
		t.Errorf("pattern Connection refused:\n%s", out)
	}

	// get_log_detail shows the entry's text: the first line from
	// @timestamp, level and logcreel.node (no service is sent), the
	// message, then the trace as Logback wrote it.
	id := firstID(t, errs)
	detail := a.call("get_log_detail", map[string]any{"log_id": id})
	dl := strings.Split(detail, "\n")
	if len(dl) < 6 || !strings.HasPrefix(dl[0], "run r1 project e2e ") || dl[1] != "#"+strconv.Itoa(id) {
		t.Fatalf("get_log_detail:\n%s", detail)
	}
	if len(dl[2]) < 23 || dl[2][23:] != " ERROR node-a -" {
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
	contains(t, detail,
		" ERROR node-a -\nOrder 778 failed on node-a\njava.lang.IllegalStateException: pool exhausted\n\tat com.example.OrderDemo.place(",
		"\nCaused by: java.net.ConnectException: Connection refused\n\tat com.example.OrderDemo.connect(")
	// Logger and thread are key=value lines of the text, each once,
	// under the names LogstashEncoder gives them; what the lines above
	// show, and the project, is not repeated.
	for _, line := range []string{"logger_name=com.example.OrderService", "thread_name=main"} {
		if n := strings.Count(detail, "\n"+line); n != 1 {
			t.Errorf("%d lines %q, want 1", n, line)
		}
	}
	for _, gone := range []string{"stack_trace=", "\nlevel=", "\nmessage=", "@timestamp=", "logcreel.", `{"`, `":"`} {
		if strings.Contains(detail, gone) {
			t.Errorf("get_log_detail shows %q", gone)
		}
	}
	// The pattern reaches those lines.
	for pattern, want := range map[string]string{
		"logger_name=com.example.OrderService": "10 matches: ", "thread_name=main": "10 matches: ",
		"at com.example.OrderDemo.connect(": "2 matches: ", "IllegalStateException": "2 matches: ",
	} {
		if out := a.call("grep_logs", map[string]any{"pattern": pattern, "output": "count"}); !strings.Contains(out, "\n"+want) {
			t.Errorf("pattern %q: want %q:\n%s", pattern, want, out)
		}
	}

	// The multi-line message arrives whole.
	accepted := a.call("grep_logs", map[string]any{"pattern": "accepted", "nodes": []string{"node-b"}})
	contains(t, a.call("get_log_detail", map[string]any{"log_id": firstID(t, accepted)}),
		" INFO node-b -\nOrder 778 accepted\nitems: 3\ntotal: 42.00\n")

	// The context of node-a's error is node-a's own entries.
	around := a.call("get_surrounding_logs", map[string]any{"around": id, "nodes": []string{"node-a"}})
	contains(t, around, "  Started OrderService on node-a", "  Connection pool is low on node-a", "  Finished on node-a")
}
