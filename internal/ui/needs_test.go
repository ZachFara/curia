package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/task"
)

func TestBlockedMarkOnCardAndDetail(t *testing.T) {
	c := task.Card{Task: model.Task{Title: "do it"}, WaitingOn: []string{"T-1", "T-2"}}
	if got := cardTitle(c); got != "[blocked by T-1 T-2] do it" {
		t.Errorf("cardTitle = %q", got)
	}
	if got := cardTitle(task.Card{Task: model.Task{Title: "do it"}}); got != "do it" {
		t.Errorf("unblocked cardTitle = %q", got)
	}
	d := DetailData{Session: model.Session{ID: "s1", State: model.StateIdle, TaskID: "T-3"}, WaitingOn: []string{"T-1"}}
	if out := RenderDetail(d, DetailDiff{}, time.Now); !strings.Contains(out, "blocked by T-1") {
		t.Errorf("detail lacks the blocker:\n%s", out)
	}
}
