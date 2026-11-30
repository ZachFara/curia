package main

import (
	"context"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/task"
)

// cairnStatusNames maps the derived status of a Cairn task to the Cairn status written back (roadmap N1).
var cairnStatusNames = map[model.TaskStatus]string{
	model.TaskRunning: "In Progress", model.TaskReview: "In Review", model.TaskDone: "Done",
}

// cairnWriteStatus is the monitor job that writes a Cairn task's derived status back through the Cairn
// CLI, once per change, only when cairn.write_status is on. The change is claimed with one UPDATE
// before the write, and the claim is released when the write fails, so the next tick tries again.
func (e *monitorEnv) cairnWriteStatus(ctx context.Context) error {
	if !e.cfg.Cairn.WriteStatus || e.cfg.Cairn.CLI == "" {
		return nil
	}
	cards, err := taskCards(ctx, e.st, e.now())
	if err != nil {
		return err
	}
	for _, c := range cards {
		want := cairnStatusNames[c.Status]
		t := c.Task
		if t.Source != model.SourceCairn || want == "" || want == t.CairnStatus || t.CairnStatus == cairnClosedMark || !task.CairnKeyRe.MatchString(t.SourceRef) {
			continue
		}
		if ok, err := e.st.ClaimCairnStatus(ctx, t.ID, t.CairnStatus, want); err != nil || !ok {
			if err != nil {
				return err
			}
			continue
		}
		if _, err := cairnRun(ctx, e.cfg.Cairn.CLI, "issue", "update", t.SourceRef, "--status", want); err != nil {
			e.log.Warn("cairn status write failed", "task", t.ID, "err", err)
			if _, rerr := e.st.ClaimCairnStatus(ctx, t.ID, want, t.CairnStatus); rerr != nil {
				return rerr
			}
		}
	}
	return nil
}
