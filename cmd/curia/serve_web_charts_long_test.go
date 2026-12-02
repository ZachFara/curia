package main

import (
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/usage"
)

func TestLongRunnersAreAboveTheNinetyFifthPercentile(t *testing.T) {
	var items []activityItem
	for i := range 20 {
		items = append(items, activityItem{s: model.Session{ID: string(rune('a' + i))}, agent: time.Duration(i+1) * time.Minute})
	}
	items[19].agent = 26 * time.Hour // the overnight run
	got := longRunnersOf(items)
	if len(got) != 1 || !got["t"] {
		t.Errorf("long-runners = %v, want only t", got)
	}
	f := chartFilter{Long: got}
	if f.sessionWanted(model.Session{ID: "t"}) || !f.sessionWanted(model.Session{ID: "a"}) {
		t.Error("sessionWanted must drop the long-runner and keep the rest")
	}
}

func TestOverviewTurnAgeIsSinceTheLastOwnerPrompt(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	live := []model.Session{{ID: "s", State: model.StateWorking, StartedAt: now.Add(-25 * time.Hour)}}
	evs := map[string][]usage.ActivityEvent{"s": {
		{Kind: model.UserPromptSubmit, At: now.Add(-3 * time.Hour)},
		{Kind: model.UserPromptSubmit, At: now.Add(-17 * time.Minute), Prompt: "go"},
		{Kind: model.UserPromptSubmit, At: now.Add(-time.Minute), Prompt: "<task-notification>"},
	}}
	if got := overviewTurnAge(live, evs, now); got != 17*time.Minute {
		t.Errorf("turn age = %v, want 17m", got)
	}
}
