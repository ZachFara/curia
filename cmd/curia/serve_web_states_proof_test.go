package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/hook"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// MIT-562: every state and event the timeline draws is proven here from the
// hook payloads Claude Code sends (the shapes in internal/hook/testdata and
// the owner's recorded sessions, text stripped), run through hook.Run into a
// store and read back by the timeline's own builder (tlBuild).

type proofStep struct {
	sec   int
	kind  model.EventKind
	extra string // JSON members added to the payload, with a leading comma
}

var proofBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

// proofPlay runs steps through hook.Run for session sid and returns the lanes tlBuild draws.
func proofPlay(t *testing.T, sid string, steps []proofStep, rules []config.ActivityRule, prep func(*store.Store)) []*servewebLane {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "curia.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var now time.Time
	env := hook.Env{
		Pane: "%1", Now: func() time.Time { return now },
		Git:      func(string) (string, string, string) { return "/r/api", "main", "" },
		PaneInfo: func(string) (string, string, string) { return "work", "@1", "" },
	}
	all := append([]proofStep{{0, model.SessionStart, `,"source":"startup"`}, {1, model.UserPromptSubmit, `,"prompt":"go"`}}, steps...)
	for _, s := range all {
		now = proofBase.Add(time.Duration(s.sec) * time.Second)
		body := fmt.Appendf(nil, `{"session_id":%q,"transcript_path":"","cwd":"/r/api","permission_mode":"default"%s}`, sid, s.extra)
		if _, rerr := hook.Run(context.Background(), s.kind, body, env, st, config.Default()); rerr != nil {
			t.Fatalf("Run(%s): %v", s.kind, rerr)
		}
	}
	if prep != nil {
		prep(st)
	}
	act := config.Activity{Rules: rules}
	drawn, quiet, err := tlBuild(context.Background(), st, act, proofBase.Add(time.Hour), 6*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lanes := slices.Concat(drawn, quiet)
	for _, l := range lanes { // the drawing fills the time by state and merges the marks
		tlDraw(l, proofBase.Add(time.Hour-6*time.Hour), 6*time.Hour)
	}
	return lanes
}

func proofTool(name, in string) string {
	return fmt.Sprintf(`,"tool_name":%q,"tool_input":%s`, name, in)
}

func proofBash(cmd string) string {
	return proofTool("Bash", fmt.Sprintf(`{"command":%q}`, cmd))
}

// proofTool1 is one tool call from sec for dur seconds.
func proofTool1(sec, dur int, extra string) []proofStep {
	return []proofStep{{sec, model.PreToolUse, extra}, {sec + dur, model.PostToolUse, extra + `,"tool_response":{}`}}
}

func proofFine(lanes []*servewebLane) map[string]time.Duration {
	out := map[string]time.Duration{}
	for _, l := range lanes {
		for k, d := range l.Fine {
			out[k] += d
		}
	}
	return out
}

func TestTimelineStatesAreRecordedFromRealHooks(t *testing.T) {
	bgRun := func(cmd, use string) []proofStep {
		pre := `,"tool_name":"Bash","tool_input":{"command":` + fmt.Sprintf("%q", cmd) + `,"run_in_background":true},"tool_use_id":"` + use + `"`
		return []proofStep{
			{10, model.PreToolUse, pre},
			{11, model.PostToolUse, pre + `,"tool_response":{"backgroundTaskId":"b1234abcd"}`},
			{12, model.Stop, `,"last_assistant_message":"started","background_tasks":[{"id":"b1234abcd","type":"shell","status":"running","description":"x"}]`},
			{600, model.UserPromptSubmit, `,"prompt":"<task-notification>\n<task-id>b1234abcd</task-id>\n<status>completed</status>"`},
		}
	}
	agent := `,"tool_name":"Agent","tool_input":{"description":"d","subagent_type":"general-purpose","prompt":"p"},"tool_use_id":"toolu_ag1"`
	cases := []struct {
		state string
		steps []proofStep
		rules []config.ActivityRule
	}{
		{"editing", proofTool1(10, 10, proofTool("Edit", `{"file_path":"/r/api/a.go","old_string":"a","new_string":"b"}`)), nil},
		{"reading", proofTool1(10, 10, proofTool("Read", `{"file_path":"/r/api/a.go"}`)), nil},
		{"testing", proofTool1(10, 10, proofBash("go test ./internal/store/")), nil},
		{"testing", proofTool1(10, 600, proofBash("nice -n 19 go test ./cmd/curia/ -run X")), nil}, // D-46: ten minutes of testing stays testing
		{"testing", proofTool1(10, 90, proofBash("make check-fast")), nil},
		{"building", proofTool1(10, 10, proofBash("go build ./...")), nil},
		{"git", proofTool1(10, 10, proofBash("git status --short")), nil},
		{"thinking", proofTool1(60, 5, proofTool("Read", `{"file_path":"/r/api/a.go"}`)), nil}, // the gap before the call
		{"researching", proofTool1(10, 10, proofTool("WebFetch", `{"url":"https://example.com","prompt":"p"}`)), nil},
		{"other", proofTool1(10, 10, proofTool("SendMessage", `{"to":"x","message":"m"}`)), nil},
		{"cmd", proofTool1(10, 60, proofBash("python3 slow_job.py")), nil},
		{"driving", proofTool1(10, 10, proofBash("screencapture -x /tmp/s.png")), nil},
		{"wait-loop", proofTool1(10, 120, proofBash("until [ -f done ]; do sleep 2; done")), nil},
		{"wait-away", []proofStep{{10, model.Stop, `,"last_assistant_message":"done"`}, {10 + 20*60, model.UserPromptSubmit, `,"prompt":"back"`}}, nil},
		{"ci", proofTool1(10, 20, proofBash("gh run watch 123")), nil},
		{"wait-turn", []proofStep{{10, model.Stop, `,"last_assistant_message":"done","background_tasks":[]`}}, nil},
		{"wait-permission", []proofStep{{10, model.Notification, `,"message":"Claude needs your permission to use Bash","notification_type":"permission_prompt"`}, {300, model.Stop, `,"last_assistant_message":"done"`}}, nil},
		{"wait-turn", []proofStep{{10, model.Stop, `,"last_assistant_message":"done"`}, {70, model.Notification, `,"message":"Claude is waiting for your input","notification_type":"idle_prompt"`}}, nil},
		{"wait-agents", []proofStep{{10, model.PreToolUse, agent}, {200, model.PostToolUse, agent + `,"tool_response":{"agentId":"a1b2c3d4e5f6a7b8c"}`}}, nil},
		{"wait-testing", bgRun("go test ./...", "toolu_t1"), nil},
		{"wait-building", bgRun("go build ./...", "toolu_b1"), nil},
		{"wait-other", bgRun("npm run dev", "toolu_o1"), nil},
		{"idle", append([]proofStep{{10, model.Stop, `,"last_assistant_message":"done"`}, {45 * 60, model.UserPromptSubmit, `,"prompt":"again"`}}, proofTool1(45*60+30, 10, proofTool("Read", `{"file_path":"/r/api/a.go"}`))...), nil},
		{"deploy", proofTool1(10, 10, proofBash("make deploy")), []config.ActivityRule{{Class: "deploy", Match: `^make deploy`}}},
	}
	for _, tc := range cases {
		t.Run(tc.state, func(t *testing.T) {
			steps := append(slices.Clone(tc.steps), proofStep{3000 * 3, model.SessionEnd, `,"reason":"other"`})
			lanes := proofPlay(t, "sp-"+tc.state, steps, tc.rules, nil)
			if got := proofFine(lanes)[tc.state]; got <= 0 {
				t.Errorf("state %q not drawn; time by state = %v", tc.state, proofFine(lanes))
			}
		})
	}
}

func proofMarks(lanes []*servewebLane) map[string]int {
	out := map[string]int{}
	for _, l := range lanes {
		for _, m := range l.Marks {
			out[m.Class] += m.N
		}
	}
	return out
}

var proofEnd = proofStep{600, model.SessionEnd, `,"reason":"other"`}

// A failed call is a mark: an interrupted PostToolUse, a PostToolUseFailure, or a denied action.
func TestTimelineFailedIsRecordedFromRealHooks(t *testing.T) {
	pre := proofBash("go test ./x")
	deny := func(st *store.Store) {
		e := store.PermissionEvent{SessionID: "se-deny", Mode: "auto", Tool: "Bash", Summary: "rm -rf", Verdict: "deny", At: proofBase.Add(30 * time.Second)}
		if err := st.AddPermissionEvent(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		sid   string
		steps []proofStep
		prep  func(*store.Store)
	}{
		{"se-int", []proofStep{{10, model.PreToolUse, pre}, {20, model.PostToolUse, pre + `,"tool_response":{"interrupted":true}`}, proofEnd}, nil},
		{"se-fail", []proofStep{{10, model.PreToolUse, pre}, {20, model.PostToolUseFailure, pre + `,"tool_use_id":"toolu_f","error":"Interrupted by user"`}, proofEnd}, nil},
		{"se-deny", []proofStep{proofEnd}, deny},
	} {
		if got := proofMarks(proofPlay(t, tc.sid, tc.steps, nil, tc.prep)); got["failed"] != 1 {
			t.Errorf("%s: marks = %v, want one failed", tc.sid, got)
		}
	}
}

// proofDecisions asks three tickets (blocking, assume confirmed, assume overridden) and opens a review.
func proofDecisions(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.CreateTask(ctx, model.Task{Title: "t", Repo: "/r/api", Status: model.TaskReady, CreatedAt: proofBase}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []struct {
		mode      model.Mode
		hash, key string
	}{{model.ModeBlocking, "h1", "A"}, {model.ModeAssume, "h2", "A"}, {model.ModeAssume, "h3", "B"}} {
		made, _, err := st.CreateDecision(ctx, model.Decision{
			SessionID: "se-dec", Repo: "/r/api", Question: "q " + a.hash, Options: []model.Option{{Key: "A", Label: "a"}, {Key: "B", Label: "b"}},
			Recommendation: "A", Rationale: "r", Reversibility: model.ReversCheap, Mode: a.mode, Scope: model.ScopeRepo, CreatedAt: proofBase.Add(20 * time.Second), ArgsHash: a.hash,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.AnswerDecision(ctx, made.ID, model.Answer{Key: a.key, Via: model.AnsweredCLI}, proofBase.Add(40*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	rev := model.Review{TaskID: "T-1", SessionID: "se-dec", Summary: "done", Tests: model.TestsNotRun, Status: model.ReviewPending, CreatedAt: proofBase.Add(50 * time.Second)}
	if _, _, err := st.CompleteTask(ctx, rev); err != nil {
		t.Fatal(err)
	}
}

func TestTimelineDecisionAndReviewMarksAreRecorded(t *testing.T) {
	got := proofMarks(proofPlay(t, "se-dec", []proofStep{proofEnd}, nil, func(st *store.Store) { proofDecisions(t, st) }))
	for _, c := range []string{"ticket", "answered", "confirmed", "overridden", "review"} {
		if got[c] == 0 {
			t.Errorf("no %q mark; marks = %v", c, got)
		}
	}
}

// proofAsk opens a blocking ticket (answered at 320 s) or a pending review (never closed) of session sid from second 20.
func proofAsk(t *testing.T, st *store.Store, kind, sid string) {
	t.Helper()
	ctx := context.Background()
	if kind == "wait-decision" {
		made, _, err := st.CreateDecision(ctx, model.Decision{
			SessionID: sid, Repo: "/r/api", Question: "q", Options: []model.Option{{Key: "A", Label: "a"}, {Key: "B", Label: "b"}},
			Recommendation: "A", Rationale: "r", Reversibility: model.ReversCheap, Mode: model.ModeBlocking, Scope: model.ScopeRepo, CreatedAt: proofBase.Add(20 * time.Second), ArgsHash: "h1",
		})
		if err == nil {
			_, err = st.AnswerDecision(ctx, made.ID, model.Answer{Key: "A", Via: model.AnsweredCLI}, proofBase.Add(320*time.Second))
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := st.CreateTask(ctx, model.Task{Title: "t", Repo: "/r/api", Status: model.TaskReady, CreatedAt: proofBase}); err != nil {
		t.Fatal(err)
	}
	rev := model.Review{TaskID: "T-1", SessionID: sid, Summary: "done", Tests: model.TestsNotRun, Status: model.ReviewPending, CreatedAt: proofBase.Add(20 * time.Second)}
	if _, _, err := st.CompleteTask(ctx, rev); err != nil {
		t.Fatal(err)
	}
}

// A turn that ends while a blocking ticket or a pre-PR review is open waits on that, not on a plain turn end (MIT-541).
func TestTimelineWaitingKindsFromTicketsAndReviews(t *testing.T) {
	stop := []proofStep{{10, model.Stop, `,"last_assistant_message":"asked"`}, {900, model.UserPromptSubmit, `,"prompt":"ok"`}, proofEnd}
	for _, kind := range []string{"wait-decision", "wait-review"} {
		sid := "se-" + kind
		fine := proofFine(proofPlay(t, sid, stop, nil, func(st *store.Store) { proofAsk(t, st, kind, sid) }))
		if fine[kind] < time.Minute || fine["wait-turn"] <= 0 {
			t.Errorf("%s: time by state = %v, want %s and a turn end before the ticket", kind, fine, kind)
		}
	}
}
