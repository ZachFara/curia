package task

import (
	"slices"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func TestNeedsProblem(t *testing.T) {
	all := map[string][]string{"T-1": nil, "T-2": {"T-1"}, "T-3": {"T-2"}}
	for _, c := range []struct {
		id    string
		needs []string
		want  string // substring; "" is fine
	}{
		{"T-3", []string{"T-1"}, ""},
		{"T-4", []string{"T-3"}, ""},
		{"T-1", []string{"T-1"}, "cannot need itself"},
		{"T-1", []string{"T-9"}, "T-9 does not exist"},
		{"T-1", []string{"T-3"}, "T-1 -> T-3 -> T-2 -> T-1"},
	} {
		got := NeedsProblem(c.id, c.needs, all)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s needs %v: %q, want %q", c.id, c.needs, got, c.want)
		}
	}
}

func TestCardsWaitingOnAndAutoSkip(t *testing.T) {
	tasks := []model.Task{
		{N: 1, ID: "T-1", Status: model.TaskReady},
		{N: 2, ID: "T-2", Status: model.TaskDropped},
		{N: 3, ID: "T-3", Status: model.TaskReady},
		{N: 4, ID: "T-4", Status: model.TaskReady, Needs: []string{"T-1", "T-2", "T-3"}},
	}
	latest := map[string]model.Review{"T-3": {TaskID: "T-3", Status: model.ReviewMerged}}
	var got Card
	for _, c := range Cards(tasks, nil, nil, latest) {
		if c.Task.ID == "T-4" {
			got = c
		}
	}
	if want := []string{"T-1", "T-2"}; !slices.Equal(got.WaitingOn, want) {
		t.Fatalf("WaitingOn = %v, want %v (a dropped need is not done)", got.WaitingOn, want)
	}
	g, c := autoBase()
	c.WaitingOn = got.WaitingOn
	if v := AutoEligible(g, c); v.OK || v.Check != AutoBlocked || !strings.Contains(v.Reason, "T-1") {
		t.Errorf("verdict = %+v", v)
	}
}
