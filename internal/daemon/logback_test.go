package daemon_test

import (
	"fmt"
	"strings"
	"testing"
)

// §3, §9.1: the field names logstash-logback-encoder's LogstashEncoder
// writes (logger_name, thread_name, stack_trace) are among the default
// candidates, so its lines need no json_mapping. It sends no exception
// type or message: the entry line takes them from the first line of the
// stack trace.
func TestLogbackFieldNamesAreDefaultCandidates(t *testing.T) {
	e := start(t, nil)
	trace := "java.lang.IllegalStateException: pool exhausted\n" +
		"\tat com.example.OrderDemo.place(OrderDemo.java:36)\n" +
		"Caused by: java.net.ConnectException: Connection refused\n" +
		"\tat com.example.OrderDemo.connect(OrderDemo.java:41)\n" +
		"\t... 1 common frames omitted\n"
	// The fields in the order LogstashEncoder writes them.
	e.dial().send(
		fmt.Sprintf(`{"@timestamp":"2026-11-20T10:00:01.234+09:00","@version":"1","message":"Order 778 failed","logger_name":"com.example.OrderService","thread_name":"main","level":"ERROR","level_value":40000,"stack_trace":%q,"logcreel.project":"shop","logcreel.node":"node-a"}`, trace),
		`{"@timestamp":"2026-11-20T10:00:01.300+09:00","@version":"1","message":"Finished","logger_name":"com.example.OrderService","thread_name":"worker-1","level":"INFO","level_value":20000,"logcreel.project":"shop","logcreel.node":"node-a"}`,
	)
	e.awaitLast("shop", "r1", 2)

	failed := " ERROR node-a  Order 778 failed  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused"
	out := e.call("grep_logs", M{"min_level": "ERROR"})
	e.wantIDs(out, "1")
	e.contains(out, failed+"\n1 matches, 1 shown")
	// The root cause is found by pattern.
	e.wantIDs(e.call("grep_logs", M{"pattern": "ConnectException"}), "1")

	// The stack trace is the trace of the text, not a key=value line;
	// logger_name and thread_name are lines, each once.
	detail := e.call("get_log_detail", M{"log_id": 1})
	e.contains(detail,
		" ERROR node-a -\nOrder 778 failed\njava.lang.IllegalStateException: pool exhausted\n\tat com.example.OrderDemo.place(OrderDemo.java:36)\n"+
			"Caused by: java.net.ConnectException: Connection refused\n\tat com.example.OrderDemo.connect(OrderDemo.java:41)\n\t... 1 common frames omitted\n",
		"\t... 1 common frames omitted\n@version=1\nlogger_name=com.example.OrderService\nthread_name=main\nlevel_value=40000")
	e.lacks(detail, "stack_trace=", "level=", "message=", "logcreel.")
	for _, key := range []string{"logger_name=", "thread_name="} {
		if n := strings.Count(detail, key); n != 1 {
			t.Errorf("%d lines %s in:\n%s", n, key, detail)
		}
	}
	e.contains(e.call("get_log_detail", M{"log_id": 2}), " INFO node-a -\nFinished\n@version=1\nlogger_name=com.example.OrderService\nthread_name=worker-1\nlevel_value=20000")
}
