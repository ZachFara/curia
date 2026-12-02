package main

import (
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/usage"
)

func TestChartModelsMedianKindsAndSettings(t *testing.T) {
	if median([]float64{1, 100, 3}) != 3 || median([]float64{1, 3}) != 2 || median(nil) != 0 {
		t.Error("median")
	}
	if !modelsDisplayKey("web.palette") || !modelsDisplayKey("editor") || modelsDisplayKey("activity.idle_cap") {
		t.Error("modelsDisplayKey")
	}
	types := []string{"feat", "fix", "docs"}
	in := modelsIn{Titles: map[string]string{"t": "Fix the broken filter"}, Events: map[string][]usage.ActivityEvent{
		"p": {{Kind: model.UserPromptSubmit, Prompt: "<task-notification>"}, {Kind: model.UserPromptSubmit, Prompt: "docs: explain the tabs"}},
	}}
	for _, c := range []struct {
		s    model.Session
		want string
	}{
		{model.Session{ID: "x", Branch: "feat/a"}, "feat"},
		{model.Session{ID: "x", TaskID: "t", Branch: "curia/T-1-x"}, "fix"},
		{model.Session{ID: "p", Branch: "main"}, "docs"},
		{model.Session{ID: "none", Branch: "main"}, "untyped"},
	} {
		if k := modelsKindOf(in, c.s, types); k != c.want {
			t.Errorf("%+v: kind %q, want %q", c.s, k, c.want)
		}
	}
}

func TestChartModelsScorecardNewRows(t *testing.T) {
	v, _ := modelsFixture()
	rows := map[string]modelsRow{}
	for _, r := range v.Rows {
		rows[r.Label] = r
	}
	if r := rows["Owner messages per session (median)"]; len(r.Cells) == 0 || r.Cells[0].Text == "–" && r.Cells[1].Text == "–" {
		t.Errorf("owner row = %+v", r)
	}
	if _, ok := rows["Tool failure rate"]; !ok {
		t.Error("no tool failure row")
	}
}

func TestFlowTurnsSkipSystemPrompts(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 1, 12, m, 0, 0, time.UTC) }
	turns := flowTurnsIn("s", []usage.ActivityEvent{
		{Kind: model.UserPromptSubmit, At: at(0), Prompt: "hi"},
		{Kind: model.UserPromptSubmit, At: at(5), Prompt: "<task-notification>"},
		{Kind: model.Stop, At: at(10)},
		{Kind: model.Stop, At: at(11)},
	})
	if len(turns) != 1 || turns[0].dur != 10*time.Minute {
		t.Errorf("turns = %+v", turns)
	}
}

func TestInsightsOf(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	in := modelsIn{
		F:        chartFilter{Window: 7 * 24 * time.Hour, Since: now.Add(-7 * 24 * time.Hour), Now: now},
		Sessions: []model.Session{{ID: "a", UpdatedAt: now}},
		Events: map[string][]usage.ActivityEvent{"a": {
			{Kind: model.UserPromptSubmit, At: now.Add(-5 * time.Hour)},
			{Kind: model.Stop, At: now.Add(-2 * time.Hour)},
			{Kind: model.PreToolUse, Tool: "Bash", Command: "taskapp list"},
		}},
	}
	ins := insightsOf(in)
	if len(ins) != 2 { // the stuck turn and the missing cairn skill
		t.Errorf("insights = %+v", ins)
	}
}
