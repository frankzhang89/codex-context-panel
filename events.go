package main

import (
	"encoding/json"
	"path"
	"strings"
	"time"
)

// A nil field means the source omitted the count. A recorded zero is valid.
type Usage struct {
	Input  *int64 `json:"input_tokens,omitempty"`
	Cached *int64 `json:"cached_input_tokens,omitempty"`
	Write  *int64 `json:"cache_write_input_tokens,omitempty"`
	Output *int64 `json:"output_tokens,omitempty"`
	Reason *int64 `json:"reasoning_output_tokens,omitempty"`
	Total  *int64 `json:"total_tokens,omitempty"`
}

func (u Usage) amount() (int64, bool) {
	if u.Total != nil {
		return *u.Total, true
	}
	if u.Input != nil && u.Output != nil {
		return *u.Input + *u.Output, true
	}
	return 0, false
}

// Context carries metadata across JSONL records and is saved with the file offset.
type Context struct {
	Thread, Turn, RootTurn, Model, Project, Provider, Parent string
	Window                                                   *int64
	FromStart                                                bool
}
type Event struct {
	Context
	Kind, ID, Time, Source string
	Usage                  Usage
	Anchor                 *Usage `json:",omitempty"`
}

// Decode only the fields needed for accounting. Message bodies and tool arguments
// never become part of the normalized event.
type payload struct {
	ID               string
	Thread           string `json:"thread_id"`
	Turn             string `json:"turn_id"`
	RootTurn         string `json:"root_turn_id"`
	Response         string `json:"response_id"`
	Call             string `json:"call_id"`
	Cwd, Model, Type string
	Provider         string `json:"model_provider"`
	Window           *int64 `json:"model_context_window"`
	Usage            Usage
	Anchor           *Usage `json:"thread_token_usage"`
	Info             *struct {
		Total  *Usage `json:"total_token_usage"`
		Window *int64 `json:"model_context_window"`
	}
	Source json.RawMessage
}

func parse(line []byte, c *Context) (Event, bool, error) {
	var r struct {
		Type, Timestamp string
		Payload         payload
	}
	if err := json.Unmarshal(line, &r); err != nil {
		return Event{}, false, err
	}
	p := r.Payload
	e := Event{Time: r.Timestamp, Source: "JSONL"}
	switch {
	case r.Type == "session_meta":
		c.Thread = p.ID
		c.Provider = p.Provider
		c.Project = path.Base(strings.ReplaceAll(p.Cwd, "\\", "/"))
		c.FromStart = true
		var src struct {
			Sub struct {
				Spawn struct {
					Parent string `json:"parent_thread_id"`
				} `json:"thread_spawn"`
			} `json:"subagent"`
		}
		_ = json.Unmarshal(p.Source, &src)
		c.Parent = src.Sub.Spawn.Parent
		e.Kind = "session"
	case r.Type == "turn_context" || r.Type == "event_msg" && p.Type == "task_started":
		if p.Turn != "" {
			c.Turn = p.Turn
			c.RootTurn = p.RootTurn
		}
		if p.Model != "" {
			if c.Model != "" && c.Model != p.Model && p.Window == nil {
				c.Window = nil
			}
			c.Model = p.Model
		}
		if p.Window != nil {
			c.Window = p.Window
		}
		e.Kind = "turn"
	case r.Type == "token_usage_record":
		e.Kind = "response"
		e.ID = p.Response
		e.Usage = p.Usage
		e.Anchor = p.Anchor
	case r.Type == "event_msg" && p.Type == "token_count":
		if p.Info == nil {
			return Event{}, false, nil
		}
		if p.Info.Window != nil {
			c.Window = p.Info.Window
		}
		if p.Info.Total == nil {
			e.Kind = "window"
		} else {
			e.Kind = "snapshot"
			e.Usage = *p.Info.Total
		}
	case r.Type == "compacted" || r.Type == "event_msg" && p.Type == "context_compacted":
		e.Kind = "compaction"
	case r.Type == "response_item" && (p.Type == "function_call" || p.Type == "custom_tool_call") && p.Call != "":
		e.Kind = "tool"
		e.ID = p.Call
	default:
		return Event{}, false, nil
	}
	e.Context = *c
	e.Time = normalizedTime(r.Timestamp)
	if p.Thread != "" {
		e.Thread = p.Thread
	}
	if p.Turn != "" {
		e.Turn = p.Turn
	}
	if p.RootTurn != "" {
		e.RootTurn = p.RootTurn
	}
	return e, e.Thread != "", nil
}

func normalizedTime(raw string) string {
	if stamp, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		// Fixed-width UTC timestamps sort chronologically as strings.
		return stamp.UTC().Format("2006-01-02T15:04:05.000000000Z")
	}
	return raw
}
