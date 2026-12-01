package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// planFixture is the tools with the Cairn hooks recorded instead of run.
type planFixture struct {
	*fixture
	cairnKey  string
	cairnTask []PlanTask
	cairnDesc string
	cairnErr  error
	agent     config.Agent
}

func newPlanFixture(t *testing.T) *planFixture {
	t.Helper()
	p := &planFixture{fixture: newFixture(t), agent: config.Default().Agent}
	p.tools = Tools(Deps{
		Store: p.st, Cfg: config.Default(), Now: func() time.Time { return p.now }, Log: slog.New(slog.DiscardHandler),
		Caller: func(context.Context) Caller { return p.caller },
		Agent:  func(string) config.Agent { return p.agent },
		Cairn: func(_ context.Context, key string, ts []PlanTask) error {
			p.cairnKey, p.cairnTask = key, ts
			return p.cairnErr
		},
		CairnDescribe: func(_ context.Context, _, text string) error { p.cairnDesc = text; return p.cairnErr },
	})
	return p
}

func (p *planFixture) markPlan() {
	p.t.Helper()
	if err := p.st.MarkPlanSession(context.Background(), p.caller.SessionID, p.now); err != nil {
		p.t.Fatal(err)
	}
}

func (p *planFixture) linkCairn() {
	p.t.Helper()
	err := p.st.SaveProject(context.Background(), store.Project{Repo: p.caller.Repo, Name: "a", Tracker: "cairn", TrackerKey: "proj", UpdatedAt: p.now})
	if err != nil {
		p.t.Fatal(err)
	}
}

func planArgs(titles ...string) map[string]any {
	var ts []map[string]any
	for _, s := range titles {
		ts = append(ts, map[string]any{"title": s, "body": "Do " + s, "priority": 1})
	}
	return map[string]any{"tasks": ts}
}

func TestPlanToolsRefuseOutsideAPlanSession(t *testing.T) {
	p := newPlanFixture(t)
	p.wantError("file_tasks", planArgs("a"), "not_plan_session")
	p.wantError("save_project_description", map[string]any{"text": "x"}, "not_plan_session")
	p.markPlan()
	p.agent.Plan = false
	p.wantError("file_tasks", planArgs("a"), "switch_off")
	p.wantError("save_project_description", map[string]any{"text": "x"}, "switch_off")
	if n := len(p.filedTasks()); n != 0 {
		t.Errorf("%d tasks stored by refused calls", n)
	}
}

func TestFileTasksCuriaBypassesDailyCap(t *testing.T) {
	p := newPlanFixture(t)
	p.markPlan()
	p.level("backlog", 1) // one a day for file_task
	p.markPlan()
	titles := make([]string, 12)
	for i := range titles {
		titles[i] = fmt.Sprintf("task %d", i+1)
	}
	args := planArgs(titles...)
	needs(args, 2, []int{1, 2})
	m := p.mustCall("file_tasks", args)
	if m["filed"] != float64(12) || m["tracker"] != "curia" {
		t.Fatalf("result = %v", m)
	}
	ts := p.filedTasks()
	if len(ts) != 12 || ts[2].Status != model.TaskBacklog || ts[2].Priority != 1 || len(ts[2].Needs) != 2 || ts[2].Needs[1] != "T-2" {
		t.Errorf("stored %d tasks, third = %+v", len(ts), ts[2])
	}
	p.wantError("file_tasks", planArgs(), "invalid_arguments")
}

func TestFileTasksRefusesBadList(t *testing.T) {
	p := newPlanFixture(t)
	p.markPlan()
	args := planArgs("a", "b")
	needs(args, 0, []int{2}) // a later task
	p.wantError("file_tasks", args, "invalid_arguments")
	many := make([]string, 31)
	for i := range many {
		many[i] = "t"
	}
	p.wantError("file_tasks", planArgs(many...), "invalid_arguments")
	p.wantError("file_tasks", planArgs(""), "invalid_arguments")
	if n := len(p.filedTasks()); n != 0 {
		t.Errorf("%d tasks stored by refused calls", n)
	}
}

func TestFileTasksGoToCairnWhenLinked(t *testing.T) {
	p := newPlanFixture(t)
	p.markPlan()
	p.linkCairn()
	m := p.mustCall("file_tasks", planArgs("one", "two"))
	if m["tracker"] != "cairn" || p.cairnKey != "proj" || len(p.cairnTask) != 2 || p.cairnTask[1].Title != "two" {
		t.Fatalf("result %v, cairn got %q %+v", m, p.cairnKey, p.cairnTask)
	}
	if n := len(p.filedTasks()); n != 0 {
		t.Errorf("%d Curia tasks stored; the import brings them back", n)
	}
	p.cairnErr = errors.New("boom")
	p.wantError("file_tasks", planArgs("three"), "tracker_failed")
}

func TestSaveProjectDescription(t *testing.T) {
	p := newPlanFixture(t)
	p.markPlan()
	p.mustCall("save_project_description", map[string]any{"text": "first"})
	m := p.mustCall("save_project_description", map[string]any{"text": "second"})
	got, _, _ := p.st.GetProject(context.Background(), "/r/a")
	if got.Description != "second" || m["tracker"] != nil || p.cairnDesc != "" {
		t.Errorf("project %+v, result %v, cairn %q", got, m, p.cairnDesc)
	}
	p.linkCairn()
	p.mustCall("save_project_description", map[string]any{"text": "third"})
	if got, _, _ = p.st.GetProject(context.Background(), "/r/a"); got.Description != "third" || got.Tracker != "cairn" || p.cairnDesc != "third" {
		t.Errorf("project %+v, cairn %q", got, p.cairnDesc)
	}
	long := make([]byte, 1501)
	for i := range long {
		long[i] = 'x'
	}
	p.wantError("save_project_description", map[string]any{"text": string(long)}, "invalid_arguments")
	p.wantError("save_project_description", map[string]any{"text": "  "}, "invalid_arguments")
}

// needs sets the needs of task i of args built by planArgs.
func needs(args map[string]any, i int, n []int) {
	if ts, ok := args["tasks"].([]map[string]any); ok {
		ts[i]["needs"] = n
	}
}
