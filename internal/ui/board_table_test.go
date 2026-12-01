package ui_test

import (
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/tmux"
)

// v shows the board as one row per task with its agent count, and again as columns.
func TestBoardTableMode(t *testing.T) {
	src := &fakeBoardSource{cards: []task.Card{card(1, model.TaskReady, ""), card(2, model.TaskRunning, "%3")}}
	m := newBoard(t, src, &tmux.Fake{}, 140, false)
	first := func() string { return strings.SplitN(m.View(), "\n", 2)[0] }
	if !strings.Contains(first(), "READY") || !strings.Contains(first(), "RUNNING") || strings.Contains(m.View(), "agents") {
		t.Fatalf("wide board is not columns:\n%s", m.View())
	}
	m = bpress(t, m, "v")
	if strings.Contains(first(), "RUNNING") || !strings.Contains(m.View(), "1 agents") {
		t.Errorf("v did not give the table:\n%s", m.View())
	}
	m = bpress(t, m, "v")
	if !strings.Contains(first(), "RUNNING") || strings.Contains(m.View(), "agents") {
		t.Errorf("second v did not give columns back:\n%s", m.View())
	}
}
