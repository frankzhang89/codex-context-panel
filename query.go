package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

type Args struct {
	Thread        string `json:"thread,omitempty"`
	Turn          string `json:"turn,omitempty"`
	Children      bool   `json:"children,omitempty"`
	Project       string `json:"project,omitempty"`
	Sort          string `json:"sort,omitempty"`
	Model         string `json:"model,omitempty"`
	From          string `json:"from,omitempty"`
	To            string `json:"to,omitempty"`
	Zone          string `json:"zone,omitempty"`
	Cursor        int    `json:"cursor,omitempty"`
	ActionsCursor int    `json:"actions_cursor,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}
type Counts struct{ Total, Input, Cached, Output, Responses, Tools, Turns, Unassigned, Opening, Covered, CoveredInput int64 }

func (c *Counts) add(e Event) {
	n, _ := e.Usage.amount()
	if e.Kind != "response" && e.Kind != "opening" && e.Kind != "residual" {
		n = 0
	}
	c.Total += n
	switch e.Kind {
	case "response":
		c.Responses++
	case "residual":
		c.Unassigned += n
		return
	case "opening":
		c.Opening += n
		return
	case "tool":
		c.Tools++
		return
	default:
		return
	}
	if e.Usage.Input != nil {
		c.Input += *e.Usage.Input
	}
	if e.Usage.Output != nil {
		c.Output += *e.Usage.Output
	}
	// The hit-rate numerator and denominator must describe the same responses.
	input := tokenCount(e.Usage.Input)
	if cached := tokenSubset(e.Usage.Cached, input); input != nil && cached != nil {
		c.Covered++
		c.CoveredInput += *input
		c.Cached += *cached
	}
}

type Ledger struct {
	Events   []Event
	Sessions map[string]Context
	Issues   int
}

func (l Ledger) hasAncestor(thread, ancestor string) bool {
	visited := map[string]bool{}
	for parent := l.Sessions[thread].Parent; parent != "" && !visited[parent]; parent = l.Sessions[parent].Parent {
		if parent == ancestor {
			return true
		}
		visited[parent] = true
	}
	return false
}

// Each interval represents one advance of a continuous cumulative counter.
type interval struct {
	start, end, covered int64
	sample              Event
	previous            *Usage
	nextBaseline        *Usage
	coveredParts        tokenParts
	incomplete          bool
	opening             bool
	sameTurn            bool
}
type segment struct {
	intervals []interval
	responses []Event
}

// Match detailed responses to snapshot intervals before adding their remaining
// usage. This keeps a response that appears in both sources from counting twice.
func (s *segment) finish(l *Ledger) {
	spans := s.intervals
	for _, e := range s.responses {
		n, ok := e.Usage.amount()
		if !ok {
			l.Issues++
			continue
		}
		var i int
		if e.Anchor != nil {
			anchor, ok := e.Anchor.amount()
			if !ok {
				l.Issues++
				continue
			}
			i = sort.Search(len(spans), func(i int) bool { return spans[i].end >= anchor })
			if i < len(spans) && anchor-n < spans[i].start {
				l.Issues++
				continue
			}
		} else {
			// Unanchored detail can replace a residual only inside its observation interval.
			i = sort.Search(len(spans), func(i int) bool { return spans[i].sample.Time >= e.Time })
			if i < len(spans) && e.Turn != "" && spans[i].sameTurn && spans[i].sample.Turn != e.Turn {
				l.Issues++
				continue
			}
		}
		if i < len(spans) {
			spans[i].covered += n
			if parts, ok := e.Usage.parts(); ok {
				for j, part := range parts {
					spans[i].coveredParts[j] += part
				}
			} else {
				spans[i].incomplete = true
			}
		}
	}
	for _, v := range spans {
		remainder := v.end - v.start - v.covered
		if remainder < 0 {
			l.Issues++
			continue
		}
		if remainder == 0 {
			continue
		}
		e := v.sample
		e.Kind = "residual"
		e.Usage = Usage{Total: &remainder}
		if parts, ok := v.remainingParts(remainder); ok {
			input := parts[0] + parts[1]
			e.Usage.Input, e.Usage.Cached, e.Usage.Output = &input, &parts[0], &parts[2]
		}
		if v.opening {
			e.Kind = "opening"
		}
		if !v.sameTurn || v.opening {
			e.Turn = ""
		}
		l.Events = append(l.Events, e)
	}
}

func (v interval) remainingParts(total int64) (tokenParts, bool) {
	if v.previous == nil || v.incomplete {
		return tokenParts{}, false
	}
	start, startOK := v.previous.parts()
	end, endOK := v.sample.Usage.parts()
	if !startOK || !endOK {
		return tokenParts{}, false
	}
	for i := range end {
		delta := end[i] - start[i]
		if delta < 0 || delta < v.coveredParts[i] || delta-v.coveredParts[i] > total {
			return tokenParts{}, false
		}
		end[i] = delta - v.coveredParts[i]
		total -= end[i]
	}
	return end, total == 0
}
func reconcile(events []Event) Ledger {
	l := Ledger{Sessions: map[string]Context{}}
	seen := map[string]Event{}
	segs := map[string]*segment{}
	for _, e := range events {
		if e.Kind == "bad" {
			l.Issues++
			continue
		}
		if e.Kind == "session" || l.Sessions[e.Thread].Thread == "" {
			l.Sessions[e.Thread] = e.Context
		}
		s := segs[e.Thread]
		if s == nil {
			s = &segment{}
			segs[e.Thread] = s
		}
		if (e.Kind == "response" || e.Kind == "tool") && e.ID != "" {
			key := e.Kind + "|" + e.Provider + "|" + e.ID
			if prev, ok := seen[key]; ok {
				a, _ := prev.Usage.amount()
				b, _ := e.Usage.amount()
				if a != b {
					l.Issues++
				}
				continue
			}
			seen[key] = e
		}
		switch e.Kind {
		case "response":
			s.responses = append(s.responses, e)
		case "snapshot":
			n, ok := e.Usage.amount()
			if !ok {
				l.Issues++
				continue
			}
			start := int64(0)
			var previous *Usage
			sameTurn := e.FromStart
			if k := len(s.intervals); k > 0 {
				prev := s.intervals[k-1]
				start = prev.end
				previous = &prev.sample.Usage
				if prev.nextBaseline != nil {
					previous = prev.nextBaseline
				}
				sameTurn = prev.sample.Turn == e.Turn
				if n < start {
					// A falling counter starts a separate cumulative sequence.
					s.finish(&l)
					*s = segment{}
					start = 0
					previous = nil
					e.FromStart = false
					sameTurn = false
					l.Issues++
				}
			}
			if n > start || len(s.intervals) == 0 {
				s.intervals = append(s.intervals, interval{start: start, end: n, sample: e, previous: previous, opening: len(s.intervals) == 0 && !e.FromStart, sameTurn: sameTurn})
			} else {
				// A repeated total can still supply a newer snapshot of its components.
				// Keep the original interval attribution and use this reading as the next baseline.
				s.intervals[len(s.intervals)-1].nextBaseline = &e.Usage
			}
		}
		l.Events = append(l.Events, e)
	}
	for _, s := range segs {
		s.finish(&l)
	}
	sort.SliceStable(l.Events, func(i, j int) bool { return l.Events[i].Time < l.Events[j].Time })
	return l
}

type Row struct {
	ID, Project, Model, Time string
	Title                    string `json:",omitempty"`
	Counts
}
type Day struct {
	Row
	Breakdown *UsageBreakdown `json:",omitempty"`
}
type Result struct {
	Revision         int64
	TitlesRevision   int64
	SessionTitle     string `json:",omitempty"`
	Updated, State   string
	Issues           int
	Summary          Counts
	SummaryBreakdown *UsageBreakdown `json:",omitempty"`
	Rows             []Row
	Days             []Day
	Events, Trend    []Event
	Actions          []TurnAction `json:",omitempty"`
	ResponseActions  []TurnAction `json:",omitempty"`
	ActionsAvailable bool         `json:",omitempty"`
	ActionsNext      int          `json:",omitempty"`
	Latest           *Event
	InputDelta       *int64
	AfterCompaction  bool
	Next             int
}

func page[T any](rows []T, a Args) ([]T, int) {
	n := a.Limit
	if n < 1 || n > 200 {
		n = 50
	}
	i := min(max(a.Cursor, 0), len(rows))
	j := min(i+n, len(rows))
	next := 0
	if j < len(rows) {
		next = j
	}
	return rows[i:j], next
}
func summarize(l Ledger, titles map[string]string, name string, a Args, r *Result) error {
	loc := time.Local
	if a.Zone != "" {
		var err error
		loc, err = time.LoadLocation(a.Zone)
		if err != nil {
			return fmt.Errorf("unknown time zone")
		}
	}
	if (name == "get_session" || name == "get_turn") && l.Sessions[a.Thread].Thread == "" {
		return fmt.Errorf("session not indexed")
	}
	groups := map[string]*Row{}
	days := map[string]*Day{}
	turns := map[string]bool{}
	group := func(m map[string]*Row, id string) *Row {
		if m[id] == nil {
			m[id] = &Row{ID: id}
		}
		return m[id]
	}
	detail := name == "get_session" || name == "get_turn"
	project := strings.ToLower(strings.TrimSpace(a.Project))
	if name == "get_overview" || name == "get_session" {
		r.SummaryBreakdown = &UsageBreakdown{}
	}
	for _, e := range l.Events {
		c := l.Sessions[e.Thread]
		turn := e.Turn
		if detail && e.Thread != a.Thread {
			if !a.Children || !l.hasAncestor(e.Thread, a.Thread) {
				continue
			}
			// Attribute a descendant's work to the originating turn.
			turn = e.RootTurn
		}
		if name == "get_turn" && turn != a.Turn {
			continue
		}
		if project != "" && !strings.Contains(strings.ToLower(c.Project), project) || a.Model != "" && e.Model != a.Model {
			continue
		}
		t, _ := time.Parse(time.RFC3339Nano, e.Time)
		day := t.In(loc).Format("2006-01-02")
		if a.From != "" && day < a.From || a.To != "" && day > a.To {
			continue
		}
		id := e.Thread
		if detail {
			id = turn
		}
		row := group(groups, id)
		row.Project = c.Project
		if e.Model != "" {
			row.Model = e.Model
		}
		row.Time = e.Time
		row.add(e)
		r.Summary.add(e)
		if turn != "" && (!detail || e.Thread == a.Thread) && e.Kind != "session" {
			key := e.Thread + "|" + turn
			if !turns[key] {
				turns[key] = true
				r.Summary.Turns++
				row.Turns++
			}
		}
		if e.Kind == "response" || e.Kind == "residual" || e.Kind == "opening" {
			if r.SummaryBreakdown != nil {
				r.SummaryBreakdown.add(e)
			}
			entry := days[day]
			if entry == nil {
				entry = &Day{Row: Row{ID: day}}
				if name == "get_overview" {
					entry.Breakdown = &UsageBreakdown{}
				}
				days[day] = entry
			}
			entry.Counts.add(e)
			if entry.Breakdown != nil {
				entry.Breakdown.add(e)
			}
		}
		if detail {
			switch e.Kind {
			case "response":
				if name == "get_turn" {
					r.Events = append(r.Events, e)
				}
				if e.Thread == a.Thread {
					r.InputDelta = nil
					prev := r.Latest
					// Only compare consecutive samples that share a model and window.
					if prev != nil && !r.AfterCompaction && prev.Model == e.Model && prev.Window != nil && e.Window != nil && *prev.Window == *e.Window && prev.Usage.Input != nil && e.Usage.Input != nil {
						delta := *e.Usage.Input - *prev.Usage.Input
						r.InputDelta = &delta
					}
					r.AfterCompaction = false
					sample := e
					r.Latest = &sample
					r.Trend = append(r.Trend, e)
				}
			case "compaction":
				if e.Thread == a.Thread {
					r.AfterCompaction = true
					r.Trend = append(r.Trend, e)
				}
			case "snapshot", "window":
				if r.Latest != nil && e.Thread == a.Thread && e.Turn == r.Latest.Turn && e.Model == r.Latest.Model && e.Window != nil {
					r.Latest.Window = e.Window
				}
			}
		}
	}
	for _, v := range groups {
		if detail && v.ID == "" && v.Total == 0 {
			continue
		}
		r.Rows = append(r.Rows, *v)
	}
	order := ""
	if name == "get_overview" {
		order = a.Sort
	}
	sort.Slice(r.Rows, func(i, j int) bool {
		x, y := r.Rows[i], r.Rows[j]
		switch order {
		case "project":
			xName, yName := strings.ToLower(x.Project), strings.ToLower(y.Project)
			// path.Base returns "." when a session has no working directory.
			xMissing, yMissing := xName == "" || xName == ".", yName == "" || yName == "."
			if xMissing != yMissing {
				return !xMissing
			}
			if !xMissing && xName != yName {
				return xName < yName
			}
		case "updated":
			if x.Time != y.Time {
				return x.Time > y.Time
			}
		}
		if !detail && x.Total != y.Total {
			return x.Total > y.Total
		}
		if x.Time != y.Time {
			return x.Time > y.Time
		}
		return x.ID < y.ID
	})
	for _, v := range days {
		r.Days = append(r.Days, *v)
	}
	sort.Slice(r.Days, func(i, j int) bool { return r.Days[i].ID < r.Days[j].ID })
	if name == "get_turn" {
		r.Events, r.Next = page(r.Events, a)
	} else {
		r.Rows, r.Next = page(r.Rows, a)
	}
	if !detail {
		for i := range r.Rows {
			r.Rows[i].Title = titles[r.Rows[i].ID]
		}
	} else if name == "get_session" {
		r.SessionTitle = titles[a.Thread]
	}
	return nil
}
func (s *Index) query(ctx context.Context, name string, a Args) (Result, error) {
	var r Result
	titles, titlesRevision := s.titles.read(s.root)
	r.TitlesRevision = titlesRevision
	s.mu.RLock()
	r.State = s.state
	s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	if err = tx.QueryRow("SELECT revision,updated FROM version").Scan(&r.Revision, &r.Updated); err != nil {
		return r, err
	}
	if name == "get_status" {
		return r, nil
	}
	// Reuse the reconciled ledger only for the revision read by this transaction.
	s.mu.RLock()
	cached, revision := s.ledger, s.ledgerRevision
	s.mu.RUnlock()
	if cached != nil && revision == r.Revision {
		err = queryLedger(tx, *cached, titles, name, a, &r)
		return r, err
	}
	rows, err := tx.Query("SELECT event FROM events ORDER BY k,pos")
	if err != nil {
		return r, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var b []byte
		var e Event
		if err = rows.Scan(&b); err != nil {
			return r, err
		}
		if err = json.Unmarshal(b, &e); err != nil {
			return r, err
		}
		events = append(events, e)
	}
	if err = rows.Err(); err != nil {
		return r, err
	}
	if err = rows.Close(); err != nil {
		return r, err
	}
	l := reconcile(events)
	s.mu.Lock()
	s.ledger = &l
	s.ledgerRevision = r.Revision
	s.mu.Unlock()
	err = queryLedger(tx, l, titles, name, a, &r)
	return r, err
}

func queryLedger(tx *sql.Tx, l Ledger, titles map[string]string, name string, a Args, r *Result) error {
	r.Issues = l.Issues
	if err := summarize(l, titles, name, a, r); err != nil {
		return err
	}
	if name == "get_turn" {
		return loadTurnActions(tx, l, a, r)
	}
	return nil
}
