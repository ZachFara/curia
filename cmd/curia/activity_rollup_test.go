package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

var rollupNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// rollupFixture seeds one session whose events span 11-28, 11-29 (a failing test run twice, a permission
// prompt, an idle notice, an interrupted call, a tool call across midnight) and today.
func rollupFixture(t *testing.T) *store.Store {
	t.Helper()
	st := openTestStore(t, filepath.Join(t.TempDir(), "curia.db"))
	ctx := context.Background()
	err := st.UpdateSessionTx(ctx, "s1", func(tx *store.Tx, s model.Session, _ bool) (model.Session, error) {
		s.ID, s.Repo, s.Branch, s.Model, s.TaskID, s.State = "s1", "/src/web", "feat/x", "opus", "T-1", model.StateEnded
		start := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC) // finished long before the turn end below
		if err := tx.OpenSubagent(ctx, "s1", "a1", "Explore", "d", start); err != nil {
			return s, err
		}
		return s, tx.CloseSubagent(ctx, "s1", "a1", "Explore", model.SubagentStats{}, start.Add(time.Minute))
	})
	if err != nil {
		t.Fatal(err)
	}
	at := func(d, h, m, s int) time.Time { return time.Date(2026, 11, d, h, m, s, 0, time.UTC) }
	add := func(k model.EventKind, when time.Time, raw string) {
		t.Helper()
		if err := st.AppendEvent(ctx, model.Event{Kind: k, SessionID: "s1", At: when}, []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	bash := func(id, cmd string) string {
		return `{"tool_name":"Bash","tool_use_id":"` + id + `","tool_input":{"command":"` + cmd + `"}}`
	}
	add(model.UserPromptSubmit, at(27, 10, 0, 0), `{"prompt":"hi"}`) // the day before: makes 11-28 whole
	add(model.Stop, at(27, 10, 1, 0), `{}`)
	add(model.UserPromptSubmit, at(28, 23, 58, 0), `{"prompt":"go"}`)
	add(model.PreToolUse, at(28, 23, 59, 0), bash("t1", "go test ./..."))
	add(model.PostToolUse, at(29, 0, 1, 0), `{"tool_use_id":"t1"}`) // testing crosses midnight: 60s on each day
	add(model.PreToolUse, at(29, 10, 0, 0), bash("t2", "go test ./pkg"))
	add(model.PostToolUseFailure, at(29, 10, 0, 30), `{"tool_use_id":"t2","reason":"Exit code 1"}`)
	add(model.PreToolUse, at(29, 10, 1, 0), bash("t3", "go test ./pkg"))
	add(model.PostToolUseFailure, at(29, 10, 1, 30), `{"tool_use_id":"t3","reason":"Exit code 1"}`)
	add(model.PreToolUse, at(29, 10, 2, 0), `{"tool_name":"Edit","tool_use_id":"t4"}`)
	add(model.PostToolUse, at(29, 10, 2, 20), `{"tool_use_id":"t4"}`)
	add(model.Notification, at(29, 10, 3, 0), `{"notification_type":"permission_prompt"}`)
	add(model.UserPromptSubmit, at(29, 10, 3, 30), `{"prompt":"ok"}`)
	add(model.Stop, at(29, 10, 5, 0), `{}`)
	add(model.Notification, at(29, 10, 5, 30), `{"notification_type":"idle_prompt"}`)
	add(model.UserPromptSubmit, at(29, 10, 10, 0), `{"prompt":"<task-notification>done"}`) // a system turn, not the owner
	add(model.PreToolUse, at(29, 10, 11, 0), `{"tool_name":"Read","tool_use_id":"t5"}`)
	add(model.PostToolUse, at(29, 10, 11, 10), `{"tool_use_id":"t5","tool_response":{"interrupted":true}}`)
	add(model.SessionEnd, at(29, 10, 12, 0), `{}`)
	add(model.UserPromptSubmit, rollupNow.Add(-3*time.Hour), `{"prompt":"today"}`) // today is never stored
	return st
}

func rollupDay(t *testing.T, st *store.Store, d int) store.DayRollup {
	t.Helper()
	rows, err := st.Rollups(context.Background(), time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, d+1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rollups of 11-%d = %+v, %v; want one row", d, rows, err)
	}
	return rows[0]
}

func rollupAll(t *testing.T, st *store.Store) []store.DayRollup {
	t.Helper()
	rows, err := st.Rollups(context.Background(), time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), rollupNow)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestRollupRunStoresFullDays(t *testing.T) {
	st := rollupFixture(t)
	if err := rollupRun(context.Background(), st, rollupNow, config.Default().Activity); err != nil {
		t.Fatal(err)
	}
	if rows := rollupAll(t, st); len(rows) != 2 {
		t.Fatalf("rollups = %+v; want 11-28 and 11-29 only (11-27 is the oldest day, 12-01 is today)", rows)
	}
	d28 := rollupDay(t, st, 28)
	if d28.Seconds[usage.ClassTesting] != 60 || d28.ToolCalls != 1 || d28.OwnerPrompts != 1 || d28.Repo != "/src/web" || d28.Model != "opus" || d28.TaskID != "T-1" || d28.Kind != "feat" {
		t.Errorf("11-28 = %+v", d28)
	}
	d29 := rollupDay(t, st, 29)
	want := store.DayRollup{
		Day: d29.Day, SessionID: "s1", Repo: "/src/web", Model: "opus", TaskID: "T-1", Kind: "feat",
		Seconds: d29.Seconds, WaitPermission: 30, ToolCalls: 4, FailedCalls: 2, FailingCommands: 1, Interrupts: 1,
		OwnerPrompts: 1, PermissionPrompts: 1, IdlePrompts: 1, SubagentsStarted: 1,
	}
	if !reflect.DeepEqual(d29, want) {
		t.Errorf("11-29 = %+v, want %+v", d29, want)
	}
	// testing: 60s across midnight, then two 30s runs; waiting on me: 30s on the permission prompt; the turn end is idle and not stored.
	for class, secs := range map[string]int{usage.ClassTesting: 120, usage.ClassCoding: 20, usage.ClassReading: 10, usage.ClassWaitingMe: 30} {
		if d29.Seconds[class] != secs {
			t.Errorf("11-29 %s = %ds, want %ds (all: %v)", class, d29.Seconds[class], secs, d29.Seconds)
		}
	}
}

func TestRollupRunIsIdempotent(t *testing.T) {
	st := rollupFixture(t)
	ctx := context.Background()
	if err := rollupRun(ctx, st, rollupNow, config.Default().Activity); err != nil {
		t.Fatal(err)
	}
	first := rollupAll(t, st)
	if err := rollupRun(ctx, st, rollupNow, config.Default().Activity); err != nil {
		t.Fatal(err)
	}
	// Writing the same days again, as a rerun after a crash would, leaves the rows as they are.
	if err := st.UpsertRollups(ctx, first); err != nil {
		t.Fatal(err)
	}
	if again := rollupAll(t, st); !reflect.DeepEqual(first, again) {
		t.Errorf("after a rerun %+v; want %+v", again, first)
	}
}

// A stored day whose events are kept is recomputed with the current rules; a stored day without events stays (MIT-636).
func TestRollupRunRecomputesKeptDaysOnly(t *testing.T) {
	st := rollupFixture(t)
	ctx := context.Background()
	old := []store.DayRollup{
		{Day: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC), SessionID: "s1", Interrupts: 99, Seconds: map[string]int{usage.ClassWaitingMe: 9999}},
		{Day: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), SessionID: "gone", Interrupts: 7},
	}
	if err := st.UpsertRollups(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := rollupRun(ctx, st, rollupNow, config.Default().Activity); err != nil {
		t.Fatal(err)
	}
	if d29 := rollupDay(t, st, 29); d29.Interrupts != 1 || d29.Seconds[usage.ClassWaitingMe] != 30 {
		t.Errorf("11-29 = %+v, want the recomputed interrupts 1 and waiting 30s", d29)
	}
	if d20 := rollupDay(t, st, 20); d20.Interrupts != 7 {
		t.Errorf("11-20 = %+v, a day without events must stay as stored", d20)
	}
}

func TestMCPPruneRollsUpBeforeItPrunes(t *testing.T) {
	st := rollupFixture(t)
	ctx := context.Background()
	later := rollupNow.Add(8 * 24 * time.Hour) // 12-09: every event is older than 7 days
	mcpPrune(ctx, st, later, config.Default().Activity, slog.New(slog.DiscardHandler))
	if left, err := st.ActivityEvents(ctx, time.Time{}, "s1"); err != nil || len(left["s1"]) != 0 {
		t.Fatalf("events left = %d, %v; want none", len(left["s1"]), err)
	}
	if rows, err := st.Rollups(ctx, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), later); err != nil || len(rows) != 3 {
		t.Errorf("rollups after the prune = %+v, %v; want 11-28, 11-29 and 12-01 kept", rows, err)
	}
}
