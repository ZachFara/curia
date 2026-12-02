package usage

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
)

var actT0 = time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)

func actAt(sec int) time.Time { return actT0.Add(time.Duration(sec) * time.Second) }

func mustRules(t *testing.T, user ...config.ActivityRule) *ActivityRules {
	t.Helper()
	r, err := NewActivityRules(user)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestActivityDefaultClasses(t *testing.T) {
	r := mustRules(t)
	for _, tc := range []struct{ tool, cmd, want string }{
		{"Edit", "", ClassCoding},
		{"Write", "", ClassCoding},
		{"MultiEdit", "", ClassCoding},
		{"NotebookEdit", "", ClassCoding},
		{"Read", "", ClassReading},
		{"Grep", "", ClassReading},
		{"Glob", "", ClassReading},
		{"LS", "", ClassReading},
		{"WebFetch", "", ClassResearching},
		{"WebSearch", "", ClassResearching},
		{"mcp__claude_ai_Context7__query-docs", "", ClassResearching},
		{"mcp__claude_ai_Linear__search_documentation", "", ClassResearching},
		{"mcp__claude_ai_Claude_Docs__update", "", ClassOther}, // editing a doc is not research
		{"Bash", "go test ./...", ClassTesting},
		{"Bash", "cd x && npm test", ClassTesting},
		{"Bash", "pytest -q", ClassTesting},
		{"Bash", "make test", ClassTesting},
		{"Bash", "make check-fast", ClassTesting},
		{"Bash", "make check-local 2>&1 | tail -5", ClassTesting},
		{"Bash", "nice -n 19 go test ./cmd/curia/ -run X", ClassTesting},
		{"Bash", "cd web && npm run test", ClassTesting},
		{"Bash", "python -m pytest tests/", ClassTesting},
		{"Bash", "go build ./...", ClassBuilding},
		{"Bash", "npm run build", ClassBuilding},
		{"Bash", "make", ClassBuilding},
		{"Bash", "docker build .", ClassBuilding},
		{"Bash", "gh run watch 12", ClassCI},
		{"Bash", "gh pr checks 5 --watch", ClassCI},
		{"Bash", "git status", ClassGit},
		{"Bash", "gh pr view 3", ClassGit},
		{"Bash", "cd a && git diff", ClassGit},
		{"Bash", "./check.sh", ClassOther},
		{"Bash", "git commit -m 'go test'", ClassGit},
		{"Task", "", ClassWaitingTask}, // a sub-agent launch: the parent waits for it
		{"Agent", "", ClassWaitingTask},
		{"mcp__x__y", "", ClassOther},
		{"Read", "go test", ClassReading}, // a command is read only for Bash
	} {
		if got := r.Class(tc.tool, tc.cmd); got != tc.want {
			t.Errorf("Class(%s, %q) = %q, want %q", tc.tool, tc.cmd, got, tc.want)
		}
	}
}

func TestActivityUserRulesFirst(t *testing.T) {
	r := mustRules(t,
		config.ActivityRule{Class: ClassTesting, Match: `^\./check\.sh`},
		config.ActivityRule{Class: ClassReading, Tool: `^Edit$`})
	if got := r.Class("Bash", "./check.sh all"); got != ClassTesting {
		t.Errorf("check.sh = %q", got)
	}
	if got := r.Class("Edit", ""); got != ClassReading {
		t.Errorf("user rule did not beat the default: %q", got)
	}
	if got := r.Class("Bash", "go test"); got != ClassTesting {
		t.Errorf("defaults lost: %q", got)
	}
}

func TestActivityRulesValidation(t *testing.T) {
	many := make([]config.ActivityRule, maxActivityRules+1)
	for i := range many {
		many[i] = config.ActivityRule{Class: ClassGit, Match: "x"}
	}
	for name, tc := range map[string]struct {
		rules []config.ActivityRule
		want  string
	}{
		"bad regexp":    {[]config.ActivityRule{{Class: ClassGit, Match: "("}}, "activity.rules[0].match"},
		"bad tool":      {[]config.ActivityRule{{Class: ClassGit, Match: "x"}, {Class: ClassGit, Tool: "[a"}}, "activity.rules[1].tool"},
		"unknown class": {[]config.ActivityRule{{Class: "Not A Class", Match: "x"}}, "activity.rules[0].class"},
		"empty rule":    {[]config.ActivityRule{{Class: ClassGit}}, "needs tool or match"},
		"too long":      {[]config.ActivityRule{{Class: ClassGit, Match: strings.Repeat("a", maxActivityPattern+1)}}, "at most"},
		"too many":      {many, "at most"},
	} {
		_, err := NewActivityRules(tc.rules)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestActivityHostilePatternIsFast(t *testing.T) {
	r := mustRules(t, config.ActivityRule{Class: ClassGit, Match: `(a+)+$`})
	start := time.Now()
	r.Class("Bash", strings.Repeat("a", 1_000_000)+"!")
	if d := time.Since(start); d > time.Second {
		t.Errorf("classification took %v", d)
	}
}

func ev(kind model.EventKind, sec int, tool, cmd string) ActivityEvent {
	return ActivityEvent{Kind: kind, At: actAt(sec), Tool: tool, Command: cmd}
}

func classify(t *testing.T, evs []ActivityEvent, o ActivityOpts) map[string]time.Duration {
	t.Helper()
	if o.IdleCap == 0 {
		o.IdleCap = 30 * time.Minute
	}
	if o.Now.IsZero() {
		o.Now = actAt(100000)
	}
	return ClassifyActivity(evs, mustRules(t), o).ByClass
}

func TestActivityScriptedStream(t *testing.T) {
	evs := []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		ev(model.PreToolUse, 10, "Read", ""), // 10s thinking
		ev(model.PostToolUse, 15, "Read", ""),
		ev(model.PreToolUse, 17, "Bash", "go test ./..."), // 5s reading, 2s thinking
		ev(model.PostToolUse, 47, "Bash", ""),             // 30s testing
		ev(model.PreToolUse, 50, "Bash", "git status"),    // 3s thinking
		ev(model.PostToolUse, 51, "Bash", ""),             // 1s git
		ev(model.Notification, 60, "", ""),                // 9s thinking
		ev(model.PreToolUse, 100, "Edit", ""),             // 40s waiting on me
		ev(model.PostToolUse, 104, "Edit", ""),            // 4s coding
		ev(model.Stop, 110, "", ""),                       // 6s thinking
		ev(model.UserPromptSubmit, 410, "", ""),           // 300s waiting
		ev(model.SessionEnd, 420, "", ""),                 // 10s thinking
	}
	got := classify(t, evs, ActivityOpts{})
	want := map[string]time.Duration{
		ClassThinking: (10 + 2 + 3 + 9 + 6 + 10) * time.Second, ClassReading: 5 * time.Second,
		ClassTesting: 30 * time.Second, ClassGit: time.Second, ClassWaitingMe: 40 * time.Second, ClassIdle: 300 * time.Second,
		ClassCoding: 4 * time.Second,
	}
	checkTimes(t, got, want)
}

func checkTimes(t *testing.T, got, want map[string]time.Duration) {
	t.Helper()
	for c, d := range want {
		if got[c] != d {
			t.Errorf("%s = %v, want %v", c, got[c], d)
		}
	}
	for c, d := range got {
		if _, ok := want[c]; !ok && d != 0 {
			t.Errorf("unexpected %s = %v", c, d)
		}
	}
}

func TestActivityParallelToolsCountOnce(t *testing.T) {
	evs := []ActivityEvent{
		ev(model.PreToolUse, 0, "Bash", "go test ./..."),
		ev(model.PreToolUse, 2, "Read", ""),
		ev(model.PostToolUse, 5, "Read", ""),
		ev(model.PostToolUse, 40, "Bash", ""),
		ev(model.SessionEnd, 40, "", ""),
	}
	checkTimes(t, classify(t, evs, ActivityOpts{}), map[string]time.Duration{ClassTesting: 40 * time.Second})
}

func TestActivityIdleCap(t *testing.T) {
	evs := []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		ev(model.Stop, 60, "", ""),
		ev(model.Notification, 120, "", ""), // idle_prompt: still the same capped wait
		ev(model.UserPromptSubmit, 7260, "", ""),
		ev(model.SessionEnd, 7270, "", ""),
	}
	checkTimes(t, classify(t, evs, ActivityOpts{}), map[string]time.Duration{
		ClassThinking: 70 * time.Second, ClassIdle: 30 * time.Minute,
	})
}

func TestActivityLiveTailAndWindow(t *testing.T) {
	evs := []ActivityEvent{ev(model.UserPromptSubmit, 0, "", ""), ev(model.Stop, 100, "", "")}
	got := classify(t, evs, ActivityOpts{Live: true, Now: actAt(160)})
	checkTimes(t, got, map[string]time.Duration{ClassThinking: 100 * time.Second, ClassIdle: 60 * time.Second})
	// Not live: the open interval is not counted.
	checkTimes(t, classify(t, evs, ActivityOpts{Now: actAt(160)}), map[string]time.Duration{ClassThinking: 100 * time.Second})
	// A window clips intervals.
	got = classify(t, evs, ActivityOpts{Live: true, Now: actAt(160), Since: actAt(90)})
	checkTimes(t, got, map[string]time.Duration{ClassThinking: 10 * time.Second, ClassIdle: 60 * time.Second})
}

func TestActivityStrayPostIgnored(t *testing.T) {
	evs := []ActivityEvent{ev(model.UserPromptSubmit, 0, "", ""), ev(model.PostToolUse, 5, "Read", ""), ev(model.SessionEnd, 9, "", "")}
	checkTimes(t, classify(t, evs, ActivityOpts{}), map[string]time.Duration{ClassThinking: 9 * time.Second})
}

func TestActivityWallAndHeadline(t *testing.T) {
	a := ActivityTime{Spans: []Span{{actAt(0), actAt(100), "", false, ""}, {actAt(100), actAt(200), "", false, ""}}}
	b := ActivityTime{Spans: []Span{{actAt(50), actAt(300), "", false, ""}}}
	if got := WallTime(a, b); got != 300*time.Second {
		t.Errorf("wall = %v", got)
	}
	by := map[string]time.Duration{ClassWaitingMe: 38 * time.Hour / 10, ClassCoding: 62 * time.Hour / 10}
	if got := ActivityHeadline(by, 6*time.Hour+5*time.Minute); got != "waiting on me: 38% of 10h 00m agent time (wall 6h 05m)" {
		t.Errorf("headline = %q", got)
	}
	if got := ActivityHeadline(nil, 0); got != "no agent time in this window" {
		t.Errorf("empty headline = %q", got)
	}
}

func TestActivityTaskType(t *testing.T) {
	types := []string{"feat", "fix"}
	for branch, want := range map[string]string{
		"feat/x": "feat", "fix/y/z": "fix", "curia/T-1-slug": "untyped", "main": "untyped", "": "untyped", "docs/a": "untyped", "feat": "untyped",
	} {
		if got := ActivityTaskType(branch, types); got != want {
			t.Errorf("%q = %q, want %q", branch, got, want)
		}
	}
}

// Background commands (F27, probe round 2).

func bgPre(sec int, cmd, use string) ActivityEvent {
	e := ev(model.PreToolUse, sec, "Bash", cmd)
	e.Background, e.ToolUseID = true, use
	return e
}

func bgPost(sec int, use, id string) ActivityEvent {
	e := ev(model.PostToolUse, sec, "Bash", "")
	e.ToolUseID, e.TaskID = use, id
	return e
}

func stopListing(sec int, ids ...string) ActivityEvent {
	e := ev(model.Stop, sec, "", "")
	e.HasList, e.Listed = true, ids
	return e
}

func notice(sec int, id string) ActivityEvent {
	e := ev(model.UserPromptSubmit, sec, "", "")
	e.Prompt = "<task-notification>\n<task-id>" + id + "</task-id>\n<status>completed</status>\n</task-notification>"
	return e
}

func classifyFull(t *testing.T, evs []ActivityEvent, o ActivityOpts) ActivityTime {
	t.Helper()
	if o.IdleCap == 0 {
		o.IdleCap = 30 * time.Minute
	}
	if o.Now.IsZero() {
		o.Now = actAt(100000)
	}
	return ClassifyActivity(evs, mustRules(t), o)
}

func TestActivityBackgroundCompletes(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(10, "make test", "tu1"), bgPost(10, "tu1", "b1"),
		stopListing(15, "b1"),
		notice(75, "b1"),
		stopListing(80),
		ev(model.UserPromptSubmit, 380, "", ""),
		ev(model.SessionEnd, 380, "", ""),
	}, ActivityOpts{})
	// The agent's own turn (10 to 15) counts as thinking; 15 to 75 is its command.
	checkTimes(t, a.ByClass, map[string]time.Duration{
		ClassThinking: 20 * time.Second, ClassWaitingTask: 60 * time.Second, ClassIdle: 300 * time.Second,
	})
	checkTimes(t, a.Background, map[string]time.Duration{ClassTesting: 65 * time.Second})
	if a.Unfinished != 0 {
		t.Errorf("unfinished = %d", a.Unfinished)
	}
}

func TestActivityBackgroundWhileAgentWorksCountsOnce(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(0, "make test", "tu1"), bgPost(0, "tu1", "b1"),
		ev(model.PreToolUse, 10, "Edit", ""), ev(model.PostToolUse, 40, "Edit", ""),
		stopListing(50, "b1"),
		notice(60, "b1"),
		stopListing(60),
		ev(model.SessionEnd, 60, "", ""),
	}, ActivityOpts{})
	// 60 seconds in all: editing is coding, not also testing.
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 20 * time.Second, ClassCoding: 30 * time.Second, ClassWaitingTask: 10 * time.Second})
	checkTimes(t, a.Background, map[string]time.Duration{ClassTesting: 60 * time.Second})
}

func TestActivityBackgroundUnfinishedAtSessionEnd(t *testing.T) {
	evs := []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(10, "go build ./...", "tu1"), bgPost(10, "tu1", "b1"),
		stopListing(15, "b1"),
		ev(model.SessionEnd, 100, "", ""),
	}
	a := classifyFull(t, evs, ActivityOpts{})
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 15 * time.Second, ClassWaitingTask: 85 * time.Second})
	checkTimes(t, a.Background, map[string]time.Duration{ClassBuilding: 90 * time.Second})
	if a.Unfinished != 1 {
		t.Errorf("unfinished = %d", a.Unfinished)
	}
	// A live session with no end: the command runs to now.
	a = classifyFull(t, evs[:4], ActivityOpts{Live: true, Now: actAt(160)})
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 15 * time.Second, ClassWaitingTask: 145 * time.Second})
	// Not live and no end event: it ends at the last Stop that listed it.
	a = classifyFull(t, evs[:4], ActivityOpts{})
	checkTimes(t, a.Background, map[string]time.Duration{ClassBuilding: 5 * time.Second})
	if a.Unfinished != 1 {
		t.Errorf("unfinished = %d", a.Unfinished)
	}
}

func TestActivityBackgroundEndedByLaterStop(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(10, "go test ./...", "tu1"), bgPost(10, "tu1", "b1"),
		stopListing(15, "b1"),
		ev(model.UserPromptSubmit, 40, "", ""), // the user types; the command ends meanwhile
		stopListing(50),
		ev(model.SessionEnd, 50, "", ""),
	}, ActivityOpts{})
	checkTimes(t, a.Background, map[string]time.Duration{ClassTesting: 40 * time.Second})
	if a.Unfinished != 0 {
		t.Errorf("unfinished = %d", a.Unfinished)
	}
}

func TestActivityBackgroundTwoOverlapping(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(10, "go test ./...", "tu1"), bgPost(10, "tu1", "a"),
		bgPre(12, "go build ./...", "tu2"), bgPost(12, "tu2", "b"),
		stopListing(15, "a", "b"),
		notice(55, "a"), stopListing(58, "b"),
		notice(100, "b"), stopListing(103),
		ev(model.SessionEnd, 200, "", ""),
	}, ActivityOpts{})
	// Two running commands count once, as waiting on a task.
	checkTimes(t, a.ByClass, map[string]time.Duration{
		ClassThinking: 21 * time.Second, ClassWaitingTask: 82 * time.Second, ClassIdle: 97 * time.Second,
	})
	checkTimes(t, a.Background, map[string]time.Duration{ClassTesting: 45 * time.Second, ClassBuilding: 88 * time.Second})
}

func TestActivityNoticeDuringWaitingOnMeIsNotTheUser(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		stopListing(10),
		notice(100, "gone"), // a task this stream never saw start
		stopListing(110),
		ev(model.UserPromptSubmit, 7000, "", ""),
		ev(model.SessionEnd, 7000, "", ""),
	}, ActivityOpts{})
	// The notice wakes the agent (10 s thinking) but is no user: the wait
	// is one capped gap, not two. A user prompt there would give 90 + 1800.
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 20 * time.Second, ClassIdle: 30 * time.Minute})
	// Agent messages are the same.
	m := ev(model.UserPromptSubmit, 100, "", "")
	m.Prompt = "  <agent-message from=\"x\">\n[Subagent hand-back] done"
	b := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""), stopListing(10), m, stopListing(110),
		ev(model.UserPromptSubmit, 7000, "", ""), ev(model.SessionEnd, 7000, "", ""),
	}, ActivityOpts{})
	checkTimes(t, b.ByClass, a.ByClass)
}

func TestActivityNoticeForUnknownIdLeavesCommandRunning(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(10, "go test ./...", "tu1"), bgPost(10, "tu1", "b1"),
		stopListing(15, "b1"),
		notice(30, "zzz"), stopListing(32, "b1"),
		ev(model.SessionEnd, 100, "", ""),
	}, ActivityOpts{})
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 17 * time.Second, ClassWaitingTask: 83 * time.Second})
	if a.Unfinished != 1 {
		t.Errorf("unfinished = %d", a.Unfinished)
	}
}

func TestActivityBackgroundHostileIds(t *testing.T) {
	huge := strings.Repeat("i", 1<<20)
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(10, "go test ./...", "tu1"), bgPost(10, "tu1", huge), // too long to be an id
		stopListing(15, huge),
		notice(30, huge),
		ev(model.SessionEnd, 100, "", ""),
	}, ActivityOpts{})
	if a.Unfinished != 1 || a.Background[ClassTesting] != 90*time.Second {
		t.Errorf("hostile id: unfinished %d, background %v", a.Unfinished, a.Background)
	}
}

func TestActivityBackgroundClippedToWindow(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(10, "go test ./...", "tu1"), bgPost(10, "tu1", "b1"),
		stopListing(15, "b1"),
		notice(75, "b1"),
	}, ActivityOpts{Since: actAt(50), Live: true, Now: actAt(80)})
	checkTimes(t, a.Background, map[string]time.Duration{ClassTesting: 25 * time.Second})
}

func TestActivityInterruptedToolIsFailed(t *testing.T) {
	post := ev(model.PostToolUse, 20, "", "")
	post.Interrupted = true
	evs := []ActivityEvent{ev(model.UserPromptSubmit, 0, "", ""), ev(model.PreToolUse, 10, "Bash", "go test"), post, ev(model.PostToolUse, 30, "", "")}
	got := ClassifyActivity(evs, mustRules(t), ActivityOpts{IdleCap: time.Hour, Now: actAt(100)}).Failed
	if len(got) != 1 || !got[0].Equal(actAt(20)) {
		t.Errorf("Failed = %v, want [%v]", got, actAt(20))
	}
}

// A failed tool call ends its interval like a PostToolUse, and a failed turn
// is a waiting stop; both count as failures (MIT-437).
func TestActivityFailureEventsEndAndCount(t *testing.T) {
	fail := ev(model.PostToolUseFailure, 20, "", "")
	fail.Interrupted = true
	stop := ev(model.StopFailure, 40, "", "")
	stop.Interrupted = true
	evs := []ActivityEvent{ev(model.UserPromptSubmit, 0, "", ""), ev(model.PreToolUse, 10, "Bash", "go test"), fail, stop}
	a := ClassifyActivity(evs, mustRules(t), ActivityOpts{IdleCap: time.Hour, Now: actAt(100)})
	if got := a.ByClass[ClassTesting]; got != 10*time.Second {
		t.Errorf("testing time = %v, want 10s: the failed call must end its interval", got)
	}
	if len(a.Failed) != 2 || !a.Failed[0].Equal(actAt(20)) || !a.Failed[1].Equal(actAt(40)) {
		t.Errorf("Failed = %v, want [%v %v]", a.Failed, actAt(20), actAt(40))
	}
}

// subagent is a sub-agent that started at 12 seconds and ended at end (zero: still running).
func subagent(end int) Span {
	s := Span{Start: actAt(12)}
	if end > 0 {
		s.End = actAt(end)
	}
	return s
}

func TestActivityWaitingOnSubagent(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		stopListing(10),
		ev(model.UserPromptSubmit, 100, "", ""),
		ev(model.SessionEnd, 100, "", ""),
	}, ActivityOpts{Tasks: []Span{subagent(70)}})
	// The turn ended at 10; a builder runs 12 to 70. That is waiting on a
	// task, not on me; the rest of the wait is waiting on me.
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 10 * time.Second, ClassWaitingTask: 58 * time.Second, ClassIdle: 32 * time.Second})
}

func TestActivityWaitingOnRunningSubagentUntilNow(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		stopListing(10),
	}, ActivityOpts{Tasks: []Span{subagent(0)}, Live: true, Now: actAt(50)})
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 10 * time.Second, ClassIdle: 2 * time.Second, ClassWaitingTask: 38 * time.Second})
}

func TestActivityNewPromptEndsWaitingOnTask(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		stopListing(10),
		ev(model.UserPromptSubmit, 30, "", ""),
		ev(model.SessionEnd, 100, "", ""),
	}, ActivityOpts{Tasks: []Span{subagent(70)}})
	// The user's prompt at 30 ends the wait: the sub-agent still running
	// after it is the agent working (thinking), not waiting on a task.
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassIdle: 2 * time.Second, ClassWaitingTask: 18 * time.Second, ClassThinking: 80 * time.Second})
}

// fromAgent is ev from a sub-agent (its hook events carry its agent_id).
func fromAgent(e ActivityEvent, agent string) ActivityEvent {
	e.Agent = agent
	return e
}

func TestActivitySubagentEventsAreNotTheParent(t *testing.T) {
	evs := []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		fromAgent(ev(model.PreToolUse, 12, "Bash", "go test ./..."), "a1"),
		fromAgent(ev(model.PostToolUse, 60, "Bash", ""), "a1"),
		ev(model.Stop, 10, "", ""),
		ev(model.UserPromptSubmit, 100, "", ""),
		ev(model.SessionEnd, 100, "", ""),
	}
	a := classifyFull(t, evs, ActivityOpts{Tasks: []Span{subagent(60)}})
	// The builder's test run is not the parent working: the parent waits on
	// it (12 to 60), thinks until its turn ends, and waits on me after.
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 10 * time.Second, ClassWaitingTask: 48 * time.Second, ClassIdle: 42 * time.Second})
	if _, ok := a.ByClass[ClassTesting]; ok {
		t.Errorf("sub-agent test run counted for the parent: %v", a.ByClass)
	}
}

func TestActivityAgentSpansAreTheSubagentsOwnWork(t *testing.T) {
	evs := []ActivityEvent{
		fromAgent(ev(model.PreToolUse, 12, "Bash", "go test ./..."), "a1"),
		fromAgent(ev(model.PostToolUse, 60, "Bash", ""), "a1"),
		fromAgent(ev(model.PreToolUse, 61, "Edit", ""), "a1"),
		fromAgent(ev(model.PostToolUse, 70, "Edit", ""), "a1"),
		fromAgent(ev(model.PreToolUse, 80, "Read", ""), "a2"),
		fromAgent(ev(model.PostToolUse, 85, "Read", ""), "a2"),
		ev(model.UserPromptSubmit, 0, "", ""),
	}
	got := ClassifyAgents(evs, mustRules(t), ActivityOpts{IdleCap: time.Minute, Now: actAt(100000)})
	if want := []Span{{Start: actAt(12), End: actAt(60), Class: ClassTesting, Bash: true}, {Start: actAt(60), End: actAt(61), Class: ClassThinking}, {Start: actAt(61), End: actAt(70), Class: ClassCoding}}; !slices.Equal(got["a1"].Spans, want) {
		t.Errorf("a1 spans = %v, want %v", got["a1"].Spans, want)
	}
	if len(got["a2"].Spans) != 1 || got["a2"].Spans[0].Class != ClassReading {
		t.Errorf("a2 spans = %v", got["a2"].Spans)
	}
}

func TestActivityAgentToolIsWaitingOnATask(t *testing.T) {
	// The parent's own Agent call is the wait for its sub-agent.
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		ev(model.PreToolUse, 5, "Agent", ""), ev(model.PostToolUse, 50, "Agent", ""),
		ev(model.SessionEnd, 60, "", ""),
	}, ActivityOpts{})
	checkTimes(t, a.ByClass, map[string]time.Duration{ClassThinking: 15 * time.Second, ClassWaitingTask: 45 * time.Second})
}

// Claude Code moves a foreground Bash to the background when its timeout
// passes: the PreToolUse has no run_in_background, the PostToolUse comes
// timeout later with a backgroundTaskId, and the Stop lists the shell.
func TestActivityTimedOutForegroundBashIsABackgroundCommand(t *testing.T) {
	pre := ev(model.PreToolUse, 10, "Bash", "make all")
	pre.ToolUseID = "tu1"
	evs := []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""), pre,
		bgPost(610, "tu1", "b1"), // the 10 minute timeout
		stopListing(615, "b1"),
		notice(2000, "b1"), stopListing(2005),
		ev(model.UserPromptSubmit, 9000, "", ""), ev(model.SessionEnd, 9000, "", ""),
	}
	a := classifyFull(t, evs, ActivityOpts{})
	// 615 to 2000 is the agent waiting on its own shell, not on the user.
	checkTimes(t, a.ByClass, map[string]time.Duration{
		ClassThinking: 20 * time.Second, ClassBuilding: 600 * time.Second,
		ClassWaitingTask: 1385 * time.Second, ClassIdle: 30 * time.Minute,
	})
	if a.Unfinished != 0 {
		t.Errorf("unfinished = %d", a.Unfinished)
	}
}

func TestActivityBashSpansAreFlagged(t *testing.T) {
	a := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		ev(model.PreToolUse, 0, "Bash", "echo hi"), ev(model.PostToolUse, 100, "Bash", ""),
		ev(model.PreToolUse, 100, "Read", ""), ev(model.PostToolUse, 110, "Read", ""),
		ev(model.SessionEnd, 110, "", ""),
	}, ActivityOpts{})
	if len(a.Spans) != 2 || !a.Spans[0].Bash || a.Spans[1].Bash {
		t.Errorf("spans = %v", a.Spans)
	}
}

// MIT-634: an open turn with no event past the idle cap counts nothing after
// the last event, and a wait on a Notification counts the cap only.
func TestActivityStuckSpansEndAtLastEvent(t *testing.T) {
	stuck := []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		ev(model.PreToolUse, 10, "Read", ""),
		ev(model.PostToolUse, 12, "Read", ""), // 10s thinking, 2s reading
		ev(model.SessionEnd, 26*3600, "", ""), // 26h of nothing
	}
	checkTimes(t, classify(t, stuck, ActivityOpts{}), map[string]time.Duration{ClassThinking: 10 * time.Second, ClassReading: 2 * time.Second})
	asked := []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		ev(model.Notification, 10, "", ""),
		ev(model.UserPromptSubmit, 10+10*3600, "", ""), // unanswered overnight
	}
	checkTimes(t, classify(t, asked, ActivityOpts{}), map[string]time.Duration{ClassThinking: 10 * time.Second, ClassWaitingMe: 30 * time.Minute})
}
