package daemon_test

import (
	"regexp"
	"strconv"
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
	e.contains(e.trapLineOn("shop", "r1", "t1"), "  step 1 done  (+3 more)")
	e.contains(e.trapLineOn("shop", "r1", "t2"), "  step 2 done")
	e.lacks(e.trapLineOn("shop", "r1", "t2"), "more)")
	e.contains(e.trapLineOn("shop", "r1", "t3"), "  step 4 done")
	e.lacks(e.trapLineOn("shop", "r1", "t3"), "more)")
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
	wantLine(t, e.trapLineOn("shop", "r1", "t1"), `t1 \[pattern "Server ready"\] caught in r1: #1 `+reClock+` INFO node-a  Server ready`)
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
	e.contains(e.trapLineOn("shop", "r2", "t2"), `t2 [run r2, pattern "Server ready"] caught in r2: #2 `)
	e.contains(e.trapLineOn("shop", "r1", "t1"), "] caught in r1: #1 ")
	e.lacks(e.trapLineOn("shop", "r1", "t1"), "more)")
	e.contains(e.trapLineOn("shop", "ext:par1", "t3"), "] caught in ext:par1: #1 ")
	e.lacks(e.trapLineOn("shop", "ext:par1", "t3"), "more)")

	if got := e.fail("set_log_trap", M{"run_id": "r9", "pattern": "Server ready"}); got != `error: run "r9" is not held in project "shop"` {
		t.Errorf("a run not held: %q", got)
	}
	if got := e.fail("set_log_trap", M{"run_id": "par1", "pattern": "Server ready"}); got != `error: run "par1" is not held in project "shop"` {
		t.Errorf("a run not held: %q", got)
	}
	for _, run := range []string{"r1", "r2", "ext:par1"} {
		if got := lines(e.call("check_log_traps", M{"run_id": run})); len(got) != 2 {
			t.Errorf("a refused call set a trap on %s: %q", run, got)
		}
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

// §4.1, §8.6: set_log_trap creates a project not yet held, and traps do
// not keep a project held: a project holding only a trap is released
// after empty_project_release, its trap with it.
func TestProjectHoldingOnlyATrapIsReleased(t *testing.T) {
	const release = 400 * time.Millisecond
	e := start(t, func(c *config.Config) { c.Storage.EmptyProjectRelease = config.Duration(release) })
	if got := e.call("list_runs", nil); got != "no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)" {
		t.Fatalf("list_runs = %q", got)
	}

	begin := time.Now()
	out := e.trap(M{"project_id": "trapped", "pattern": "Server ready"})
	wantLine(t, out, `t1 \[pattern "Server ready"\] waiting for the next run since `+reSince)
	if time.Since(begin) < release/2 {
		if got := e.call("list_runs", M{"project_id": "trapped"}); got != "project trapped" {
			t.Errorf("list_runs of the project the trap created: %q", got)
		}
		if got := e.call("check_log_traps", M{"project_id": "trapped"}); got != "project trapped\n"+out {
			t.Errorf("check_log_traps:\n%s\nwant:\n%s", got, "project trapped\n"+out)
		}
	}

	await(t, "release of the project holding only a trap", func() bool {
		out, _ := e.callOn(e.a, "list_runs", nil)
		return out == "no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)"
	})
	if got := e.fail("check_log_traps", M{"project_id": "trapped"}); got != `error: project "trapped" is not held; no projects are held` {
		t.Errorf("check_log_traps of the released project: %q", got)
	}
	// The trap went with the project: a log that would have matched
	// starts the project anew, with no trap.
	s := e.dial()
	s.send(ev("trapped", "node-a", "INFO", "Server ready"))
	e.awaitLast("trapped", "r1", 1)
	if got := e.call("check_log_traps", nil); got != "project trapped\nno traps" {
		t.Errorf("check_log_traps after the project came back:\n%s", got)
	}
	if got := e.call("check_log_traps", M{"run_id": "r1"}); got != "project trapped\nno traps" {
		t.Errorf("check_log_traps of r1 after the project came back:\n%s", got)
	}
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
	if got := e.call("check_log_traps", M{"run_id": "r1"}); got != "project shop\nno traps" {
		t.Errorf("check_log_traps with run_id: %q", got)
	}
	e.fail("check_log_traps", M{"nodes": []string{"node-a"}}) // not a parameter of this tool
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

// §8.6, §8.7: after a new run has started automatically, check_log_traps
// without run_id no longer lists the previous run's traps, and lists
// those that were waiting for the next run, on the new run.
func TestCheckLogTrapsAfterAnAutomaticRun(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	caught := e.trap(M{"pattern": "Server ready"})
	wantLine(t, caught, `t1 \[pattern "Server ready"\] caught in r1: #1 `+reClock+` INFO node-a  Server ready`)
	waiting := e.trap(M{"pattern": "never logged"})
	wantLine(t, waiting, `t2 \[pattern "never logged"\] waiting on r1 since `+reSince)
	s.close()
	e.awaitState("shop", "r1", "closed")
	next := e.trap(M{"pattern": "Listening"})
	wantLine(t, next, `t3 \[pattern "Listening"\] waiting for the next run since `+reSince)
	// r1 is still the latest run: its traps and the waiting one.
	if got, want := e.call("check_log_traps", nil), "project shop\n"+caught+"\n"+waiting+"\n"+next; got != want {
		t.Errorf("check_log_traps before the new run:\n%s\nwant:\n%s", got, want)
	}

	// The system starts again: r2, by itself.
	s2 := e.dial()
	s2.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r2", 1)
	if r := e.runs("shop"); r["r2"][colBoundary] != "auto" {
		t.Fatalf("runs = %v, want r2 started automatically", r)
	}
	got := lines(e.call("check_log_traps", nil))
	if len(got) != 2 || got[0] != "project shop" {
		t.Fatalf("check_log_traps after the new run, want the project and t3 only: %q", got)
	}
	wantLine(t, got[1], `t3 \[pattern "Listening"\] waiting on r2 since `+reSince)
	// The previous run's traps are its own, unchanged.
	if got, want := e.call("check_log_traps", M{"run_id": "r1"}), "project shop\n"+caught+"\n"+waiting; got != want {
		t.Errorf("check_log_traps of r1:\n%s\nwant:\n%s", got, want)
	}
	if got, want := e.call("check_log_traps", M{"run_id": "r2"}), strings.Join(got, "\n"); got != want {
		t.Errorf("check_log_traps of r2:\n%s\nwant:\n%s", got, want)
	}
}

// §8.6, §8.7: the same after start_new_run: without run_id the previous
// run's traps are no longer listed, and those that were waiting for the
// next run are, on the new run.
func TestCheckLogTrapsAfterStartNewRun(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	caught := e.trap(M{"pattern": "Server ready"})
	e.contains(caught, `t1 [pattern "Server ready"] caught in r1: #1 `)
	waiting := e.trap(M{"pattern": "never logged"})
	e.contains(waiting, `t2 [pattern "never logged"] waiting on r1 since `)
	s.close()
	e.awaitState("shop", "r1", "closed")
	next := e.trap(M{"pattern": "Listening"})
	e.contains(next, `t3 [pattern "Listening"] waiting for the next run since `)

	e.contains(e.call("start_new_run", nil), "run r2 project shop ")
	if r := e.runs("shop"); r["r2"][colBoundary] != "manual" {
		t.Fatalf("runs = %v, want r2 started by start_new_run", r)
	}
	got := lines(e.call("check_log_traps", nil))
	if len(got) != 2 || got[0] != "project shop" {
		t.Fatalf("check_log_traps after start_new_run, want the project and t3 only: %q", got)
	}
	wantLine(t, got[1], `t3 \[pattern "Listening"\] waiting on r2 since `+reSince)
	if got, want := e.call("check_log_traps", M{"run_id": "r1"}), "project shop\n"+caught+"\n"+waiting; got != want {
		t.Errorf("check_log_traps of r1:\n%s\nwant:\n%s", got, want)
	}
	// A trap set now is on the new run, and listed with the other.
	e.contains(e.trap(M{"pattern": "Server ready"}), `t4 [pattern "Server ready"] waiting on r2 since `)
	if got := lines(e.call("check_log_traps", nil)); len(got) != 3 || trapID(got[1]) != "t3" || trapID(got[2]) != "t4" {
		t.Errorf("check_log_traps, want t3 and t4: %q", got)
	}
}

// §8.6, §8.7: a trap on a run is not carried to the next run: it does
// not catch there, even when the same line arrives; with run_id of the
// old run it is still listed, with what it caught.
func TestTrapDoesNotCatchInTheNextRun(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 1)
	caught := e.trap(M{"pattern": "Server ready"})
	wantLine(t, caught, `t1 \[pattern "Server ready"\] caught in r1: #1 `+reClock+` INFO node-a  Server ready`)
	waiting := e.trap(M{"pattern": "Listening"})
	wantLine(t, waiting, `t2 \[pattern "Listening"\] waiting on r1 since `+reSince)

	// The next run, with the connection kept open, gets the same line
	// and the line the other trap waits for.
	e.contains(e.call("start_new_run", nil), "run r2 project shop ")
	s.send(ev("shop", "node-a", "INFO", "Server ready"), ev("shop", "node-a", "INFO", "Listening on 8080"))
	e.awaitLast("shop", "r2", 2)
	e.wantIDs(e.call("grep_logs", M{"run_id": "r2", "pattern": "Server ready"}), "1")

	// The new run has no trap of its own.
	if got := e.call("check_log_traps", nil); got != "project shop\nno traps" {
		t.Errorf("check_log_traps after the new run:\n%s", got)
	}
	if got := e.call("check_log_traps", M{"run_id": "r2"}); got != "project shop\nno traps" {
		t.Errorf("check_log_traps of r2:\n%s", got)
	}
	// The old run's traps are as they were: what was caught, nothing
	// counted from r2, and the waiting one still waiting on r1.
	if got, want := e.call("check_log_traps", M{"run_id": "r1"}), "project shop\n"+caught+"\n"+waiting; got != want {
		t.Errorf("check_log_traps of r1:\n%s\nwant:\n%s", got, want)
	}

	// The same again through an automatic run.
	s.close()
	e.awaitState("shop", "r2", "closed")
	s2 := e.dial()
	s2.send(ev("shop", "node-a", "INFO", "Server ready"), ev("shop", "node-a", "INFO", "Listening on 8080"))
	e.awaitLast("shop", "r3", 2)
	if got := e.call("check_log_traps", nil); got != "project shop\nno traps" {
		t.Errorf("check_log_traps after r3:\n%s", got)
	}
	if got, want := e.call("check_log_traps", M{"run_id": "r1"}), "project shop\n"+caught+"\n"+waiting; got != want {
		t.Errorf("check_log_traps of r1 after r3:\n%s\nwant:\n%s", got, want)
	}
	// To trap the line in the new run, the trap is set again: another trap.
	e.contains(e.trap(M{"pattern": "Server ready"}), `t3 [pattern "Server ready"] caught in r3: #1 `)
}

// §8.6: a trap waiting for the next run takes a run started by
// start_new_run, and catches in it.
func TestTrapWaitingForTheNextRunTakesStartNewRun(t *testing.T) {
	e := start(t, nil)

	// A project with no run yet.
	first := e.trap(M{"project_id": "shop", "pattern": "Server ready"})
	wantLine(t, first, `t1 \[pattern "Server ready"\] waiting for the next run since `+reSince)
	e.contains(e.call("start_new_run", M{"project_id": "shop", "label": "first start"}), "run r1 project shop ")
	wantLine(t, e.trapLine("shop", "t1"), `t1 \[pattern "Server ready"\] waiting on r1 since `+reSince)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting"), ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 2)
	if r := e.runs("shop"); len(r) != 1 {
		t.Fatalf("runs = %v, want r1 only", r)
	}
	wantLine(t, e.trapLine("shop", "t1"), `t1 \[pattern "Server ready"\] caught in r1: #2 `+reClock+` INFO node-a  Server ready`)

	// After a closed run.
	s.close()
	e.awaitState("shop", "r1", "closed")
	wantLine(t, e.trap(M{"pattern": "Server ready"}), `t2 \[pattern "Server ready"\] waiting for the next run since `+reSince)
	e.contains(e.call("start_new_run", nil), "run r2 project shop ")
	wantLine(t, e.trapLine("shop", "t2"), `t2 \[pattern "Server ready"\] waiting on r2 since `+reSince)
	// Once it has a run it is that run's trap: the same conditions set
	// again return it.
	if got := trapID(e.trap(M{"pattern": "Server ready"})); got != "t2" {
		t.Errorf("the same conditions on r2 gave %s, want t2", got)
	}
	s2 := e.dial()
	s2.send(ev("shop", "node-a", "INFO", "Server ready"))
	e.awaitLast("shop", "r2", 1)
	wantLine(t, e.trapLine("shop", "t2"), `t2 \[pattern "Server ready"\] caught in r2: #1 `+reClock+` INFO node-a  Server ready`)
	wantLine(t, e.trapLineOn("shop", "r1", "t1"), `t1 \[pattern "Server ready"\] caught in r1: #2 `+reClock+` INFO node-a  Server ready`)
}

// §8.7: check_log_traps with run_id of a run not held is an error.
func TestCheckLogTrapsOfARunNotHeld(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "Server ready"), ev("shop", "node-b", "INFO", "Server ready", "logcreel.run", "par1"))
	e.awaitLast("shop", "r1", 1)
	e.awaitLast("shop", "ext:par1", 1)
	e.contains(e.trap(M{"run_id": "r1", "pattern": "Server ready"}), "] caught in r1: #1 ")

	for _, run := range []string{"r9", "r0", "par1", "ext:par2", "R1"} {
		if got, want := e.fail("check_log_traps", M{"run_id": run}), `error: run "`+run+`" is not held in project "shop"`; got != want {
			t.Errorf("run_id %q: %q, want %q", run, got, want)
		}
	}
	// The runs held are not errors, with or without traps.
	e.contains(e.call("check_log_traps", M{"run_id": "r1"}), "project shop\nt1 [")
	if got := e.call("check_log_traps", M{"run_id": "ext:par1"}); got != "project shop\nno traps" {
		t.Errorf("check_log_traps of ext:par1: %q", got)
	}
	// A project with no run yet holds no run at all.
	e.contains(e.trap(M{"project_id": "later", "pattern": "x"}), "] waiting for the next run since ")
	if got := e.fail("check_log_traps", M{"project_id": "later", "run_id": "r1"}); got != `error: run "r1" is not held in project "later"` {
		t.Errorf("a project with no run: %q", got)
	}
	e.contains(e.call("check_log_traps", M{"project_id": "later"}), "project later\nt1 [")
}

// maxTraps starts a daemon whose traps.max_per_run is n.
func maxTraps(t *testing.T, n int) *env {
	t.Helper()
	return start(t, func(c *config.Config) { c.Traps.MaxPerRun = n })
}

// §8.6: a run takes traps.max_per_run traps and refuses one more with
// the line of §8.6; a call that returns a trap already set is not
// refused.
func TestRunTakesMaxPerRunTraps(t *testing.T) {
	e := maxTraps(t, 3)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r1", 1)

	var set []string
	for _, pattern := range []string{"one", "two", "booting"} {
		set = append(set, e.trap(M{"pattern": pattern}))
	}
	wantLine(t, set[0], `t1 \[pattern "one"\] waiting on r1 since `+reSince)
	wantLine(t, set[2], `t3 \[pattern "booting"\] caught in r1: #1 `+reClock+` INFO node-a  booting`)

	const refused = "error: run r1 has 3 traps already (traps.max_per_run)"
	if got := e.fail("set_log_trap", M{"pattern": "four"}); got != refused {
		t.Errorf("a fourth trap: %q, want %q", got, refused)
	}
	// Named by run_id it is the same run and the same limit; a caught
	// trap counts like a waiting one.
	if got := e.fail("set_log_trap", M{"run_id": "r1", "pattern": "four"}); got != refused {
		t.Errorf("a fourth trap with run_id: %q, want %q", got, refused)
	}
	// The same conditions as a trap already set: that trap, not a refusal.
	for i, pattern := range []string{"one", "two", "booting"} {
		if got := e.trap(M{"pattern": pattern}); got != set[i] {
			t.Errorf("the same conditions again:\n%s\nwant the trap already set:\n%s", got, set[i])
		}
	}
	if got, want := e.call("check_log_traps", nil), "project shop\n"+strings.Join(set, "\n"); got != want {
		t.Errorf("check_log_traps:\n%s\nwant:\n%s", got, want)
	}
}

// §8.6: the traps waiting for the next run are limited in the same way,
// and count towards the run that takes them.
func TestNextRunTakesMaxPerRunTraps(t *testing.T) {
	e := maxTraps(t, 3)
	var set []string
	for _, pattern := range []string{"one", "two", "three"} {
		set = append(set, e.trap(M{"project_id": "shop", "pattern": pattern}))
	}
	wantLine(t, set[2], `t3 \[pattern "three"\] waiting for the next run since `+reSince)

	const refused = "error: the next run has 3 traps already (traps.max_per_run)"
	if got := e.fail("set_log_trap", M{"project_id": "shop", "pattern": "four"}); got != refused {
		t.Errorf("a fourth trap for the next run: %q, want %q", got, refused)
	}
	if got := e.trap(M{"project_id": "shop", "pattern": "two"}); got != set[1] {
		t.Errorf("the same conditions again:\n%s\nwant the trap already set:\n%s", got, set[1])
	}

	// The run starts and takes the three: it is full.
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r1", 1)
	out := lines(e.call("check_log_traps", M{"run_id": "r1"}))
	if len(out) != 4 {
		t.Fatalf("check_log_traps of r1: %q, want the three traps", out)
	}
	wantLine(t, out[1], `t1 \[pattern "one"\] waiting on r1 since `+reSince)
	if got, want := e.fail("set_log_trap", M{"pattern": "four"}), "error: run r1 has 3 traps already (traps.max_per_run)"; got != want {
		t.Errorf("a fourth trap on the run that took three waiting ones: %q, want %q", got, want)
	}
	// The same conditions on that run: the trap it took, not a refusal.
	if got := e.trap(M{"pattern": "two"}); got != out[2] {
		t.Errorf("the same conditions on the run:\n%s\nwant:\n%s", got, out[2])
	}
}

// §8.6: the limit is per run. The traps of an earlier run do not count
// towards a new run, nor towards the traps waiting for the next one.
func TestTrapsOfAnEarlierRunDoNotCountTowardsANewRun(t *testing.T) {
	e := maxTraps(t, 2)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r1", 1)
	e.trap(M{"pattern": "one"})
	e.trap(M{"pattern": "two"})
	if got, want := e.fail("set_log_trap", M{"pattern": "three"}), "error: run r1 has 2 traps already (traps.max_per_run)"; got != want {
		t.Fatalf("a third trap on r1: %q, want %q", got, want)
	}

	// r1 is full and closed: the next run still has room for two.
	s.close()
	e.awaitState("shop", "r1", "closed")
	wantLine(t, e.trap(M{"pattern": "three"}), `t3 \[pattern "three"\] waiting for the next run since `+reSince)
	wantLine(t, e.trap(M{"pattern": "four"}), `t4 \[pattern "four"\] waiting for the next run since `+reSince)
	if got, want := e.fail("set_log_trap", M{"pattern": "five"}), "error: the next run has 2 traps already (traps.max_per_run)"; got != want {
		t.Errorf("a third trap for the next run: %q, want %q", got, want)
	}

	// r2 takes those two. r3, started by hand, has none: two more fit.
	s = e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting again"))
	e.awaitLast("shop", "r2", 1)
	if got, want := e.fail("set_log_trap", M{"pattern": "five"}), "error: run r2 has 2 traps already (traps.max_per_run)"; got != want {
		t.Errorf("a third trap on r2: %q, want %q", got, want)
	}
	e.call("start_new_run", nil)
	wantLine(t, e.trap(M{"pattern": "five"}), `t5 \[pattern "five"\] waiting on r3 since `+reSince)
	wantLine(t, e.trap(M{"pattern": "six"}), `t6 \[pattern "six"\] waiting on r3 since `+reSince)
	if got, want := e.fail("set_log_trap", M{"pattern": "seven"}), "error: run r3 has 2 traps already (traps.max_per_run)"; got != want {
		t.Errorf("a third trap on r3: %q, want %q", got, want)
	}
	// Each earlier run still has its own two, and is still full.
	for run, ids := range map[string][2]string{"r1": {"t1", "t2"}, "r2": {"t3", "t4"}, "r3": {"t5", "t6"}} {
		out := lines(e.call("check_log_traps", M{"run_id": run}))
		if len(out) != 3 || trapID(out[1]) != ids[0] || trapID(out[2]) != ids[1] {
			t.Errorf("check_log_traps of %s: %q, want %v", run, out, ids)
		}
		if got, want := e.fail("set_log_trap", M{"run_id": run, "pattern": "eight"}), "error: run "+run+" has 2 traps already (traps.max_per_run)"; got != want {
			t.Errorf("one more trap on %s: %q, want %q", run, got, want)
		}
	}
}

// §3, §8.6: with the default configuration a run takes 32 traps.
func TestDefaultMaxPerRunIs32(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "booting"))
	e.awaitLast("shop", "r1", 1)
	for i := 1; i <= 32; i++ {
		if got := trapID(e.trap(M{"pattern": "line " + strconv.Itoa(i)})); got != "t"+strconv.Itoa(i) {
			t.Fatalf("trap %d has id %q", i, got)
		}
	}
	if got, want := e.fail("set_log_trap", M{"pattern": "line 33"}), "error: run r1 has 32 traps already (traps.max_per_run)"; got != want {
		t.Errorf("the 33rd trap: %q, want %q", got, want)
	}
	if out := lines(e.call("check_log_traps", nil)); len(out) != 33 {
		t.Errorf("check_log_traps shows %d lines, want the project line and 32 traps", len(out))
	}
}
