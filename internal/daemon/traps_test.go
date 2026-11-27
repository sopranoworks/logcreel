package daemon_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/config"
)

// Parts of a trap line (§7) as regular expressions: the time of an entry
// line, and the time a trap was set.
const (
	reClock = `\d\d:\d\d:\d\d\.\d{3}`
	reSince = `\d\d:\d\d:\d\d`
)

// wantLine requires a line to match a regular expression as a whole.
func wantLine(t *testing.T, line, re string) {
	t.Helper()
	if !regexp.MustCompile(`^` + re + `$`).MatchString(line) {
		t.Errorf("line:\n%s\nwant it to match:\n%s", line, re)
	}
}

// §8.6, §7: a trap set on a run that already holds a match is caught at
// once, and the trap line says so, with the entry line of that entry.
func TestTrapCaughtAtOnce(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("shop", "login", "INFO", "booting"),
		ev("shop", "login", "INFO", "incoming servers:List(a, b)"),
	)
	e.awaitLast("shop", "r1", 2)

	out := e.trap(M{"nodes": []string{"login"}, "min_level": "INFO", "pattern": "incoming servers:"})
	wantLine(t, out, `t1 \[nodes login, min_level INFO, pattern "incoming servers:"\] caught in r1: #2 `+reClock+` INFO login  incoming servers:List\(a, b\)`)
	// The entry line in it is the one grep_logs shows for the entry.
	if entry := lines(e.call("grep_logs", M{"pattern": "incoming servers:"}))[1]; !strings.HasSuffix(out, "] caught in r1: "+entry) {
		t.Errorf("the trap line:\n%s\ndoes not end with the entry line:\n%s", out, entry)
	}
	if got, want := e.call("check_log_traps", nil), "project shop\n"+out; got != want {
		t.Errorf("check_log_traps:\n%s\nwant:\n%s", got, want)
	}
}

// §8.6, §7: a trap set before its line arrives is waiting; after the
// line has arrived, check_log_traps shows it caught, with that entry
// line.
func TestTrapWaitingThenCaught(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r1", 1)

	out := e.trap(M{"pattern": "Started OrderService"})
	wantLine(t, out, `t1 \[pattern "Started OrderService"\] waiting on r1 since `+reSince)
	if got, want := e.call("check_log_traps", nil), "project shop\n"+out; got != want {
		t.Errorf("check_log_traps before the line:\n%s\nwant:\n%s", got, want)
	}

	s.send(
		ev("shop", "node-a", "INFO", "still booting"),
		ev("shop", "node-a", "INFO", "Started OrderService in 3.2s"),
	)
	e.awaitLast("shop", "r1", 3)
	got := lines(e.call("check_log_traps", nil))
	if len(got) != 2 || got[0] != "project shop" {
		t.Fatalf("check_log_traps after the line: %q", got)
	}
	wantLine(t, got[1], `t1 \[pattern "Started OrderService"\] caught in r1: #3 `+reClock+` INFO node-a  Started OrderService in 3\.2s`)
	if entry := lines(e.call("grep_logs", M{"pattern": "Started OrderService"}))[1]; !strings.HasSuffix(got[1], "] caught in r1: "+entry) {
		t.Errorf("the trap line:\n%s\ndoes not end with the entry line:\n%s", got[1], entry)
	}
}

// §8.6: the caught entry line is kept with the trap: after the entry has
// flowed out of the buckets, the trap still shows the same line.
func TestTrapKeepsCaughtLineAfterEntryFlowedOut(t *testing.T) {
	e := start(t, func(c *config.Config) { c.Storage.GeneralBucketBytes = 1000 })
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	before := e.trap(M{"pattern": "Server ready"})
	e.contains(before, `t1 [pattern "Server ready"] caught in r1: #1 `, " INFO node-a  Server ready")

	for i := 0; i < 8; i++ {
		s.send(sized(300, "logcreel.project", "shop", "logcreel.node", "node-a", "log.level", "INFO", "message", "filling the bucket"))
	}
	e.awaitLast("shop", "r1", 9)
	e.flowedOut(nil, 1)
	e.wantIDs(e.call("grep_logs", M{"pattern": "Server ready"}), "")

	if got := e.trapLine("shop", "t1"); got != before {
		t.Errorf("the trap after its entry flowed out:\n%s\nwant the line as it was:\n%s", got, before)
	}
	// Set again, it is the same trap with the same line, not a new one
	// that finds nothing.
	if got := e.trap(M{"pattern": "Server ready"}); got != before {
		t.Errorf("set again:\n%s\nwant:\n%s", got, before)
	}
}

// §7, §8.6: (+N more) counts the entries of the same run that matched
// after the caught one, and is absent when there are none.
func TestTrapCountsLaterMatches(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("shop", "node-a", "INFO", "step 1 done"),
		ev("shop", "node-a", "INFO", "something else"),
		ev("shop", "node-b", "INFO", "step 2 done"),
	)
	e.awaitLast("shop", "r1", 3)

	// Among the entries already held: the first is caught, the other counted.
	wantLine(t, e.trap(M{"pattern": "done"}), `t1 \[pattern "done"\] caught in r1: #1 `+reClock+` INFO node-a  step 1 done  \(\+1 more\)`)
	// No later match: nothing follows the entry line.
	wantLine(t, e.trap(M{"pattern": "step 2"}), `t2 \[pattern "step 2"\] caught in r1: #3 `+reClock+` INFO node-b  step 2 done`)
	// Not caught: no count either.
	wantLine(t, e.trap(M{"pattern": "step 4"}), `t3 \[pattern "step 4"\] waiting on r1 since `+reSince)

	s.send(
		ev("shop", "node-a", "INFO", "step 3 done"),
		ev("shop", "node-a", "INFO", "nothing"),
		ev("shop", "node-b", "INFO", "step 4 done"),
	)
	e.awaitLast("shop", "r1", 6)
	wantLine(t, e.trapLine("shop", "t1"), `t1 \[pattern "done"\] caught in r1: #1 `+reClock+` INFO node-a  step 1 done  \(\+3 more\)`)
	wantLine(t, e.trapLine("shop", "t2"), `t2 \[pattern "step 2"\] caught in r1: #3 `+reClock+` INFO node-b  step 2 done`)
	wantLine(t, e.trapLine("shop", "t3"), `t3 \[pattern "step 4"\] caught in r1: #6 `+reClock+` INFO node-b  step 4 done`)

	// A match in another run is not counted.
	e.call("start_new_run", nil)
	s.send(ev("shop", "node-a", "INFO", "step 5 done"))
	e.awaitLast("shop", "r2", 1)
	e.contains(e.trapLine("shop", "t1"), "  step 1 done  (+3 more)")
	e.lacks(e.trapLine("shop", "t2"), "more)")
	e.lacks(e.trapLine("shop", "t3"), "more)")
}

// §8.6: with no run yet, and with the latest run closed, a trap waits
// for the next run: it does not catch the closed run's entries, and it
// catches in the new run.
func TestTrapWaitsForTheNextRun(t *testing.T) {
	e := start(t, nil)

	// No run yet.
	wantLine(t, e.trap(M{"project_id": "shop", "pattern": "Server ready"}), `t1 \[pattern "Server ready"\] waiting for the next run since `+reSince)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	wantLine(t, e.trapLine("shop", "t1"), `t1 \[pattern "Server ready"\] caught in r1: #1 `+reClock+` INFO node-a  Server ready`)

	// The latest run closed: its entry, which matches, is not caught.
	s.close()
	e.awaitState("shop", "r1", "closed")
	out := e.trap(M{"pattern": "Server ready"})
	wantLine(t, out, `t2 \[pattern "Server ready"\] waiting for the next run since `+reSince)
	if got := e.trapLine("shop", "t2"); got != out {
		t.Errorf("check_log_traps: %q, want %q", got, out)
	}

	// The next run starts: the trap is on it, and catches in it.
	s2 := e.dial()
	s2.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r2", 1)
	wantLine(t, e.trapLine("shop", "t2"), `t2 \[pattern "Server ready"\] waiting on r2 since `+reSince)
	s2.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r2", 2)
	wantLine(t, e.trapLine("shop", "t2"), `t2 \[pattern "Server ready"\] caught in r2: #2 `+reClock+` INFO node-a  Server ready`)
	// The first trap stays with its run: r2's match is not its own.
	wantLine(t, e.trapLine("shop", "t1"), `t1 \[pattern "Server ready"\] caught in r1: #1 `+reClock+` INFO node-a  Server ready`)
}

// §8.6: with run_id the trap is on that run, whatever the latest run
// is; a run not held is an error.
func TestTrapOnNamedRun(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	e.contains(e.call("start_new_run", nil), "run r2 project shop ")
	s.send(ev("shop", "node-a", "INFO", "booting"), ev("shop", "node-b", "INFO", "Server ready", "logcreel.run", "par1"))
	e.awaitLast("shop", "r2", 1)
	e.awaitLast("shop", "ext:par1", 1)

	// r1 is not the latest run; its entry is caught.
	wantLine(t, e.trap(M{"run_id": "r1", "pattern": "Server ready"}), `t1 \[run r1, pattern "Server ready"\] caught in r1: #1 `+reClock+` INFO node-a  Server ready`)
	wantLine(t, e.trap(M{"run_id": "r2", "pattern": "Server ready"}), `t2 \[run r2, pattern "Server ready"\] waiting on r2 since `+reSince)
	wantLine(t, e.trap(M{"run_id": "ext:par1", "pattern": "Server ready"}), `t3 \[run ext:par1, pattern "Server ready"\] caught in ext:par1: #1 `+reClock+` INFO node-b  Server ready`)

	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r2", 2)
	e.contains(e.trapLine("shop", "t2"), `t2 [run r2, pattern "Server ready"] caught in r2: #2 `)
	e.lacks(e.trapLine("shop", "t1"), "more)")
	e.lacks(e.trapLine("shop", "t3"), "more)")

	if got := e.fail("set_log_trap", M{"run_id": "r9", "pattern": "Server ready"}); got != `error: run "r9" is not held in project "shop"` {
		t.Errorf("a run not held: %q", got)
	}
	if got := e.fail("set_log_trap", M{"run_id": "par1", "pattern": "Server ready"}); got != `error: run "par1" is not held in project "shop"` {
		t.Errorf("a run not held: %q", got)
	}
	if got := lines(e.call("check_log_traps", nil)); len(got) != 4 {
		t.Errorf("a refused call set a trap: %q", got)
	}
}

// §8.6: the same conditions and the same run twice return the same trap,
// not another one.
func TestSameConditionsReturnTheSameTrap(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting", "service.name", "orders"))
	e.awaitLast("shop", "r1", 1)

	args := func() M {
		return M{"nodes": []string{"node-b", "node-a"}, "service_name": "orders", "min_level": "info", "pattern": "Server ready"}
	}
	first := e.trap(args())
	// §7: the conditions in the order run, nodes, service_name,
	// min_level, pattern.
	wantLine(t, first, `t1 \[nodes node-a,node-b, service_name orders, min_level INFO, pattern "Server ready"\] waiting on r1 since `+reSince)
	if got := e.trap(args()); got != first {
		t.Errorf("the same conditions again:\n%s\nwant:\n%s", got, first)
	}
	// The same conditions written another way.
	if got := e.trap(M{"nodes": []string{"node-a", "node-b", "node-a"}, "service_name": "orders", "min_level": "INFO", "pattern": "Server ready", "regex": false}); got != first {
		t.Errorf("the same conditions written another way:\n%s\nwant:\n%s", got, first)
	}
	// From another session.
	if got, _ := e.callOn(e.b, "set_log_trap", args()); got != first {
		t.Errorf("the same conditions from another session:\n%s\nwant:\n%s", got, first)
	}

	// Any condition that differs makes another trap.
	other := func(change func(M), want string) {
		t.Helper()
		a := args()
		change(a)
		wantLine(t, e.trap(a), want+` waiting on r1 since `+reSince)
	}
	other(func(a M) { a["pattern"] = "Server ready!" }, `t2 \[nodes node-a,node-b, service_name orders, min_level INFO, pattern "Server ready!"\]`)
	other(func(a M) { a["regex"] = true }, `t3 \[nodes node-a,node-b, service_name orders, min_level INFO, regex "Server ready"\]`)
	other(func(a M) { a["run_id"] = "r1" }, `t4 \[run r1, nodes node-a,node-b, service_name orders, min_level INFO, pattern "Server ready"\]`)
	other(func(a M) { a["nodes"] = []string{"node-a"} }, `t5 \[nodes node-a, service_name orders, min_level INFO, pattern "Server ready"\]`)
	other(func(a M) { delete(a, "service_name") }, `t6 \[nodes node-a,node-b, min_level INFO, pattern "Server ready"\]`)
	other(func(a M) { a["min_level"] = "warning" }, `t7 \[nodes node-a,node-b, service_name orders, min_level WARN, pattern "Server ready"\]`)
	other(func(a M) { delete(a, "min_level") }, `t8 \[nodes node-a,node-b, service_name orders, pattern "Server ready"\]`)
	if got := lines(e.call("check_log_traps", nil)); len(got) != 9 || got[1] != first {
		t.Errorf("check_log_traps, want the project and eight traps, the first unchanged: %q", got)
	}

	// Once it has caught, the same conditions return it with what it caught.
	s.send(ev("shop", "node-a", "INFO", "Server ready", "service.name", "orders"))
	e.awaitLast("shop", "r1", 2)
	caught := e.trap(args())
	e.contains(caught, `t1 [nodes node-a,node-b, service_name orders, min_level INFO, pattern "Server ready"] caught in r1: #2 `)

	// The same "next run": the run is closed, and a trap for the next
	// run is another trap than the one on r1, and itself returned again.
	s.close()
	e.awaitState("shop", "r1", "closed")
	next := e.trap(args())
	wantLine(t, next, `t9 \[nodes node-a,node-b, service_name orders, min_level INFO, pattern "Server ready"\] waiting for the next run since `+reSince)
	if got := e.trap(args()); got != next {
		t.Errorf("the same next run again:\n%s\nwant:\n%s", got, next)
	}
	if got := e.trapLine("shop", "t1"); got != caught {
		t.Errorf("the trap on r1: %q, want %q", got, caught)
	}
}

// §8.6: a trap is removed traps.ttl after it was set, caught or not, and
// its id is not used again.
func TestTrapRemovedAfterTTL(t *testing.T) {
	const ttl = 1500 * time.Millisecond
	e := start(t, func(c *config.Config) { c.Traps.TTL = config.Duration(ttl) })
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)

	begin := time.Now()
	e.contains(e.trap(M{"pattern": "Server ready"}), `t1 [pattern "Server ready"] caught in r1: #1 `)
	e.contains(e.trap(M{"pattern": "never logged"}), `t2 [pattern "never logged"] waiting on r1 since `)
	if time.Since(begin) < ttl/2 {
		if got := lines(e.call("check_log_traps", nil)); len(got) != 3 {
			t.Errorf("before the ttl: %q", got)
		}
	}

	time.Sleep(time.Until(begin.Add(ttl + 300*time.Millisecond)))
	if got := e.call("check_log_traps", nil); got != "project shop\nno traps" {
		t.Errorf("after the ttl:\n%s", got)
	}
	// The entry is still held; only the traps went.
	e.wantIDs(e.call("grep_logs", M{"pattern": "Server ready"}), "1")
	// Set again they are new traps, with ids not used before.
	e.contains(e.trap(M{"pattern": "Server ready"}), `t3 [pattern "Server ready"] caught in r1: #1 `)
	e.contains(e.trap(M{"pattern": "never logged"}), `t4 [pattern "never logged"] waiting on r1 since `)
}

// §4.1, §8.6: set_log_trap creates a project not yet held, and a
// project holding only a trap is not released after
// empty_project_release, while one holding nothing is.
func TestProjectHoldingOnlyATrapIsNotReleased(t *testing.T) {
	const release = 400 * time.Millisecond
	e := start(t, func(c *config.Config) { c.Storage.EmptyProjectRelease = config.Duration(release) })
	if got := e.call("list_runs", nil); got != "no projects are held" {
		t.Fatalf("list_runs = %q", got)
	}

	out := e.trap(M{"project_id": "trapped", "pattern": "Server ready"})
	wantLine(t, out, `t1 \[pattern "Server ready"\] waiting for the next run since `+reSince)
	if got := e.call("list_runs", M{"project_id": "trapped"}); got != "project trapped" {
		t.Errorf("list_runs of the project the trap created: %q", got)
	}
	// A project holding nothing, for comparison.
	e.contains(e.call("start_new_run", M{"project_id": "bare"}), "run r1 project bare ")
	e.contains(e.call("list_runs", nil), "project bare\n", "project trapped")

	await(t, "release of the project holding nothing", func() bool {
		out, _ := e.callOn(e.a, "list_runs", nil)
		return !strings.Contains(out, "project bare")
	})
	// Well past empty_project_release and several sweeps later the
	// project with the trap is held, and its trap with it.
	time.Sleep(release + 2500*time.Millisecond)
	if got := e.call("list_runs", nil); got != "project trapped" {
		t.Errorf("list_runs = %q, want the project holding only a trap", got)
	}
	if got := e.call("check_log_traps", nil); got != "project trapped\n"+out {
		t.Errorf("check_log_traps:\n%s\nwant:\n%s", got, "project trapped\n"+out)
	}
	// And the trap still works.
	s := e.dial()
	s.send(ev("trapped", "node-a", "INFO", "Server ready"))
	e.awaitLast("trapped", "r1", 1)
	e.contains(e.trapLine("trapped", "t1"), "] caught in r1: #1 ")
}

// §8.6: traps belong to the project, not to the session that set them:
// traps set in one MCP session are seen by check_log_traps in another.
func TestTrapsAreSeenFromAnotherSession(t *testing.T) {
	e := start(t, nil)
	if e.a.ID() == e.b.ID() {
		t.Fatalf("both sessions have the id %q", e.a.ID())
	}
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r1", 1)

	fromA := e.trap(M{"pattern": "Server ready"})
	fromB, isErr := e.callOn(e.b, "set_log_trap", M{"pattern": "Listening"})
	if isErr || !strings.HasPrefix(fromB, `t2 [pattern "Listening"] waiting on r1 since `) {
		t.Fatalf("set_log_trap in the second session: %q", fromB)
	}
	want := "project shop\n" + fromA + "\n" + fromB
	for i, cs := range []*mcp.ClientSession{e.a, e.b} {
		if got, _ := e.callOn(cs, "check_log_traps", nil); got != want {
			t.Errorf("check_log_traps in session %d:\n%s\nwant:\n%s", i+1, got, want)
		}
	}

	// What one session's trap caught, the other sees.
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 2)
	got, _ := e.callOn(e.b, "check_log_traps", M{"project_id": "shop"})
	e.contains(got, `t1 [pattern "Server ready"] caught in r1: #2 `, "\n"+fromB)

	// A session connected afterwards sees them too.
	c := connect(t, e.d.MCPURL())
	later, _ := e.callOn(c, "check_log_traps", nil)
	if later != got {
		t.Errorf("check_log_traps in a third session:\n%s\nwant:\n%s", later, got)
	}
}

// §7, §8.7: check_log_traps for a project with no traps.
func TestCheckLogTrapsWithNone(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	if got := e.call("check_log_traps", nil); got != "project shop\nno traps" {
		t.Errorf("check_log_traps: %q", got)
	}
	if got := e.call("check_log_traps", M{"project_id": "shop"}); got != "project shop\nno traps" {
		t.Errorf("check_log_traps with project_id: %q", got)
	}
	// It creates nothing: a project not held is an error (§5.3).
	if got := e.fail("check_log_traps", M{"project_id": "other"}); got != `error: project "other" is not held; projects held: shop` {
		t.Errorf("a project not held: %q", got)
	}
	e.fail("check_log_traps", M{"run_id": "r1"}) // not a parameter of this tool
}

// §1, §8.6, §8.7, §10: no call of either tool waits for logs: each
// returns at once, whatever the state of what it is asked about.
func TestTrapToolsReturnAtOnce(t *testing.T) {
	e := start(t, nil)
	timed := func(tool string, args M, want string) {
		t.Helper()
		begin := time.Now()
		out := e.call(tool, args)
		if d := time.Since(begin); d > time.Second {
			t.Errorf("%s(%v) took %v", tool, args, d)
		}
		e.contains(out, want)
	}
	// A project not yet held, with no run.
	timed("set_log_trap", M{"project_id": "shop", "pattern": "never logged"}, "] waiting for the next run since ")
	timed("check_log_traps", M{"project_id": "shop"}, "] waiting for the next run since ")

	// An open run that never gets the line.
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r1", 1)
	timed("set_log_trap", M{"pattern": "never logged", "min_level": "ERROR"}, "] waiting on r1 since ")
	timed("set_log_trap", M{"run_id": "r1", "pattern": `never \w+`, "regex": true, "nodes": []string{"node-a"}}, "] waiting on r1 since ")
	timed("set_log_trap", M{"pattern": "booting"}, "] caught in r1: #1 ")
	timed("check_log_traps", nil, "] waiting on r1 since ")

	// A closed run, with nothing starting after it.
	s.close()
	e.awaitState("shop", "r1", "closed")
	timed("set_log_trap", M{"pattern": "never logged", "service_name": "orders"}, "] waiting for the next run since ")
	timed("set_log_trap", M{"run_id": "r1", "pattern": "never logged"}, "] waiting on r1 since ")
	timed("check_log_traps", nil, "] waiting for the next run since ")

	// The errors come at once too.
	begin := time.Now()
	if got := e.fail("set_log_trap", M{"pattern": "(unclosed", "regex": true}); !strings.HasPrefix(got, "error: invalid regex: ") {
		t.Errorf("got %q", got)
	}
	if got := e.fail("set_log_trap", M{"regex": true}); got != "error: pattern is required" {
		t.Errorf("got %q", got)
	}
	if d := time.Since(begin); d > time.Second {
		t.Errorf("the refused calls took %v", d)
	}
}
