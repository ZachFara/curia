package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

func modelsFixture() (modelsView, chartFilter) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	f := chartFilter{Window: 7 * 24 * time.Hour, Since: now.Add(-7 * 24 * time.Hour), Now: now}
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	sess := func(id, mdl, task, branch string, cost float64) model.Session {
		return model.Session{ID: id, Model: mdl, TaskID: task, Branch: branch, CostUSD: cost, StartedAt: ago(30), UpdatedAt: ago(29)}
	}
	pre := func(tool, cmd string) usage.ActivityEvent {
		return usage.ActivityEvent{Kind: model.PreToolUse, At: ago(29), Tool: tool, Command: cmd}
	}
	in := modelsIn{
		F:        f,
		Sessions: []model.Session{sess("a", "claude-opus-5-5", "t1", "feat/x", 4), sess("b", "claude-sonnet-5-5", "t2", "fix/y", 1), sess("c", "claude-sonnet-5-5", "", "main", 1)},
		Done:     map[string]bool{"t1": true, "t2": true},
		Reviews:  []modelsReview{{ago(20), "a", "claude-opus-5-5", true}, {ago(10), "a", "claude-opus-5-5", false}},
		Spans:    map[string][]usage.Span{"a": {{Start: ago(40), End: ago(39), Class: usage.ClassWaitingMe}, {Start: ago(39), End: ago(38), Class: "coding"}}},
		Events:   map[string][]usage.ActivityEvent{"a": {pre("Bash", "taskapp list"), pre("mcp__curia__request_decision", "")}, "b": {pre("Bash", "ls")}},
		Effort:   map[string]string{"a": "high", "b": "high"},
		Uses:     []store.SkillUse{{Session: "a", Tool: "Skill", Name: "x:cairn"}, {Session: "b", Tool: "Edit", Name: "/r/a.css"}},
		Revs:     []store.ConfigRevision{{N: 3, At: ago(48), Key: "k", Old: "1", New: "2"}},
	}
	return modelsViewOf(in, []string{"feat", "fix"}), f
}

func TestChartModelsTab(t *testing.T) {
	v, f := modelsFixture()
	if len(v.Heads) != 2 || v.Rows[0].Cells[0].Text != "$4.00" && v.Rows[0].Cells[1].Text != "$4.00" {
		t.Errorf("scorecard = %+v", v.Rows[0])
	}
	if len(v.Effort) != 2 { // "high" and "not recorded"; no row for an effort with no session
		t.Errorf("effort = %+v", v.Effort)
	}
	if len(v.Kinds.Cols) != 8 || len(v.Kinds.Legend) == 0 {
		t.Errorf("kinds = %+v", v.Kinds)
	}
	var buf bytes.Buffer
	if err := webScreens.byName("charts").tmpl().ExecuteTemplate(&buf, "tab-models", chartTabView{Data: v, F: f}); err != nil || !bytes.Contains(buf.Bytes(), []byte("Which skills ran?")) {
		t.Errorf("render: %v", err)
	}
}

func TestChartModelsSignalsAndRevs(t *testing.T) {
	v, _ := modelsFixture()
	if s := v.Signals; s[0].Did != 1 || s[0].Missed != 0 || s[1].Missed != 1 || s[2].Did != 1 || s[2].Missed != 1 {
		t.Errorf("signals = %+v", s)
	}
	if len(v.Revs) != 1 || v.Revs[0].Short || v.Revs[0].Before[3].Text != "–" || v.Revs[0].After[3].Text != "50%" {
		t.Errorf("revs = %+v", v.Revs)
	}
}
