package daemon_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// §3: a mapping candidate is tried as a literal dotted key, then as a
// nested path.
func TestMappingLiteralDottedKeyAndNestedPath(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		`{"logcreel.project":"p","logcreel.node":"n","log.level":"ERROR","message":"literal key"}`,
		`{"logcreel":{"project":"p","node":"n"},"log":{"level":"WARN","logger":"com.example.Nested"},"message":"nested path"}`,
		`{"logcreel.project":"p","logcreel.node":"n","log.level":"DEBUG","log":{"level":"FATAL"},"message":"literal first"}`,
	)
	e.awaitLast("p", "r1", 3)
	out := e.call("grep_logs", M{"project_id": "p"})
	e.contains(out, " ERROR n  literal key", " WARN n  nested path", " DEBUG n  literal first")
	e.contains(e.call("get_log_detail", M{"log_id": 2}), " WARN n -\nnested path\nlog.logger=com.example.Nested")
}

// §3: json_mapping from the file replaces the candidates of a field.
func TestMappingFromConfiguration(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Mapping.Message = []string{"text"}
		c.Mapping.ProjectID = []string{"app.project"}
	})
	s := e.dial()
	s.send(`{"app":{"project":"custom"},"text":"mapped message","message":"ignored"}`)
	e.awaitLast("custom", "r1", 1)
	out := e.call("grep_logs", nil)
	e.contains(out, "run r1 project custom ", "  mapped message")
	e.lacks(out, "ignored")
}

// §4.3: the general bucket overflows oldest-first, by bytes.
func TestGeneralBucketOverflowsOldestFirstByBytes(t *testing.T) {
	e := start(t, func(c *config.Config) { c.Storage.GeneralBucketBytes = 1000 })
	s := e.dial()
	for i := 1; i <= 10; i++ {
		s.send(sized(100, "logcreel.project", "p", "message", fmt.Sprint("m", i)))
	}
	e.awaitLast("p", "r1", 10)
	e.wantIDs(e.call("grep_logs", nil), "1 2 3 4 5 6 7 8 9 10") // exactly 1000 bytes: all fit

	s.send(sized(250, "logcreel.project", "p", "message", "big"))
	e.awaitLast("p", "r1", 11)
	e.wantIDs(e.call("grep_logs", nil), "4 5 6 7 8 9 10 11") // 3 x 100 removed to fit 250
	if got := e.runs("p")["r1"][colEntries]; got != "8 entries" {
		t.Errorf("entries = %q, want 8 entries", got)
	}
	e.fail("get_log_detail", M{"log_id": 3})
}

// §4.3: the error bucket overflows oldest-first, by bytes.
func TestErrorBucketOverflowsOldestFirstByBytes(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Storage.GeneralBucketBytes = 400
		c.Storage.ErrorBucketBytes = 300
		c.Storage.ContextBefore, c.Storage.ContextAfter = 0, 0
	})
	s := e.dial()
	for i := 1; i <= 5; i++ {
		s.send(sized(100, "logcreel.project", "p", "log.level", "ERROR", "message", fmt.Sprint("e", i)))
	}
	// The general bucket flows past the errors: what is still held of
	// them is what the error bucket kept.
	for i := 6; i <= 9; i++ {
		s.send(sized(100, "logcreel.project", "p", "message", fmt.Sprint("m", i)))
	}
	e.awaitLast("p", "r1", 9)
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "3 4 5") // 300 bytes: the oldest two went
	e.flowedOut(nil, 1, 2)
	e.call("get_log_detail", M{"log_id": 3})

	// By bytes, not by count: an error of 200 bytes pushes two out.
	s.send(sized(200, "logcreel.project", "p", "log.level", "ERROR", "message", "e10"))
	e.awaitLast("p", "r1", 10)
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "5 10")
	e.flowedOut(nil, 3, 4)
	e.call("get_log_detail", M{"log_id": 5})
}

// §4.3: removing an error releases its context references, and context
// counts against error_bucket_bytes.
func TestErrorBucketCountsContext(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Storage.GeneralBucketBytes = 200
		c.Storage.ErrorBucketBytes = 400
		c.Storage.ContextBefore, c.Storage.ContextAfter = 1, 0
	})
	s := e.dial()
	line := func(level, msg string) string {
		return sized(100, "logcreel.project", "p", "logcreel.node", "n", "log.level", level, "message", msg)
	}
	s.send(line("INFO", "c1"), line("ERROR", "e1"), line("INFO", "c2"), line("ERROR", "e2"))
	e.awaitLast("p", "r1", 4)
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "2 4")
	e.call("get_log_detail", M{"log_id": 1}) // context of #2, 400 bytes held in all

	s.send(line("INFO", "c3"), line("ERROR", "e3")) // needs 200: #2 and its context #1 go
	e.awaitLast("p", "r1", 6)
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "4 6")
	e.fail("get_log_detail", M{"log_id": 1})
	e.fail("get_log_detail", M{"log_id": 2})
	e.call("get_log_detail", M{"log_id": 3})
}

// §4.3: an entry referenced by the error bucket survives removal from the
// general bucket.
func TestErrorSurvivesRemovalFromGeneralBucket(t *testing.T) {
	e := start(t, func(c *config.Config) { c.Storage.GeneralBucketBytes = 300 })
	s := e.dial()
	s.send(sized(100, "logcreel.project", "p", "logcreel.node", "a", "log.level", "ERROR", "message", "kept"))
	for i := 0; i < 5; i++ {
		s.send(sized(100, "logcreel.project", "p", "logcreel.node", "b", "message", "flow"))
	}
	e.awaitLast("p", "r1", 6)
	e.wantIDs(e.call("grep_logs", nil), "1 4 5 6") // the general bucket holds #4..#6
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "1")
	e.contains(e.call("get_log_detail", M{"log_id": 1}), "\n#1\n", "\nkept\n")
	e.flowedOut(nil, 2, 3)
}

// §4.3: the global limit removes from the least recently updated project
// first: its general bucket oldest-first, then its error bucket, then the
// next project.
func TestGlobalLimitRemovesFromLeastRecentlyUpdatedProjectFirst(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Storage.GlobalLimitBytes = 1000
		c.Storage.ContextBefore, c.Storage.ContextAfter = 0, 0
	})
	s := e.dial()
	line := func(project, level string) string {
		return sized(100, "logcreel.project", project, "log.level", level, "message", "m")
	}
	s.send(line("old", "ERROR"))
	for i := 0; i < 4; i++ {
		s.send(line("old", "INFO"))
	}
	e.awaitLast("old", "r1", 5)
	for i := 0; i < 5; i++ {
		s.send(line("new", "INFO"))
	}
	e.awaitLast("new", "r1", 5)
	e.wantIDs(e.call("grep_logs", M{"project_id": "old"}), "1 2 3 4 5") // 1000 bytes: at the limit

	// One more: "old" loses general entries until 100 bytes are freed. #1
	// stays alive through the error bucket, so #2 goes as well.
	s.send(line("new", "INFO"))
	e.awaitLast("new", "r1", 6)
	e.wantIDs(e.call("grep_logs", M{"project_id": "old"}), "1 3 4 5")
	e.wantIDs(e.call("grep_logs", M{"project_id": "old", "min_level": "ERROR"}), "1")
	e.wantIDs(e.call("grep_logs", M{"project_id": "new"}), "1 2 3 4 5 6")

	// Three more empty the general bucket of "old"; its error is still kept.
	s.send(line("new", "INFO"), line("new", "INFO"), line("new", "INFO"))
	e.awaitLast("new", "r1", 9)
	e.wantIDs(e.call("grep_logs", M{"project_id": "old"}), "1")
	e.flowedOut(M{"project_id": "old"}, 2, 3, 4, 5)

	// The next takes the error bucket of "old".
	s.send(line("new", "INFO"))
	e.awaitLast("new", "r1", 10)
	e.wantIDs(e.call("grep_logs", M{"project_id": "old"}), "")
	e.flowedOut(M{"project_id": "old"}, 1)
	e.wantIDs(e.call("grep_logs", M{"project_id": "new"}), "1 2 3 4 5 6 7 8 9 10")

	// "old" is empty: now the next least recently updated project gives.
	s.send(line("new", "INFO"))
	e.awaitLast("new", "r1", 11)
	e.wantIDs(e.call("grep_logs", M{"project_id": "new"}), "2 3 4 5 6 7 8 9 10 11")
	if got := e.d.Store.TotalBytes(); got != 1000 {
		t.Errorf("total bytes = %d, want 1000", got)
	}
}

// §4.3: general_ttl and error_ttl, each from arrival.
func TestTTLs(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Storage.GeneralTTL = config.Duration(1500 * time.Millisecond)
		c.Storage.ErrorTTL = config.Duration(4 * time.Second)
	})
	s := e.dial()
	begin := time.Now()
	// #4 is another node's: it is no error's context.
	s.send(ev("p", "n", "INFO", "before"), ev("p", "n", "ERROR", "boom"), ev("p", "n", "INFO", "after"), ev("p", "other", "INFO", "flows"))
	e.awaitLast("p", "r1", 4)
	if time.Since(begin) < time.Second {
		e.wantIDs(e.call("grep_logs", nil), "1 2 3 4")
	}

	time.Sleep(time.Until(begin.Add(2 * time.Second)))
	e.flowedOut(nil, 4) // general_ttl passed
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "2")
	e.wantIDs(e.call("grep_logs", nil), "1 2 3")                       // context lives with the error
	e.wantIDs(e.call("get_surrounding_logs", M{"around": 2}), "1 2 3") // context lives with the error

	time.Sleep(time.Until(begin.Add(4500 * time.Millisecond)))
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "") // error_ttl passed
	e.flowedOut(nil, 2)
	e.flowedOut(nil, 1, 3) // its context left with it
}

// §4.1: an empty project is released after empty_project_release.
func TestEmptyProjectReleased(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Storage.GeneralTTL = config.Duration(300 * time.Millisecond)
		c.Storage.ErrorTTL = config.Duration(300 * time.Millisecond)
		c.Storage.EmptyProjectRelease = config.Duration(700 * time.Millisecond)
	})
	s := e.dial()
	s.send(ev("gone", "n", "INFO", "hello"))
	e.awaitLast("gone", "r1", 1)
	s.send(ev("stays", "n", "INFO", "hello"))
	e.awaitLast("stays", "r1", 1)

	// "stays" keeps receiving; "gone" does not.
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				s.send(ev("stays", "n", "INFO", "tick"))
			}
		}
	}()
	await(t, "release of the empty project", func() bool {
		out, _ := e.callOn(e.a, "list_runs", nil)
		return !strings.Contains(out, "project gone")
	})
	close(stop)
	<-done
	e.contains(e.call("list_runs", nil), "project stays")
	if got := e.fail("grep_logs", M{"project_id": "gone"}); !strings.Contains(got, `project "gone" is not held`) {
		t.Errorf("got %q", got)
	}

	// The same connection delivers to it again: the project is created
	// anew, and its run numbers go on from the released one's (§4.1).
	s.send(ev("gone", "n", "INFO", "back"))
	e.awaitLast("gone", "r2", 1)
	e.contains(e.call("grep_logs", M{"project_id": "gone"}), "  back")
}

// §4.4: the context of an error is the same node's previous
// context_before and next context_after entries, and it survives the
// general bucket flowing past it.
func TestErrorContextSameNodeSurvivesGeneralBucket(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Storage.GeneralBucketBytes = 3000 // twenty entries of 150 bytes
		c.Storage.ContextBefore, c.Storage.ContextAfter = 3, 2
	})
	s := e.dial()
	line := func(node, level, msg string) string {
		return sized(150, "logcreel.project", "p", "logcreel.node", node, "log.level", level, "message", msg)
	}
	// node-a and node-b interleaved: #1..#10 before, the error is #11.
	for i := 1; i <= 5; i++ {
		s.send(line("node-a", "INFO", fmt.Sprint("a", i)), line("node-b", "INFO", fmt.Sprint("b", i)))
	}
	s.send(line("node-a", "ERROR", "a failed")) // #11
	for i := 6; i <= 9; i++ {
		s.send(line("node-b", "INFO", fmt.Sprint("b", i)), line("node-a", "INFO", fmt.Sprint("a", i))) // #12..#19
	}
	for i := 0; i < 30; i++ {
		s.send(line("node-b", "INFO", "flood")) // #20..#49
	}
	e.awaitLast("p", "r1", 49)

	// The general bucket has flowed past: it holds #30..#49 only. Below
	// that the error and its context remain.
	out := e.call("grep_logs", nil)
	if got := ids(out); len(got) != 26 || idString(out[:strings.Index(out, "\n#30 ")]) != "5 7 9 11 13 15" {
		t.Errorf("held %v, want #5 #7 #9 #11 #13 #15 and #30..#49", got)
	}
	e.contains(out, "\n26 matches, 26 shown\nnote: #1-#29 have partly flowed out; only errors and their context remain there")

	// node-a's entries are the odd ids up to #9, then #11, #13, #15...
	out = e.call("get_surrounding_logs", M{"around": 11, "nodes": []string{"node-a"}})
	e.wantIDs(out, "5 7 9 11 13 15")
	e.contains(out, "  a3", "  a4", "  a5", "  a failed", "  a6", "  a7")
	e.lacks(out, "node-b")

	// Without the filter: the kept context, plus what the general bucket
	// still holds.
	e.wantIDs(e.call("get_surrounding_logs", M{"around": 11, "before": 30, "after": 5}), "5 7 9 11 13 15 30 31 32")

	e.contains(e.call("get_log_detail", M{"log_id": 7}), "\na4\n")
	for _, id := range []int{3, 10, 12, 17} { // older than the context, other node, past the context
		e.fail("get_log_detail", M{"log_id": id})
	}
}

// §4.5: oversized and invalid lines produce LogCreel's own ERROR entry,
// empty lines are ignored, and the connection stays up.
func TestOversizedAndInvalidLines(t *testing.T) {
	e := start(t, func(c *config.Config) { c.Storage.GeneralBucketBytes = 2000 })
	s := e.dial()

	// Nothing valid delivered yet: the entry goes to project "default".
	s.send("this is not json")
	e.awaitLast("default", "r1", 1)
	out := e.call("grep_logs", M{"project_id": "default", "min_level": "ERROR"})
	e.contains(out, " ERROR logcreel  LogCreel did not store a line: not valid JSON; 16 bytes; connection conn-1 (127.0.0.1:", "; head: this is not json")

	// The same connection still works; empty lines are ignored.
	s.raw("\n\r\n\n")
	s.send(ev("p", "n", "INFO", "still connected"))
	e.awaitLast("p", "r1", 1)

	// From now on its rejects go to the project and run it last delivered to.
	big := `{"message":"` + strings.Repeat("A", 5000) + `"}`
	s.send(big)
	e.awaitLast("p", "r1", 2)
	out = e.call("grep_logs", M{"project_id": "p", "min_level": "ERROR"})
	e.contains(out, fmt.Sprintf(" ERROR logcreel  LogCreel did not store a line: larger than general_bucket_bytes (2000); %d bytes; connection conn-1 (", len(big)),
		`; head: {"message":"AAAA`)
	if strings.Contains(out, strings.Repeat("A", 300)) {
		t.Error("the entry carries more than the head of the oversized line")
	}

	s.send(`[1,2,3]`)
	e.awaitLast("p", "r1", 3)
	e.contains(e.call("get_log_detail", M{"project_id": "p", "log_id": 3}), "\n#3\n", " ERROR logcreel -\nLogCreel did not store a line: not a JSON object; 7 bytes")

	// An entry of exactly general_bucket_bytes is accepted, its line
	// ending in CRLF.
	exact := sized(2000, "logcreel.project", "p", "logcreel.node", "n", "message", "exactly the limit")
	s.raw(exact + "\r\n")
	e.awaitLast("p", "r1", 4)
	e.contains(e.call("get_log_detail", M{"project_id": "p", "log_id": 4}), " - n -\nexactly the limit\npad=xxxx")

	s.send(ev("p", "n", "INFO", "after all that"))
	e.awaitLast("p", "r1", 5)
	e.contains(e.call("grep_logs", M{"project_id": "p"}), "  after all that")
	if got := e.runs("default")["r1"][colEntries]; got != "1 entries" {
		t.Errorf("default holds %q, want 1 entries", got)
	}
}

// §4.2: nothing is truncated on receipt: the entry's text carries the
// whole message and every other field; the JSON it arrived as is not
// kept.
func TestEntriesAreKeptWhole(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	long := "long " + strings.Repeat("z", 100000)
	s.send(`{"logcreel.project":"p", "message":"` + long + `" , "custom":{"mdc":"value"}}`)
	e.awaitLast("p", "r1", 1)
	out := e.call("get_log_detail", M{"log_id": 1})
	l := lines(out)
	if len(l) != 5 || l[1] != "#1" || !strings.HasSuffix(l[2], " - conn-1 -") || l[3] != long ||
		l[4] != "custom.mdc=value" {
		t.Errorf("the entry is not returned whole, as its text: %d lines, %.200s", len(l), out)
	}
	e.lacks(out, "raw:", `"message"`, "{")
}
