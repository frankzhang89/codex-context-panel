package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

const actionFixture = `{"timestamp":"2026-11-06T16:05:00Z","type":"session_meta","payload":{"id":"sample","cwd":"C:\\work\\dv-calculator"}}
{"timestamp":"2026-11-06T16:05:01Z","type":"turn_context","payload":{"turn_id":"T1","model":"sample-model"}}
{"timestamp":"2026-11-06T16:05:02Z","type":"response_item","payload":{"type":"message","role":"assistant","content":"PRIVATE_ACTION_BODY"}}
{"timestamp":"2026-11-06T16:05:03Z","type":"response_item","payload":{"type":"function_call","name":"read_file","call_id":"call-1","arguments":"PRIVATE_ACTION_BODY"}}
{"timestamp":"2026-11-06T16:05:10Z","type":"token_usage_record","payload":{"response_id":"R1","usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":100,"total_tokens":1100}}}
{"timestamp":"2026-11-06T16:05:11Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"T1"}}
{"timestamp":"2026-11-06T16:05:12Z","type":"event_msg","payload":{"type":"task_started","turn_id":"T2"}}
{"timestamp":"2026-11-06T16:05:13Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call-1","status":"completed","output":"PRIVATE_ACTION_BODY"}}
{"timestamp":"2026-11-06T16:05:14Z","type":"response_item","payload":{"type":"message","role":"assistant","response_id":"R2"}}
{"timestamp":"2026-11-06T16:05:15Z","type":"token_usage_record","payload":{"response_id":"R2","usage":{"input_tokens":50,"output_tokens":20,"total_tokens":70}}}
{"timestamp":"2026-11-06T16:05:16Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"call-2"}}
`

func TestTurnActionUpgradeAndArchive(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	plain := filepath.Join(root, "sessions", "rollout-actions.jsonl")
	archive := filepath.Join(root, "archived_sessions", "rollout-actions.jsonl.zst")
	for _, file := range []string{plain, archive} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(plain, []byte(actionFixture), 0600); err != nil {
		t.Fatal(err)
	}
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	if err = os.WriteFile(archive, encoder.EncodeAll([]byte(actionFixture), nil), 0600); err != nil {
		t.Fatal(err)
	}
	open := func() *Index {
		t.Helper()
		s, err := openIndex(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.db.Close() })
		return s
	}
	get := func(s *Index, turn string, cursor int) Result {
		t.Helper()
		result, err := s.query(context.Background(), "get_turn", Args{Thread: "sample", Turn: turn, ActionsCursor: cursor, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	s := open()
	s.scan(nil)
	if err = os.Remove(plain); err != nil {
		t.Fatal(err)
	}
	s.scan(nil)
	// Simulate an index created before actions were supported.
	if _, err = s.db.Exec("DROP TABLE action_records; DROP TABLE action_files"); err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	s = open()
	before := get(s, "T1", 0)
	if before.Summary.Total != 1100 || before.ActionsAvailable {
		t.Fatalf("unexpected pre-upgrade state: %+v", before)
	}
	// Abort a backfill after records start to be written to check atomic retry.
	if _, err = s.db.Exec(`CREATE TRIGGER fail_backfill BEFORE INSERT ON action_records
		WHEN NEW.pos > 300 BEGIN SELECT RAISE(ABORT,'test retry'); END`); err != nil {
		t.Fatal(err)
	}
	if err = s.ingest(archive); err == nil {
		t.Fatal("expected failed backfill")
	}
	failed := get(s, "T1", 0)
	if failed.Revision != before.Revision || failed.ActionsAvailable {
		t.Fatalf("failed backfill changed visible state: %+v", failed)
	}
	if _, err = s.db.Exec("DROP TRIGGER fail_backfill"); err != nil {
		t.Fatal(err)
	}
	s.scan(nil)
	first := get(s, "T1", 0)
	if len(first.Actions) != 1 || len(first.ResponseActions) != 2 || first.ActionsNext != 1 || first.Next != 0 ||
		first.Actions[0].Name != "read_file" || first.Actions[0].Status != "completed" || first.Actions[0].ResponseID != "R1" ||
		first.Summary.Cached != 600 || first.Summary.CoveredInput != 1000 {
		t.Fatalf("unexpected first action page or counts: %+v", first)
	}
	second := get(s, "T1", 1)
	if len(second.Actions) != 1 || second.Actions[0].Name != "reply" || second.Actions[0].Step != 1 {
		t.Fatalf("unexpected second action page: %+v", second)
	}
	other := get(s, "T2", 0)
	if len(other.Actions) != 1 || other.Actions[0].ResponseID != "" || len(other.ResponseActions) != 1 || other.Summary.CoveredInput != 0 {
		t.Fatalf("unexpected attribution: %+v", other)
	}
	if err = os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	s = open()
	s.scan(nil)
	after := get(s, "T1", 0)
	if after.Revision != first.Revision || after.Summary.Total != 1100 || len(after.ResponseActions) != 2 {
		t.Fatalf("existing index was lost when the source disappeared: %+v", after)
	}
	var leaks int
	if err = s.db.QueryRow("SELECT count(*) FROM action_records WHERE instr(record, 'PRIVATE_ACTION_BODY') > 0").Scan(&leaks); err != nil || leaks != 0 {
		t.Fatalf("private body in the action index: count=%d, error=%v", leaks, err)
	}
}

func TestProjectSubstringAndLocalDay(t *testing.T) {
	root := t.TempDir()
	s, err := openIndex(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	file := filepath.Join(root, "rollout-filter.jsonl")
	if err = os.WriteFile(file, []byte(actionFixture), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.ingest(file); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		project, zone, day string
		total              int64
	}{
		{"calcul", "Asia/Shanghai", "2026-11-07", 1170},
		{" CALCUL ", "America/Los_Angeles", "2026-11-06", 1170},
		{"", "America/Los_Angeles", "2026-11-07", 0},
		{"%calcul%", "Asia/Shanghai", "2026-11-07", 0},
		{"calcul", "Asia/Shanghai", "2026-11-06", 0},
	} {
		r, err := s.query(context.Background(), "get_overview", Args{Project: tc.project, Zone: tc.zone, From: tc.day, To: tc.day})
		if err != nil || r.Summary.Total != tc.total || tc.total > 0 && (len(r.Days) != 1 || r.Days[0].ID != tc.day || len(r.Rows) != 1) {
			t.Fatalf("%+v: result %+v, error %v", tc, r, err)
		}
	}
	r, err := s.query(context.Background(), "get_overview", Args{Project: "CALCUL"})
	if err != nil || len(r.Days) != 1 || r.Days[0].ID != time.Date(2026, 11, 6, 16, 5, 10, 0, time.UTC).In(time.Local).Format("2006-01-02") {
		t.Fatalf("expected OS local day, got %+v: %v", r.Days, err)
	}
}

func TestSnapshotResidualBreakdown(t *testing.T) {
	log := `{"timestamp":"2026-11-06T16:05:00Z","type":"session_meta","payload":{"id":"sample"}}
{"timestamp":"2026-11-06T16:05:01Z","type":"turn_context","payload":{"turn_id":"T1"}}
{"timestamp":"2026-11-06T16:05:02Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":80,"cached_input_tokens":20,"output_tokens":20,"total_tokens":100}}}}
{"timestamp":"2026-11-06T16:05:03Z","type":"token_usage_record","payload":{"response_id":"R1","usage":{"input_tokens":20,"cached_input_tokens":10,"output_tokens":10,"total_tokens":30}}}
{"timestamp":"2026-11-06T16:05:04Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":150,"cached_input_tokens":50,"output_tokens":50,"total_tokens":200}}}}`
	for _, valid := range []bool{true, false} {
		data := log
		want := [4]int64{30, 40, 30, 100}
		if !valid {
			data = strings.Replace(log, `"cached_input_tokens":50,`, "", 1)
			want = [4]int64{10, 10, 10, 170}
		}
		var ctx Context
		var events []Event
		for _, line := range strings.Split(data, "\n") {
			e, keep, err := parse([]byte(line), &ctx)
			if err != nil || !keep {
				t.Fatalf("unexpected fixture parse: %v", err)
			}
			events = append(events, e)
		}
		l := reconcile(events)
		for _, name := range []string{"get_overview", "get_session"} {
			var r Result
			if err := summarize(l, nil, name, Args{Thread: "sample"}, &r); err != nil {
				t.Fatal(err)
			}
			b := r.SummaryBreakdown
			if got := [4]int64{*b.Cached, *b.Uncached, *b.Output, b.Unsplit}; got != want || r.Summary.Total != 200 {
				t.Fatalf("valid=%v %s: got %v and total %d, want %v and total 200", valid, name, got, r.Summary.Total, want)
			}
		}
	}
}

func TestDailyFilterAfterDaylightSavingSwitch(t *testing.T) {
	events := []Event{
		{Context: Context{Thread: "sample"}, Kind: "response"},
	}
	events[0].Time = "2026-03-09T06:59:59Z"
	events[0].Usage.Total = new(int64)
	*events[0].Usage.Total = 10
	second := events[0]
	second.Time = "2026-03-09T07:00:00Z"
	second.Usage.Total = new(int64)
	*second.Usage.Total = 20
	events = append(events, second)
	var r Result
	args := Args{Zone: "America/Los_Angeles", From: "2026-03-09", To: "2026-03-09"}
	if err := summarize(reconcile(events), nil, "get_overview", args, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Days) != 1 || r.Days[0].ID != args.From || r.Summary.Total != 20 {
		t.Fatalf("expected 20 tokens after local midnight: %+v", r)
	}
}

func TestOverviewSessionSort(t *testing.T) {
	var events []Event
	add := func(id, project, model, stamp string, tokens int64) {
		events = append(events, Event{
			Context: Context{Thread: id, Project: project, Model: model},
			Kind:    "response",
			Time:    stamp,
			Usage:   Usage{Total: &tokens},
		})
	}
	add("zebra", "Zebra", "test", "2026-01-01T08:00:00Z", 100)
	add("alpha", "Alpha", "test", "2026-01-01T12:00:00Z", 40)
	add("charlie", "Beta", "test", "2026-01-01T13:00:00Z", 60)
	add("bravo", "beta", "test", "2026-01-01T13:00:00Z", 60)
	add("missing", ".", "test", "2026-01-01T10:00:00Z", 90)
	add("empty", "", "test", "2026-01-01T15:00:00Z", 10)
	// Newer events outside either filter must not change zebra's rank or total.
	add("zebra", "Zebra", "test", "2026-01-02T09:00:00Z", 100)
	add("zebra", "Zebra", "other", "2026-01-01T16:00:00Z", 100)
	ledger := reconcile(events)

	usage := []string{"zebra", "missing", "bravo", "charlie", "alpha", "empty"}
	var baseline Result
	args := Args{From: "2026-01-01", To: "2026-01-01", Zone: "UTC", Model: "test", Limit: 2}
	if err := summarize(ledger, nil, "get_overview", args, &baseline); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, order string
		want        []string
	}{
		{"get_overview", "", usage},
		{"get_overview", "usage", usage},
		{"get_overview", "unknown", usage},
		{"get_overview", "project", []string{"alpha", "bravo", "charlie", "zebra", "missing", "empty"}},
		{"get_overview", "updated", []string{"empty", "bravo", "charlie", "alpha", "missing", "zebra"}},
		{"list_sessions", "project", usage},
	} {
		t.Run(tc.name+"/"+tc.order, func(t *testing.T) {
			query := args
			query.Sort = tc.order
			var got []string
			for {
				var r Result
				if err := summarize(ledger, nil, tc.name, query, &r); err != nil {
					t.Fatal(err)
				}
				if r.Summary != baseline.Summary || tc.name == "get_overview" && !reflect.DeepEqual(r.Days, baseline.Days) {
					t.Fatal("sorting changed the filtered usage")
				}
				if len(r.Rows) != args.Limit {
					t.Fatalf("unexpected page length: %d", len(r.Rows))
				}
				for _, row := range r.Rows {
					got = append(got, row.ID)
				}
				if r.Next == 0 {
					break
				}
				if r.Next != query.Cursor+args.Limit {
					t.Fatalf("unexpected next cursor %d from %d", r.Next, query.Cursor)
				}
				query.Cursor = r.Next
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("session order: got %v, want %v", got, tc.want)
			}
		})
	}
}
