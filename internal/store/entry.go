package store

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Entry is one log entry, kept whole (§4.2): the columns the store and
// the tools work with, and the text an agent reads. The line it arrived
// as is not kept, and no field of the entry refers into it.
type Entry struct {
	// Columns.
	id       uint64 // log_id
	arrival  int64  // unix nanoseconds
	ts       int64  // unix nanoseconds; the arrival time if the entry carried none
	level    string // normalised (§6.1); "-" if absent
	node     *node  // §6.2
	service  string
	trace    string
	headline string // the entry line of §7 without the log_id

	// The text.
	text string

	// Where the entry is and which bucket references it. Guarded by the
	// project lock.
	run       *Run
	inGeneral bool
	errRefs   int32
}

// size is the entry's size for every byte count (§4.2).
func (e *Entry) size() int64 { return int64(len(e.text) + len(e.headline)) }

// ID is the entry's log_id within its run.
func (e *Entry) ID() uint64 { return e.id }

// Time is the entry's timestamp, or its arrival time if it carried none.
func (e *Entry) Time() time.Time { return time.Unix(0, e.ts) }

// Arrival is when the entry was received.
func (e *Entry) Arrival() time.Time { return time.Unix(0, e.arrival) }

// Level is the normalised level.
func (e *Entry) Level() string { return e.level }

// Rank is the level's rank (§6.1).
func (e *Entry) Rank() int { return levelRank(e.level) }

// Node is the entry's node (§6.2).
func (e *Entry) Node() string { return e.node.name }

// Service is the entry's service_name, empty if absent.
func (e *Entry) Service() string { return e.service }

// TraceID is the entry's trace_id, empty if absent.
func (e *Entry) TraceID() string { return e.trace }

// Headline is the entry line of §7 without the log_id.
func (e *Entry) Headline() string { return e.headline }

// Text is what an agent reads of the entry (§4.2).
func (e *Entry) Text() string { return e.text }

// stackTrace returns the stack trace found at sp as text. An array of
// frames is rendered one frame per line; fromArray reports that case.
func stackTrace(raw string, sp span) (text string, fromArray bool) {
	if sp.e == 0 {
		return "", false
	}
	tok := raw[sp.s:sp.e]
	if tok[0] != '[' {
		return tokenText(raw, sp), false
	}
	var frames []json.RawMessage
	if err := json.Unmarshal([]byte(tok), &frames); err != nil {
		return tok, true
	}
	lines := make([]string, 0, len(frames))
	for _, f := range frames {
		lines = append(lines, renderFrame(f))
	}
	return strings.Join(lines, "\n"), true
}

// renderFrame renders one array element as "at class.method(file:line)".
func renderFrame(f json.RawMessage) string {
	var s string
	if json.Unmarshal(f, &s) == nil {
		return s
	}
	var m map[string]any
	if json.Unmarshal(f, &m) != nil {
		return string(f)
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			switch v := m[k].(type) {
			case string:
				return v
			case float64:
				return strconv.FormatFloat(v, 'f', -1, 64)
			}
		}
		return ""
	}
	return "at " + pick("class", "className") + "." + pick("method", "methodName") +
		"(" + pick("file", "fileName") + ":" + pick("line", "lineNumber") + ")"
}
