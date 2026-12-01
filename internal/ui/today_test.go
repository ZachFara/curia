package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/tmux"
)

type fakeToday struct {
	data      TodayData
	dismissed []string
}

func (f *fakeToday) Today(context.Context) (TodayData, error) { return f.data, nil }
func (f *fakeToday) Dismiss(_ context.Context, id string) error {
	f.dismissed = append(f.dismissed, id)
	f.data.Card = nil
	return nil
}

func todayFixture() *fakeToday {
	return &fakeToday{data: TodayData{
		Running:    []model.Session{{ID: "S1", Pane: "%3", State: model.StateWorking}},
		InProgress: []task.Card{{Task: model.Task{ID: "T-1", Title: "build it"}, Sessions: []model.Session{{ID: "S2", Pane: "%5"}}}},
		UpNext:     []task.Card{{Task: model.Task{ID: "T-2", Title: "next one"}}},
		Done:       []task.Card{{Task: model.Task{ID: "T-3", Title: "shipped"}}},
		Card:       &TodayCard{ID: "away", Text: "You were away 2h."},
	}}
}

// run feeds the command's message back until the chain ends.
func todayStep(t *testing.T, m tea.Model, msg tea.Msg) (tea.Model, tea.Cmd) {
	t.Helper()
	m, cmd := m.Update(msg)
	for cmd != nil {
		out := cmd()
		if _, quit := out.(tea.QuitMsg); quit {
			return m, cmd
		}
		if _, closed := out.(TodayClosedMsg); closed {
			return m, cmd
		}
		m, cmd = m.Update(out)
	}
	return m, nil
}

func newToday(t *testing.T, src TodaySource, tm tmux.Client) tea.Model {
	t.Helper()
	var m tea.Model = NewToday(src, tm, func() time.Time { return testNow })
	m, _ = todayStep(t, m, m.Init()())
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	return m
}

func TestTodayShowsSectionsAndCard(t *testing.T) {
	view := newToday(t, todayFixture(), &tmux.Fake{}).View()
	for _, want := range []string{"You were away 2h.", "Running now 1", "S1", "In progress 1", "build it", "Up next 1", "Done since yesterday 1", "shipped"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
}

func TestTodayKeysAct(t *testing.T) {
	src, fake := todayFixture(), &tmux.Fake{Panes: []tmux.Pane{{ID: "%3"}, {ID: "%5"}}}
	m := newToday(t, src, fake)
	// Enter on the running session jumps to its pane.
	if _, cmd := todayStep(t, m, key("enter")); cmd == nil || len(calls(fake, "SwitchTo")) != 1 {
		t.Fatalf("enter did not jump: %v", fake.Calls)
	}
	// j moves to the task card; its first session's pane is used.
	m, _ = todayStep(t, m, key("j"))
	if !strings.Contains(m.View(), "> T-1") {
		t.Fatalf("j did not select the task:\n%s", m.View())
	}
	// A card with no session says so and jumps nowhere.
	m, _ = todayStep(t, m, key("j"))
	m, _ = todayStep(t, m, key("enter"))
	if !strings.Contains(m.View(), "jump failed") {
		t.Errorf("no notice for a row without a pane:\n%s", m.View())
	}
	// d dismisses the card and re-reads.
	m, _ = todayStep(t, m, key("d"))
	if len(src.dismissed) != 1 || strings.Contains(m.View(), "away") {
		t.Errorf("d: dismissed %v, view:\n%s", src.dismissed, m.View())
	}
	if _, cmd := m.Update(key("q")); cmd == nil || cmd() != (TodayClosedMsg{}) {
		t.Error("q did not close")
	}
}

func TestDashboardOpensToday(t *testing.T) {
	m0, _, _ := newTest(t, ModePopup, threeSessions()...)
	m := detailAsModel(t, m0).WithToday(func() tea.Model {
		return NewToday(todayFixture(), &tmux.Fake{}, func() time.Time { return testNow })
	})
	tm, _ := m.Update(key("y"))
	if detailAsModel(t, tm).child == nil {
		t.Fatal("y did not open Today")
	}
}

func TestHeadShowsInStatusLine(t *testing.T) {
	m0, _, src := newTest(t, ModePopup, threeSessions()...)
	src.budget = Budget{Head: "needs 2 | review 1 | decisions 1 | spend today $3.00 | burn $1.00/h"}
	m, _ := m0.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	m = refresh(t, m)
	if v := m.View(); !strings.Contains(v, "needs 2 | review 1") {
		t.Errorf("head badges missing:\n%s", v)
	}
}

func TestDetailAnswerAndAssignKeys(t *testing.T) {
	d := NewDetail(&fakeDetail{}, "a", func() time.Time { return testNow })
	if _, cmd := d.Update(key("a")); cmd == nil || cmd() != (DetailJumpMsg{Answer: "a"}) {
		t.Error("a did not ask to answer session a")
	}
	if _, cmd := d.Update(key("A")); cmd == nil || cmd() != (DetailJumpMsg{Assign: true}) {
		t.Error("A did not ask to assign a task")
	}
}

func TestDetailAnswerOpensDecide(t *testing.T) {
	var asked string
	m0, _ := newDecTest(t, ModePopup, decCounts(), func(id string) tea.Model {
		asked = id
		return NewDetail(&fakeDetail{}, id, func() time.Time { return testNow })
	})
	m, id := detailAsModel(t, m0), "S1"
	next, _ := m.updateChild(DetailJumpMsg{Answer: id})
	if asked != id || detailAsModel(t, next).child == nil {
		t.Errorf("a did not open decide for %q (asked %q)", id, asked)
	}
	next, _ = m.updateChild(DetailJumpMsg{Answer: "nobody"})
	if detailAsModel(t, next).child != nil || detailAsModel(t, next).notice != "no open decisions" {
		t.Errorf("a on a session with no ticket: notice %q", detailAsModel(t, next).notice)
	}
}
