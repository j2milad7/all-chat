package handlers

import (
	"strings"
	"testing"
)

func getter(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

const testOverlay = "6942a15f-6f78-457d-91be-2d8f9c61f874"

func TestParseHistoryQuery_Defaults(t *testing.T) {
	q, err := ParseHistoryQuery(testOverlay, getter(nil))
	if err != nil {
		t.Fatal(err)
	}
	if q.Limit != historyDefaultLimit || q.From != nil || q.To != nil || q.BeforeAt != nil {
		t.Fatalf("unexpected defaults %+v", q)
	}
}

func TestParseHistoryQuery_DatesCoverWholeDays(t *testing.T) {
	q, err := ParseHistoryQuery(testOverlay, getter(map[string]string{"from": "2026-11-20", "to": "2026-11-21"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := q.From.Format("2006-01-02T15:04:05"); got != "2026-11-20T00:00:00" {
		t.Fatalf("from = %s", got)
	}
	if got := q.To.Format("2006-01-02T15:04:05"); got != "2026-11-21T23:59:59" {
		t.Fatalf("to = %s", got)
	}
}

func TestParseHistoryQuery_Rejects(t *testing.T) {
	bad := []map[string]string{
		{"limit": "0"},
		{"limit": "500"},
		{"from": "yesterday"},
		{"before_at": "2026-11-20T00:00:00Z"},
		{"q": strings.Repeat("a", historyMaxSearch+1)},
	}
	for _, m := range bad {
		if _, err := ParseHistoryQuery(testOverlay, getter(m)); err == nil {
			t.Errorf("expected error for %v", m)
		}
	}
	if _, err := ParseHistoryQuery("nope", getter(nil)); err == nil {
		t.Error("expected error for a bad overlay id")
	}
}

func TestBuildHistorySQL_AllFilters(t *testing.T) {
	q, err := ParseHistoryQuery(testOverlay, getter(map[string]string{
		"q": "50%_off", "platform": "Kick", "from": "2026-11-01", "to": "2026-11-30",
		"before_at": "2026-11-29T10:00:00Z", "before_id": "abc", "limit": "20",
	}))
	if err != nil {
		t.Fatal(err)
	}
	sql, args := BuildHistorySQL(q)
	for _, want := range []string{
		"overlay_id = $1", "(body ILIKE $2 OR author ILIKE $2)", "platform = $3",
		"posted_at >= $4", "posted_at <= $5", "(posted_at, message_id) < ($6, $7)", "LIMIT $8",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("sql missing %q:\n%s", want, sql)
		}
	}
	if args[1] != `%50\%\_off%` {
		t.Errorf("search must escape LIKE wildcards, got %v", args[1])
	}
	if args[2] != "kick" || args[6] != "abc" || args[7] != 21 {
		t.Errorf("unexpected args %v", args)
	}
}

func TestBuildHistorySQL_NoFilters(t *testing.T) {
	q, _ := ParseHistoryQuery(testOverlay, getter(nil))
	sql, args := BuildHistorySQL(q)
	if !strings.Contains(sql, "WHERE overlay_id = $1 ORDER BY") || len(args) != 2 {
		t.Fatalf("unexpected %s %v", sql, args)
	}
}
