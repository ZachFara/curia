package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestSessionTickets(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	at0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	add := func(sid string, sec int, raw string) {
		t.Helper()
		if err := s.AppendEvent(ctx, model.Event{Kind: model.UserPromptSubmit, SessionID: sid, At: at0.Add(time.Duration(sec) * time.Second)}, []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	add("a", 0, `{"prompt":"hello"}`)
	add("a", 1, `{"prompt":"Your task is Cairn ticket MIT-635, not MIT-9"}`)
	add("a", 2, `{"prompt":"now MIT-7"}`)
	add("b", 3, `{"prompt":"fix T-12 please"}`)
	add("c", 4, `not json`)
	add("d", -100, `{"prompt":"MIT-1"}`)
	got, err := s.SessionTickets(ctx, at0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["a"] != "MIT-635" || got["b"] != "T-12" {
		t.Errorf("SessionTickets = %v", got)
	}
}
