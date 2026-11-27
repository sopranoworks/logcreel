package mcpserver

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/sopranoworks/logcreel/internal/store"
)

const dateLayout = "2006-01-02 15:04:05"

func oneLine(s string) string {
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
}

func openOrClosed(closed bool) string {
	if closed {
		return "closed"
	}
	return "open"
}

// runHeader is the line that names a run; it carries the date.
func runHeader(r store.RunInfo) string {
	s := fmt.Sprintf("run %s project %s started %s %s",
		r.ID, r.Project, r.Started.Local().Format(dateLayout), openOrClosed(r.Closed))
	if r.Label != "" {
		s += " " + strconv.Quote(r.Label)
	}
	return s
}

// runLine is one run in list_runs.
func runLine(r store.RunInfo) string {
	nodes := "-"
	if len(r.Nodes) > 0 {
		nodes = strings.Join(r.Nodes, ",")
	}
	s := fmt.Sprintf("%s  %s  %s  %s  %d entries  last #%d  %s",
		r.ID, r.Started.Local().Format(dateLayout), openOrClosed(r.Closed), r.Boundary,
		r.Entries, r.LastID, nodes)
	if r.Label != "" {
		s += "  " + strconv.Quote(r.Label)
	}
	return s
}

// entryLine is the one line of an entry (§7): its log_id and the
// headline made when it was received.
func entryLine(e *store.Entry) string {
	return "#" + strconv.FormatUint(e.ID(), 10) + " " + e.Headline()
}

// countLine is the answer of grep_logs with output count (§7).
func countLine(f store.Found) string {
	if f.Matches == 0 {
		return "0 matches"
	}
	parts := make([]string, len(f.Nodes))
	for i, n := range f.Nodes {
		parts[i] = fmt.Sprintf("%s %d", n.Node, n.N)
	}
	return fmt.Sprintf("%d matches: %s", f.Matches, strings.Join(parts, ", "))
}

// matchLine follows the entries of grep_logs (§7).
func matchLine(f store.Found, newerThan *int64) string {
	shown := len(f.Entries)
	switch {
	case shown == f.Matches:
		return fmt.Sprintf("%d matches, %d shown", f.Matches, shown)
	case newerThan == nil:
		return fmt.Sprintf("%d matches, newest %d shown", f.Matches, shown)
	default:
		return fmt.Sprintf("%d matches, first %d after #%d shown", f.Matches, shown, *newerThan)
	}
}

// note is the last line of grep_logs and get_surrounding_logs when what
// was searched includes log_ids that have flowed out (§7); empty if not.
func note(r store.Range) string {
	if !r.Any {
		return ""
	}
	return fmt.Sprintf("note: #%d-#%d have partly flowed out; only errors and their context remain there", r.Lo, r.Hi)
}

// detail is the get_log_detail form of an entry (§7): its log_id and
// its text as stored.
func detail(e *store.Entry) string {
	return "#" + strconv.FormatUint(e.ID(), 10) + "\n" + e.Text()
}

// trapLine is one trap (§7): its id, its conditions in brackets in the
// order run, nodes, service_name, min_level, pattern, then its state.
func trapLine(t store.TrapInfo) string {
	var conds []string
	c := t.Spec
	if c.Run != "" {
		conds = append(conds, "run "+c.Run)
	}
	if len(c.Nodes) > 0 {
		conds = append(conds, "nodes "+strings.Join(c.Nodes, ","))
	}
	if c.Service != "" {
		conds = append(conds, "service_name "+c.Service)
	}
	if c.MinLevel != "" {
		conds = append(conds, "min_level "+c.MinLevel)
	}
	if c.Regex {
		conds = append(conds, "regex "+strconv.Quote(c.Pattern))
	} else {
		conds = append(conds, "pattern "+strconv.Quote(c.Pattern))
	}
	s := t.ID + " [" + strings.Join(conds, ", ") + "] "
	since := " since " + t.Set.Local().Format("15:04:05")
	switch {
	case t.Caught:
		s += "caught in " + t.On + ": #" + strconv.FormatUint(t.CaughtID, 10) + " " + t.Headline
		if t.More > 0 {
			s += fmt.Sprintf("  (+%d more)", t.More)
		}
	case t.On != "":
		s += "waiting on " + t.On + since
	default:
		s += "waiting for the next run" + since
	}
	return s
}
