package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

func attentionFixture() attentionInput {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	f := chartFilter{Window: 30 * 24 * time.Hour, Since: now.Add(-30 * 24 * time.Hour), Now: now}
	s := model.Session{ID: "sess-1234-abcd", Repo: "/r/api", Branch: "feat/x"}
	// A 90-minute wait from 09:30 to 11:00 today: 30 min in hour 9, 60 in hour 10.
	at := usage.ActivityTime{Spans: []usage.Span{{
		Class: usage.ClassWaitingMe, Why: usage.WaitReview,
		Start: now.Add(-150 * time.Minute), End: now.Add(-60 * time.Minute),
	}, { // a finished turn waiting: neither heat nor an ask (MIT-636)
		Class: usage.ClassIdle, Why: usage.WaitTurn, Start: now.Add(-40 * time.Minute), End: now.Add(-20 * time.Minute),
	}}}
	in := attentionInput{
		F: f, Items: []activityItem{{s: s, t: at}}, Sessions: map[string]model.Session{s.ID: s},
		Rollups: []store.DayRollup{{Day: now.AddDate(0, 0, -20), Repo: "/r/api", Seconds: map[string]int{usage.ClassWaitingMe: 1800}, Interrupts: 4}},
		Decs: []model.Decision{
			{ID: "D-1", Mode: model.ModeBlocking, Question: "Which db?", SessionID: s.ID, CreatedAt: now.Add(-3 * time.Hour), AnsweredAt: now.Add(-3*time.Hour + 10*time.Minute)},
			{ID: "D-2", Mode: model.ModeAssume, SessionID: s.ID, CreatedAt: now.Add(-3 * time.Hour), AnsweredAt: now.Add(-2 * time.Hour)},
		},
		Perms: []store.AppPermWait{
			{ID: "1", SessionID: s.ID, Tool: "Bash", Status: "allow", Asked: now.Add(-time.Hour), Answered: now.Add(-time.Hour + 30*time.Second)},
			{ID: "2", SessionID: s.ID, Tool: "Bash", Status: "allow", Asked: now.Add(-time.Hour), Answered: now.Add(-time.Hour + time.Second)},
		}, // answered by rule
	}
	return in
}

func TestChartAttentionData(t *testing.T) {
	in := attentionFixture()
	v := attentionData(in)
	last := v.Heat.Rows[len(v.Heat.Rows)-1]
	if last.Total != "1h 30m" || last.Cells[9].Level == 0 || last.Cells[10].Level != 4 || !strings.Contains(last.Cells[10].Title, "1h 00m") {
		t.Errorf("today = %+v %+v", last.Total, last.Cells[10])
	}
	if !strings.Contains(v.Heat.Finding, "10:00 and 11:00") {
		t.Errorf("finding = %q", v.Heat.Finding)
	}
	if old := v.Heat.Rows[len(v.Heat.Rows)-21]; !old.Coarse || old.Total != "30 min" {
		t.Errorf("old day = %+v", old)
	}
	// 3 real asks: the decision, the app permission and the review wait. The turn end and the 1 s auto-answer are left out.
	if n := len(v.Resp.Dots); n != 3 || !strings.Contains(v.Resp.Finding, "over 3 asks") {
		t.Errorf("dots = %d, finding %q", n, v.Resp.Finding)
	}
	if len(v.Interr) != 1 || v.Interr[0].Value != "4" || !strings.HasPrefix(v.Interr[0].Href, "/timeline?") {
		t.Errorf("interrupts = %+v", v.Interr)
	}
}

// The owner's interrupts of a live session are its mid-turn messages and Esc stops, not its failed calls (MIT-636).
func TestChartAttentionCountsOwnerInterrupts(t *testing.T) {
	in := attentionFixture()
	in.Rollups = nil
	s := in.Items[0].s
	in.Evs = map[string][]usage.ActivityEvent{s.ID: {
		{Kind: model.UserPromptSubmit, At: in.F.Now.Add(-4 * time.Hour)},
		{Kind: model.UserPromptSubmit, At: in.F.Now.Add(-3 * time.Hour)},                                                     // typed mid-turn
		{Kind: model.UserPromptSubmit, At: in.F.Now.Add(-170 * time.Minute), Prompt: "<system-reminder>x</system-reminder>"}, // a system turn is not the owner
		{Kind: model.PostToolUseFailure, At: in.F.Now.Add(-2 * time.Hour), Note: "exit 1"},
	}}
	if got := attentionInterrupts(in); len(got) != 1 || got[0].Value != "1" {
		t.Errorf("interrupts = %+v, want one mid-turn message and no failed call", got)
	}
}

func TestChartAttentionRenders(t *testing.T) {
	in := attentionFixture()
	f := in.F
	var buf bytes.Buffer
	err := webScreens.byName("charts").tmpl().ExecuteTemplate(&buf, "tab-attention", chartTabView{Data: attentionData(in), F: f})
	if err != nil || !strings.Contains(buf.String(), `href="/decisions/D-1"`) || !strings.Contains(buf.String(), "Which db?") {
		t.Errorf("render: %v %s", err, buf.String())
	}
	buf.Reset()
	if err := webScreens.byName("charts").tmpl().ExecuteTemplate(&buf, "tab-attention", chartTabView{Data: attentionData(attentionInput{F: f}), F: f}); err != nil || !strings.Contains(buf.String(), "No interruptions") {
		t.Errorf("empty render: %v", err)
	}
}
