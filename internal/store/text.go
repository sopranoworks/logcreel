package store

import (
	"strconv"
	"strings"
	"time"
)

const (
	clockLayout = "15:04:05.000"
	fullLayout  = "2006-01-02 15:04:05.000"
)

// converted is an entry as §4.2 keeps it, made once from the received
// line. None of its strings shares memory with that line.
type converted struct {
	ts       int64 // unix nanoseconds
	level    string
	node     string
	service  string
	trace    string
	headline string
	text     string
}

func (cv *converted) size() int64 { return int64(len(cv.text) + len(cv.headline)) }

// convert turns a received line into columns and text (§4.2). pr is the
// line's mapping; conn names the connection, the node of last resort
// (§6.2).
func (mp *mapper) convert(raw string, pr *parsed, conn string, arrival time.Time) converted {
	at := arrival
	if pr.hasTS {
		at = pr.ts
	}
	level, _ := normLevel(tokenText(raw, pr.sp[fLevel]))
	service := tokenText(raw, pr.sp[fService])
	node := pr.node
	if node == "" {
		node = service
	}
	if node == "" {
		node = conn
	}
	msg := tokenText(raw, pr.sp[fMessage])
	trace, fromArray := stackTrace(raw, pr.sp[fStack])
	trace = strings.TrimRight(trace, "\r\n")
	errType := tokenText(raw, pr.sp[fErrType])
	errMsg := tokenText(raw, pr.sp[fErrMsg])
	local := at.Local()

	var b strings.Builder
	b.Grow(len(raw) + 64)

	// The headline: the entry line of §7 without the log_id.
	first, more := splitMessage(msg)
	b.WriteString(local.Format(clockLayout))
	b.WriteByte(' ')
	b.WriteString(level)
	b.WriteByte(' ')
	b.WriteString(node)
	b.WriteString("  ")
	b.WriteString(first)
	if more > 0 {
		b.WriteString("  [+")
		b.WriteString(strconv.Itoa(more))
		b.WriteString(" lines]")
	}
	if what := exception(errType, errMsg, trace); what != "" {
		b.WriteString("  ! ")
		b.WriteString(what)
	}
	if !fromArray {
		if cause := rootCause(trace); cause != "" {
			b.WriteString("  <- ")
			b.WriteString(cause)
		}
	}
	headline := strings.Clone(strings.TrimRight(b.String(), " "))
	b.Reset()
	b.Grow(len(raw) + 64)

	// The text. First line: time with date, level, node, service.
	b.WriteString(local.Format(fullLayout))
	b.WriteByte(' ')
	b.WriteString(level)
	b.WriteByte(' ')
	b.WriteString(node)
	b.WriteByte(' ')
	if service == "" {
		b.WriteByte('-')
	} else {
		b.WriteString(oneLine(service))
	}
	// The full message, then the stack trace.
	if msg != "" {
		b.WriteByte('\n')
		b.WriteString(msg)
	}
	if trace != "" {
		b.WriteByte('\n')
		b.WriteString(trace)
	}
	above := b.Len()

	// Then every other field. Not repeated: the fields the lines above
	// already show (the timestamp only if it could be read as a time;
	// the exception type and message only when those lines contain
	// them). Being a column does not take a field out of the text:
	// trace_id is written. project_id and run_id are not: the run header
	// names them.
	w := fieldWriter{raw: raw, mp: mp, b: &b}
	skip := func(f int) {
		if sp := pr.sp[f]; sp.e != 0 {
			w.skip = append(w.skip, sp.s)
		}
	}
	if pr.hasTS {
		skip(fTimestamp)
	}
	for _, f := range [...]int{fLevel, fMessage, fService, fNode, fStack, fProject, fRun} {
		skip(f)
	}
	lines := b.String()[:above]
	if errType != "" && strings.Contains(lines, errType) {
		skip(fErrType)
	}
	if errMsg != "" && strings.Contains(lines, errMsg) {
		skip(fErrMsg)
	}
	w.object(skipWS(raw, 0), "")

	if _, known := levelNames[level]; !known && level != "-" {
		level = strings.Clone(level)
	}
	return converted{
		ts:       at.UnixNano(),
		level:    level,
		node:     node, // copied when the node is first seen (insert)
		service:  strings.Clone(service),
		trace:    strings.Clone(tokenText(raw, pr.sp[fTrace])),
		headline: headline,
		text:     strings.Clone(b.String()),
	}
}

// fieldWriter writes the key=value lines of an entry's text.
type fieldWriter struct {
	raw  string
	mp   *mapper
	b    *strings.Builder
	skip []int // where the values that are not written start
}

// object writes one line per member of the object at raw[i], nested
// objects flattened with dots.
func (w *fieldWriter) object(i int, prefix string) {
	var arr [24]member
members:
	for _, m := range members(w.raw, i, arr[:0]) {
		for _, s := range w.skip {
			if s == m.vs {
				continue members
			}
		}
		key := prefix + m.key
		tok := w.raw[m.vs:m.ve]
		if tok[0] == '{' && hasMembers(w.raw, m.vs) {
			w.object(m.vs, key+".")
			continue
		}
		// A key of json_mapping whose value counts as absent (§3) is
		// the absence of that field, not another field.
		if w.mp.keys[key] && !present(w.raw, m.vs, m.ve) {
			continue
		}
		w.b.WriteByte('\n')
		w.b.WriteString(escapeBreaks(key))
		w.b.WriteByte('=')
		if tok[0] == '"' {
			w.b.WriteString(escapeBreaks(decodeString(tok)))
		} else {
			w.b.WriteString(tok)
		}
	}
}

func hasMembers(raw string, i int) bool {
	i = skipWS(raw, i+1)
	return i < len(raw) && raw[i] == '"'
}

var breaks = strings.NewReplacer("\n", `\n`, "\r", `\r`)

// escapeBreaks writes line breaks as \n and \r, so that a value stays on
// its line.
func escapeBreaks(s string) string {
	if strings.IndexByte(s, '\n') < 0 && strings.IndexByte(s, '\r') < 0 {
		return s
	}
	return breaks.Replace(s)
}

func oneLine(s string) string {
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
}

// splitMessage returns the first line of a message and how many more
// lines follow it.
func splitMessage(msg string) (first string, more int) {
	msg = strings.TrimRight(msg, "\r\n")
	first, rest, cut := strings.Cut(msg, "\n")
	if cut {
		more = strings.Count(rest, "\n") + 1
	}
	return strings.TrimRight(first, "\r"), more
}

func isFrame(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "at ") }

// exception returns what an entry line says after "!": the exception
// type and the first line of its message. An entry that carries only a
// stack trace is described by the trace's first line.
func exception(errType, errMsg, trace string) string {
	typ, _ := splitMessage(errType)
	msg, _ := splitMessage(errMsg)
	switch {
	case typ != "" && msg != "":
		return typ + ": " + msg
	case typ != "":
		return typ
	case msg != "":
		return msg
	}
	if head, _ := splitMessage(trace); head != "" && !isFrame(head) {
		return strings.TrimSpace(head)
	}
	return ""
}

// rootCause returns the last line of a stack trace beginning
// "Caused by:", without that prefix (§6.4).
func rootCause(trace string) string {
	lines := strings.Split(trace, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if rest, ok := strings.CutPrefix(lines[i], "Caused by:"); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}
