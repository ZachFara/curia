package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/ui"
)

func TestPlanStartOpensTheAgentWithTheFirstPrompt(t *testing.T) {
	z, repo := talkFix(t, `{}`)
	src := planSource{st: z.st, tm: z.tm, now: time.Now}
	line, err := src.Start(context.Background(), ui.PlanForm{Name: "Atlas", Folder: repo, Idea: "a map of everything", Key: "ATL"})
	if err != nil || !strings.Contains(line, "started a planning agent") {
		t.Fatalf("Start = %q, %v", line, err)
	}
	ms := z.messages()
	want := "Use the curia-plan skill. Project: Atlas. Idea: a map of everything. Cairn project: ATL."
	if len(ms) != 1 || ms[0].Text != want || ms[0].Kind != model.KindSession {
		t.Fatalf("messages = %+v, want one session message %q", ms, want)
	}
	if !strings.Contains(strings.Join(z.tm.Calls, "\n"), "NewWindow") {
		t.Errorf("no window was opened: %q", z.tm.Calls)
	}
	_, plans, err := src.List(context.Background())
	if err != nil || len(plans) != 1 || plans[0].Name != "Atlas" || plans[0].Repo != repo {
		t.Errorf("List = %+v, %v", plans, err)
	}
}

func TestPlanStartRefusesWhatTheFormRefuses(t *testing.T) {
	z, repo := talkFix(t, `{}`)
	src := planSource{st: z.st, tm: z.tm, now: time.Now}
	for _, f := range []ui.PlanForm{{Name: "A", Folder: "/no/such/dir", Idea: "x"}, {Name: "", Folder: repo, Idea: "x"}} {
		if _, err := src.Start(context.Background(), f); err == nil {
			t.Errorf("Start(%+v) was accepted", f)
		}
	}
	if len(z.messages()) != 0 {
		t.Errorf("a refused form stored a message")
	}
}

func TestChartsSourceReadsEveryTab(t *testing.T) {
	z := zoomNew(t, true, "x")
	src := chartsSource(z.st, time.Now)
	d, err := src(context.Background(), 0, 24*time.Hour)
	if err != nil || len(d.Rows) != stackDays || d.Legend[len(d.Legend)-1] != "Other" {
		t.Errorf("per day: %d rows, legend %v, %v", len(d.Rows), d.Legend, err)
	}
	for tab := 1; tab <= 3; tab++ {
		if _, err := src(context.Background(), tab, 24*time.Hour); err != nil {
			t.Errorf("tab %d: %v", tab, err)
		}
	}
	if _, err := src(context.Background(), 4, time.Hour); err == nil {
		t.Errorf("tab 4 was accepted")
	}
}
