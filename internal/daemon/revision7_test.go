package daemon_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// Specification revision 7: an entry is converted on receipt to columns
// and text, the JSON is not kept, pattern matches the text and the
// headline, and get_log_detail returns the text.

// §4.2, §7: the text of an entry, as get_log_detail returns it, and its
// headline, as the entry line shows it.
func TestEntryText(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	at := time.Date(2026, 11, 19, 3, 0, 1, 234e6, time.UTC)
	const stamp = `"@timestamp":"2026-11-19T03:00:01.234Z","logcreel.project":"p"`
	date, clock := at.Local().Format("2006-01-02 15:04:05.000"), at.Local().Format("15:04:05.000")

	cases := []struct {
		name, line string
		text, head string // exact; the text without the date and time
	}{{
		name: "message only",
		line: `{` + stamp + `,"logcreel.node":"node-a","service.name":"orders","log.level":"INFO","message":"Order 778 received"}`,
		text: " INFO node-a orders\n" +
			"Order 778 received",
		head: " INFO node-a  Order 778 received",
	}, {
		name: "stringified trace with causes",
		line: `{` + stamp + `,"logcreel.node":"node-a","service.name":"orders","log.level":"ERROR","message":"Order 778 failed",` +
			`"log.logger":"com.example.OrderService","process.thread.name":"main","trace.id":"abc123",` +
			`"error.type":"java.lang.IllegalStateException","error.message":"pool exhausted",` +
			`"error.stack_trace":"java.lang.IllegalStateException: pool exhausted\n\tat com.example.Pool.take(Pool.java:88)\n` +
			`Caused by: java.io.IOException: wrapped\n\t... 1 more\nCaused by: java.net.ConnectException: Connection refused\n\tat sun.nio.ch.Net.connect0(Native Method)\n",` +
			`"labels":{"tenant":"acme"}}`,
		// The trace is verbatim, without the line break it ends with.
		// The exception type and message are in its first line and are
		// not repeated; trace.id is a column and is still written.
		text: " ERROR node-a orders\n" +
			"Order 778 failed\n" +
			"java.lang.IllegalStateException: pool exhausted\n" +
			"\tat com.example.Pool.take(Pool.java:88)\n" +
			"Caused by: java.io.IOException: wrapped\n" +
			"\t... 1 more\n" +
			"Caused by: java.net.ConnectException: Connection refused\n" +
			"\tat sun.nio.ch.Net.connect0(Native Method)\n" +
			"log.logger=com.example.OrderService\n" +
			"process.thread.name=main\n" +
			"trace.id=abc123\n" +
			"labels.tenant=acme",
		head: " ERROR node-a  Order 778 failed  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused",
	}, {
		name: "exception type and message without a trace",
		line: `{` + stamp + `,"logcreel.node":"node-a","log.level":"WARN","message":"Retrying",` +
			`"error.type":"java.net.SocketTimeoutException","error.message":"Read timed out"}`,
		// Nothing above carries them, so they are fields like any other.
		text: " WARN node-a -\n" +
			"Retrying\n" +
			"error.type=java.net.SocketTimeoutException\n" +
			"error.message=Read timed out",
		head: " WARN node-a  Retrying  ! java.net.SocketTimeoutException: Read timed out",
	}, {
		name: "array-form trace",
		line: `{` + stamp + `,"logcreel.node":"node-a","log.level":"ERROR","message":"array trace","error.stack_trace":[` +
			`{"class":"com.example.Pool","method":"take","file":"Pool.java","line":88},` +
			`{"className":"com.example.Main","methodName":"main","fileName":"Main.java","lineNumber":7}]}`,
		text: " ERROR node-a -\n" +
			"array trace\n" +
			"at com.example.Pool.take(Pool.java:88)\n" +
			"at com.example.Main.main(Main.java:7)",
		head: " ERROR node-a  array trace",
	}, {
		name: "MDC labels and nested objects",
		line: `{` + stamp + `,"logcreel":{"node":"node-b"},"log":{"level":"INFO","logger":"com.example.Stock","origin":{"file":{"name":"Stock.java","line":12}}},` +
			`"message":"Stock checked","labels.tenant":"acme","labels":{"user":{"id":"u-1","roles":["admin","ops"]},"region":"eu"},"empty":{}}`,
		// Nested objects are flattened with dots; a field written with
		// a dotted key reads the same. The nested node and level became
		// columns.
		text: " INFO node-b -\n" +
			"Stock checked\n" +
			"log.logger=com.example.Stock\n" +
			"log.origin.file.name=Stock.java\n" +
			"log.origin.file.line=12\n" +
			"labels.tenant=acme\n" +
			"labels.user.id=u-1\n" +
			"labels.user.roles=[\"admin\",\"ops\"]\n" +
			"labels.region=eu\n" +
			"empty={}",
		head: " INFO node-b  Stock checked",
	}, {
		name: "multi-line string value",
		line: `{` + stamp + `,"logcreel.node":"node-a","log.level":"INFO","message":"Order 778 accepted\nitems: 3\ntotal: 42.00",` +
			`"sql":"SELECT *\nFROM orders\r\nWHERE id = 778","tab":"a\tb"}`,
		// The message keeps its lines; a line break in a field's value
		// is written \n (or \r), so the field stays one line.
		text: " INFO node-a -\n" +
			"Order 778 accepted\nitems: 3\ntotal: 42.00\n" +
			`sql=SELECT *\nFROM orders\r\nWHERE id = 778` + "\n" +
			"tab=a\tb",
		head: " INFO node-a  Order 778 accepted  [+2 lines]",
	}, {
		name: "non-string values",
		line: `{` + stamp + `,"logcreel.node":"node-a","log.level":"DEBUG","message":"Cart priced",` +
			`"items":3,"total":42.50,"paid":true,"coupon":null,"skus":[1, 2,{"sku":"a\nb"}],"big":12345678901234567890}`,
		// Other values are written as the JSON they arrived as.
		text: " DEBUG node-a -\n" +
			"Cart priced\n" +
			"items=3\n" +
			"total=42.50\n" +
			"paid=true\n" +
			"coupon=null\n" +
			`skus=[1, 2,{"sku":"a\nb"}]` + "\n" +
			"big=12345678901234567890",
		head: " DEBUG node-a  Cart priced",
	}, {
		name: "absent service and level",
		line: `{` + stamp + `,"message":"bare","service.name":"","log.level":null,"logcreel.node":"","logcreel.run":"","trace.id":"","blank":""}`,
		// Absent level and service are "-"; the node is the connection.
		// A key of json_mapping whose value counts as absent is not a
		// field; any other empty field is.
		text: " - conn-1 -\n" +
			"bare\n" +
			"blank=",
		head: " - conn-1  bare",
	}, {
		name: "no message",
		line: `{` + stamp + `,"logcreel.node":"node-a","log.level":"INFO","event":"tick"}`,
		text: " INFO node-a -\n" +
			"event=tick",
		head: " INFO node-a",
	}}
	for _, c := range cases {
		s.send(c.line)
	}
	e.awaitLast("p", "r1", len(cases))
	header := "run r1 project p started " + e.runs("p")["r1"][colStarted] + " open"
	list := lines(e.call("grep_logs", nil))
	for i, c := range cases {
		id := i + 1
		want := fmt.Sprintf("%s\n#%d\n%s%s", header, id, date, c.text)
		if got := e.call("get_log_detail", M{"log_id": id}); got != want {
			t.Errorf("%s: get_log_detail:\n%s\nwant:\n%s", c.name, got, want)
		}
		if got, want := list[id], fmt.Sprintf("#%d %s%s", id, clock, c.head); got != want {
			t.Errorf("%s: entry line %q, want %q", c.name, got, want)
		}
	}

	// LogCreel's own ERROR entry for a bad line (§4.5) is an entry like
	// any other: a first line, its message, and no fields.
	s.send(`{"not json`)
	own := len(cases) + 1
	e.awaitLast("p", "r1", own)
	got := e.call("get_log_detail", M{"log_id": own})
	ownRE := regexp.MustCompile(`^` + regexp.QuoteMeta(header) + `\n#` + fmt.Sprint(own) + `\n` +
		`\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3} ERROR logcreel -\n` +
		`LogCreel did not store a line: not valid JSON; 10 bytes; connection conn-1 \(127\.0\.0\.1:\d+\); head: \{"not json$`)
	if !ownRE.MatchString(got) {
		t.Errorf("LogCreel's own entry:\n%s", got)
	}

	// The JSON is not kept: nothing shows it, and nothing finds it.
	for id := 1; id <= len(cases); id++ {
		e.lacks(e.call("get_log_detail", M{"log_id": id}), "raw:", `"message"`, `"@timestamp"`, `{"@`)
	}
	for _, pattern := range []string{`"message":`, `"logcreel.project":"p"`, "@timestamp", "2026-11-19T03:00:01.234Z"} {
		if out := e.call("grep_logs", M{"pattern": pattern, "output": "count"}); out != header+"\n0 matches" {
			t.Errorf("pattern %q finds the received JSON:\n%s", pattern, out)
		}
	}
}

// §8.3, §8.6: pattern is matched against everything an agent can see of
// an entry: the root cause, a stack frame and a key=value line, by
// grep_logs and by wait_for_log.
func TestPatternReachesTraceAndFields(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	failed := func(node string) string {
		return ev("shop", node, "ERROR", "Order 778 failed on "+node, "error.type", "java.lang.IllegalStateException",
			"error.message", "pool exhausted", "error.stack_trace", javaTrace, "labels", M{"tenant": "acme", "order": 778})
	}
	s.send(
		ev("shop", "node-a", "INFO", "Started OrderService", "labels", M{"tenant": "acme"}),
		failed("node-a"),
		ev("shop", "node-b", "INFO", "Started OrderService", "labels", M{"tenant": "other"}),
		failed("node-b"),
	)
	e.awaitLast("shop", "r1", 4)
	check := checker(t, e)
	all := func(n int) string { return fmt.Sprintf("%d matches, %d shown", n, n) }

	// The real-run case: the root cause finds the errors.
	out := e.call("grep_logs", M{"pattern": "ConnectException"})
	e.wantIDs(out, "2 4")
	e.contains(out, " ERROR node-a  Order 778 failed on node-a  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused\n",
		"\n2 matches, 2 shown")
	if got := lines(e.call("grep_logs", M{"pattern": "ConnectException", "output": "count"}))[1]; got != "2 matches: node-a 1, node-b 1" {
		t.Errorf("count of ConnectException: %q", got)
	}
	check("grep_logs", M{"pattern": "Caused by: java.net.ConnectException: Connection refused"}, "2 4", all(2))
	check("grep_logs", M{"pattern": "java.io.IOException: wrapped"}, "2 4", all(2)) // a cause that is not the root cause
	// A stack frame.
	check("grep_logs", M{"pattern": "at com.example.Pool.take(Pool.java:88)"}, "2 4", all(2))
	check("grep_logs", M{"pattern": "sun.nio.ch.Net.connect0", "nodes": []string{"node-b"}}, "4", all(1))
	check("grep_logs", M{"pattern": `(?m)^\tat com\.example\.\w+\.place\(`, "regex": true}, "2 4", all(2))
	check("grep_logs", M{"pattern": "... 7 more"}, "2 4", all(2))
	// A key=value line.
	check("grep_logs", M{"pattern": "labels.tenant=acme"}, "1 2 4", all(3))
	check("grep_logs", M{"pattern": "labels.tenant=other"}, "3", all(1))
	check("grep_logs", M{"pattern": "labels.order=778"}, "2 4", all(2))
	check("grep_logs", M{"pattern": `(?m)^labels\.tenant=(acme|other)$`, "regex": true, "min_level": "ERROR"}, "2 4", all(2))
	check("grep_logs", M{"pattern": "labels.tenant=ACME"}, "", all(0))

	// wait_for_log matches each of these among the entries already held.
	for pattern, id := range map[string]int{
		"ConnectException":                       2,
		"java.io.IOException: wrapped":           2,
		"at com.example.Pool.take(Pool.java:88)": 2,
		"labels.tenant=other":                    3,
		"labels.order=778":                       2,
	} {
		got := e.call("wait_for_log", M{"pattern": pattern, "timeout_seconds": 0})
		e.contains(got, "matched run r1 ", fmt.Sprintf("\n#%d ", id))
	}
	e.contains(e.call("wait_for_log", M{"pattern": `(?m)^Caused by: java\.net\.\w+Exception`, "regex": true, "nodes": []string{"node-b"}, "timeout_seconds": 0}), "\n#4 ")

	// And in a new arrival: a wait blocked on a root cause, a frame and
	// a field ends when an entry carrying it arrives.
	for i, pattern := range []string{"java.sql.SQLTransientException: deadlock 0", "at com.example.Stock.reserve(Stock.java:31)", "labels.warehouse=north-2"} {
		done := make(chan string, 1)
		go func() {
			text, _ := e.callOn(e.b, "wait_for_log", M{"project_id": "shop", "pattern": pattern, "timeout_seconds": 20})
			done <- text
		}()
		time.Sleep(200 * time.Millisecond)
		s.send(ev("shop", "node-a", "INFO", "nothing of the kind"))
		select {
		case text := <-done:
			t.Fatalf("the wait for %q ended early: %q", pattern, text)
		case <-time.After(200 * time.Millisecond):
		}
		s.send(ev("shop", "node-b", "ERROR", "Stock update failed", "error.stack_trace",
			fmt.Sprintf("java.lang.RuntimeException: update failed\n\tat com.example.Stock.reserve(Stock.java:3%d)\nCaused by: java.sql.SQLTransientException: deadlock %d\n", i, i),
			"labels", M{"warehouse": fmt.Sprint("north-", i)}))
		select {
		case text := <-done:
			e.contains(text, "matched run r1 elapsed ", fmt.Sprintf("\n#%d ", 6+2*i),
				fmt.Sprintf(" ERROR node-b  Stock update failed  ! java.lang.RuntimeException: update failed  <- java.sql.SQLTransientException: deadlock %d", i))
		case <-time.After(20 * time.Second):
			t.Fatalf("wait_for_log did not match %q", pattern)
		}
	}
}

// §4.2, §4.5: an entry's size is that of its text plus its headline. A
// line shorter than general_bucket_bytes whose entry is larger is
// treated as too large: not stored, with LogCreel's own ERROR entry in
// its place.
func TestEntryTooLargeAfterConversion(t *testing.T) {
	const limit = 2000
	e := start(t, func(c *config.Config) { c.Storage.GeneralBucketBytes = limit })
	s := e.dial()
	s.send(ev("p", "n", "INFO", "first"))
	e.awaitLast("p", "r1", 1)

	// A one-line message is in the text and in the headline: 1100 bytes
	// of it make a line of under 1200 bytes and an entry of over 2200.
	fields := []any{"logcreel.project", "p", "logcreel.node", "n", "message", strings.Repeat("M", 1100)}
	long := js(fields...)
	size := entrySize(kv(fields))
	if len(long) >= limit || size <= limit {
		t.Fatalf("test data: a line of %d bytes, an entry of %d", len(long), size)
	}
	s.send(long)
	e.awaitLast("p", "r1", 2)
	out := e.call("grep_logs", nil)
	e.wantIDs(out, "1 2")
	e.contains(out, fmt.Sprintf("#2 %s ERROR logcreel  LogCreel did not store a line: larger than general_bucket_bytes (%d) after conversion (%d bytes); %d bytes; connection conn-1 (127.0.0.1:",
		lines(out)[2][3:15], limit, size, len(long)), `; head: {"logcreel.node":"n","logcreel.project":"p","message":"MMMM`)
	if strings.Contains(out, strings.Repeat("M", 300)) {
		t.Error("the entry carries more than the head of the line")
	}
	e.contains(e.call("get_log_detail", M{"log_id": 2}), " ERROR logcreel -\nLogCreel did not store a line: larger than general_bucket_bytes")

	// The limit is on the entry: one of exactly general_bucket_bytes is
	// stored, one of a byte more is not, though its line is shorter than
	// the limit as well.
	exact := sized(limit, "logcreel.project", "p", "logcreel.node", "n", "message", "exactly the limit")
	over := sized(limit+1, "logcreel.project", "p", "logcreel.node", "n", "message", "over it by a byte")
	if len(exact) >= limit || len(over) >= limit {
		t.Fatalf("test data: lines of %d and %d bytes", len(exact), len(over))
	}
	s.send(exact)
	e.awaitLast("p", "r1", 3)
	e.contains(e.call("get_log_detail", M{"log_id": 3}), " - n -\nexactly the limit\npad=xxxx")
	s.send(over)
	e.awaitLast("p", "r1", 4)
	out = e.call("grep_logs", M{"min_level": "ERROR"})
	e.wantIDs(out, "2 4")
	e.contains(out, fmt.Sprintf("larger than general_bucket_bytes (%d) after conversion (%d bytes); %d bytes; connection conn-1 (", limit, limit+1, len(over)))
	e.lacks(e.call("grep_logs", M{"pattern": "over"}), "  over")

	// The connection is still up and still delivers to the same run.
	s.send(ev("p", "n", "INFO", "after all that"))
	e.awaitLast("p", "r1", 5)
	e.contains(e.call("grep_logs", M{"pattern": "after all that"}), " INFO n  after all that\n1 matches, 1 shown")
}
