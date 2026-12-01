package review

import (
	"context"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// SkillState says whether a pinned skill ran on the reviewed commit.
type SkillState int

// Skill states.
const (
	SkillNotRun   SkillState = iota // never ran in the review's session
	SkillRanOlder                   // ran, but before the reviewed commit was made
	SkillRan                        // ran after the reviewed commit was made
)

// SkillRun is the evidence for one pinned skill; At and Sha are set for SkillRan.
type SkillRun struct {
	Name  string
	State SkillState
	At    time.Time
	Sha   string // the review's head, shortened
}

// SkillRuns reports, for each pinned skill, whether the review's session ran
// it after commitTime (the commit time of r.Head). The events record no sha,
// so a run counts for this commit only by being later than the commit.
func SkillRuns(ctx context.Context, st *store.Store, r model.Review, commitTime time.Time, names []string) ([]SkillRun, error) {
	out := make([]SkillRun, 0, len(names))
	for _, n := range names {
		at, ok, err := st.LastSkillRun(ctx, r.SessionID, n)
		if err != nil {
			return nil, err
		}
		run := SkillRun{Name: n}
		switch {
		case ok && at.After(commitTime):
			run.State, run.At, run.Sha = SkillRan, at, r.Head[:min(7, len(r.Head))]
		case ok:
			run.State = SkillRanOlder
		}
		out = append(out, run)
	}
	return out, nil
}
