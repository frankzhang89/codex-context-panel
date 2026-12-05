package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestPrivateBodyNeverLeavesCollector(t *testing.T) {
	const marker = "PRIVATE_BODY_CANARY"
	dir, root := t.TempDir(), t.TempDir()
	s, err := openIndex(root, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	data, err := os.ReadFile("testdata/rollout-responses.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte("\n"+`{"type":"response_item","payload":{"type":"function_call","call_id":"test","arguments":"PRIVATE_BODY_CANARY"}}`+"\n"+`{"type":"event_msg","payload":{"type":"user_message","message":"PRIVATE_BODY_CANARY"}}`+"\n"+`{"type":"response_item","payload":{"type":"function_call_output","output":"PRIVATE_BODY_CANARY"}}`+"\n")...)
	p := filepath.Join(root, "rollout-private.jsonl")
	if err = os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.ingest(p); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"get_overview", "list_sessions", "get_session", "get_turn", "get_status"} {
		result, err := s.query(context.Background(), op, Args{Thread: "sample", Turn: "T2"})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(result)
		if err != nil || bytes.Contains(raw, []byte(marker)) {
			t.Fatal("private data in query", op)
		}
	}
	if err = s.db.Close(); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "usage.sqlite*"))
	if err != nil || len(paths) == 0 {
		t.Fatal("missing index")
	}
	for _, file := range paths {
		raw, err := os.ReadFile(file)
		if err != nil || bytes.Contains(raw, []byte(marker)) {
			t.Fatal("private data in index")
		}
	}
}

func TestSessionTitlesRefreshWithoutUsageChanges(t *testing.T) {
	s, err := openIndex(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	if err = s.ingest("testdata/rollout-responses.jsonl"); err != nil {
		t.Fatal(err)
	}
	query := func(name string) Result {
		t.Helper()
		result, err := s.query(context.Background(), name, Args{Thread: "sample"})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := query("get_overview")
	if len(before.Rows) != 1 || before.Rows[0].Title != "" || before.Rows[0].ID != "sample" {
		t.Fatalf("unexpected row with no title index: %+v", before.Rows)
	}
	path := filepath.Join(s.root, "session_index.jsonl")
	write := func(lines string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(lines), 0600); err != nil {
			t.Fatal(err)
		}
	}
	initial := `{"id":"sample","thread_name":"初始标题"}` + "\n"
	write(initial)
	first := query("get_status")
	if first.Revision != before.Revision || first.TitlesRevision == before.TitlesRevision {
		t.Fatalf("unexpected revisions after loading titles: %+v", first)
	}
	write(initial + "malformed\n" + `{"id":"sample","thread_name":"检查工单查询"}` + "\n")
	rename := query("get_status")
	if rename.Revision != before.Revision || rename.TitlesRevision == first.TitlesRevision {
		t.Fatalf("unexpected revisions after rename: %+v", rename)
	}
	for _, name := range []string{"get_overview", "list_sessions"} {
		result := query(name)
		if len(result.Rows) != 1 || result.Rows[0].Title != "检查工单查询" || result.Rows[0].ID != "sample" || result.Summary != before.Summary {
			t.Fatalf("%s returned unexpected results: %+v", name, result)
		}
	}
	if result := query("get_session"); result.SessionTitle != "检查工单查询" || result.Rows[0].Title != "" {
		t.Fatalf("unexpected session or turn title: %+v", result)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if result := query("get_overview"); result.Rows[0].Title != "" || result.TitlesRevision == rename.TitlesRevision {
		t.Fatalf("unexpected result after removing the title index: %+v", result)
	}
}

func TestFixtures(t *testing.T) {
	for _, tc := range []struct {
		id   string
		n, c int64
	}{{"responses", 4950, 3}, {"legacy", 160, 0}, {"mixed", 500, 2}} {
		t.Run(tc.id, func(t *testing.T) {
			s, err := openIndex(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.db.Close()
			p := filepath.Join(s.root, "rollout.jsonl")
			b, err := os.ReadFile("testdata/rollout-" + tc.id + ".jsonl")
			if err != nil {
				t.Fatal(err)
			}
			b = append([]byte(strings.TrimSpace(string(b))), '\n')
			load := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
				if err := s.ingest(path); err != nil {
					t.Fatal(err)
				}
			}
			check := func() {
				t.Helper()
				r, err := s.query(context.Background(), "get_overview", Args{})
				if err != nil || r.Summary.Total != tc.n || r.Summary.Responses != tc.c {
					t.Fatalf("%v %+v", err, r.Summary)
				}
			}
			load(p, b[:len(b)-3])
			load(p, b)
			load(p, b)
			check()
			load(filepath.Join(t.TempDir(), "rollout.jsonl"), b)
			check()
			if tc.id == "responses" {
				r, err := s.query(context.Background(), "get_session", Args{Thread: "sample"})
				if err != nil || r.Summary.Turns != 2 || r.Rows[0].Total != 1650 || r.Rows[1].Total != 3300 || *r.Latest.Window != 8000 || *r.Latest.Usage.Input != 1500 || r.Summary.Cached != 3000 || r.Summary.CoveredInput != 4500 {
					t.Fatalf("%+v", r)
				}
			}
			load(p, []byte{})
			r, err := s.query(context.Background(), "get_overview", Args{})
			if err != nil || r.Summary.Total != 0 {
				t.Fatal("truncate")
			}
		})
	}
}

func TestRolloutCompressionLifecycle(t *testing.T) {
	root := t.TempDir()
	s, err := openIndex(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Close() })
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { encoder.Close() })
	fixture, err := os.ReadFile("testdata/rollout-legacy.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(root, "sessions", "rollout-legacy.jsonl")
	compressed := filepath.Join(root, "archived_sessions", "rollout-legacy.jsonl.zst")
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	scan := func(want int64, state string) int64 {
		t.Helper()
		s.scan(nil)
		result, err := s.query(context.Background(), "get_overview", Args{})
		if err != nil {
			t.Fatal(err)
		}
		if result.State != state || len(result.Days) != 1 || result.Days[0].Total != want {
			t.Fatalf("want total %d in state %s, got %s %+v", want, state, result.State, result.Days)
		}
		var files int
		if err := s.db.QueryRow("SELECT count(*) FROM files").Scan(&files); err != nil || files != 1 {
			t.Fatalf("want one indexed rollout, got %d (%v)", files, err)
		}
		return result.Revision
	}

	write(plain, fixture)
	original := scan(160, "ready")
	extended := []byte(strings.TrimSpace(string(fixture)) + "\n" +
		`{"timestamp":"2026-01-01T12:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":200}}}}` + "\n")
	data := encoder.EncodeAll(extended, nil)
	write(compressed, data)
	if got := scan(160, "ready"); got != original {
		t.Fatal("the compressed sibling changed the index while the plain log existed")
	}
	if err := os.Remove(plain); err != nil {
		t.Fatal(err)
	}
	archived := scan(200, "ready")
	if got := scan(200, "ready"); got != archived {
		t.Fatal("an unchanged archive was indexed again")
	}
	write(compressed, data[:len(data)-1])
	if got := scan(200, "partial"); got != archived {
		t.Fatal("a truncated archive replaced valid usage")
	}
	write(compressed, data)
	scan(200, "ready")
	write(plain, extended)
	scan(200, "ready")
	write(plain, append(extended,
		[]byte(`{"timestamp":"2026-01-01T12:00:06Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":260}}}}`+"\n")...))
	scan(260, "ready")
}
func TestIdentityAndPrivacy(t *testing.T) {
	n, m := int64(300), int64(120)
	p := Event{Context: Context{Thread: "p", Turn: "t"}, Kind: "response", ID: "one", Usage: Usage{Total: &n}}
	child := Event{Context: Context{Thread: "c", Parent: "p", RootTurn: "t", Turn: "ct"}, Kind: "response", ID: "two", Usage: Usage{Total: &m}}
	duplicate := p
	duplicate.Source = "OTel"
	ledger := reconcile([]Event{p, child, duplicate})
	for _, tc := range []struct {
		op   string
		args Args
		want int64
	}{{"get_overview", Args{}, 420}, {"get_session", Args{Thread: "p"}, 300}, {"get_turn", Args{Thread: "p", Turn: "t", Children: true}, 420}} {
		var r Result
		if err := summarize(ledger, nil, tc.op, tc.args, &r); err != nil || r.Summary.Total != tc.want {
			t.Fatalf("%v %+v", err, r)
		}
	}
	c := Context{}
	e, _, err := parse([]byte(`{"type":"session_meta","payload":{"id":"t","cwd":"/private/project","base_instructions":"SECRET_MARKER"}}`), &c)
	b, _ := json.Marshal(e)
	if err != nil || strings.Contains(string(b), "SECRET_MARKER") || strings.Contains(string(b), "/private") {
		t.Fatal("metadata allowlist")
	}
}
func TestOpening(t *testing.T) {
	var events []Event
	for _, n := range []int64{100, 100, 160} {
		events = append(events, Event{Context: Context{Thread: "t"}, Kind: "snapshot", Usage: Usage{Total: &n}})
	}
	var r Result
	summarize(reconcile(events), nil, "get_overview", Args{}, &r)
	if r.Summary.Opening != 100 || r.Summary.Unassigned != 60 || r.Summary.Total != 160 {
		t.Fatal(r.Summary)
	}
}

func TestCacheHitRateCountsOnlyValidPairs(t *testing.T) {
	count := func(n int64) *int64 { return &n }
	var counts Counts
	for _, usage := range []Usage{
		{Input: count(100), Cached: count(75)},
		{Input: count(50), Cached: count(0)},
		{Input: count(100)},
		{Cached: count(50)},
		{Input: count(100), Cached: count(-1)},
		{Input: count(-1), Cached: count(-1)},
		{Input: count(100), Cached: count(101)},
	} {
		counts.add(Event{Kind: "response", Usage: usage})
	}
	if counts.Cached != 75 || counts.CoveredInput != 150 || counts.Covered != 2 || counts.Responses != 7 {
		t.Fatalf("unexpected cache coverage: %+v", counts)
	}
}

func TestDailyUsageBreakdown(t *testing.T) {
	count := func(n int64) *int64 { return &n }
	thread := Context{Thread: "sample"}
	complete := Event{Context: thread, Kind: "response", ID: "first", Time: "2026-01-01T20:00:00Z", Usage: Usage{
		Input: count(100), Cached: count(75), Output: count(20), Reason: count(0), Total: count(120),
	}}
	incomplete := Event{Context: thread, Kind: "response", ID: "second", Time: "2026-01-02T01:00:00Z", Usage: Usage{
		Input: count(30), Cached: count(31), Output: count(10), Total: count(40),
	}}
	legacy := Event{Context: Context{Thread: "legacy"}, Kind: "snapshot", Time: "2026-01-02T02:00:00Z", Usage: Usage{Total: count(90)}}
	ledger := reconcile([]Event{complete, complete, incomplete, legacy})
	for _, tc := range []struct {
		name    string
		args    Args
		want    int64
		details UsageBreakdown
	}{
		{"complete", Args{Zone: "UTC", To: "2026-01-01"}, 120, UsageBreakdown{
			Input: count(100), Cached: count(75), Uncached: count(25), Output: count(20), Thinking: count(0), Response: count(20),
		}},
		{"incomplete", Args{Zone: "UTC", From: "2026-01-02"}, 130, UsageBreakdown{
			Input: count(30), Output: count(10), Unsplit: 120, Partial: true,
		}},
		{"combined", Args{Zone: "Asia/Shanghai"}, 250, UsageBreakdown{
			Input: count(130), Cached: count(75), Uncached: count(25), Output: count(30), Thinking: count(0), Response: count(20), Unsplit: 120, Partial: true,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Result
			if err := summarize(ledger, nil, "get_overview", tc.args, &r); err != nil {
				t.Fatal(err)
			}
			if len(r.Days) != 1 || r.Days[0].Total != tc.want || !reflect.DeepEqual(r.Days[0].Breakdown, &tc.details) {
				got, _ := json.Marshal(r.Days)
				want, _ := json.Marshal(tc.details)
				t.Fatalf("got %s; want total %d and breakdown %s", got, tc.want, want)
			}
		})
	}
	var r Result
	if err := summarize(reconcile([]Event{legacy}), nil, "get_overview", Args{}, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Days) != 1 || r.Days[0].Total != 90 || !reflect.DeepEqual(r.Days[0].Breakdown, &UsageBreakdown{Unsplit: 90, Partial: true}) {
		t.Fatalf("unexpected legacy breakdown: %+v", r.Days)
	}
}
