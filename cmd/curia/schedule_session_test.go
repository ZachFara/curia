package main

import (
	"slices"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// MIT-555: a schedule made from the Code composer names one session and reaches only it.
func TestScheduleSessionTargetFiresForThatSessionOnly(t *testing.T) {
	e, _, _ := schedFixture(t, readSession("a", model.StateIdle, "%1"), readSession("b", model.StateIdle, "%2"))
	schedAdd(t, e.st, func(sc *store.Schedule) { sc.Target = "session:b" })
	e.tickAt(t)
	if got := schedTargets(schedMessages(t, e.st)); !slices.Equal(got, []string{"b"}) {
		t.Errorf("delivered to %v, want [b]", got)
	}
}
