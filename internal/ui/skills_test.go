package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type skillsFake struct {
	sent []string // "skill id,id"
}

func (f *skillsFake) Skills(context.Context) ([]SkillRow, error) {
	return []SkillRow{{Name: "simplify", Desc: "Review changed code", Source: "plugin"}, {Name: "review", Source: "user"}}, nil
}

func (f *skillsFake) Sessions(context.Context) ([]SkillTarget, error) {
	return []SkillTarget{{ID: "s1", Label: "curia@main", State: "idle"}, {ID: "s2", Label: "cairn@x\x1b[31m", State: "working"}}, nil
}

func (f *skillsFake) Send(_ context.Context, skill string, ids []string) ([]string, error) {
	f.sent = append(f.sent, skill+" "+strings.Join(ids, ","))
	return []string{"s1 curia@main: sent", "s2 cairn@x: not sent (ended)"}, nil
}

type skillsDrive struct {
	m   tea.Model
	now time.Time
}

func (d *skillsDrive) pump(cmd tea.Cmd) {
	for cmd != nil {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				d.pump(c)
			}
			return
		}
		d.m, cmd = d.m.Update(msg)
	}
}

func (d *skillsDrive) key(k string) {
	d.now = d.now.Add(2 * time.Second)
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	switch k {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case " ":
		msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
	}
	var cmd tea.Cmd
	d.m, cmd = d.m.Update(msg)
	d.pump(cmd)
}

func skillsStart(f *skillsFake, readOnly string) *skillsDrive {
	d := &skillsDrive{now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	m := NewSkills(f, func() time.Time { return d.now }, readOnly)
	d.m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	d.pump(m.Init())
	return d
}

func TestSkillsPickTickConfirmSend(t *testing.T) {
	f := &skillsFake{}
	d := skillsStart(f, "")
	if v := d.m.View(); !strings.Contains(v, "simplify  plugin  Review changed code") || strings.Contains(v, "\x1b") {
		t.Fatalf("skill list:\n%s", v)
	}
	d.key("enter") // simplify
	d.key(" ")
	d.key("j")
	d.key(" ")
	d.key("enter")
	if v := d.m.View(); !strings.Contains(v, "y types /simplify into 2 sessions") {
		t.Fatalf("no confirmation:\n%s", v)
	}
	if len(f.sent) != 0 {
		t.Fatalf("sent before y: %v", f.sent)
	}
	d.key("y")
	if len(f.sent) != 1 || f.sent[0] != "simplify s1,s2" {
		t.Errorf("sent = %v", f.sent)
	}
	if v := d.m.View(); !strings.Contains(v, "s2 cairn@x: not sent (ended)") {
		t.Errorf("result:\n%s", v)
	}
}

func TestSkillsNeedATickAndReadOnlyAndCancel(t *testing.T) {
	f := &skillsFake{}
	d := skillsStart(f, "")
	d.key("enter")
	d.key("enter")
	if v := d.m.View(); !strings.Contains(v, "space ticks a session first") {
		t.Errorf("no tick:\n%s", v)
	}
	d.key(" ")
	d.key("enter")
	d.key("n") // any other key cancels
	d.key("y")
	if len(f.sent) != 0 {
		t.Errorf("sent after cancel: %v", f.sent)
	}
	d = skillsStart(f, "CLAUDECODE is set")
	d.key("enter")
	d.key(" ")
	d.key("enter")
	d.key("y")
	if v := d.m.View(); len(f.sent) != 0 || !strings.Contains(v, "CLAUDECODE is set") {
		t.Errorf("read-only sent %v:\n%s", f.sent, v)
	}
}

func TestSkillsBurstYDoesNotConfirm(t *testing.T) {
	f := &skillsFake{}
	d := skillsStart(f, "")
	d.key("enter")
	d.key(" ")
	d.key("enter")
	d.now = d.now.Add(10 * time.Millisecond)
	var cmd tea.Cmd
	d.m, cmd = d.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	d.pump(cmd)
	if len(f.sent) != 0 {
		t.Errorf("a y in a burst sent %v", f.sent)
	}
}
