package daemon_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Specification revision 7 as amended after directive 007: a column is
// still written in the text, project_id and run_id are not, and ^ and $
// match per line.

// §4.2: the field mapped as trace_id is a column and is also a key=value
// line of the text, so get_log_detail shows it and pattern reaches it.
func TestTraceIDIsInTheText(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("shop", "node-a", "INFO", "Order 778 received", "trace.id", "4bf92f3577b34da6", "labels", M{"tenant": "acme"}),
		ev("shop", "node-a", "ERROR", "Order 778 failed", "traceId", "second-candidate-77"),
		`{"logcreel.project":"shop","logcreel.node":"node-b","log.level":"WARN","message":"Stock is low","trace":{"id":"nested-88","flags":"01"}}`,
		ev("shop", "node-b", "INFO", "no trace at all"),
		ev("shop", "node-b", "INFO", "an empty trace id", "trace.id", ""),
	)
	e.awaitLast("shop", "r1", 5)
	header := "run r1 project shop started " + e.runs("shop")["r1"][colStarted] + " open\n"

	// get_log_detail: the line is there, under the key it arrived with.
	suffix := func(id int, want string) {
		t.Helper()
		out := e.call("get_log_detail", M{"log_id": id})
		if !strings.HasPrefix(out, header+fmt.Sprintf("#%d\n", id)) || !strings.HasSuffix(out, want) {
			t.Errorf("get_log_detail #%d:\n%s\nwant it to end:\n%s", id, out, want)
		}
	}
	suffix(1, " INFO node-a -\nOrder 778 received\nlabels.tenant=acme\ntrace.id=4bf92f3577b34da6")
	suffix(2, " ERROR node-a -\nOrder 778 failed\ntraceId=second-candidate-77")
	suffix(3, " WARN node-b -\nStock is low\ntrace.id=nested-88\ntrace.flags=01")
	suffix(4, " INFO node-b -\nno trace at all")
	suffix(5, " INFO node-b -\nan empty trace id")

	// pattern finds it, as the value alone and as the line.
	all := func(n int) string { return fmt.Sprintf("\n%d matches, %d shown", n, n) }
	grep := func(args M, ids string, n int) {
		t.Helper()
		out := e.call("grep_logs", args)
		e.wantIDs(out, ids)
		e.contains(out, all(n))
	}
	grep(M{"pattern": "4bf92f3577b34da6"}, "1", 1)
	grep(M{"pattern": "trace.id=4bf92f3577b34da6"}, "1", 1)
	grep(M{"pattern": "traceId=second-candidate-77"}, "2", 1)
	grep(M{"pattern": "nested-88"}, "3", 1)
	grep(M{"pattern": `^trace\.id=\w+-88$`, "regex": true}, "3", 1)
	grep(M{"pattern": "trace.id="}, "1 3", 2)
	if got := lines(e.call("grep_logs", M{"pattern": "4bf92f3577b34da6", "output": "count"}))[1]; got != "1 matches: node-a 1" {
		t.Errorf("count: %q", got)
	}
	// The column still filters, exactly.
	grep(M{"trace_id": "4bf92f3577b34da6"}, "1", 1)
	grep(M{"trace_id": "nested-88", "pattern": "nested-88"}, "3", 1)
	grep(M{"trace_id": "4bf92f3577b34da"}, "", 0)

	// wait_for_log reaches it too: in an entry already held, and in one
	// that arrives.
	e.contains(e.call("wait_for_log", M{"pattern": "traceId=second-candidate-77", "timeout_seconds": 0}), "matched run r1 ", "\n#2 ")
	done := make(chan string, 1)
	go func() {
		text, _ := e.callOn(e.b, "wait_for_log", M{"project_id": "shop", "pattern": "trace.id=late-99", "timeout_seconds": 20})
		done <- text
	}()
	time.Sleep(200 * time.Millisecond)
	s.send(ev("shop", "node-a", "INFO", "late-99 is only in this message"))
	select {
	case text := <-done:
		t.Fatalf("the wait ended early: %q", text)
	case <-time.After(200 * time.Millisecond):
	}
	s.send(ev("shop", "node-a", "INFO", "traced", "trace.id", "late-99"))
	select {
	case text := <-done:
		e.contains(text, "matched run r1 elapsed ", "\n#7 ", " INFO node-a  traced")
	case <-time.After(20 * time.Second):
		t.Fatal("wait_for_log did not match the trace id of a new arrival")
	}
}

// §4.2: the fields mapped as project_id and run_id produce no key=value
// line, whichever candidate of json_mapping they arrived under; the run
// header names them.
func TestProjectAndRunAreNotInTheText(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("shop", "node-a", "INFO", "automatic", "labels", M{"tenant": "acme"}),
		ev("shop", "node-a", "ERROR", "external", "logcreel.run", "par1", "labels", M{"tenant": "acme"}),
		`{"projectId":"shop","runId":"par2","nodeId":"node-b","message":"second candidates","other":"kept"}`,
		`{"logcreel":{"project":"shop","run":"par3","node":"node-c","extra":"kept"},"message":"nested"}`,
		`{"project":{"id":"shop"},"run":{"id":"par4"},"node":{"id":"node-d"},"message":"third candidates, nested"}`,
	)
	e.awaitLast("shop", "r1", 1)
	for _, run := range []string{"ext:par1", "ext:par2", "ext:par3", "ext:par4"} {
		e.awaitLast("shop", run, 1)
	}

	detail := func(run, want string) {
		t.Helper()
		out := e.call("get_log_detail", M{"run_id": run, "log_id": 1})
		header := "run " + run + " project shop started " + e.runs("shop")[run][colStarted] + " "
		if !strings.HasPrefix(out, header) || !strings.HasSuffix(out, want) {
			t.Errorf("get_log_detail in %s:\n%s\nwant it to begin %q and end:\n%s", run, out, header, want)
		}
		// The header is the only place the project and the run are named.
		body := out[strings.Index(out, "\n"):]
		e.lacks(body, "logcreel.project", "logcreel.run", "project", "run", "shop", "par")
	}
	detail("r1", " INFO node-a -\nautomatic\nlabels.tenant=acme")
	detail("ext:par1", " ERROR node-a -\nexternal\nlabels.tenant=acme")
	detail("ext:par2", " - node-b -\nsecond candidates\nother=kept")
	detail("ext:par3", " - node-c -\nnested\nlogcreel.extra=kept")
	detail("ext:par4", " - node-d -\nthird candidates, nested")

	// So pattern does not reach them, in grep_logs or in wait_for_log.
	for _, run := range []string{"r1", "ext:par1", "ext:par2", "ext:par3", "ext:par4"} {
		for _, pattern := range []string{"logcreel.project", "logcreel.run", "shop", "par", "projectId", "runId", "run.id"} {
			out := e.call("grep_logs", M{"run_id": run, "pattern": pattern})
			e.wantIDs(out, "")
			e.contains(out, "\n0 matches, 0 shown")
			e.contains(e.call("wait_for_log", M{"run_id": run, "pattern": pattern, "timeout_seconds": 0}), "timeout after 0s")
		}
		out := e.call("grep_logs", M{"run_id": run})
		e.wantIDs(out, "1")
	}
}

// §8.3, §8.6: with regex, ^ and $ match at the start and end of every
// line of the text and of the headline, without (?m).
func TestAnchorsMatchPerLine(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	trace := "java.lang.IllegalStateException: pool exhausted\n\tat com.example.Pool.take(Pool.java:88)\n" +
		"Caused by: java.net.ConnectException: Connection refused\n\tat sun.nio.ch.Net.connect0(Native Method)\n"
	s.send(
		ev("shop", "node-a", "INFO", "Order 778 accepted\nitems: 3\ntotal: 42.00", "labels", M{"tenant": "acme"}),
		ev("shop", "node-a", "ERROR", "Order 778 failed", "service.name", "orders", "trace.id", "abc123",
			"error.type", "java.lang.IllegalStateException", "error.message", "pool exhausted", "error.stack_trace", trace,
			"labels", M{"tenant": "acme", "note": "first\nsecond"}),
		ev("shop", "node-b", "INFO", "items: 3 of them"),
	)
	e.awaitLast("shop", "r1", 3)
	grep := func(pattern string, regex bool, ids string) {
		t.Helper()
		out := e.call("grep_logs", M{"pattern": pattern, "regex": regex})
		e.wantIDs(out, ids)
		n := len(strings.Fields(ids))
		e.contains(out, fmt.Sprintf("\n%d matches, %d", n, n))
	}
	// One whole line of a multi-line text.
	grep(`^items: 3$`, true, "1")                                                   // a line of the message
	grep(`^total: 42\.00$`, true, "1")                                              // its last line
	grep(`^Order 778 failed$`, true, "2")                                           // the message, between the first line and the trace
	grep(`^Caused by: java\.net\.ConnectException: Connection refused$`, true, "2") // a line of the trace
	grep(`^\tat sun\.nio\.ch\.Net\.connect0\(Native Method\)$`, true, "2")          // its last line
	grep(`^labels\.tenant=acme$`, true, "1 2")                                      // a key=value line
	grep(`^trace\.id=abc123$`, true, "2")                                           // the trace id's line
	grep(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3} ERROR node-a orders$`, true, "2")  // the first line of the text
	grep(`^labels\.note=first\\nsecond$`, true, "2")                                // the last line; a break in a value is not a line
	grep(`^second$`, true, "")                                                      // so this is not one
	grep(`^items: 3`, true, "1 3")                                                  // the start of a line of the text, and of #3's message
	grep(`Order 778 \w+$`, true, "1 2")                                             // the end of a line
	// Not a whole line.
	grep(`^items$`, true, "")
	grep(`^778 failed$`, true, "")
	grep(`^Order 778 accepted items: 3$`, true, "")
	// The headline is matched the same way: only it starts with the
	// clock time and ends with the root cause.
	grep(`^\d\d:\d\d:\d\d\.\d{3} INFO node-b  items: 3 of them$`, true, "3")
	grep(`^\d\d:\d\d:\d\d\.\d{3} ERROR node-a  Order 778 failed  ! .*  <- java\.net\.ConnectException: Connection refused$`, true, "2")
	grep(`^\d\d:\d\d:\d\d\.\d{3} INFO node-a  Order 778 accepted  \[\+2 lines\]$`, true, "1")
	// (?m) written out changes nothing; without regex ^ and $ are text.
	grep(`(?m)^items: 3$`, true, "1")
	grep(`(?i)^ITEMS: 3$`, true, "1")
	grep(`^items: 3$`, false, "")
	// An invalid regex is reported as it was given.
	if got, want := e.fail("grep_logs", M{"pattern": `^(unclosed$`, "regex": true}), "error: invalid regex: error parsing regexp: missing closing ): `^(unclosed$`"; got != want {
		t.Errorf("invalid regex: %q, want %q", got, want)
	}
	if got, want := e.fail("wait_for_log", M{"pattern": `^(unclosed$`, "regex": true}), "error: invalid regex: error parsing regexp: missing closing ): `^(unclosed$`"; got != want {
		t.Errorf("invalid regex: %q, want %q", got, want)
	}

	// wait_for_log matches the same way: among the entries held ...
	wait := func(args M) string {
		args["timeout_seconds"] = 0
		return e.call("wait_for_log", args)
	}
	e.contains(wait(M{"pattern": `^items: 3$`, "regex": true}), "matched run r1 ", "\n#1 ")
	e.contains(wait(M{"pattern": `^Caused by: java\.net\.ConnectException: Connection refused$`, "regex": true}), "\n#2 ")
	e.contains(wait(M{"pattern": `^labels\.tenant=acme$`, "regex": true, "min_level": "WARN"}), "\n#2 ")
	e.contains(wait(M{"pattern": `^\d\d:\d\d:\d\d\.\d{3} INFO node-b  items: 3 of them$`, "regex": true}), "\n#3 ")
	e.contains(wait(M{"pattern": `^items$`, "regex": true}), "timeout after 0s")
	e.contains(wait(M{"pattern": `^items: 3$`}), "timeout after 0s")

	// ... and in a new arrival.
	done := make(chan string, 1)
	go func() {
		text, _ := e.callOn(e.b, "wait_for_log", M{"project_id": "shop", "pattern": `^Server ready$`, "regex": true, "timeout_seconds": 20})
		done <- text
	}()
	time.Sleep(200 * time.Millisecond)
	s.send(ev("shop", "node-b", "INFO", "Server ready soon\nnot Server ready"))
	select {
	case text := <-done:
		t.Fatalf("the wait ended early: %q", text)
	case <-time.After(200 * time.Millisecond):
	}
	s.send(ev("shop", "node-b", "INFO", "Listening on 8080\nServer ready\nin 2.1s"))
	select {
	case text := <-done:
		e.contains(text, "matched run r1 elapsed ", "\n#5 ", " INFO node-b  Listening on 8080  [+2 lines]")
	case <-time.After(20 * time.Second):
		t.Fatal("wait_for_log did not match one line of a multi-line text")
	}
}
