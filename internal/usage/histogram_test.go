package usage

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func f1(v float64) string { return fmt.Sprintf("%.1f", v) }

func TestHistogramBarsScale(t *testing.T) {
	h := Hist{By: "task", Rows: []HistRow{{"T-1", 4}, {"T-22", 1}, {"T-3", 0.01}}}
	got := h.Lines(20, f1)
	want := []string{
		"T-1  ███████████ 4.0",
		"T-22 ███         1.0",
		"T-3  █           0.0",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestHistogramLabelsAreCleaned(t *testing.T) {
	h := Hist{By: "task", Rows: []HistRow{{"\x1b]0;pwned\x07evil\u202e\x1b[31mred", 2}, {"ok", 1}}}
	for _, l := range h.Lines(40, f1) {
		if strings.ContainsAny(l, "\x1b\x07\u202e") {
			t.Errorf("line %q keeps a control or bidi rune", l)
		}
	}
}

func TestHistogramSeriesSplitsSpans(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 30, 0, 0, time.UTC)
	since := now.Add(-2 * time.Hour) // 10:30
	sp := []Span{{time.Date(2026, 11, 28, 10, 45, 0, 0, time.UTC), time.Date(2026, 11, 28, 11, 15, 0, 0, time.UTC), "", false, ""}}
	b, err := SpanSeries(sp, "hour", since, now)
	if err != nil || len(b) != 3 {
		t.Fatalf("buckets = %v, %v", b, err)
	}
	if b[0].Value != 15*60 || b[1].Value != 15*60 || b[2].Value != 0 || !b[0].Start.Equal(time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("buckets = %+v", b)
	}
	if _, err = SpanSeries(sp, "week", since, now); err == nil {
		t.Error("over week accepted")
	}
	if _, err = SpanSeries(sp, "hour", now.AddDate(0, -3, 0), now); err == nil || !strings.Contains(err.Error(), "shorten") {
		t.Errorf("too many buckets: %v", err)
	}
}

func TestCostHistDeltasAndSelection(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	since := now.Add(-3 * time.Hour)
	at := func(h float64) time.Time { return now.Add(-time.Duration(h * float64(time.Hour))) }
	cost := []model.CostSample{
		{N: 1, At: at(5), SessionID: "a", CostUSD: 10}, // before since: baseline only
		{N: 2, At: at(2.5), SessionID: "a", CostUSD: 12},
		{N: 3, At: at(0.5), SessionID: "a", CostUSD: 11}, // a fall counts nothing
		{N: 4, At: at(1.5), SessionID: "b", CostUSD: 3},  // first sample counts from zero
	}
	tasks := map[string]string{"a": "T-1", "b": "T-2"}
	h, err := CostHist(cost, tasks, "task", "", "", "hour", since, now)
	if err != nil || len(h.Rows) != 2 || h.Rows[0] != (HistRow{"T-2", 3}) || h.Rows[1] != (HistRow{"T-1", 2}) {
		t.Fatalf("rows = %+v, %v", h.Rows, err)
	}
	var sum float64
	for _, b := range h.Buckets {
		sum += b.Value
	}
	if len(h.Buckets) != 4 || sum != 5 || h.Buckets[0].Value != 2 {
		t.Errorf("buckets = %+v", h.Buckets)
	}
	h, _ = CostHist(cost, tasks, "session", "T-1", "", "", since, now)
	if len(h.Rows) != 1 || h.Rows[0] != (HistRow{"a", 2}) || h.Buckets != nil {
		t.Errorf("selected = %+v", h)
	}
	if _, err = CostHist(cost, tasks, "repo", "", "", "", since, now); err == nil {
		t.Error("by repo accepted")
	}
}
