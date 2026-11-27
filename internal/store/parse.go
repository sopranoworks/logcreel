package store

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// The fields of json_mapping (§3), located in a received line.
const (
	fTimestamp = iota
	fLevel
	fMessage
	fLogger
	fThread
	fService
	fProject
	fNode
	fRun
	fTrace
	fErrType
	fErrMsg
	fStack
	nMapped
)

// span is the position of a JSON value in a received line. A zero span
// means the field is absent.
type span struct{ s, e int }

type candidate struct {
	literal string
	path    []string // nil unless the candidate contains dots
}

// mapper resolves the fields of §3 from a received line.
type mapper struct {
	cands [nMapped][]candidate
	keys  map[string]bool // every candidate key
}

func newMapper(m config.Mapping) *mapper {
	mp := &mapper{keys: map[string]bool{}}
	set := func(f int, keys []string) {
		for _, k := range keys {
			mp.keys[k] = true
			c := candidate{literal: k}
			if strings.Contains(k, ".") {
				c.path = strings.Split(k, ".")
			}
			mp.cands[f] = append(mp.cands[f], c)
		}
	}
	set(fTimestamp, m.Timestamp)
	set(fLevel, m.Level)
	set(fMessage, m.Message)
	set(fLogger, m.Logger)
	set(fThread, m.Thread)
	set(fService, m.ServiceName)
	set(fProject, m.ProjectID)
	set(fNode, m.NodeID)
	set(fRun, m.RunID)
	set(fTrace, m.TraceID)
	set(fErrType, m.ErrorType)
	set(fErrMsg, m.ErrorMessage)
	set(fStack, m.StackTrace)
	return mp
}

// parsed is where the mapped fields are in a line, and the ones receipt
// reads at once.
type parsed struct {
	sp      [nMapped]span
	ts      time.Time
	hasTS   bool
	project string
	node    string
	run     string
}

type member struct {
	key    string
	vs, ve int
}

// parse locates the mapped fields in raw, which must be valid JSON. It
// reports false if raw is not a JSON object.
func (mp *mapper) parse(raw string) (parsed, bool) {
	var p parsed
	i := skipWS(raw, 0)
	if i >= len(raw) || raw[i] != '{' {
		return p, false
	}
	var arr [24]member
	top := members(raw, i, arr[:0])
	for f := 0; f < nMapped; f++ {
		for _, c := range mp.cands[f] {
			if sp, ok := lookup(raw, top, c); ok {
				p.sp[f] = sp
				break
			}
		}
	}
	if sp := p.sp[fTimestamp]; sp.e != 0 {
		p.ts, p.hasTS = parseTime(raw[sp.s:sp.e])
	}
	p.project = tokenText(raw, p.sp[fProject])
	p.node = tokenText(raw, p.sp[fNode])
	p.run = tokenText(raw, p.sp[fRun])
	return p, true
}

// lookup tries the candidate as a literal key, then as a nested path.
func lookup(raw string, top []member, c candidate) (span, bool) {
	for _, m := range top {
		if m.key == c.literal {
			if present(raw, m.vs, m.ve) {
				return span{m.vs, m.ve}, true
			}
			break
		}
	}
	if c.path == nil {
		return span{}, false
	}
	cur := top
	var arr [16]member
	for depth, part := range c.path {
		found := false
		for _, m := range cur {
			if m.key != part {
				continue
			}
			if depth == len(c.path)-1 {
				if present(raw, m.vs, m.ve) {
					return span{m.vs, m.ve}, true
				}
				return span{}, false
			}
			if raw[m.vs] != '{' {
				return span{}, false
			}
			cur = members(raw, m.vs, arr[:0])
			found = true
			break
		}
		if !found {
			return span{}, false
		}
	}
	return span{}, false
}

// present reports whether a value counts as given: not null, not an empty
// string, not an empty array.
func present(raw string, s, e int) bool {
	switch raw[s:e] {
	case "null", `""`, "[]":
		return false
	}
	return true
}

func skipWS(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// skipString returns the index after the string starting at s[i] == '"'.
func skipString(s string, i int) int {
	i++
	for i < len(s) {
		switch s[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1
		default:
			i++
		}
	}
	return len(s)
}

// skipValue returns the index after the JSON value starting at s[i].
func skipValue(s string, i int) int {
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '"':
		return skipString(s, i)
	case '{', '[':
		depth := 0
		for i < len(s) {
			switch s[i] {
			case '"':
				i = skipString(s, i)
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return len(s)
	}
	for i < len(s) {
		switch s[i] {
		case ',', '}', ']', ' ', '\t', '\r', '\n':
			return i
		}
		i++
	}
	return i
}

// members appends the members of the object starting at s[i] == '{'.
func members(s string, i int, out []member) []member {
	i = skipWS(s, i+1)
	for i < len(s) && s[i] == '"' {
		ke := skipString(s, i)
		key := decodeString(s[i:ke])
		i = skipWS(s, ke)
		if i >= len(s) || s[i] != ':' {
			break
		}
		vs := skipWS(s, i+1)
		ve := skipValue(s, vs)
		out = append(out, member{key, vs, ve})
		i = skipWS(s, ve)
		if i >= len(s) || s[i] != ',' {
			break
		}
		i = skipWS(s, i+1)
	}
	return out
}

// decodeString decodes a JSON string token. A token without escapes is
// returned as a slice of the line, not a copy; what an entry keeps of it
// is copied (text.go).
func decodeString(tok string) string {
	if len(tok) < 2 {
		return ""
	}
	if strings.IndexByte(tok, '\\') < 0 {
		return tok[1 : len(tok)-1]
	}
	var v string
	if err := json.Unmarshal([]byte(tok), &v); err != nil {
		return tok[1 : len(tok)-1]
	}
	return v
}

// tokenText returns a field's value as text: a string decoded, any other
// value as written.
func tokenText(raw string, sp span) string {
	if sp.e == 0 {
		return ""
	}
	tok := raw[sp.s:sp.e]
	if tok[0] == '"' {
		return decodeString(tok)
	}
	return tok
}

var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999Z0700",
	"2006-01-02T15:04:05.999999999Z07",
	"2006-01-02T15:04:05.999999999",
}

// parseTime reads ISO 8601 or epoch milliseconds.
func parseTime(tok string) (time.Time, bool) {
	s := tok
	if tok[0] == '"' {
		s = strings.TrimSpace(decodeString(tok))
	}
	if s == "" {
		return time.Time{}, false
	}
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.UnixMilli(ms), true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return time.UnixMicro(int64(f * 1000)), true
	}
	for _, l := range timeLayouts {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Level ranks, §6.1.
const (
	RankTrace = iota
	RankDebug
	RankInfo
	RankWarn
	RankError
	RankFatal
)

var levelNames = map[string]int{
	"TRACE": RankTrace, "DEBUG": RankDebug, "INFO": RankInfo,
	"WARN": RankWarn, "WARNING": RankWarn, "ERROR": RankError, "FATAL": RankFatal,
}

var rankNames = [...]string{"TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL"}

// ParseLevel returns the rank of a known level name.
func ParseLevel(s string) (int, bool) {
	r, ok := levelNames[strings.ToUpper(strings.TrimSpace(s))]
	return r, ok
}

// LevelName is the name of a rank ParseLevel returned.
func LevelName(rank int) string { return rankNames[rank] }

// levelRank is the rank of a normalised level: an unknown or absent one
// ranks as INFO (§6.1).
func levelRank(level string) int {
	if r, ok := levelNames[level]; ok {
		return r
	}
	return RankInfo
}

// normLevel returns the display form and rank of a level as received.
func normLevel(s string) (string, int) {
	if s == "" {
		return "-", RankInfo
	}
	if r, ok := ParseLevel(s); ok {
		return rankNames[r], r
	}
	return s, RankInfo
}
