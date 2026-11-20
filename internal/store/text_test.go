package store

import "testing"

func TestSplitMessage(t *testing.T) {
	for _, c := range []struct {
		msg, first string
		more       int
	}{
		{"", "", 0},
		{"one line", "one line", 0},
		{"one line\n", "one line", 0},
		{"first\nsecond", "first", 1},
		{"first\r\nsecond\r\nthird\r\n", "first", 2},
		{"first\n\nthird\nfourth", "first", 3},
	} {
		if first, more := splitMessage(c.msg); first != c.first || more != c.more {
			t.Errorf("splitMessage(%q) = %q, %d; want %q, %d", c.msg, first, more, c.first, c.more)
		}
	}
}

func TestRootCause(t *testing.T) {
	trace := "java.lang.IllegalStateException: pool exhausted\n" +
		"\tat a.A.a(A.java:1)\n\tat b.B.b(B.java:2)\n\tat c.C.c(C.java:3)\n" +
		"\tSuppressed: java.lang.Exception: closing\n\t\tat s.S.s(S.java:9)\n" +
		"\tCaused by: java.lang.Exception: of the suppressed one\n" +
		"Caused by: java.io.IOException: middle\n\tat m.M.m(M.java:4)\n\t... 3 more\n" +
		"Caused by: java.net.ConnectException: Connection refused\r\n\tat n.N.n(N.java:5)\r\n\t... 4 more\n"
	for _, c := range []struct{ name, trace, want string }{
		{"empty", "", ""},
		{"the last line beginning Caused by:", trace, "java.net.ConnectException: Connection refused"},
		{"no cause", "java.lang.Error: x\n\tat a.A.a(A.java:1)", ""},
		{"an indented Caused by: is not one", "java.lang.Error: x\n\tCaused by: java.lang.Exception: nested\n", ""},
		{"the last line of the trace", "java.lang.Error: x\nCaused by: java.lang.Exception: last", "java.lang.Exception: last"},
	} {
		if got := rootCause(c.trace); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
