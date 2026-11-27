package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The line of §9.2, as the specification and the skill give it.
const anyProcessLine = `{"@timestamp":"2026-11-27T12:00:01.234Z","level":"INFO","message":"reading 42.1","logcreel.project":"sensors","logcreel.node":"probe-1"}`

// §9.2: a process that is not a JVM (this test, a Go process) opens TCP
// to the input address and writes one JSON object per line. The line of
// §9.2, sent as is, is held with its level, node, project and time; the
// other fields of such a line are kept in the text and can be grepped;
// and a connection that stays open stays in its run.
func TestAnyProcessSendsJSONLinesOverTCP(t *testing.T) {
	// The line sent is the one the skill tells an agent to write.
	skill, err := os.ReadFile(filepath.Join("..", "..", "skills", "logcreel", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skill), "\n  "+anyProcessLine+"\n") {
		t.Fatalf("SKILL.md does not give the line this test sends:\n%s", anyProcessLine)
	}

	e := start(t, nil)
	s := e.dial()
	s.send(anyProcessLine)
	e.awaitLast("sensors", "r1", 1)

	// Project and node.
	r := e.runs("sensors")
	if len(r) != 1 || r["r1"][colState] != "open" || r["r1"][colBoundary] != "auto" ||
		r["r1"][colEntries] != "1 entries" || r["r1"][colNodes] != "probe-1" {
		t.Errorf("runs = %v, want r1 alone, open, auto, 1 entry, node probe-1", r)
	}
	// Level and time: the sender's time, shown in the daemon's zone.
	at := time.Date(2026, 11, 27, 12, 0, 1, 234e6, time.UTC).Local()
	entry := "#1 " + at.Format("15:04:05.000") + " INFO probe-1  reading 42.1"
	out := lines(e.call("grep_logs", nil))
	if len(out) != 3 || !strings.HasPrefix(out[0], "run r1 project sensors started ") || out[1] != entry || out[2] != "1 matches, 1 shown" {
		t.Errorf("grep_logs:\n%s\nwant the entry line:\n%s", strings.Join(out, "\n"), entry)
	}
	e.wantIDs(e.call("grep_logs", M{"project_id": "sensors", "min_level": "INFO", "nodes": []string{"probe-1"}}), "1")
	e.wantIDs(e.call("grep_logs", M{"min_level": "WARN"}), "")
	e.wantIDs(e.call("grep_logs", M{"nodes": []string{"probe-2"}}), "")
	// The whole entry: nothing but what the line said.
	detail := lines(e.call("get_log_detail", M{"log_id": 1}))
	want := []string{"#1", at.Format("2006-01-02 15:04:05.000") + " INFO probe-1 -", "reading 42.1"}
	if len(detail) != 4 || strings.Join(detail[1:], "\n") != strings.Join(want, "\n") {
		t.Errorf("get_log_detail:\n%s\nwant after the run header:\n%s", strings.Join(detail, "\n"), strings.Join(want, "\n"))
	}

	// Other fields of such a line are kept in the text and can be grepped.
	s.send(`{"@timestamp":"2026-11-27T12:00:02.234Z","level":"WARN","message":"reading 97.3","logcreel.project":"sensors","logcreel.node":"probe-1","celsius":97.3,"unit":"C","probe":{"rack":"b4","slot":7}}`)
	e.awaitLast("sensors", "r1", 2)
	for _, pattern := range []string{"celsius=97.3", "unit=C", "probe.rack=b4", "probe.slot=7"} {
		e.wantIDs(e.call("grep_logs", M{"pattern": pattern}), "2")
	}
	e.wantIDs(e.call("grep_logs", M{"pattern": `^celsius=9[0-9]\.`, "regex": true, "min_level": "WARN"}), "2")
	e.contains(e.call("get_log_detail", M{"log_id": 2}), " WARN probe-1 -\nreading 97.3\ncelsius=97.3\nunit=C\nprobe.rack=b4\nprobe.slot=7")

	// The connection stays open: what it sends later is in the same run.
	time.Sleep(300 * time.Millisecond)
	s.send(strings.Replace(anyProcessLine, "reading 42.1", "reading 42.2", 1))
	e.awaitLast("sensors", "r1", 3)
	if r := e.runs("sensors"); len(r) != 1 || r["r1"][colState] != "open" || r["r1"][colEntries] != "3 entries" {
		t.Errorf("runs after a later line on the open connection = %v, want r1 alone, open, 3 entries", r)
	}
	// Once it closes the run is closed, and the next connection starts
	// another.
	s.close()
	e.awaitState("sensors", "r1", "closed")
	e.dial().send(anyProcessLine)
	e.awaitLast("sensors", "r2", 1)
	if r := e.runs("sensors"); len(r) != 2 || r["r1"][colLast] != "last #3" {
		t.Errorf("runs after a new connection = %v, want r1 with 3 entries and r2", r)
	}
}

// §7: list_runs, when the daemon holds no project and no project_id was
// given, answers one line, exactly; it is an answer, not an error.
func TestListRunsWithNothingHeld(t *testing.T) {
	const want = "no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)"
	e := start(t, nil)
	if got := e.call("list_runs", nil); got != want {
		t.Errorf("list_runs:\n got %q\nwant %q", got, want)
	}
	if got, isErr := e.callOn(e.b, "list_runs", M{}); isErr || got != want {
		t.Errorf("list_runs from another session: %q (isError %v)\nwant %q", got, isErr, want)
	}
	// Once something has sent, the line is gone.
	e.dial().send(anyProcessLine)
	e.awaitLast("sensors", "r1", 1)
	if got := e.call("list_runs", nil); !strings.HasPrefix(got, "project sensors\nr1  ") || strings.Contains(got, "no projects") {
		t.Errorf("list_runs with a project held:\n%s", got)
	}
}
