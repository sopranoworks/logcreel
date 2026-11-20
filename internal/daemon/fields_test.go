package daemon_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// §6.1: levels are case-insensitive, WARNING is WARN, an unknown level is
// kept verbatim and ranks as INFO.
func TestLevelNormalisation(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("p", "n", "trace", "m1"),
		ev("p", "n", "Debug", "m2"),
		ev("p", "n", "info", "m3"),
		ev("p", "n", "warning", "m4"),
		ev("p", "n", "Warn", "m5"),
		ev("p", "n", "error", "m6"),
		ev("p", "n", "fatal", "m7"),
		ev("p", "n", "Notice", "m8"),
		`{"logcreel.project":"p","logcreel.node":"n","message":"m9"}`,
	)
	e.awaitLast("p", "r1", 9)
	out := e.call("grep_logs", nil)
	e.contains(out, " TRACE n  m1", " DEBUG n  m2", " INFO n  m3", " WARN n  m4", " WARN n  m5",
		" ERROR n  m6", " FATAL n  m7", " Notice n  m8", " - n  m9")

	e.wantIDs(e.call("grep_logs", M{"min_level": "TRACE"}), "1 2 3 4 5 6 7 8 9")
	e.wantIDs(e.call("grep_logs", M{"min_level": "debug"}), "2 3 4 5 6 7 8 9")
	e.wantIDs(e.call("grep_logs", M{"min_level": "INFO"}), "3 4 5 6 7 8 9") // unknown ranks as INFO
	e.wantIDs(e.call("grep_logs", M{"min_level": "WARNING"}), "4 5 6 7")
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "6 7")
	e.wantIDs(e.call("grep_logs", M{"min_level": "FATAL"}), "7")
	if got := e.fail("grep_logs", M{"min_level": "LOUD"}); got != `error: min_level "LOUD" is not one of TRACE, DEBUG, INFO, WARN, ERROR, FATAL` {
		t.Errorf("got %q", got)
	}
}

// §4.3, §6.1: WARN, ERROR and FATAL are what the error bucket takes; an
// unknown or absent level ranks as INFO and flows out with the rest.
func TestErrorBucketTakesWarnErrorAndFatal(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Storage.GeneralBucketBytes = 300
		c.Storage.ContextBefore, c.Storage.ContextAfter = 0, 0
	})
	s := e.dial()
	for _, level := range []string{"trace", "Debug", "info", "warning", "Warn", "error", "fatal", "Notice", ""} {
		pairs := []any{"logcreel.project", "p", "logcreel.node", "n", "message", "m"}
		if level != "" {
			pairs = append(pairs, "log.level", level)
		}
		s.send(sized(100, pairs...))
	}
	for i := 0; i < 3; i++ {
		s.send(sized(100, "logcreel.project", "p", "logcreel.node", "n", "message", "flow")) // #10..#12
	}
	e.awaitLast("p", "r1", 12)
	out := e.call("grep_logs", nil)
	e.wantIDs(out, "4 5 6 7 10 11 12")
	e.contains(out, " WARN n  m", " ERROR n  m", " FATAL n  m")
	e.flowedOut(nil, 1, 2, 3, 8, 9)
}

// §6.2: the node is node_id, else service_name, else the connection.
func TestNodeFallback(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		`{"logcreel.project":"p","logcreel.node":"node-a","service.name":"orders","message":"m1"}`,
		`{"logcreel.project":"p","service.name":"orders","message":"m2"}`,
		`{"logcreel.project":"p","message":"m3"}`,
	)
	e.awaitLast("p", "r1", 3)
	s2 := e.dial()
	s2.send(`{"logcreel.project":"p","message":"m4"}`)
	e.awaitLast("p", "r1", 4)

	out := e.call("grep_logs", nil)
	e.contains(out, " - node-a  m1", " - orders  m2", " - conn-1  m3", " - conn-2  m4")
	if got := e.runs("p")["r1"][colNodes]; got != "conn-1,conn-2,node-a,orders" {
		t.Errorf("nodes = %q", got)
	}
	e.wantIDs(e.call("grep_logs", M{"nodes": []string{"conn-2", "orders"}}), "2 4")
}

// §6.3: the timestamp is ISO 8601 or epoch milliseconds; absent or
// unparseable, the arrival time is used.
func TestTimestampParsing(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	at := time.Date(2026, 3, 4, 5, 6, 7, 891e6, time.UTC)
	begin := time.Now()
	s.send(
		js("logcreel.project", "p", "message", "iso utc", "@timestamp", "2026-03-04T05:06:07.891Z"),
		js("logcreel.project", "p", "message", "iso offset", "@timestamp", "2026-03-04T14:06:07.891+09:00"),
		js("logcreel.project", "p", "message", "epoch number", "@timestamp", at.UnixMilli()),
		js("logcreel.project", "p", "message", "epoch string", "@timestamp", "1772600767891"),
		js("logcreel.project", "p", "message", "absent"),
		js("logcreel.project", "p", "message", "unparseable", "@timestamp", "yesterday afternoon"),
		js("logcreel.project", "p", "message", "second candidate", "timestamp", "2026-03-04T05:06:07.891Z"),
	)
	e.awaitLast("p", "r1", 7)
	end := time.Now()
	if at.UnixMilli() != 1772600767891 {
		t.Fatalf("test data: %d", at.UnixMilli())
	}
	// The first line of the text carries the time, with the date; a
	// timestamp that was read is not repeated as a field.
	want := at.Local().Format("2006-01-02 15:04:05.000") + " - conn-1 -\n"
	for _, id := range []int{1, 2, 3, 4, 7} {
		out := e.call("get_log_detail", M{"log_id": id})
		e.contains(out, "\n#"+strconv.Itoa(id)+"\n"+want)
		e.lacks(out, "timestamp=")
	}
	e.contains(e.call("grep_logs", M{"pattern": "iso utc"}), "#1 "+at.Local().Format("15:04:05.000")+" - conn-1  iso utc")

	for _, id := range []int{5, 6} {
		out := e.call("get_log_detail", M{"log_id": id})
		stamp := lines(out)[2]
		if len(stamp) > 23 {
			stamp = stamp[:23]
		}
		got, err := time.ParseInLocation("2006-01-02 15:04:05.000", stamp, time.Local)
		if err != nil {
			t.Fatalf("#%d: %v", id, err)
		}
		if got.Before(begin.Add(-time.Second)) || got.After(end.Add(time.Second)) {
			t.Errorf("#%d: time %v is not the arrival time (%v..%v)", id, got, begin, end)
		}
	}
	// A timestamp that could not be read did not become the time: it is
	// still a field of the entry.
	if out := e.call("get_log_detail", M{"log_id": 6}); !strings.HasSuffix(out, "\nunparseable\n@timestamp=yesterday afternoon") {
		t.Errorf("get_log_detail:\n%s", out)
	}
}

// §6.3: everything is selected and shown in log_id order, which is
// arrival order, whatever the timestamps; each line shows its time.
func TestLogIDOrderWhateverTheTimestamps(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	at := func(sec string) string { return "2026-11-19T10:00:" + sec + "Z" }
	clock := func(sec string) string {
		x, _ := time.Parse(time.RFC3339, at(sec))
		return x.Local().Format("15:04:05.000")
	}
	s.send(
		ev("p", "a", "ERROR", "m1", "@timestamp", at("05.000")),
		ev("p", "b", "ERROR", "m2", "@timestamp", at("01.000")), // arrives late with an earlier timestamp
		ev("p", "a", "ERROR", "m3", "@timestamp", at("03.000")),
		ev("p", "b", "ERROR", "m4", "@timestamp", at("03.000")), // the same timestamp as #3
		ev("p", "a", "ERROR", "m5", "@timestamp", at("02.000")),
	)
	e.awaitLast("p", "r1", 5)

	out := e.call("grep_logs", nil)
	e.wantIDs(out, "1 2 3 4 5")
	e.contains(out, "\n#1 "+clock("05.000")+" ERROR a  m1\n#2 "+clock("01.000")+" ERROR b  m2\n#3 "+clock("03.000")+" ERROR a  m3\n")
	e.wantIDs(e.call("grep_logs", M{"min_level": "ERROR"}), "1 2 3 4 5")
	// The newest two are #4 and #5 by log_id (by timestamp they would be
	// #1 and one of #3 and #4).
	e.wantIDs(e.call("grep_logs", M{"count": 2}), "4 5")
	// newer_than selects by log_id: #2 and #5 have earlier timestamps
	// than #1 and are still returned.
	e.wantIDs(e.call("grep_logs", M{"newer_than": 1}), "2 3 4 5")
	e.wantIDs(e.call("grep_logs", M{"newer_than": 1, "count": 2}), "2 3") // the first two above #1
	e.wantIDs(e.call("grep_logs", M{"newer_than": 0, "count": 1}), "1")
	e.wantIDs(e.call("grep_logs", M{"newer_than": 5}), "")

	// get_surrounding_logs: neighbours by log_id, shown in log_id order.
	out = e.call("get_surrounding_logs", M{"around": 3, "before": 1, "after": 1})
	e.wantIDs(out, "2 3 4")
	e.contains(out, "\n#2 "+clock("01.000")+" ERROR b  m2\n#3 "+clock("03.000")+" ERROR a  m3\n#4 "+clock("03.000")+" ERROR b  m4")
	e.wantIDs(e.call("get_surrounding_logs", M{"around": 3, "before": 0, "after": 2}), "3 4 5")
	e.wantIDs(e.call("get_surrounding_logs", M{"around": 3, "before": 2, "after": 0}), "1 2 3")
	e.wantIDs(e.call("get_surrounding_logs", M{"around": 5}), "1 2 3 4 5")
}

const javaTrace = "java.lang.IllegalStateException: pool exhausted\n" +
	"\tat com.example.Pool.take(Pool.java:88)\n" +
	"\tat com.example.OrderService.place(OrderService.java:41)\n" +
	"\tat com.example.A.a(A.java:1)\n" +
	"\tat com.example.B.b(B.java:2)\n" +
	"\tat com.example.C.c(C.java:3)\n" +
	"\tat com.example.D.d(D.java:4)\n" +
	"\tat com.example.E.e(E.java:5)\n" +
	"Caused by: java.io.IOException: wrapped\n" +
	"\tat com.example.Pool.open(Pool.java:60)\n" +
	"\t... 7 more\n" +
	"Caused by: java.net.ConnectException: Connection refused\n" +
	"\tat sun.nio.ch.Net.connect0(Native Method)\n" +
	"\tat sun.nio.ch.Net.connect(Net.java:579)\n" +
	"\t... 9 more\n"

// §6.4, §7: the root cause is the last line beginning "Caused by:"; the
// entry line carries the exception after "!" and the root cause after
// "<-".
func TestRootCauseFromStringifiedTrace(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(
		ev("p", "n", "ERROR", "Order 778 failed", "error.type", "java.lang.IllegalStateException",
			"error.message", "pool exhausted", "error.stack_trace", javaTrace),
		ev("p", "n", "ERROR", "no cause", "error.type", "java.lang.RuntimeException", "error.message", "plain",
			"error.stack_trace", "java.lang.RuntimeException: plain\n\tat com.example.A.a(A.java:1)\n"),
		ev("p", "n", "ERROR", "trace only", "error.stack_trace",
			"java.lang.Error: bare\n\tat com.example.A.a(A.java:1)\nCaused by: java.lang.Exception: last line"),
	)
	e.awaitLast("p", "r1", 3)
	out := e.call("grep_logs", M{"min_level": "ERROR"})
	e.contains(out,
		" ERROR n  Order 778 failed  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused\n",
		" ERROR n  no cause  ! java.lang.RuntimeException: plain\n#3",
		" ERROR n  trace only  ! java.lang.Error: bare  <- java.lang.Exception: last line\n3 matches, 3 shown")
	e.lacks(out, "java.io.IOException", "\tat ", "    at ")
}

// §6.4: an array of frames is rendered as "at class.method(file:line)"
// and treated as text; no root cause is available.
func TestArrayFormTrace(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(`{"logcreel.project":"p","logcreel.node":"n","log.level":"ERROR","message":"array trace",` +
		`"error.type":"java.lang.IllegalStateException","error.message":"pool exhausted","error.stack_trace":[` +
		`{"class":"com.example.Pool","method":"take","file":"Pool.java","line":88},` +
		`{"class":"com.example.OrderService","method":"place","file":"OrderService.java","line":41},` +
		`"Caused by: java.lang.Exception: an element that reads like a cause",` +
		`{"class":"com.example.Main","method":"main","file":"Main.java","line":7}]}`)
	e.awaitLast("p", "r1", 1)
	out := e.call("grep_logs", M{"min_level": "ERROR"})
	if l := lines(out); len(l) != 3 || !strings.HasSuffix(l[1], " ERROR n  array trace  ! java.lang.IllegalStateException: pool exhausted") {
		t.Errorf("grep_logs:\n%s", out)
	}
	out = e.call("get_log_detail", M{"log_id": 1})
	if want := " ERROR n -\narray trace\n" +
		"at com.example.Pool.take(Pool.java:88)\n" +
		"at com.example.OrderService.place(OrderService.java:41)\n" +
		"Caused by: java.lang.Exception: an element that reads like a cause\n" +
		"at com.example.Main.main(Main.java:7)\n" +
		"error.type=java.lang.IllegalStateException\nerror.message=pool exhausted"; !strings.HasSuffix(out, want) {
		t.Errorf("get_log_detail:\n%s\nwant it to end:\n%s", out, want)
	}
}
