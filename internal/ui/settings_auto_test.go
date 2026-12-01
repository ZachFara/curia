package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type autoFake struct {
	*settingsFake
	auto  []AutoSkillRow
	flips []string
}

func (f *autoFake) AutoSkills(context.Context) ([]AutoSkillRow, error) { return f.auto, nil }
func (f *autoFake) SetAutoSkill(_ context.Context, repo, skill string, on bool) (string, error) {
	f.flips = append(f.flips, repo+" "+skill+" "+onOff(on))
	return "flipped", nil
}

func TestSettingsAutoSkillSwitchFlipsAfterConfirmation(t *testing.T) {
	f := &autoFake{settingsFake: &settingsFake{rows: settingsFakeRows()}, auto: []AutoSkillRow{{Repo: "/r/a", Skill: "simplify"}, {Repo: "/r/b", Skill: "simplify", On: true}}}
	d := &settingsDrive{t: t, now: time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)}
	m := NewSettings(f, func() time.Time { return d.now }, "")
	d.m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	d.pump(m.Init())
	v := d.m.View()
	for _, want := range []string{"[agents run a skill before submitting]", "/r/a  simplify  off", "/r/b  simplify  on"} {
		if !strings.Contains(v, want) {
			t.Fatalf("view lacks %q:\n%s", want, v)
		}
	}
	for i := 0; i < 3; i++ { // from the first editable key (index 1) down to the first switch (index 4)
		d.key("j", 2*time.Second)
	}
	d.key("e", 2*time.Second)
	if v := d.m.View(); !strings.Contains(v, "y sets /r/a simplify = on") {
		t.Fatalf("no confirmation:\n%s", v)
	}
	if len(f.flips) != 0 {
		t.Fatalf("flipped before y: %v", f.flips)
	}
	d.key("y", 2*time.Second)
	if len(f.flips) != 1 || f.flips[0] != "/r/a simplify on" {
		t.Errorf("flips = %v", f.flips)
	}
}
