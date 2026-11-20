package daemon_test

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/config"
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

	got := e.call("wait_for_log", M{"pattern": "received"})
	if !regexp.MustCompile(`^matched run r1 elapsed \d+ms\n#1 ` + regexp.QuoteMeta(c1) + ` INFO node-a  Order 778 received$`).MatchString(got) {
		t.Errorf("wait_for_log: %q", got)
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
	e.fail("get_log_detail", nil)                        // log_id is required
	e.fail("grep_logs", M{"count": 0})                   // count must be at least 1
	e.fail("grep_logs", M{"no_such_parameter": true})    // unknown parameter
	e.fail("grep_logs", M{"newer_than": "not a number"}) // wrong type
	e.fail("wait_for_log", M{"pattern": "x\ny", "regex": true, "timeout_seconds": -1})
}

// §7, §8: six tools, none with an output schema, each with the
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
		"wait_for_log":         "min_level nodes pattern project_id regex run_id service_name timeout_seconds",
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
						"wait_for_log": {"pattern": "failure 49"},
					} {
						text, isErr := e.callOn(cs, tool, args)
						if isErr || !strings.Contains(text, "r1") {
							t.Errorf("%s: %q", tool, text)
						}
					}
				}
			}()
		}
	}
	wg.Wait()
}

func elapsed(t *testing.T, text string) time.Duration {
	t.Helper()
	m := regexp.MustCompile(`elapsed (\d+)ms`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no elapsed milliseconds in %q", text)
	}
	var ms int
	fmt.Sscan(m[1], &ms)
	return time.Duration(ms) * time.Millisecond
}

// §8.6: an entry already present matches at once; a later arrival
// matches when it comes.
func TestWaitForLogPresentAndLaterArrival(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Started OrderService in 3.2s", "service.name", "orders"))
	e.awaitLast("shop", "r1", 1)

	out := e.call("wait_for_log", M{"pattern": "Started OrderService"})
	e.contains(out, "matched run r1 elapsed ", "\n#1 ", " INFO node-a  Started OrderService in 3.2s")
	if d := elapsed(t, out); d > 2*time.Second {
		t.Errorf("an entry already present took %v", d)
	}
	e.contains(e.call("wait_for_log", M{"pattern": `Started \w+ in [\d.]+s`, "regex": true}), "matched run r1 ", "\n#1 ")
	// Without regex the pattern is a plain substring.
	e.contains(e.call("wait_for_log", M{"pattern": `Started \w+`, "timeout_seconds": 0}), "timeout after 0s elapsed ")

	go func() {
		time.Sleep(400 * time.Millisecond)
		s.send(
			ev("shop", "node-b", "INFO", "Started StockService", "service.name", "stock"),
			ev("shop", "node-a", "INFO", "Started StockService proxy", "service.name", "orders"),
			ev("shop", "node-a", "INFO", "Listening on 8080", "service.name", "orders"),
		)
	}()
	begin := time.Now()
	out = e.call("wait_for_log", M{"project_id": "shop", "run_id": "r1", "pattern": "Listening on \\d+", "regex": true, "timeout_seconds": 20})
	e.contains(out, "matched run r1 elapsed ", "\n#4 ", "  Listening on 8080")
	if d := time.Since(begin); d < 300*time.Millisecond || d > 10*time.Second {
		t.Errorf("a later arrival matched after %v", d)
	}
	if d := elapsed(t, out); d < 300*time.Millisecond || d > 10*time.Second {
		t.Errorf("reported elapsed %v", d)
	}

	// nodes and service_name restrict what can match.
	e.contains(e.call("wait_for_log", M{"pattern": "Started StockService", "nodes": []string{"node-a"}}), "\n#3 ")
	e.contains(e.call("wait_for_log", M{"pattern": "Started", "service_name": "stock"}), "\n#2 ")
	e.contains(e.call("wait_for_log", M{"pattern": "Listening", "nodes": []string{"node-b"}, "timeout_seconds": 1}), "timeout after 1s")
}

// §8.6: with the latest run closed, wait_for_log waits for the next run
// to start instead of matching the previous execution.
func TestWaitForLogWaitsPastClosedRun(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	s.close()
	e.awaitState("shop", "r1", "closed")

	go func() {
		time.Sleep(400 * time.Millisecond)
		s2 := e.dial()
		s2.send(ev("shop", "node-a", "INFO", "booting"), ev("shop", "node-a", "INFO", "Server ready"))
	}()
	out := e.call("wait_for_log", M{"pattern": "Server ready", "timeout_seconds": 20})
	e.contains(out, "matched run r2 elapsed ", "\n#2 ", "  Server ready")
	if d := elapsed(t, out); d < 300*time.Millisecond {
		t.Errorf("matched after %v: that is the previous execution", d)
	}

	// Naming the closed run searches it.
	e.contains(e.call("wait_for_log", M{"pattern": "Server ready", "run_id": "r1"}), "matched run r1 elapsed ", "\n#1 ")

	// A run just created by start_new_run is empty, never closed: it is
	// the target, and the old run's entries do not match.
	e.call("start_new_run", nil)
	e.contains(e.call("wait_for_log", M{"pattern": "Server ready", "timeout_seconds": 1}), "timeout after 1s elapsed ")
}

// §8.6: timeout, the maximum, and an invalid regex.
func TestWaitForLogTimeoutAndInvalidRegex(t *testing.T) {
	e := start(t, func(c *config.Config) { c.Output.WaitTimeoutMaxSeconds = 2 })
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "hello"))
	e.awaitLast("shop", "r1", 1)

	begin := time.Now()
	out := e.call("wait_for_log", M{"pattern": "never logged", "timeout_seconds": 1})
	if !regexp.MustCompile(`^timeout after 1s elapsed [1-3]\d\d\dms$`).MatchString(out) {
		t.Errorf("got %q", out)
	}
	if d := time.Since(begin); d < time.Second || d > 5*time.Second {
		t.Errorf("timed out after %v", d)
	}

	// timeout_seconds is at most wait_timeout_max_seconds.
	begin = time.Now()
	out = e.call("wait_for_log", M{"pattern": "never logged", "timeout_seconds": 3600})
	if !regexp.MustCompile(`^timeout after 2s elapsed [2-4]\d\d\dms$`).MatchString(out) {
		t.Errorf("got %q", out)
	}
	if d := time.Since(begin); d > 10*time.Second {
		t.Errorf("timed out after %v", d)
	}

	begin = time.Now()
	got := e.fail("wait_for_log", M{"pattern": "(unclosed", "regex": true, "timeout_seconds": 2})
	if !strings.HasPrefix(got, "error: invalid regex: ") {
		t.Errorf("got %q", got)
	}
	if d := time.Since(begin); d > time.Second {
		t.Errorf("an invalid regex took %v, want an immediate error", d)
	}
	e.fail("wait_for_log", M{"regex": true}) // pattern is required
}

// §8.6, §10: a blocked wait_for_log holds up neither receipt nor other
// tools, on its own session or another.
func TestBlockedWaitForLogHoldsNothingUp(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "hello"))
	e.awaitLast("shop", "r1", 1)

	type result struct {
		text  string
		isErr bool
	}
	blocked := make(chan result, 3)
	for _, cs := range []*mcp.ClientSession{e.a, e.a, e.b} {
		go func() {
			text, isErr := e.callOn(cs, "wait_for_log", M{"project_id": "shop", "pattern": "release the waiters", "timeout_seconds": 30})
			blocked <- result{text, isErr}
		}()
	}
	time.Sleep(300 * time.Millisecond) // let them block

	other := e.dial()
	other.send(ev("other", "node-z", "INFO", "another project"))
	e.awaitLast("other", "r1", 1)

	begin := time.Now()
	for i := 0; i < 200; i++ {
		s.send(ev("shop", "node-a", "ERROR", fmt.Sprint("while blocked ", i)))
	}
	e.awaitLast("shop", "r1", 201) // receipt goes on
	shop := func(extra M) M {
		m := M{"project_id": "shop"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for _, cs := range []*mcp.ClientSession{e.a, e.b} {
		for _, c := range []struct {
			tool string
			args M
		}{
			{"list_runs", M{}},
			{"grep_logs", shop(M{"min_level": "ERROR"})},
			{"grep_logs", shop(M{"pattern": "while blocked 199", "output": "count"})},
			{"get_log_detail", shop(M{"log_id": 201})},
			{"get_surrounding_logs", shop(M{"around": 201})},
			{"wait_for_log", shop(M{"pattern": "while blocked 7"})},
			{"start_new_run", M{"project_id": "other", "label": "meanwhile"}},
		} {
			if text, isErr := e.callOn(cs, c.tool, c.args); isErr {
				t.Errorf("%s while a wait is blocked: %s", c.tool, text)
			}
		}
	}
	if d := time.Since(begin); d > 5*time.Second {
		t.Errorf("receipt and tools took %v while wait_for_log was blocked", d)
	}
	select {
	case r := <-blocked:
		t.Fatalf("a waiter returned early: %q", r.text)
	default:
	}

	s.send(ev("shop", "node-a", "INFO", "release the waiters"))
	for i := 0; i < 3; i++ {
		select {
		case r := <-blocked:
			if r.isErr || !strings.Contains(r.text, "matched run r1 elapsed ") || !strings.Contains(r.text, "\n#202 ") {
				t.Errorf("waiter: %q", r.text)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("a blocked wait_for_log did not return")
		}
	}
}
