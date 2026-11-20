package daemon_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/config"
)

const flowedNote = "; only errors and their context remain there"

// sparse starts a daemon whose project "shop" has a run r1 of twelve
// entries of which the general bucket holds the last six, #7..#12. The
// errors are #2, #5 and #9; each keeps the entry of the same node before
// it as context: #1, #4 and #7. #8 and #10 are node-b's. So the held
// entries are #1 #2 #4 #5 and #7..#12; #3 and #6 have flowed out.
func sparse(t *testing.T) (*env, *sender) {
	t.Helper()
	e := start(t, func(c *config.Config) {
		c.Storage.GeneralBucketBytes = 1200 // six entries of 200 bytes
		c.Storage.ContextBefore, c.Storage.ContextAfter = 1, 0
	})
	s := e.dial()
	for i := 1; i <= 12; i++ {
		level, node, svc, trace := "INFO", "node-a", "orders", "t-1"
		if i == 2 || i == 5 || i == 9 {
			level = "ERROR"
		}
		if i == 8 || i == 10 {
			node, svc, trace = "node-b", "stock", "t-2"
		}
		s.send(sized(200, "logcreel.project", "shop", "logcreel.node", node, "log.level", level,
			"message", fmt.Sprint("m", i), "service.name", svc, "trace.id", trace))
	}
	e.awaitLast("shop", "r1", 12)
	return e, s
}

// flow sends n more entries of 200 bytes, without a level, from node-b
// to project shop.
func flow(s *sender, n int) {
	for i := 0; i < n; i++ {
		s.send(sized(200, "logcreel.project", "shop", "logcreel.node", "node-b", "message", "flow"))
	}
}

// tail returns what follows the entry lines of an answer: the match line
// and the note, or whichever of them is there.
func tail(text string) string {
	var out []string
	for _, l := range lines(text)[1:] {
		if !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// checker returns a function that calls a tool on project shop and
// compares the log_ids of the entry lines, in the order shown, and the
// lines after them.
func checker(t *testing.T, e *env) func(tool string, args M, wantIDs, wantTail string) {
	return func(tool string, args M, wantIDs, wantTail string) {
		t.Helper()
		if args == nil {
			args = M{}
		}
		args["project_id"] = "shop"
		out := e.call(tool, args)
		if got := idString(out); got != wantIDs {
			t.Errorf("%s %v: log_ids %q, want %q", tool, args, got, wantIDs)
		}
		if got := tail(out); got != wantTail {
			t.Errorf("%s %v: ends with %q, want %q", tool, args, got, wantTail)
		}
		for _, gone := range []string{"held:", "shown:", "flowed:", "all from"} {
			if strings.Contains(out, gone) {
				t.Errorf("%s %v: output has %q:\n%s", tool, args, gone, out)
			}
		}
	}
}

// §8.3, §7: the readiness check. grep_logs with min_level INFO, a pattern
// and output count answers how many matches each node has, in order of
// first match, or "0 matches".
func TestReadinessCheckByCount(t *testing.T) {
	e := start(t, nil)
	a, b, c := e.dial(), e.dial(), e.dial()
	ready := M{"min_level": "INFO", "pattern": "Server ready", "output": "count"}

	b.send(ev("shop", "node-b", "INFO", "booting"), ev("shop", "node-b", "DEBUG", "Server ready soon"))
	e.awaitLast("shop", "r1", 2)
	header := "run r1 project shop started " + e.runs("shop")["r1"][colStarted] + " open"
	if got, want := e.call("grep_logs", ready), header+"\n0 matches"; got != want {
		t.Errorf("nothing ready yet: %q, want %q", got, want)
	}

	b.send(ev("shop", "node-b", "INFO", "Server ready on 8082"))
	e.awaitLast("shop", "r1", 3)
	a.send(ev("shop", "node-a", "INFO", "Server ready on 8081"))
	e.awaitLast("shop", "r1", 4)
	if got, want := e.call("grep_logs", ready), header+"\n2 matches: node-b 1, node-a 1"; got != want {
		t.Errorf("two of three ready: %q, want %q", got, want)
	}

	c.send(ev("shop", "node-c", "WARN", "Server ready on 8083, with warnings"))
	e.awaitLast("shop", "r1", 5)
	if got, want := e.call("grep_logs", ready), header+"\n3 matches: node-b 1, node-a 1, node-c 1"; got != want {
		t.Errorf("all three ready: %q, want %q", got, want)
	}
	// A node that logs it twice is counted twice; the order stays that of
	// each node's first match.
	a.send(ev("shop", "node-a", "INFO", "Server ready on 8081 again"))
	e.awaitLast("shop", "r1", 6)
	if got, want := e.call("grep_logs", ready), header+"\n4 matches: node-b 1, node-a 2, node-c 1"; got != want {
		t.Errorf("counted per node: %q, want %q", got, want)
	}

	// The count obeys every filter; count mode shows no entry lines and
	// is not cut by the count parameter. Without a pattern or a level it
	// counts every entry.
	for _, c := range []struct {
		extra M
		want  string
	}{
		{M{"min_level": "WARN"}, "1 matches: node-c 1"},
		{M{"min_level": "DEBUG"}, "5 matches: node-b 2, node-a 2, node-c 1"},
		{M{"nodes": []string{"node-a"}}, "2 matches: node-a 2"},
		{M{"newer_than": 3, "nodes": []string{"node-a", "node-c"}}, "3 matches: node-a 2, node-c 1"},
		{M{"newer_than": 6}, "0 matches"},
		{M{"pattern": "server ready"}, "0 matches"},
		{M{"pattern": "booting"}, "1 matches: node-b 1"},
		{M{"pattern": `ready on 808[12]`, "regex": true}, "3 matches: node-b 1, node-a 2"},
		{M{"count": 1}, "4 matches: node-b 1, node-a 2, node-c 1"},
		{M{"run_id": "r1", "project_id": "shop"}, "4 matches: node-b 1, node-a 2, node-c 1"},
		{M{"pattern": nil, "min_level": nil}, "6 matches: node-b 3, node-a 2, node-c 1"},
	} {
		args := M{}
		for k, v := range ready {
			args[k] = v
		}
		for k, v := range c.extra {
			if v == nil {
				delete(args, k)
			} else {
				args[k] = v
			}
		}
		if got := e.call("grep_logs", args); got != header+"\n"+c.want {
			t.Errorf("%v: %q, want %q", c.extra, got, c.want)
		}
	}
	if got := e.fail("grep_logs", M{"output": "summary"}); got != `error: output "summary" is not one of lines, count` {
		t.Errorf("output summary: %q", got)
	}
}

// §8.3: min_level, pattern (the entry's text and its headline; a
// case-sensitive substring), regex, and trace_id.
func TestGrepFilters(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("shop", "node-a", "DEBUG", "Order 1 received", "trace.id", "t-1"),
		ev("shop", "node-a", "INFO", "order 1 accepted (a.b)", "trace.id", "t-1"),
		ev("shop", "node-b", "WARN", "Stock is low", "trace.id", "t-10"),
		ev("shop", "node-a", "ERROR", "Request failed", "trace.id", "t-1",
			"error.type", "java.lang.IllegalStateException", "error.message", "Pool exhausted"),
		ev("shop", "node-b", "ERROR", "Request failed", "trace.id", "t-2",
			"error.type", "java.sql.SQLTransientException", "error.message", "deadlock detected"),
		ev("shop", "node-b", "FATAL", "Shutting down"),
	)
	e.awaitLast("shop", "r1", 6)
	check := checker(t, e)
	all := func(n int) string { return fmt.Sprintf("%d matches, %d shown", n, n) }

	// min_level: at this level or above; any case.
	check("grep_logs", nil, "1 2 3 4 5 6", all(6))
	check("grep_logs", M{"min_level": "DEBUG"}, "1 2 3 4 5 6", all(6))
	check("grep_logs", M{"min_level": "INFO"}, "2 3 4 5 6", all(5))
	check("grep_logs", M{"min_level": "warn"}, "3 4 5 6", all(4))
	check("grep_logs", M{"min_level": "ERROR"}, "4 5 6", all(3))
	check("grep_logs", M{"min_level": "FATAL"}, "6", all(1))

	// pattern: everything shown of an entry, its text and its headline.
	check("grep_logs", M{"pattern": "Order 1"}, "1", all(1))                          // message
	check("grep_logs", M{"pattern": "IllegalState"}, "4", all(1))                     // exception type
	check("grep_logs", M{"pattern": "java."}, "4 5", all(2))                          // exception type
	check("grep_logs", M{"pattern": "deadlock"}, "5", all(1))                         // exception message
	check("grep_logs", M{"pattern": "Request failed"}, "4 5", all(2))                 // message
	check("grep_logs", M{"pattern": "e"}, "1 2 3 4 5 6", all(6))                      // every text has one
	check("grep_logs", M{"pattern": ""}, "1 2 3 4 5 6", all(6))                       // the empty substring
	check("grep_logs", M{"pattern": "node-a"}, "1 2 4", all(3))                       // the node, on the first line
	check("grep_logs", M{"pattern": " ERROR node-b -"}, "5", all(1))                  // the first line of the text
	check("grep_logs", M{"pattern": "error.message=deadlock detected"}, "5", all(1))  // a key=value line
	check("grep_logs", M{"pattern": "logcreel.project=shop"}, "", all(0))             // the project is not a key=value line
	check("grep_logs", M{"pattern": "failed  ! java.sql.SQLTransient"}, "5", all(1))  // the headline
	check("grep_logs", M{"pattern": "Request failed\nerror.message="}, "4 5", all(2)) // the text is one text
	check("grep_logs", M{"pattern": "t-1"}, "1 2 3 4", all(4))                        // the trace id, a key=value line
	check("grep_logs", M{"pattern": "failedjava"}, "", all(0))                        // nothing shown reads so
	check("grep_logs", M{"pattern": `"message"`}, "", all(0))                         // not the JSON it arrived as
	// Case-sensitive.
	check("grep_logs", M{"pattern": "order 1"}, "2", all(1))
	check("grep_logs", M{"pattern": "ORDER 1"}, "", all(0))
	check("grep_logs", M{"pattern": "pool exhausted"}, "", all(0))
	check("grep_logs", M{"pattern": "illegalstate"}, "", all(0))
	// Without regex the pattern is plain text.
	check("grep_logs", M{"pattern": "a.b"}, "2", all(1))
	check("grep_logs", M{"pattern": "Order|Stock"}, "", all(0))

	// regex: Go RE2, (?i) for case-insensitive.
	check("grep_logs", M{"pattern": "Order|Stock", "regex": true}, "1 3", all(2))
	check("grep_logs", M{"pattern": "order 1", "regex": true}, "2", all(1))
	check("grep_logs", M{"pattern": "(?i)order 1", "regex": true}, "1 2", all(2))
	check("grep_logs", M{"pattern": "(?i)POOL EXHAUSTED", "regex": true}, "4", all(1))
	check("grep_logs", M{"pattern": `(?m)^error\.type=java\.sql\.\w+Exception$`, "regex": true}, "5", all(1))
	check("grep_logs", M{"pattern": `(?m)^(Request failed|Shutting down)$`, "regex": true}, "4 5 6", all(3))
	check("grep_logs", M{"pattern": `^(Request failed|Shutting down)$`, "regex": true}, "4 5 6", all(3)) // ^ and $ are the ends of each line
	check("grep_logs", M{"pattern": "a.c"}, "", all(0))
	check("grep_logs", M{"pattern": "a.c", "regex": true}, "2", all(1)) // "accepted"
	check("grep_logs", M{"pattern": "Order 1", "regex": false}, "1", all(1))
	for _, args := range []M{{"pattern": "(unclosed", "regex": true}, {"pattern": "(unclosed", "regex": true, "output": "count"}} {
		if got := e.fail("grep_logs", args); !strings.HasPrefix(got, "error: invalid regex: ") {
			t.Errorf("%v: %q", args, got)
		}
	}
	check("grep_logs", M{"pattern": "(unclosed"}, "", all(0)) // plain text without regex

	// trace_id: exact.
	check("grep_logs", M{"trace_id": "t-1"}, "1 2 4", all(3))
	check("grep_logs", M{"trace_id": "t-10"}, "3", all(1))
	check("grep_logs", M{"trace_id": "t-"}, "", all(0))
	check("grep_logs", M{"trace_id": "T-1"}, "", all(0))

	// Together, with the common filters.
	check("grep_logs", M{"min_level": "ERROR", "pattern": "Request", "trace_id": "t-1"}, "4", all(1))
	check("grep_logs", M{"min_level": "ERROR", "nodes": []string{"node-b"}}, "5 6", all(2))
	check("grep_logs", M{"min_level": "WARN", "pattern": "(?i)exception", "regex": true, "nodes": []string{"node-b"}}, "5", all(1))
	if got := e.fail("grep_logs", M{"level": "ERROR"}); got != `error: invalid arguments: unknown field "level"` {
		t.Errorf("level: %q", got)
	}
	if got := e.fail("grep_logs", M{"keyword": "x"}); got != `error: invalid arguments: unknown field "keyword"` {
		t.Errorf("keyword: %q", got)
	}
	// query_errors and query_logs are gone.
	for _, tool := range []string{"query_errors", "query_logs"} {
		res, err := e.a.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: M{"project_id": "shop"}})
		if err == nil && !res.IsError {
			t.Errorf("%s still answers", tool)
		}
	}
}

// §8.3, §7: newer_than and count, and the three forms of the match line.
func TestNewerThanCountAndMatchLine(t *testing.T) {
	e, _ := sparse(t)
	check := checker(t, e)
	note := "\nnote: #3-#6 have partly flowed out" + flowedNote

	// Every match shown.
	check("grep_logs", nil, "1 2 4 5 7 8 9 10 11 12", "10 matches, 10 shown"+note)
	check("grep_logs", M{"count": 10}, "1 2 4 5 7 8 9 10 11 12", "10 matches, 10 shown"+note)
	check("grep_logs", M{"min_level": "ERROR"}, "2 5 9", "3 matches, 3 shown"+note)
	check("grep_logs", M{"pattern": "no such text"}, "", "0 matches, 0 shown"+note)
	// Cut by count without newer_than: the newest.
	check("grep_logs", M{"count": 9}, "2 4 5 7 8 9 10 11 12", "10 matches, newest 9 shown"+note)
	check("grep_logs", M{"count": 3}, "10 11 12", "10 matches, newest 3 shown"+note)
	check("grep_logs", M{"count": 1}, "12", "10 matches, newest 1 shown"+note)
	check("grep_logs", M{"min_level": "ERROR", "count": 2}, "5 9", "3 matches, newest 2 shown"+note)
	check("grep_logs", M{"nodes": []string{"node-a"}, "count": 2}, "11 12", "8 matches, newest 2 shown"+note)
	// newer_than: only entries above it; cut by count, the first above
	// it, so nothing between it and them is skipped.
	check("grep_logs", M{"newer_than": 2}, "4 5 7 8 9 10 11 12", "8 matches, 8 shown"+note)
	check("grep_logs", M{"newer_than": 2, "count": 2}, "4 5", "8 matches, first 2 after #2 shown"+note)
	check("grep_logs", M{"newer_than": 0, "count": 3}, "1 2 4", "10 matches, first 3 after #0 shown"+note)
	check("grep_logs", M{"newer_than": 7, "count": 4}, "8 9 10 11", "5 matches, first 4 after #7 shown")
	check("grep_logs", M{"newer_than": 7, "count": 5}, "8 9 10 11 12", "5 matches, 5 shown")
	check("grep_logs", M{"newer_than": 11, "count": 4}, "12", "1 matches, 1 shown")
	check("grep_logs", M{"newer_than": 12, "count": 4}, "", "0 matches, 0 shown")
	check("grep_logs", M{"newer_than": 0, "min_level": "ERROR", "count": 2}, "2 5", "3 matches, first 2 after #0 shown"+note)
	check("grep_logs", M{"newer_than": 5, "min_level": "ERROR", "count": 2}, "9", "1 matches, 1 shown\nnote: #6-#6 have partly flowed out"+flowedNote)
	check("grep_logs", M{"newer_than": 0, "count": 1, "nodes": []string{"node-b"}}, "8", "2 matches, first 1 after #0 shown"+note)
	// A position is any integer: one that has flowed out, one above the
	// run's last, a negative one.
	check("grep_logs", M{"newer_than": 3}, "4 5 7 8 9 10 11 12", "8 matches, 8 shown\nnote: #6-#6 have partly flowed out"+flowedNote)
	check("grep_logs", M{"newer_than": 6}, "7 8 9 10 11 12", "6 matches, 6 shown")
	check("grep_logs", M{"newer_than": 99}, "", "0 matches, 0 shown")
	check("grep_logs", M{"newer_than": -5}, "1 2 4 5 7 8 9 10 11 12", "10 matches, 10 shown"+note)
	check("grep_logs", M{"newer_than": -5, "count": 2}, "1 2", "10 matches, first 2 after #-5 shown"+note)

	if got := e.fail("grep_logs", M{"count": 0}); got != "error: count must be at least 1" {
		t.Errorf("count 0: %q", got)
	}
	e.fail("grep_logs", M{"newer_than": 1.5})
	for _, gone := range []string{"since_id", "limit", "include_warn"} {
		if got := e.fail("grep_logs", M{gone: 1}); got != fmt.Sprintf(`error: invalid arguments: unknown field %q`, gone) {
			t.Errorf("%s: %q", gone, got)
		}
	}
}

// §7: the entry line carries the exception after "!" and the root cause
// after "<-", when the entry has them.
func TestEntryLineTails(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("p", "n", "INFO", "nothing wrong"),
		ev("p", "n", "ERROR", "Order 778 failed", "error.type", "java.lang.IllegalStateException",
			"error.message", "pool exhausted", "error.stack_trace", javaTrace),
		ev("p", "n", "ERROR", "no cause", "error.type", "java.lang.RuntimeException", "error.message", "plain",
			"error.stack_trace", "java.lang.RuntimeException: plain\n\tat com.example.A.a(A.java:1)\n"),
		ev("p", "n", "WARN", "type only", "error.type", "java.util.concurrent.TimeoutException"),
		ev("p", "n", "ERROR", "trace only", "error.stack_trace",
			"java.lang.Error: bare\n\tat com.example.A.a(A.java:1)\nCaused by: java.lang.Exception: last line"),
		ev("p", "n", "ERROR", "first line\nsecond line\nthird line", "error.type", "java.io.IOException",
			"error.message", "disk full\nwhile writing segment 7", "error.stack_trace",
			"java.io.IOException: disk full\n\tat com.example.A.a(A.java:1)\nCaused by: java.io.SyncFailedException: sync failed\n\tat com.example.B.b(B.java:2)\n"),
		`{"logcreel.project":"p","logcreel.node":"n","log.level":"ERROR","message":"array trace",`+
			`"error.type":"java.lang.IllegalStateException","error.message":"pool exhausted","error.stack_trace":[`+
			`{"class":"com.example.Pool","method":"take","file":"Pool.java","line":88},`+
			`"Caused by: java.lang.Exception: reads like a cause"]}`,
		ev("p", "n", "ERROR", "", "error.type", "java.lang.Error"),
	)
	e.awaitLast("p", "r1", 8)
	want := []string{
		" INFO n  nothing wrong",
		" ERROR n  Order 778 failed  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused",
		" ERROR n  no cause  ! java.lang.RuntimeException: plain",
		" WARN n  type only  ! java.util.concurrent.TimeoutException",
		" ERROR n  trace only  ! java.lang.Error: bare  <- java.lang.Exception: last line",
		" ERROR n  first line  [+2 lines]  ! java.io.IOException: disk full  <- java.io.SyncFailedException: sync failed",
		" ERROR n  array trace  ! java.lang.IllegalStateException: pool exhausted",
		" ERROR n    ! java.lang.Error",
	}
	lineRE := regexp.MustCompile(`^#(\d+) \d\d:\d\d:\d\d\.\d\d\d( .*)$`)
	for _, tool := range []string{"grep_logs", "get_surrounding_logs"} {
		args := M{}
		if tool == "get_surrounding_logs" {
			args = M{"around": 1, "after": 10}
		}
		got := lines(e.call(tool, args))
		if len(got) < 9 {
			t.Fatalf("%s: %q", tool, got)
		}
		for i, w := range want {
			m := lineRE.FindStringSubmatch(got[i+1])
			if m == nil || m[1] != fmt.Sprint(i+1) || m[2] != w {
				t.Errorf("%s line %d:\n got %q\nwant #%d <time>%s", tool, i+1, got[i+1], i+1, w)
			}
		}
	}
	// wait_for_log answers with the same line.
	out := e.call("wait_for_log", M{"pattern": "Order 778 failed"})
	if l := lines(out); len(l) != 2 || !strings.HasSuffix(l[1], want[1]) {
		t.Errorf("wait_for_log: %q", out)
	}
}

// §7, §8.3: grep_logs ends with a note only when the log_ids it searched,
// 1 or newer_than + 1 up to the run's last, include some that have flowed
// out; the note gives the lowest and the highest of them.
func TestGrepNote(t *testing.T) {
	e, s := sparse(t)
	check := checker(t, e)
	note := func(a, b int) string {
		return fmt.Sprintf("\nnote: #%d-#%d have partly flowed out%s", a, b, flowedNote)
	}

	// Present: #3 and #6 have flowed out.
	check("grep_logs", nil, "1 2 4 5 7 8 9 10 11 12", "10 matches, 10 shown"+note(3, 6))
	check("grep_logs", M{"newer_than": 0}, "1 2 4 5 7 8 9 10 11 12", "10 matches, 10 shown"+note(3, 6))
	check("grep_logs", M{"newer_than": 2}, "4 5 7 8 9 10 11 12", "8 matches, 8 shown"+note(3, 6))
	check("grep_logs", M{"newer_than": 3}, "4 5 7 8 9 10 11 12", "8 matches, 8 shown"+note(6, 6))
	check("grep_logs", M{"newer_than": 5}, "7 8 9 10 11 12", "6 matches, 6 shown"+note(6, 6))
	// It does not depend on the filters, on count, or on what matched.
	check("grep_logs", M{"min_level": "ERROR", "nodes": []string{"node-b"}}, "", "0 matches, 0 shown"+note(3, 6))
	check("grep_logs", M{"count": 1}, "12", "10 matches, newest 1 shown"+note(3, 6))
	check("grep_logs", M{"output": "count"}, "", "10 matches: node-a 8, node-b 2"+note(3, 6))
	check("grep_logs", M{"output": "count", "newer_than": 4, "pattern": "m9"}, "", "1 matches: node-a 1"+note(6, 6))
	// Absent: nothing searched has flowed out.
	check("grep_logs", M{"newer_than": 6}, "7 8 9 10 11 12", "6 matches, 6 shown")
	check("grep_logs", M{"newer_than": 9}, "10 11 12", "3 matches, 3 shown")
	check("grep_logs", M{"newer_than": 12}, "", "0 matches, 0 shown")
	check("grep_logs", M{"newer_than": 99}, "", "0 matches, 0 shown")
	check("grep_logs", M{"output": "count", "newer_than": 6}, "", "6 matches: node-a 4, node-b 2")

	// A run held whole has no note.
	s.send(ev("whole", "n", "ERROR", "w1"), ev("whole", "n", "INFO", "w2"))
	e.awaitLast("whole", "r1", 2)
	for _, args := range []M{{}, {"newer_than": 0}, {"newer_than": -3}, {"output": "count"}} {
		args["project_id"] = "whole"
		if out := e.call("grep_logs", args); strings.Contains(out, "note:") {
			t.Errorf("%v on a run held whole: %q", args, out)
		}
	}

	// The general bucket flows on: the range grows with it. #8 goes; #7
	// and #9 stay as an error and its context.
	flow(s, 2)
	e.awaitLast("shop", "r1", 14)
	check("grep_logs", nil, "1 2 4 5 7 9 10 11 12 13 14", "11 matches, 11 shown"+note(3, 8))
	check("grep_logs", M{"newer_than": 6}, "7 9 10 11 12 13 14", "7 matches, 7 shown"+note(8, 8))
	check("grep_logs", M{"newer_than": 8}, "9 10 11 12 13 14", "6 matches, 6 shown")

	// The general bucket holds nothing of r1 once another run has filled
	// it: everything above the last error has flowed out.
	e.call("start_new_run", M{"project_id": "shop"})
	flow(s, 6)
	e.awaitLast("shop", "r2", 6)
	r1 := func(args M) M { args["run_id"] = "r1"; return args }
	check("grep_logs", r1(M{}), "1 2 4 5 7 9", "6 matches, 6 shown"+note(3, 14))
	check("grep_logs", r1(M{"newer_than": 9}), "", "0 matches, 0 shown"+note(10, 14))
	check("grep_logs", r1(M{"newer_than": 14}), "", "0 matches, 0 shown")
	check("grep_logs", nil, "1 2 3 4 5 6", "6 matches, 6 shown") // r2 is held whole

	// Nothing of a run is held; and a run that has received nothing has
	// no log_ids to have flowed out.
	e.call("start_new_run", M{"project_id": "shop"})
	flow(s, 6)
	e.awaitLast("shop", "r3", 6)
	check("grep_logs", M{"run_id": "r2"}, "", "0 matches, 0 shown"+note(1, 6))
	check("grep_logs", M{"run_id": "r2", "output": "count"}, "", "0 matches"+note(1, 6))
	e.call("start_new_run", M{"project_id": "shop"})
	check("grep_logs", nil, "", "0 matches, 0 shown")
	check("grep_logs", M{"output": "count"}, "", "0 matches")
}

// §8.5, §7: get_surrounding_logs around any position, in log_id order,
// with a note when the log_ids it looked through include some that have
// flowed out: from the lowest entry returned below around (1 if fewer
// than before were found) to the highest returned above it (the run's
// last if fewer than after were found).
func TestSurroundingLogsAndNote(t *testing.T) {
	e, _ := sparse(t)
	check := checker(t, e)
	tool := "get_surrounding_logs"
	note := func(a, b int) string {
		return fmt.Sprintf("note: #%d-#%d have partly flowed out%s", a, b, flowedNote)
	}

	// At a held entry: it is included. No note: #8..#10 are all held.
	check(tool, M{"around": 9, "before": 1, "after": 1}, "8 9 10", "")
	check(tool, M{"around": 9, "before": 2, "after": 0}, "7 8 9", "")
	check(tool, M{"around": 9, "before": 0, "after": 2}, "9 10 11", "")
	check(tool, M{"around": 9, "before": 0, "after": 0}, "9", "")
	check(tool, M{"around": 10, "before": 3, "after": 2}, "7 8 9 10 11 12", "")
	// The entries found reach across log_ids that have flowed out.
	check(tool, M{"around": 5, "before": 1, "after": 1}, "4 5 7", note(6, 6))
	check(tool, M{"around": 4, "before": 1, "after": 1}, "2 4 5", note(3, 3))
	check(tool, M{"around": 5, "before": 2, "after": 1}, "2 4 5 7", note(3, 6))
	check(tool, M{"around": 9, "before": 3, "after": 1}, "5 7 8 9 10", note(6, 6))
	// At a position with no held entry: its neighbours on both sides.
	check(tool, M{"around": 6, "before": 1, "after": 1}, "5 7", note(6, 6))
	check(tool, M{"around": 3, "before": 2, "after": 2}, "1 2 4 5", note(3, 3))
	check(tool, M{"around": 3, "before": 0, "after": 0}, "", note(3, 3))
	check(tool, M{"around": 5, "before": 0, "after": 0}, "5", "")
	// Fewer than before found: everything from #1 was looked through.
	check(tool, M{"around": 9, "before": 6, "after": 0}, "1 2 4 5 7 8 9", note(3, 6))
	check(tool, M{"around": 9, "before": 7, "after": 0}, "1 2 4 5 7 8 9", note(3, 6))
	check(tool, M{"around": 2, "before": 5, "after": 0}, "1 2", "")
	check(tool, M{"around": 5}, "1 2 4 5 7 8 9 10 11", note(3, 6)) // before 30, after 5
	// Fewer than after found: everything up to the run's last.
	check(tool, M{"around": 4, "before": 0, "after": 30}, "4 5 7 8 9 10 11 12", note(6, 6))
	check(tool, M{"around": 11, "before": 1, "after": 5}, "10 11 12", "")
	// Below the run's first log_id, and above its last.
	check(tool, M{"around": 0, "before": 2, "after": 2}, "1 2", "")
	check(tool, M{"around": 0, "before": 2, "after": 3}, "1 2 4", note(3, 3))
	check(tool, M{"around": -10, "before": 2, "after": 12}, "1 2 4 5 7 8 9 10 11 12", note(3, 6))
	check(tool, M{"around": 13, "before": 2, "after": 2}, "11 12", "")
	check(tool, M{"around": 99, "before": 2, "after": 2}, "11 12", "")
	check(tool, M{"around": 99, "before": 30, "after": 0}, "1 2 4 5 7 8 9 10 11 12", note(3, 6))
	check(tool, M{"around": 99, "before": 0, "after": 5}, "", "")

	// Filters: nodes and service_name. The entry at around is returned
	// only if it matches them.
	check(tool, M{"around": 9, "before": 1, "after": 1, "nodes": []string{"node-b"}}, "8 10", "")
	check(tool, M{"around": 8, "before": 0, "after": 1, "nodes": []string{"node-b"}}, "8 10", "")
	check(tool, M{"around": 9, "before": 1, "after": 1, "service_name": "stock"}, "8 10", "")
	check(tool, M{"around": 8, "before": 2, "after": 1, "service_name": "orders"}, "5 7 9", note(6, 6))
	check(tool, M{"around": 9, "nodes": []string{"node-b"}}, "8 10", note(3, 6)) // one below, one above: fewer than asked for
	check(tool, M{"around": 8, "nodes": []string{"node-a"}, "service_name": "stock"}, "", note(3, 6))
	check(tool, M{"around": 5, "before": 1, "after": 1, "nodes": []string{"node-a", "node-b"}}, "4 5 7", note(6, 6))

	if got := e.fail(tool, M{"project_id": "shop"}); got != "error: around is required" {
		t.Errorf("without around: %q", got)
	}
	if got := e.fail(tool, M{"log_id": 5}); got != `error: invalid arguments: unknown field "log_id"` {
		t.Errorf("log_id: %q", got)
	}
	e.fail(tool, M{"around": 5, "before": -1})
	e.fail(tool, M{"around": 5, "after": -1})
	e.fail(tool, M{"around": 5, "min_level": "INFO"}) // not a parameter of this tool
}

// §8.6: wait_for_log takes min_level and matches its pattern as
// grep_logs does: against the message, the exception type and the
// exception message, case-sensitively.
func TestWaitForLogMinLevelAndException(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("shop", "node-a", "DEBUG", "Server ready (dry run)"),
		ev("shop", "node-a", "INFO", "Server ready"),
		ev("shop", "node-a", "ERROR", "Request failed", "error.type", "java.net.ConnectException",
			"error.message", "Connection refused", "error.stack_trace",
			"java.net.ConnectException: Connection refused\n\tat a.A.a(A.java:1)\nCaused by: java.io.IOException: reset\n"),
	)
	e.awaitLast("shop", "r1", 3)
	wait := func(args M) string {
		args["timeout_seconds"] = 0
		return e.call("wait_for_log", args)
	}
	e.contains(wait(M{"pattern": "Server ready"}), "matched run r1 ", "\n#1 ")
	e.contains(wait(M{"pattern": "Server ready", "min_level": "INFO"}), "matched run r1 ", "\n#2 ", " INFO node-a  Server ready")
	e.contains(wait(M{"pattern": "Server ready", "min_level": "debug"}), "\n#1 ")
	e.contains(wait(M{"pattern": "Server ready", "min_level": "WARN"}), "timeout after 0s elapsed ")
	e.contains(wait(M{"pattern": "e", "min_level": "ERROR"}), "\n#3 ")
	// The exception, the root cause and the stack trace match too, and
	// the line answered carries the exception and its root cause.
	e.contains(wait(M{"pattern": "ConnectException"}),
		"\n#3 ", " ERROR node-a  Request failed  ! java.net.ConnectException: Connection refused  <- java.io.IOException: reset")
	e.contains(wait(M{"pattern": "Connection refused"}), "\n#3 ")
	e.contains(wait(M{"pattern": `(?m)^java\.net\.\w+: Connection refused$`, "regex": true}), "\n#3 ")
	e.contains(wait(M{"pattern": "IOException"}), "\n#3 ")                                           // the root cause
	e.contains(wait(M{"pattern": "at a.A.a(A.java:1)"}), "\n#3 ")                                    // a stack frame
	e.contains(wait(M{"pattern": "logcreel.project=shop", "min_level": "WARN"}), "timeout after 0s") // the project is not a key=value line
	// Case-sensitive; (?i) with regex.
	e.contains(wait(M{"pattern": "server ready"}), "timeout after 0s")
	e.contains(wait(M{"pattern": "(?i)server READY", "regex": true}), "\n#1 ")
	e.contains(wait(M{"pattern": "(?i)connectexception", "regex": true, "min_level": "ERROR"}), "\n#3 ")

	if got := e.fail("wait_for_log", M{"pattern": "x", "min_level": "LOUD"}); got != `error: min_level "LOUD" is not one of TRACE, DEBUG, INFO, WARN, ERROR, FATAL` {
		t.Errorf("min_level LOUD: %q", got)
	}
	// A later arrival below min_level does not end the wait; one at it does.
	done := make(chan string, 1)
	go func() {
		text, _ := e.callOn(e.b, "wait_for_log", M{"project_id": "shop", "pattern": "Listening", "min_level": "INFO", "timeout_seconds": 20})
		done <- text
	}()
	time.Sleep(200 * time.Millisecond)
	s.send(ev("shop", "node-a", "DEBUG", "Listening soon"))
	e.awaitLast("shop", "r1", 4)
	select {
	case text := <-done:
		t.Fatalf("the wait ended on an entry below min_level: %q", text)
	case <-time.After(200 * time.Millisecond):
	}
	s.send(ev("shop", "node-a", "INFO", "Listening on 8080"))
	select {
	case text := <-done:
		e.contains(text, "matched run r1 elapsed ", "\n#5 ", " INFO node-a  Listening on 8080")
	case <-time.After(20 * time.Second):
		t.Fatal("wait_for_log did not match")
	}
}

// §7: list_runs has no error count. §8.4: get_log_detail refuses a
// log_id below 1.
func TestListRunsLineAndLogIDBelowOne(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "ERROR", "failed"), ev("shop", "node-b", "FATAL", "down"), ev("shop", "node-a", "INFO", "ok"))
	e.awaitLast("shop", "r1", 3)
	e.call("start_new_run", M{"label": "after fix 2"})
	out := e.call("list_runs", nil)
	lineRE := regexp.MustCompile(`^project shop\n` +
		`r1  \d{4}-\d\d-\d\d \d\d:\d\d:\d\d  open  auto  3 entries  last #3  node-a,node-b\n` +
		`r2  \d{4}-\d\d-\d\d \d\d:\d\d:\d\d  open  manual  0 entries  last #0  -  "after fix 2"$`)
	if !lineRE.MatchString(out) || strings.Contains(out, "error") {
		t.Errorf("list_runs:\n%s", out)
	}

	for _, id := range []int{0, -1, -1000000} {
		for _, args := range []M{{"log_id": id}, {"log_id": id, "run_id": "r1"}} {
			if got := e.fail("get_log_detail", args); got != "error: log_id must be at least 1" {
				t.Errorf("%v: %q", args, got)
			}
		}
	}
	e.contains(e.call("get_log_detail", M{"log_id": 1, "run_id": "r1"}), "\n#1\n")
	if got := e.fail("get_log_detail", M{"log_id": 4, "run_id": "r1"}); got != "error: #4 does not exist (last #3)" {
		t.Errorf("#4: %q", got)
	}
	if got := e.fail("get_log_detail", M{"log_id": 1}); got != "error: #1 does not exist (last #0)" {
		t.Errorf("#1 of the empty run: %q", got)
	}
}

// §8.4: get_log_detail returns a held entry whichever bucket keeps it,
// and says which of the two kinds of "not held" a log_id is.
func TestGetLogDetailHeldFlowedOutOrNotExisting(t *testing.T) {
	e, s := sparse(t)
	// Held: in the general bucket, and only through the error bucket (an
	// error and a context entry).
	for id, msg := range map[int]string{12: "m12", 7: "m7", 5: "m5", 4: "m4", 1: "m1"} {
		e.contains(e.call("get_log_detail", M{"log_id": id}), fmt.Sprintf("\n#%d\n", id), "\n"+msg+"\n")
	}
	// Flowed out: inside the sparse region, between entries still held.
	for _, id := range []int{3, 6} {
		if got := e.fail("get_log_detail", M{"log_id": id}); got != fmt.Sprintf("error: #%d has flowed out", id) {
			t.Errorf("#%d: %q", id, got)
		}
	}
	// Above the run's last log_id.
	for _, id := range []int{13, 99} {
		if got := e.fail("get_log_detail", M{"log_id": id}); got != fmt.Sprintf("error: #%d does not exist (last #12)", id) {
			t.Errorf("#%d: %q", id, got)
		}
	}

	// The general bucket flows on: #8 is below what it holds and held by
	// nothing; #7 and #9 beside it still are.
	flow(s, 2)
	e.awaitLast("shop", "r1", 14)
	e.wantIDs(e.call("grep_logs", nil), "1 2 4 5 7 9 10 11 12 13 14")
	if got := e.fail("get_log_detail", M{"log_id": 8}); got != "error: #8 has flowed out" {
		t.Errorf("#8: %q", got)
	}
	e.call("get_log_detail", M{"log_id": 7})
	e.call("get_log_detail", M{"log_id": 9})
	e.call("get_log_detail", M{"log_id": 14})
	if got := e.fail("get_log_detail", M{"log_id": 15}); got != "error: #15 does not exist (last #14)" {
		t.Errorf("#15: %q", got)
	}

	// A run of which nothing is held, and a run that has received nothing.
	e.call("start_new_run", nil)
	flow(s, 6)
	e.awaitLast("shop", "r2", 6)
	e.call("start_new_run", nil)
	flow(s, 6)
	e.awaitLast("shop", "r3", 6)
	if got := e.fail("get_log_detail", M{"run_id": "r2", "log_id": 6}); got != "error: #6 has flowed out" {
		t.Errorf("r2 #6: %q", got)
	}
	if got := e.fail("get_log_detail", M{"run_id": "r2", "log_id": 7}); got != "error: #7 does not exist (last #6)" {
		t.Errorf("r2 #7: %q", got)
	}
	if got := e.fail("get_log_detail", M{"run_id": "r1", "log_id": 14}); got != "error: #14 has flowed out" {
		t.Errorf("r1 #14: %q", got)
	}
	e.call("start_new_run", nil)
	if got := e.fail("get_log_detail", M{"log_id": 1}); got != "error: #1 does not exist (last #0)" {
		t.Errorf("empty run #1: %q", got)
	}
}

// §8.3: searching again from the last log_id shown, over a run larger
// than count and while more logs arrive, skips nothing and returns
// nothing twice.
func TestNewerThanSkipsNothing(t *testing.T) {
	e := start(t, nil)
	const preload, senders, each = 400, 4, 200
	first := e.dial()
	for i := 0; i < preload; i++ {
		level := "INFO"
		if i%2 == 0 {
			level = "ERROR"
		}
		first.send(ev("shop", "node-0", level, fmt.Sprint("preloaded ", i)))
	}
	e.awaitLast("shop", "r1", preload)

	var sending sync.WaitGroup
	var finished atomic.Bool
	for n := 1; n <= senders; n++ {
		s := e.dial()
		sending.Add(1)
		go func() {
			defer sending.Done()
			for i := 0; i < each; i++ {
				level := "INFO"
				if i%2 == 0 {
					level = "ERROR"
				}
				// Timestamps run backwards: order does not depend on them.
				ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Duration(i) * time.Second)
				s.send(ev("shop", fmt.Sprint("node-", n), level, fmt.Sprintf("s%d-%d", n, i), "@timestamp", ts.Format(time.RFC3339)))
				if i%20 == 0 {
					time.Sleep(time.Millisecond)
				}
			}
		}()
	}
	go func() { sending.Wait(); finished.Store(true) }()

	const total = preload + senders*each
	matchRE := regexp.MustCompile(`\n(\d+) matches, (?:(\d+)|first (\d+) after #(\d+)) shown$`)
	var polling sync.WaitGroup
	poll := func(cs *mcp.ClientSession, minLevel string, count, want int) {
		defer polling.Done()
		seen := map[int]bool{}
		above, cut := 0, 0
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			done := finished.Load() // read before the call: what arrives later is seen by a later call
			text, isErr := e.callOn(cs, "grep_logs", M{"min_level": minLevel, "newer_than": above, "count": count})
			if isErr {
				t.Errorf("%s: %s", minLevel, text)
				return
			}
			m := matchRE.FindStringSubmatch(text)
			if m == nil {
				t.Errorf("%s: no match line at the end of %q", minLevel, text)
				return
			}
			got := ids(text)
			wasCut := m[3] != ""
			if shown := m[2] + m[3]; shown != fmt.Sprint(len(got)) || (wasCut && (len(got) != count || m[4] != fmt.Sprint(above))) {
				t.Errorf("%s: %d entries after #%d, match line %q", minLevel, len(got), above, m[0])
			}
			for _, id := range got {
				if seen[id] || id <= above {
					t.Errorf("%s: #%d returned for newer_than %d (seen before: %v)", minLevel, id, above, seen[id])
				}
				seen[id] = true
				above = id // in log_id order: the last one shown is the only thing carried on
			}
			if wasCut {
				cut++
			}
			if done && !wasCut {
				break
			}
		}
		if len(seen) != want {
			t.Errorf("%s: saw %d entries, want %d", minLevel, len(seen), want)
		}
		if cut < 2 {
			t.Errorf("%s: the run was never larger than count; the test shows nothing", minLevel)
		}
	}
	polling.Add(2)
	go poll(e.a, "TRACE", 37, total)
	go poll(e.b, "ERROR", 11, total/2)
	polling.Wait()
	sending.Wait()
}
