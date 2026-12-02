package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestChartQuality(t *testing.T) {
	rows := []qSession{
		{ID: "s1", Label: "api T-1", Grade: "XL", Why: []string{"cost: $52.10 (over $40.00)"}, Cost: 52.1, Active: 5 * time.Hour, Prompts: 3},
		{ID: "s2", Label: "api T-2", Grade: "XS"},
	}
	h := qualityHealthOf(rows)
	if len(h.Dots) != 2 || len(h.Bad) != 1 || h.Bad[0].Href != "/code/s1" {
		t.Fatalf("health = %+v", h)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var ds []model.Decision
	for _, k := range []string{"b", "b", "b", "a"} {
		ds = append(ds, model.Decision{ID: "d" + k, Tags: []string{"naming"}, Recommendation: "a", AnswerKey: k, Status: model.StatusAnswered, AnsweredAt: now.Add(-time.Hour)})
	}
	ts := tasteOf(ds, now)
	if len(ts.Topics) != 1 || ts.Topics[0].Over != 3 || !ts.Topics[0].Hint {
		t.Fatalf("taste = %+v", ts.Topics)
	}
	if tot, again := reworkOf(map[string]int{"a": 10, "b": 5}, map[string]int{"a": 4, "c": 9}); tot != 15 || again != 4 {
		t.Errorf("rework = %d %d", tot, again)
	}
	var buf bytes.Buffer
	v := qualityView{Health: h, Taste: ts}
	if err := webScreens.byName("charts").tmpl().ExecuteTemplate(&buf, "tab-quality", chartTabView{Data: v}); err != nil || !strings.Contains(buf.String(), "Write this down as a rule") || !strings.Contains(buf.String(), `href="/code/s1"`) {
		t.Errorf("render: %v %s", err, buf.String())
	}
}
