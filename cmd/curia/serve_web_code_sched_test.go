package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

func codeSchedules(t *testing.T, f *servewebFix) []store.Schedule {
	t.Helper()
	list, err := f.st.ListSchedules(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// MIT-555: a quick pick or a date-time schedules the text for this one session; it shows above the composer and can be canceled.
func TestCodeScheduleCreatesShowsAndCancels(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	f.post("/code/schedule", cookie, csrf, url.Values{"session": {"s1"}, "text": {"rebase please"}, "when": {"+30m"}})
	list := codeSchedules(t, f)
	if len(list) != 1 || list[0].Target != "session:s1" || list[0].Kind != "at" || list[0].CreatedVia != "web" || list[0].Text != "rebase please" {
		t.Fatalf("schedules = %+v", list)
	}
	if d := list[0].NextRun.Sub(f.web.Now()); d < 29*time.Minute || d > 31*time.Minute {
		t.Errorf("fires in %s, want 30m", d)
	}
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{"rebase please", `Scheduled · <b class="fig">` + list[0].NextRun.Local().Format("15:04"), `action="/code/schedule-cancel"`, `formaction="/code/schedule"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	f.post("/code/schedule-cancel", cookie, csrf, url.Values{"session": {"s1"}, "id": {list[0].ID}})
	if got := codeSchedules(t, f)[0].Status; got != "canceled" {
		t.Errorf("status after cancel = %s", got)
	}
	if strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, "Scheduled · ") {
		t.Error("a canceled schedule is still shown")
	}
}

func TestCodeScheduleDateTimeAndEdit(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	at := f.web.Now().Local().Add(3 * time.Hour).Format("2006-01-02T15:04")
	f.post("/code/schedule", cookie, csrf, url.Values{"session": {"s1"}, "text": {"one"}, "at": {at}})
	first := codeSchedules(t, f)[0]
	if first.NextRun.Local().Format("2006-01-02T15:04") != at {
		t.Errorf("fires %s, want %s", first.NextRun.Local(), at)
	}
	// Edit: the new one names the old one, which is canceled with it.
	f.post("/code/schedule", cookie, csrf, url.Values{"session": {"s1"}, "text": {"two"}, "when": {"tomorrow"}, "replace": {first.ID}})
	list := codeSchedules(t, f)
	if len(list) != 2 || list[1].Status != "canceled" || list[0].Status != "active" || list[0].Text != "two" || list[0].NextRun.Local().Hour() != 9 {
		t.Fatalf("schedules = %+v", list)
	}
}

func TestCodeScheduleRefusals(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	for name, form := range map[string]url.Values{
		"no time":    {"text": {"x"}},
		"past":       {"text": {"x"}, "at": {"2001-01-01T10:00"}},
		"empty":      {"text": {" "}, "when": {"+1h"}},
		"no reset":   {"text": {"x"}, "when": {"reset"}},
		"bad pick":   {"text": {"x"}, "when": {"+9999h"}},
		"slash text": {"text": {"/compact"}, "when": {"+1h"}},
	} {
		form.Set("session", "s1")
		f.post("/code/schedule", cookie, csrf, form)
		if n := len(codeSchedules(t, f)); n != 0 {
			t.Fatalf("%s: %d schedules created", name, n)
		}
	}
	// Another target's schedule is not this page's to cancel.
	sc, err := f.st.CreateSchedule(context.Background(), store.Schedule{Text: "x", Kind: "at", Target: "all", NextRun: f.web.Now().Add(time.Hour), CreatedAt: f.web.Now()}, 50)
	if err != nil {
		t.Fatal(err)
	}
	f.post("/code/schedule-cancel", cookie, csrf, url.Values{"session": {"s1"}, "id": {sc.ID}})
	if got := codeSchedules(t, f)[0].Status; got != "active" {
		t.Errorf("a schedule for all was canceled from a session page: %s", got)
	}
}

func TestCodeScheduleResetPick(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	if strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, `value="reset"`) {
		t.Error("a reset quick pick although no reset is known")
	}
	now := f.web.Now()
	if _, err := f.st.Ingest(context.Background(), store.Reading{SessionID: "s1", At: now, Limits: []model.UsageSample{{Window: model.WindowFiveHour, UsedPct: 90, ResetsAt: now.Add(2 * time.Hour)}}}, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, `value="reset"`) {
		t.Error("no reset quick pick although the reset is known")
	}
	f.post("/code/schedule", cookie, csrf, url.Values{"session": {"s1"}, "text": {"go on"}, "when": {"reset"}})
	if list := codeSchedules(t, f); len(list) != 1 || list[0].Kind != "on_reset" {
		t.Fatalf("schedules = %+v", list)
	}
}
