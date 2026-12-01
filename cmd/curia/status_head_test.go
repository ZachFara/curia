package main

import (
	"context"
	"errors"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func TestHeadLine(t *testing.T) {
	if got := headLine(headInfo{}); got != "" {
		t.Errorf("nothing to say: %q", got)
	}
	got := headLine(headInfo{Decisions: 2, Reviews: 1, SpendToday: 3, Burn: 1})
	want := "needs 3 | review 1 | decisions 2 | spend today $3.00 | burn $1.00/h"
	if got != want {
		t.Errorf("headLine = %q, want %q", got, want)
	}
}

// The tmux UI's Today source reads the web page's data and dismisses nothing when the guard refuses.
func TestUITodaySource(t *testing.T) {
	st, _ := pushStore(t)
	ctx := context.Background()
	if err := st.UpsertSession(ctx, model.Session{ID: "s1", State: model.StateWorking, UpdatedAt: clock(), StartedAt: clock()}); err != nil {
		t.Fatal(err)
	}
	d, err := uiTodaySource{st: st}.Today(ctx)
	if err != nil || len(d.Running) != 1 || d.Running[0].ID != "s1" {
		t.Fatalf("Today = %+v, %v", d, err)
	}
	refused := errors.New("user only")
	if err := (uiTodaySource{st: st, refused: refused}).Dismiss(ctx, "away"); !errors.Is(err, refused) {
		t.Errorf("Dismiss under the guard = %v", err)
	}
	if err := (uiTodaySource{st: st}).Dismiss(ctx, "away"); err != nil {
		t.Errorf("Dismiss with no card = %v", err)
	}
}
