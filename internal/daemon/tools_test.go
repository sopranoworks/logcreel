package daemon_test

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// §7: the exact line formats.
func TestExactOutputFormats(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	t1 := time.Date(2026, 11, 19, 3, 0, 1, 234e6, time.UTC)
	t2 := t1.Add(766 * time.Millisecond)
	stamp := func(x time.Time) string { return x.Format("2006-01-02T15:04:05.000Z") }
	raw1 := js("@timestamp", stamp(t1), "logcreel.project", "shop", "logcreel.node", "node-a", "log.level", "INFO",
		"message", "Order 778 received", "service.name", "orders", "log.logger", "com.example.OrderService",
		"process.thread.name", "http-1", "trace.id", "abc123")
	raw2 := js("@timestamp", stamp(t2), "logcreel.project", "shop", "logcreel.node", "node-a", "log.level", "ERROR",
		"message", "Order 778 failed\nsecond line\nthird line\nfourth line", "service.name", "orders",
		"log.logger", "com.example.OrderService", "process.thread.name", "http-1", "trace.id", "abc123",
		"error.type", "java.lang.IllegalStateException", "error.message", "pool exhausted", "error.stack_trace", javaTrace,
		"labels", map[string]any{"tenant": "t1"})
	s.send(raw1, raw2)
	e.awaitLast("shop", "r1", 2)

	started := e.runs("shop")["r1"][colStarted]
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$`).MatchString(started) {
		t.Fatalf("started = %q", started)
	}
	header := "run r1 project shop started " + started + " open"
	c1, c2 := t1.Local().Format("15:04:05.000"), t2.Local().Format("15:04:05.000")

	line1 := "#1 " + c1 + " INFO node-a  Order 778 received\n"
	line2 := "#2 " + c2 + " ERROR node-a  Order 778 failed  [+3 lines]  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused"
	want := header + "\n" + line1 + line2 + "\n2 matches, 2 shown"
	if got := e.call("grep_logs", nil); got != want {
		t.Errorf("grep_logs:\n%s\nwant:\n%s", got, want)
	}
	want = header + "\n" + line1 + line2
	if got := e.call("get_surrounding_logs", M{"around": 2}); got != want {
		t.Errorf("get_surrounding_logs:\n%s\nwant:\n%s", got, want)
	}
	want = header + "\n" + line2 + "\n1 matches, 1 shown"
	if got := e.call("grep_logs", M{"min_level": "ERROR"}); got != want {
		t.Errorf("grep_logs for errors:\n%s\nwant:\n%s", got, want)
	}
	want = header + "\n2 matches: node-a 2"
	if got := e.call("grep_logs", M{"output": "count"}); got != want {
		t.Errorf("grep_logs count:\n%s\nwant:\n%s", got, want)
	}

	// The detail is the entry's text (§4.2). The fields come in the
	// order received, which for js is by key.
	want = header + "\n" +
		"#2\n" +
		t2.Local().Format("2006-01-02 15:04:05.000") + " ERROR node-a orders\n" +
		"Order 778 failed\nsecond line\nthird line\nfourth line\n" +
		strings.TrimRight(javaTrace, "\n") + "\n" +
		"labels.tenant=t1\n" +
		"log.logger=com.example.OrderService\n" +
		"process.thread.name=http-1\n" +
		"trace.id=abc123"
	if got := e.call("get_log_detail", M{"log_id": 2}); got != want {
		t.Errorf("get_log_detail:\n%s\nwant:\n%s", got, want)
	}

	if got, want := e.call("set_log_trap", M{"pattern": "received"}), `t1 [pattern "received"] caught in r1: #1 `+c1+` INFO node-a  Order 778 received`; got != want {
		t.Errorf("set_log_trap:\n%s\nwant:\n%s", got, want)
	}
	if got, want := e.call("check_log_traps", nil), "project shop\nt1 [pattern \"received\"] caught in r1: #1 "+c1+" INFO node-a  Order 778 received"; got != want {
		t.Errorf("check_log_traps:\n%s\nwant:\n%s", got, want)
	}

	want = "project shop\nr1  " + started + "  open  auto  2 entries  last #2  node-a"
	if got := e.call("list_runs", nil); got != want {
		t.Errorf("list_runs:\n%s\nwant:\n%s", got, want)
	}

	// Errors are a single line beginning "error:".
	if got := e.fail("get_log_detail", M{"log_id": 99}); got != "error: #99 does not exist (last #2)" {
		t.Errorf("got %q", got)
	}
	if got := e.fail("get_surrounding_logs", nil); got != "error: around is required" {
		t.Errorf("got %q", got)
	}
	e.fail("get_log_detail", nil)                                    // log_id is required
	e.fail("grep_logs", M{"count": 0})                               // count must be at least 1
	e.fail("grep_logs", M{"no_such_parameter": true})                // unknown parameter
	e.fail("grep_logs", M{"newer_than": "not a number"})             // wrong type
	e.fail("set_log_trap", M{"pattern": "(x\ny", "regex": true})     // an invalid regex, with a line break in it
	e.fail("set_log_trap", M{"pattern": "x", "timeout_seconds": 30}) // nothing waits: not a parameter
}

// §7, §8: seven tools, none with an output schema, each with the
// parameters of §8.
func TestToolListing(t *testing.T) {
	e := start(t, nil)
	res, err := e.a.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"list_runs":            "project_id",
		"start_new_run":        "label project_id",
		"grep_logs":            "count min_level newer_than nodes output pattern project_id regex run_id service_name trace_id",
		"get_log_detail":       "log_id project_id run_id",
		"get_surrounding_logs": "after around before nodes project_id run_id service_name",
		"set_log_trap":         "min_level nodes pattern project_id regex run_id service_name",
		"check_log_traps":      "project_id run_id",
	}
	if len(res.Tools) != len(want) {
		t.Errorf("%d tools, want %d", len(res.Tools), len(want))
	}
	for _, tool := range res.Tools {
		if tool.OutputSchema != nil {
			t.Errorf("%s declares an output schema", tool.Name)
		}
		schema, _ := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		var names []string
		for n := range props {
			names = append(names, n)
		}
		sort.Strings(names)
		if got := strings.Join(names, " "); got != want[tool.Name] {
			t.Errorf("%s parameters = %q, want %q", tool.Name, got, want[tool.Name])
		}
		if tool.Name == "start_new_run" && tool.Description != "Logs received from now on go into a new run. Call it before starting the system again, or after stopping it." {
			t.Errorf("start_new_run description = %q", tool.Description)
		}
		// grep_logs says what it is and gives its two uses as examples.
		if tool.Name == "grep_logs" {
			for _, w := range []string{"grep over the servers' logs of a run", "`min_level: INFO`", "`output: count`", "`min_level: ERROR`"} {
				if !strings.Contains(tool.Description, w) {
					t.Errorf("grep_logs description lacks %q: %q", w, tool.Description)
				}
			}
		}
	}
}

// §8.3, §8.5: the filters of grep_logs and get_surrounding_logs.
func TestQueryParameters(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("shop", "node-a", "INFO", "Order 1 received", "service.name", "orders", "trace.id", "t-1"),
		ev("shop", "node-b", "WARN", "Stock is low", "service.name", "stock", "trace.id", "t-1"),
		ev("shop", "node-a", "ERROR", "Order 1 failed", "service.name", "orders", "trace.id", "t-1",
			"error.type", "java.lang.IllegalStateException", "error.message", "Pool Exhausted"),
		ev("shop", "node-b", "ERROR", "Stock update failed", "service.name", "stock", "trace.id", "t-2",
			"error.type", "java.sql.SQLTransientException", "error.message", "deadlock"),
		ev("shop", "node-c", "FATAL", "Shutting down", "service.name", "orders", "trace.id", "t-3"),
		ev("shop", "node-a", "DEBUG", "order 2 RECEIVED", "service.name", "orders", "trace.id", "t-4"),
	)
	e.awaitLast("shop", "r1", 6)
	p := func(extra M) M {
		m := M{"project_id": "shop", "run_id": "r1"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	// grep_logs for errors
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "ERROR"})), "3 4 5")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "WARN"})), "2 3 4 5")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "WARN", "nodes": []string{"node-b"}})), "2 4")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "ERROR", "nodes": []string{"node-a", "node-c"}})), "3 5")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "ERROR", "service_name": "orders"})), "3 5")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "ERROR", "count": 2})), "4 5")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "ERROR", "newer_than": 3})), "4 5")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "ERROR", "newer_than": 2, "count": 1})), "3")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "ERROR", "newer_than": 2, "count": 1, "nodes": []string{"node-c"}})), "5")

	// grep_logs
	e.wantIDs(e.call("grep_logs", p(nil)), "1 2 3 4 5 6")
	e.wantIDs(e.call("grep_logs", p(M{"pattern": "Order"})), "1 3")        // message, case-sensitive
	e.wantIDs(e.call("grep_logs", p(M{"pattern": "IllegalState"})), "3")   // exception type
	e.wantIDs(e.call("grep_logs", p(M{"pattern": "Pool Exhausted"})), "3") // exception message
	e.wantIDs(e.call("grep_logs", p(M{"pattern": "deadlock"})), "4")       // exception message
	e.wantIDs(e.call("grep_logs", p(M{"trace_id": "t-1"})), "1 2 3")
	e.wantIDs(e.call("grep_logs", p(M{"nodes": []string{"node-b", "node-c"}})), "2 4 5")
	e.wantIDs(e.call("grep_logs", p(M{"service_name": "stock"})), "2 4")
	e.wantIDs(e.call("grep_logs", p(M{"count": 2})), "5 6")
	e.wantIDs(e.call("grep_logs", p(M{"newer_than": 4})), "5 6")
	e.wantIDs(e.call("grep_logs", p(M{"newer_than": 0, "count": 2})), "1 2")
	e.wantIDs(e.call("grep_logs", p(M{"min_level": "INFO", "pattern": "Order", "trace_id": "t-1", "nodes": []string{"node-a"}, "service_name": "orders", "newer_than": 1, "count": 5})), "3")

	// get_surrounding_logs
	e.wantIDs(e.call("get_surrounding_logs", p(M{"around": 3})), "1 2 3 4 5 6")
	e.wantIDs(e.call("get_surrounding_logs", p(M{"around": 3, "before": 1, "after": 2})), "2 3 4 5")
	e.wantIDs(e.call("get_surrounding_logs", p(M{"around": 3, "before": 0, "after": 0})), "3")
	e.wantIDs(e.call("get_surrounding_logs", p(M{"around": 3, "nodes": []string{"node-a"}})), "1 3 6")
	e.wantIDs(e.call("get_surrounding_logs", p(M{"around": 3, "nodes": []string{"node-b"}, "before": 1, "after": 1})), "2 4")

	// get_log_detail
	e.contains(e.call("get_log_detail", p(M{"log_id": 4})), "run r1 project shop ", "\n#4\n", " ERROR node-b stock\nStock update failed\n")

	// list_runs
	e.contains(e.call("list_runs", M{"project_id": "shop"}), "  6 entries  last #6  node-a,node-b,node-c")
}

// §8: two clients connected at once, each calling tools concurrently.
func TestTwoClientsAtOnce(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	for i := 0; i < 50; i++ {
		s.send(ev("shop", "node-a", "ERROR", fmt.Sprint("failure ", i)))
	}
	e.awaitLast("shop", "r1", 50)
	var wg sync.WaitGroup
	for _, cs := range []*mcp.ClientSession{e.a, e.b} {
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					for tool, args := range map[string]M{
						"list_runs": {}, "grep_logs": {"min_level": "ERROR", "pattern": "failure 4", "count": 3},
						"get_log_detail": {"log_id": 7}, "get_surrounding_logs": {"around": 7},
						"set_log_trap": {"pattern": "failure 49"}, "check_log_traps": {"project_id": "shop"},
					} {
						text, isErr := e.callOn(cs, tool, args)
						if isErr || (!strings.Contains(text, "r1") && tool != "check_log_traps") {
							t.Errorf("%s: %q", tool, text)
						}
					}
				}
			}()
		}
	}
	wg.Wait()
}

// §8.6: an entry already present is caught at once; a later arrival is
// caught when it comes.
func TestTrapPresentAndLaterArrival(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Started OrderService in 3.2s", "service.name", "orders"))
	e.awaitLast("shop", "r1", 1)

	out := e.trap(M{"pattern": "Started OrderService"})
	e.contains(out, `t1 [pattern "Started OrderService"] caught in r1: #1 `, " INFO node-a  Started OrderService in 3.2s")
	e.contains(e.trap(M{"pattern": `Started \w+ in [\d.]+s`, "regex": true}), "t2 [regex "+strconv.Quote(`Started \w+ in [\d.]+s`)+"] caught in r1: #1 ")
	// Without regex the pattern is a plain substring.
	e.contains(e.trap(M{"pattern": `Started \w+`}), "] waiting on r1 since ")

	// Set before the line arrives, the trap is waiting; it has caught
	// once the line has come.
	e.contains(e.trap(M{"project_id": "shop", "run_id": "r1", "pattern": "Listening on \\d+", "regex": true}),
		"t4 [run r1, regex "+strconv.Quote("Listening on \\d+")+"] waiting on r1 since ")
	// nodes and service_name restrict what can be caught.
	e.contains(e.trap(M{"pattern": "Started StockService", "nodes": []string{"node-a"}}), "t5 [nodes node-a, pattern ", "] waiting on r1 since ")
	e.contains(e.trap(M{"pattern": "Started", "service_name": "stock"}), "t6 [service_name stock, pattern ", "] waiting on r1 since ")
	e.contains(e.trap(M{"pattern": "Listening", "nodes": []string{"node-b"}}), "t7 [nodes node-b, pattern ", "] waiting on r1 since ")
	s.send(
		ev("shop", "node-b", "INFO", "Started StockService", "service.name", "stock"),
		ev("shop", "node-a", "INFO", "Started StockService proxy", "service.name", "orders"),
		ev("shop", "node-a", "INFO", "Listening on 8080", "service.name", "orders"),
	)
	e.awaitLast("shop", "r1", 4)
	e.contains(e.trapLine("shop", "t4"), "] caught in r1: #4 ", "  Listening on 8080")
	e.contains(e.trapLine("shop", "t5"), "] caught in r1: #3 ")
	e.contains(e.trapLine("shop", "t6"), "] caught in r1: #2 ")
	e.contains(e.trapLine("shop", "t7"), "] waiting on r1 since ")
	e.contains(e.trapLine("shop", "t3"), "] waiting on r1 since ")
}

// §8.6: with the latest run closed, a trap takes the next run to start
// instead of catching the previous execution.
func TestTrapWaitsPastClosedRun(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	s.close()
	e.awaitState("shop", "r1", "closed")

	e.contains(e.trap(M{"pattern": "Server ready"}), `t1 [pattern "Server ready"] waiting for the next run since `)
	s2 := e.dial()
	s2.send(ev("shop", "node-a", "INFO", "booting"), ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r2", 2)
	e.contains(e.trapLine("shop", "t1"), "] caught in r2: #2 ", "  Server ready")

	// Naming the closed run searches it.
	e.contains(e.trap(M{"pattern": "Server ready", "run_id": "r1"}), `t2 [run r1, pattern "Server ready"] caught in r1: #1 `)

	// A run just created by start_new_run is empty, never closed: the
	// trap is on it, and the old runs' entries are not caught.
	e.call("start_new_run", nil)
	e.contains(e.trap(M{"pattern": "Server ready"}), `t3 [pattern "Server ready"] waiting on r3 since `)
}
