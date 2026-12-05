package main

import (
	"database/sql"
	"encoding/json"
	"sort"
)

type TurnAction struct {
	Step       int
	Thread     string
	Turn       string
	Time       string
	Kind       string
	Name       string
	Status     string `json:",omitempty"`
	ResponseID string `json:",omitempty"`
}

type actionContext struct {
	Thread, Turn string
}

type actionRecord struct {
	TurnAction
	CallID string `json:",omitempty"`
}

func parseAction(line []byte, c *actionContext) actionRecord {
	var entry struct {
		Type, Timestamp string
		Payload         struct {
			ID, Type, Role, Name, Status string
			Thread                       string `json:"thread_id"`
			Turn                         string `json:"turn_id"`
			CallID                       string `json:"call_id"`
			ResponseID                   string `json:"response_id"`
		}
	}
	if json.Unmarshal(line, &entry) != nil {
		return actionRecord{TurnAction: TurnAction{Thread: c.Thread, Turn: c.Turn, Kind: "boundary"}}
	}
	p := entry.Payload
	record := actionRecord{TurnAction: TurnAction{
		Thread: c.Thread, Turn: c.Turn, Time: normalizedTime(entry.Timestamp), ResponseID: p.ResponseID,
	}, CallID: p.CallID}
	if p.Thread != "" {
		record.Thread = p.Thread
		if p.Thread != c.Thread {
			record.Turn = ""
		}
	}
	if p.Turn != "" {
		record.Turn = p.Turn
	}
	switch {
	case entry.Type == "session_meta":
		*c = actionContext{Thread: p.ID}
	case entry.Type == "turn_context" || entry.Type == "event_msg" && p.Type == "task_started":
		if record.Thread != "" && p.Turn != "" {
			*c = actionContext{Thread: record.Thread, Turn: p.Turn}
			record.Kind = "start"
		}
	case entry.Type == "event_msg" && (p.Type == "task_complete" || p.Type == "turn_aborted"):
		record.Kind = "boundary"
		if c.Thread == record.Thread && c.Turn == record.Turn {
			c.Turn = ""
		}
	case entry.Type == "token_usage_record" && p.ResponseID != "":
		record.Kind = "response"
	case entry.Type == "response_item":
		switch p.Type {
		case "function_call", "custom_tool_call", "web_search_call", "tool_search_call":
			record.Kind, record.Name, record.Status = "tool", p.Name, p.Status
			if record.Name == "" {
				record.Name = p.Type
			}
			if record.CallID == "" {
				record.CallID = p.ID
			}
		case "function_call_output", "custom_tool_call_output", "tool_search_output":
			if p.CallID != "" {
				record.Kind, record.Status = "result", p.Status
				if record.Status == "" {
					record.Status = "result recorded"
				}
			}
		case "message":
			if p.Role == "assistant" {
				record.Kind, record.Name, record.Status = "reply", "reply", p.Status
			}
		}
	}
	if record.Thread == "" || record.Turn == "" && record.Kind != "result" {
		return actionRecord{}
	}
	return record
}

func indexAction(tx *sql.Tx, key string, pos int64, line []byte, c *actionContext) error {
	record := parseAction(line, c)
	if record.Kind == "" {
		return nil
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	turn := record.Turn
	if record.Kind == "result" {
		// Tool results may arrive after the turn has finished.
		turn = ""
	}
	_, err = tx.Exec("INSERT INTO action_records VALUES(?,?,?,?,?)", key, pos, record.Thread, turn, raw)
	return err
}

func readThreadActions(tx *sql.Tx, thread, turn string) ([]TurnAction, bool, error) {
	rows, err := tx.Query("SELECT k, record FROM action_records WHERE thread=? AND (turn=? OR turn='') ORDER BY k,pos", thread, turn)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var actions []TurnAction
	var pending []int
	var rollout string
	calls := map[string]int{}
	responses := map[string]bool{}
	available, insideTurn := false, false
	for rows.Next() {
		var key string
		var raw []byte
		if err = rows.Scan(&key, &raw); err != nil {
			return nil, false, err
		}
		var record actionRecord
		if err = json.Unmarshal(raw, &record); err != nil {
			return nil, false, err
		}
		if key != rollout {
			pending, insideTurn, rollout = nil, false, key
		}
		available = available || record.Turn == turn
		switch record.Kind {
		case "start":
			insideTurn = true
		case "boundary":
			pending, insideTurn = nil, false
		case "response":
			if !responses[record.ResponseID] {
				for _, i := range pending {
					actions[i].ResponseID = record.ResponseID
				}
				responses[record.ResponseID] = true
			}
			pending, insideTurn = nil, true
		case "result":
			if i, ok := calls[record.CallID]; ok {
				actions[i].Status = record.Status
			}
		case "tool", "reply":
			i := len(actions)
			if record.CallID != "" {
				if _, duplicate := calls[record.CallID]; duplicate {
					continue
				}
				calls[record.CallID] = i
			}
			if record.ResponseID == "" && insideTurn {
				pending = append(pending, i)
			}
			actions = append(actions, record.TurnAction)
		}
	}
	return actions, available, rows.Err()
}

func loadTurnActions(tx *sql.Tx, ledger Ledger, a Args, r *Result) error {
	var actions []TurnAction
	for thread := range ledger.Sessions {
		turn := a.Turn
		if thread != a.Thread {
			if !a.Children || !ledger.hasAncestor(thread, a.Thread) {
				continue
			}
			// Child turns can have their own ID, with the parent turn recorded as RootTurn.
			childTurns := map[string]bool{}
			for _, event := range ledger.Events {
				if event.Thread == thread && event.RootTurn == a.Turn && event.Turn != "" {
					childTurns[event.Turn] = true
				}
			}
			for childTurn := range childTurns {
				items, available, err := readThreadActions(tx, thread, childTurn)
				if err != nil {
					return err
				}
				r.ActionsAvailable = r.ActionsAvailable || available
				actions = append(actions, items...)
			}
			continue
		}
		items, available, err := readThreadActions(tx, thread, turn)
		if err != nil {
			return err
		}
		r.ActionsAvailable = r.ActionsAvailable || available
		actions = append(actions, items...)
	}
	sort.SliceStable(actions, func(i, j int) bool {
		x, y := actions[i], actions[j]
		if x.Time != y.Time {
			return x.Time < y.Time
		}
		if x.Thread != y.Thread {
			return x.Thread < y.Thread
		}
		return x.Turn < y.Turn
	})
	visible := map[[3]string]bool{}
	for _, response := range r.Events {
		visible[[3]string{response.Thread, response.Turn, response.ID}] = true
	}
	for i := range actions {
		action := &actions[i]
		action.Step = i + 1
		if action.ResponseID != "" && visible[[3]string{action.Thread, action.Turn, action.ResponseID}] {
			r.ResponseActions = append(r.ResponseActions, *action)
		}
	}
	for i, j := 0, len(actions)-1; i < j; i, j = i+1, j-1 {
		actions[i], actions[j] = actions[j], actions[i]
	}
	a.Cursor = a.ActionsCursor
	r.Actions, r.ActionsNext = page(actions, a)
	return nil
}
