package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// rollupBackfillTranscript has 10 weighted tokens on 11-20, 30 on 11-21 and 5 today.
const rollupBackfillTranscript = `{"type":"user","timestamp":"2026-11-20T10:00:00Z","message":{"content":"go"}}
{"type":"assistant","timestamp":"2026-11-20T10:00:30Z","message":{"id":"m1","model":"x","usage":{"input_tokens":4,"output_tokens":6},"content":[{"type":"tool_use","name":"Bash"}]}}
{"type":"assistant","timestamp":"2026-11-21T10:00:30Z","message":{"id":"m2","model":"x","usage":{"input_tokens":10,"output_tokens":20},"content":[]}}
{"type":"assistant","timestamp":"2026-12-01T10:00:30Z","message":{"id":"m3","model":"x","usage":{"input_tokens":5},"content":[]}}
`

func TestRollupBackfillSharesCostAndIsIdempotent(t *testing.T) {
	st := openTestStore(t, filepath.Join(t.TempDir(), "curia.db"))
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "s1.jsonl")
	if err := os.WriteFile(path, []byte(rollupBackfillTranscript), 0o600); err != nil {
		t.Fatal(err)
	}
	err := st.UpdateSessionTx(ctx, "s1", func(_ *store.Tx, s model.Session, _ bool) (model.Session, error) {
		s.ID, s.Repo, s.Branch, s.State, s.TranscriptPath, s.CostUSD, s.CostKnown = "s1", "/src/web", "feat/x", model.StateEnded, path, 0, false
		return s, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	usd := 8.0 // cost columns are written only by Ingest
	if _, err = st.Ingest(ctx, store.Reading{SessionID: "s1", CostUSD: &usd}, rollupNow); err != nil {
		t.Fatal(err)
	}
	d20 := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	// 11-20 is already measured at $2: the other $6 of the session goes to the one day without cost (today is never backfilled).
	if err = st.UpsertRollups(ctx, []store.DayRollup{{Day: d20, SessionID: "s1", ToolCalls: 7, CostUSD: 2}}); err != nil {
		t.Fatal(err)
	}
	first, err := rollupBackfill(ctx, st, rollupNow, config.Activity{TaskTypes: []string{"feat"}})
	if err != nil || first != 1 {
		t.Fatalf("first run wrote %d, %v; want 1 (11-21)", first, err)
	}
	if again, err2 := rollupBackfill(ctx, st, rollupNow, config.Activity{TaskTypes: []string{"feat"}}); err2 != nil || again != 0 {
		t.Errorf("second run wrote %d, %v; want 0", again, err2)
	}
	got, err := st.Rollups(ctx, d20, rollupNow)
	if err != nil || len(got) != 2 {
		t.Fatalf("Rollups = %+v, %v; want 2 rows", got, err)
	}
	if a, b := got[0], got[1]; [2]float64{a.CostUSD, b.CostUSD} != [2]float64{2, 6} || a.ToolCalls != 7 || b.Seconds["other"] != 1800 || b.Kind != "feat" {
		t.Errorf("rows = %+v", got)
	}
}

func TestRollupCostIsTheRisePerDay(t *testing.T) {
	st := rollupFixture(t) // session s1
	ctx := context.Background()
	for _, r := range []struct {
		day, hour int
		usd       float64
	}{{28, 22, 1}, {29, 2, 4}, {29, 3, 5}} {
		usd := r.usd
		at := time.Date(2026, 11, r.day, r.hour, 0, 0, 0, time.UTC)
		if _, err := st.Ingest(ctx, store.Reading{SessionID: "s1", At: at, CostUSD: &usd}, at); err != nil {
			t.Fatal(err)
		}
	}
	from, to := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	got, err := rollupCost(ctx, st, rollupNow, from, to)
	if err != nil || got[store.RollupKey(from, "s1")] != 1 || got[store.RollupKey(to.Add(-oneDay), "s1")] != 4 {
		t.Errorf("rollupCost = %v, %v; want 1 on 11-28 and 4 on 11-29", got, err)
	}
}

func TestCostWithRollupsTakesFinishedDaysFromTheRollup(t *testing.T) {
	st := openTestStore(t, filepath.Join(t.TempDir(), "curia.db"))
	ctx := context.Background()
	d := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	if err := st.UpsertRollups(ctx, []store.DayRollup{{Day: d, SessionID: "a", CostUSD: 3}, {Day: d, SessionID: "b"}}); err != nil {
		t.Fatal(err)
	}
	rises := []model.CostSample{
		{At: d.Add(23 * time.Hour), SessionID: "a", CostUSD: 50}, // a's whole total piled on its last day: replaced
		{At: d.Add(23 * time.Hour), SessionID: "b", CostUSD: 2},  // b has no rolled-up cost: kept
		{At: rollupNow, SessionID: "a", CostUSD: 1},              // today: kept
	}
	got, err := costWithRollups(ctx, st, rises, d.AddDate(0, 0, -1), rollupNow)
	if err != nil || len(got) != 3 || got[0].SessionID != "a" || got[0].CostUSD != 3 || got[0].At != d.Add(12*time.Hour) || got[1].CostUSD != 2 || got[2].CostUSD != 1 {
		t.Errorf("costWithRollups = %+v, %v", got, err)
	}
}
