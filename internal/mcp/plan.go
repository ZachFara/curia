package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/task"
)

// The two plan tools (MIT-507, D-36): a session the Plan tab started files a project's tasks in one go and
// saves its description. Both are guarded by agent.plan and by the plan-session mark in the store.
const (
	saveDescName        = "save_project_description"
	saveDescDescription = "Save the short description of this project (a plan session only): what it is, who it is for and what is in scope, up to 1500 characters. Saving again replaces it."
	saveDescSchema      = `{"type":"object","required":["text"],"properties":{"text":{"type":"string","maxLength":1500}}}`

	fileTasksName        = "file_tasks"
	fileTasksDescription = "File the tasks of a plan in one call (a plan session only): up to 30 of {title, body, priority 1 to 3, needs}. needs lists the 1-based positions of earlier tasks in this list that must finish first. They go to the project's tracker, or become Curia backlog tasks; they do not count against your daily filing cap and you still cannot start them."
	fileTasksSchema      = `{"type":"object","required":["tasks"],"properties":{"tasks":{"type":"array","minItems":1,"maxItems":30,"items":{"type":"object","required":["title"],"properties":{"title":{"type":"string","maxLength":120},"body":{"type":"string","maxLength":49152},"priority":{"type":"integer","minimum":1,"maximum":3},"needs":{"type":"array","maxItems":10,"items":{"type":"integer","minimum":1}}}}}}}`

	maxDescription = 1500 // characters
	maxPlanTasks   = 30
)

// PlanTask is one task of a plan as the tracker hook receives it. Needs are 1-based positions in the list.
type PlanTask struct {
	Title, Body string
	Priority    int
	Needs       []int
}

func (t *tools) saveDescTool() Tool {
	return Tool{Name: saveDescName, Description: saveDescDescription, InputSchema: json.RawMessage(saveDescSchema), Call: t.wrap(saveDescName, t.saveDesc)}
}

func (t *tools) fileTasksTool() Tool {
	return Tool{Name: fileTasksName, Description: fileTasksDescription, InputSchema: json.RawMessage(fileTasksSchema), Call: t.wrap(fileTasksName, t.fileTasks)}
}

// planGuard checks who is calling: a Curia-tracked session in a repository, with agent.plan on for it, that
// the Plan tab started.
func (t *tools) planGuard(ctx context.Context) (Caller, *ToolError) {
	c := t.Caller(ctx)
	if c.SessionID == "" || c.Repo == "" {
		return c, &ToolError{Code: "no_session", Message: "This call is not from a Curia-tracked session in a repository."}
	}
	if !t.agentFor(c.Repo).Allows("plan") {
		return c, switchOff("plan")
	}
	ok, err := t.Store.IsPlanSession(ctx, c.SessionID)
	if err != nil {
		return c, t.internal("plan", err)
	}
	if !ok {
		return c, &ToolError{Code: "not_plan_session", Message: "Only a session started from the Plan tab may use this tool."}
	}
	return c, nil
}

type saveDescResult struct {
	Saved       bool   `json:"saved"`
	Tracker     string `json:"tracker,omitempty"`
	TrackerNote string `json:"tracker_note,omitempty"`
}

// saveDesc is save_project_description: Curia keeps the text; a Cairn-linked project gets a copy.
func (t *tools) saveDesc(ctx context.Context, args json.RawMessage, now time.Time) (any, *ToolError) {
	c, terr := t.planGuard(ctx)
	if terr != nil {
		return nil, terr
	}
	var a struct{ Text string }
	if terr = decodeArgs(args, &a); terr != nil {
		return nil, terr
	}
	if utf8.RuneCountInString(a.Text) > maxDescription {
		return nil, invalidArguments([]Problem{{Field: "text", Problem: "must be at most 1500 characters"}})
	}
	text := sanitize.Block(a.Text, 4*maxDescription)
	if text == "" {
		return nil, invalidArguments([]Problem{{Field: "text", Problem: "is required"}})
	}
	if err := t.Store.SetProjectDescription(ctx, c.Repo, text, now); err != nil {
		return nil, t.internal(saveDescName, err)
	}
	res := saveDescResult{Saved: true}
	p, _, err := t.Store.GetProject(ctx, c.Repo)
	if err != nil {
		return nil, t.internal(saveDescName, err)
	}
	if p.Tracker == "cairn" && p.TrackerKey != "" && t.CairnDescribe != nil {
		res.Tracker = "cairn"
		if err = t.CairnDescribe(ctx, p.TrackerKey, text); err != nil {
			res.TrackerNote = "Curia saved it, but the copy to the Cairn project failed; tell the owner."
			t.Log.Error("mcp: cairn description", "err", err.Error())
		}
	}
	return res, nil
}

type fileTasksResult struct {
	Filed       int      `json:"filed"`
	Tracker     string   `json:"tracker"`
	Tasks       []string `json:"tasks,omitempty"`
	Instruction string   `json:"instruction"`
}

// planTasks decodes, cleans and checks the list; a task may need only earlier ones.
func planTasks(args json.RawMessage) ([]PlanTask, *ToolError) {
	var a struct{ Tasks []PlanTask }
	if terr := decodeArgs(args, &a); terr != nil {
		return nil, terr
	}
	var ps []Problem
	if len(a.Tasks) == 0 || len(a.Tasks) > maxPlanTasks {
		ps = append(ps, Problem{Field: "tasks", Problem: fmt.Sprintf("give 1 to %d tasks", maxPlanTasks)})
	}
	for i, pt := range a.Tasks {
		f := fmt.Sprintf("tasks[%d]", i)
		tk := task.Normalize(model.Task{Title: pt.Title, Body: pt.Body, Repo: "/", Priority: pt.Priority})
		for _, p := range toProblems(task.Validate(tk)) {
			ps = append(ps, Problem{Field: f + "." + p.Field, Problem: p.Problem})
		}
		for _, n := range pt.Needs {
			if n < 1 || n > i {
				ps = append(ps, Problem{Field: f + ".needs", Problem: "may list only the positions of earlier tasks"})
			}
		}
		a.Tasks[i].Title, a.Tasks[i].Body, a.Tasks[i].Priority = tk.Title, tk.Body, tk.Priority
	}
	if len(ps) > 0 {
		return nil, invalidArguments(ps)
	}
	return a.Tasks, nil
}

// fileTasks is file_tasks. Not counted against tasks.agent_filed.max_per_day: only a plan session may call
// it, and the skill has the owner agree to the list first.
func (t *tools) fileTasks(ctx context.Context, args json.RawMessage, now time.Time) (any, *ToolError) {
	c, terr := t.planGuard(ctx)
	if terr != nil {
		return nil, terr
	}
	pts, terr := planTasks(args)
	if terr != nil {
		return nil, terr
	}
	p, _, err := t.Store.GetProject(ctx, c.Repo)
	if err != nil {
		return nil, t.internal(fileTasksName, err)
	}
	if p.Tracker == "cairn" && p.TrackerKey != "" && t.Cairn != nil {
		if err = t.Cairn(ctx, p.TrackerKey, pts); err != nil {
			t.Log.Error("mcp: cairn file tasks", "err", err.Error())
			return nil, &ToolError{Code: "tracker_failed", Message: "Creating the tasks in the Cairn project failed part way or entirely; some may exist there. Tell the owner and do not file them again."}
		}
		return fileTasksResult{Filed: len(pts), Tracker: "cairn", Instruction: "Filed in Cairn; Curia imports them on its next sync. Do not start work on them unless the owner asked you to in chat."}, nil
	}
	ids := make([]string, 0, len(pts))
	for _, pt := range pts {
		tk := model.Task{Title: pt.Title, Body: pt.Body, Repo: c.Repo, Status: model.TaskBacklog, Priority: pt.Priority, CreatedAt: now}
		for _, n := range pt.Needs {
			tk.Needs = append(tk.Needs, ids[n-1])
		}
		stored, err := t.Store.CreateTask(ctx, task.Normalize(tk))
		if err != nil {
			return nil, t.internal(fileTasksName, err)
		}
		ids = append(ids, stored.ID)
	}
	return fileTasksResult{Filed: len(ids), Tracker: "curia", Tasks: ids, Instruction: "Filed as backlog tasks. Only the owner readies them; do not start them unless the owner asked you to in chat."}, nil
}
