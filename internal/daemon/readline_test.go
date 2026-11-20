package daemon

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

// §4.5: a line is read up to the limit; past it the rest is counted and
// discarded without being held.
func TestReadLine(t *testing.T) {
	const limit = 1000
	huge := strings.Repeat("H", 3<<20)
	exact := strings.Repeat("E", limit)
	input := "short\n" + "\n" + "crlf\r\n" + huge + "\n" + exact + "\r\n" + exact + "X\n" + "tail without newline"
	br := bufio.NewReaderSize(strings.NewReader(input), 4096)

	type want struct {
		line  string
		total int
		over  bool
	}
	wants := []want{
		{"short", 5, false},
		{"", 0, false},
		{"crlf", 4, false},
		{huge[:headKeep], len(huge), true},
		{exact, limit, false},
		{exact[:headKeep], limit + 1, true},
		{"tail without newline", 20, false},
	}
	for i, w := range wants {
		line, total, over, err := readLine(br, nil, limit)
		if string(line) != w.line || total != w.total || over != w.over {
			t.Errorf("line %d: got %d bytes %q..., total %d, over %v; want %d bytes, total %d, over %v",
				i, len(line), head(line), total, over, len(w.line), w.total, w.over)
		}
		if over && cap(line) > headKeep {
			t.Errorf("line %d: %d bytes of an oversized line are still held", i, cap(line))
		}
		if last := i == len(wants)-1; (err == io.EOF) != last {
			t.Errorf("line %d: err = %v", i, err)
		}
	}
}

func head(b []byte) string {
	if len(b) > 20 {
		b = b[:20]
	}
	return string(b)
}
