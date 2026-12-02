package usage

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// bash is a Bash PreToolUse with a tool_use_id; fail is the PostToolUseFailure for it.
func bash(sec int, cmd, use string) ActivityEvent {
	e := ev(model.PreToolUse, sec, "Bash", cmd)
	e.ToolUseID = use
	return e
}

func fail(sec int, use string) ActivityEvent {
	e := ev(model.PostToolUseFailure, sec, "", "")
	e.ToolUseID = use
	return e
}

func prompt(sec int) ActivityEvent { return ev(model.UserPromptSubmit, sec, "", "") }

func TestNormalizeCommand(t *testing.T) {
	for in, want := range map[string]string{
		"  go  test ./...\n":              "go test ./...",
		"go test ./... 2>&1 | tail -20":   "go test ./...",
		"go test ./... | tail -n 5 2>&1":  "go test ./...",
		"make check-fast 2>&1 | head -40": "make check-fast",
		"cat a | tail -f log":             "cat a | tail -f log", // not a count: kept
		"echo 2>&1 | grep x":              "echo 2>&1 | grep x",  // noise only counts at the end
		"":                                "",
	} {
		if got := normalizeCommand(in); got != want {
			t.Errorf("normalizeCommand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoopRunsRepeatedCommand(t *testing.T) {
	long := "echo " + strings.Repeat("x", 190)
	evs := []ActivityEvent{
		prompt(0),
		bash(10, "go test ./cmd/curia", "a"), bash(20, "go  test ./cmd/curia 2>&1 | tail -5", "b"),
		bash(30, "go test ./cmd/curia | tail -n 20", "c"), bash(70, "go test ./cmd/curia", "d"),
		bash(75, "git status", "e"), bash(76, "git status", "f"), bash(77, "git status", "g"), // 3 runs: not a loop
		bash(80, long, "h"),
		prompt(100), // a new owner turn starts the count again
		bash(110, "go test ./cmd/curia", "i"), bash(120, "go test ./cmd/curia", "j"),
	}
	// "make lint" twice by the parent and twice by a sub-agent: no agent ran it 4 times
	for i, agent := range []string{"", "sub", "", "sub"} {
		e := bash(130+i, "make lint", "m"+string(rune('a'+i)))
		e.Agent = agent
		evs = append(evs, e)
	}
	got := LoopRuns(evs)
	if len(got) != 1 {
		t.Fatalf("LoopRuns = %+v, want one loop", got)
	}
	l := got[0]
	if l.Command != "go test ./cmd/curia" || l.Count != 4 || l.Failing || l.Fails != 0 ||
		!l.First.Equal(actAt(10)) || !l.Last.Equal(actAt(70)) || l.Wasted != 50*time.Second {
		t.Errorf("loop = %+v, want 4 runs of go test from 10s to 70s, 50s wasted", l)
	}
	if n := len([]rune(LoopRuns(repeat(bash(0, long, "x"), 4))[0].Command)); n != maxLoopCommand {
		t.Errorf("Command is %d runes, want %d", n, maxLoopCommand)
	}
}

// repeat is n copies of e, a second apart.
func repeat(e ActivityEvent, n int) []ActivityEvent {
	var out []ActivityEvent
	for i := range n {
		c := e
		c.At = e.At.Add(time.Duration(i) * time.Second)
		out = append(out, c)
	}
	return out
}

func TestLoopRunsFailingCommand(t *testing.T) {
	evs := []ActivityEvent{
		prompt(0),
		bash(10, "make check-fast", "a"), fail(20, "a"),
		bash(30, "make check-fast 2>&1 | tail -5", "b"), fail(40, "b"),
		bash(50, "make check-fast", "c"), fail(60, "c"),
		bash(70, "make lint", "d"), fail(80, "d"), // failed once
		bash(90, "go build", "e"), fail(95, "unknown"), // a failure with no PreToolUse in the events
	}
	got := LoopRuns(evs)
	if len(got) != 1 {
		t.Fatalf("LoopRuns = %+v, want one loop", got)
	}
	l := got[0]
	if l.Command != "make check-fast" || l.Count != 3 || l.Fails != 3 || !l.Failing ||
		!l.First.Equal(actAt(10)) || !l.Last.Equal(actAt(50)) || l.Wasted != 20*time.Second {
		t.Errorf("loop = %+v, want 3 failing runs of make check-fast, 20s wasted", l)
	}
	fc := FailedCommands(evs)
	if len(fc) != 4 || fc[0].Command != "make check-fast" || !fc[3].At.Equal(actAt(70)) {
		t.Errorf("FailedCommands = %+v, want 3 make check-fast then make lint", fc)
	}
}

func TestLoopRunsSystemTurnKeepsTheTurn(t *testing.T) {
	note := ev(model.UserPromptSubmit, 25, "", "")
	note.Prompt = "<task-notification><task-id>x</task-id></task-notification>"
	evs := []ActivityEvent{prompt(0), bash(10, "npm test", "a"), bash(20, "npm test", "b"), note, bash(30, "npm test", "c"), bash(40, "npm test", "d")}
	if got := LoopRuns(evs); len(got) != 1 || got[0].Count != 4 {
		t.Errorf("LoopRuns = %+v, want one loop of 4 across a task notification", got)
	}
}

func TestFailureKey(t *testing.T) {
	for in, want := range map[string]string{
		"go test ./cmd/curia -run X":                "go test",
		"go test -count=1 ./...":                    "go test",
		"cd /repo && go test ./... 2>&1 | tail -5":  "go test",
		"export PATH=/x:$PATH; go build ./...":      "go build",
		"GOFLAGS=-race go vet ./...":                "go vet",
		"/opt/homebrew/opt/go@1.26/bin/go test ./a": "go test",
		"nice -n 19 go test ./cmd/curia -run X":     "go test",
		"make check-fast":                           "make check-fast",
		"make -j4 check-local 2>&1 | tail -3":       "make check-local",
		"make":                                      "make",
		"npm test":                                  "npm test",
		"npm run test -- --watch":                   "npm test",
		"cd web && npm run build":                   "npm run build",
		"npx vitest run":                            "npx vitest",
		"git commit -m 'go test'":                   "git commit",
		"go build ./... && go test ./...":           "go build",
		"./scripts/check.sh all":                    "check.sh",
		".bin/golangci-lint run ./...":              "golangci-lint",
		"go run ./cmd/curia serve":                  "go run",
		"   ":                                       "",
	} {
		if got := FailureKey(in); got != want {
			t.Errorf("FailureKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// The owner's interrupts: a message sent while a turn is open, and a failed call the owner stopped (MIT-636).
func TestOwnerInterrupted(t *testing.T) {
	esc := fail(40, "x")
	esc.Note = "[Request interrupted by user for tool use]"
	evs := []ActivityEvent{
		prompt(0),
		prompt(10), // typed while the first turn is open
		bash(20, "go test ./x", "x"), esc,
		ev(model.Stop, 50, "", ""),
		prompt(60), // a new turn after the stop
	}
	want := []bool{false, true, false, true, false, false}
	if got := OwnerInterrupted(evs); !slices.Equal(got, want) {
		t.Errorf("OwnerInterrupted = %v, want %v", got, want)
	}
}

// A failed Bash call is sorted into a class; a benign non-zero exit (a search, a read, a heredoc) is "" (MIT-636).
func TestFailureClass(t *testing.T) {
	for in, want := range map[string]string{
		"go test ./cmd/curia -run X": "tests",
		"make lint":                  "lint",
		"git commit -m 'fix'":        "commit hook",
		"cd /r && go build ./...":    "build",
		"rm -rf x":                   "other",
		"grep -rn foo .":             "",
		"cat > f <<'EOF'\nx\nEOF":    "",
		"sed -n 1,5p f":              "",
	} {
		if got := FailureClass(in); got != want {
			t.Errorf("FailureClass(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSessionSize(t *testing.T) {
	h := time.Hour
	for _, tc := range []struct {
		name          string
		cost          float64
		active        time.Duration
		prompts, ints int
		grade         string
		reasons       []string
	}{
		{"quiet", 0.5, 5 * time.Minute, 1, 0, "XS", nil},
		{"small", 3, 20 * time.Minute, 3, 0, "S", []string{"cost: $3.00 (over $1.00)", "active time: 20m (over 10m)", "owner messages: 3 (over 1)"}},
		{"medium", 4, 50 * time.Minute, 2, 0, "M", []string{"active time: 50m (over 45m)"}},
		{"large by messages", 2, 30 * time.Minute, 13, 0, "L", []string{"owner messages: 13 (over 12)"}},
		{"large by cost", 16, 30 * time.Minute, 2, 0, "L", []string{"cost: $16.00 (over $15.00)"}},
		{"huge by cost", 41, 30 * time.Minute, 2, 0, "XL", []string{"cost: $41.00 (over $40.00)"}},
		{"huge by time", 2, 4*h + 10*time.Minute, 2, 0, "XL", []string{"active time: 4h 10m (over 4h 00m)"}},
		{"huge by messages", 2, 30 * time.Minute, 26, 0, "XL", []string{"owner messages: 26 (over 25)"}},
		{"huge by interrupts", 2, 30 * time.Minute, 2, 11, "XL", []string{"interrupts: 11 (over 10)"}},
		{"on the line", 40, 4 * h, 25, 10, "L", []string{"cost: $40.00 (over $15.00)", "active time: 4h 00m (over 2h 00m)", "owner messages: 25 (over 12)", "interrupts: 10 (over 5)"}},
	} {
		grade, reasons := SessionSize(tc.cost, tc.active, tc.prompts, tc.ints)
		if grade != tc.grade || !slices.Equal(reasons, tc.reasons) {
			t.Errorf("%s: SessionSize = %s %q, want %s %q", tc.name, grade, reasons, tc.grade, tc.reasons)
		}
	}
	for g, want := range map[string]bool{"XS": false, "S": false, "M": false, "L": true, "XL": true} {
		if SizeUnhealthy(g) != want {
			t.Errorf("SizeUnhealthy(%s) = %v, want %v", g, !want, want)
		}
	}
}

func TestOwnerWaits(t *testing.T) {
	perm := ev(model.Notification, 115, "", "")
	perm.Note = "permission_prompt"
	idle := ev(model.Notification, 160, "", "")
	idle.Note = "idle_prompt" // inside the turn-end wait: the same wait
	evs := []ActivityEvent{
		prompt(0), ev(model.Stop, 10, "", ""),
		prompt(100), ev(model.PreToolUse, 110, "Bash", "go test"), perm, ev(model.PostToolUse, 140, "Bash", ""),
		ev(model.Stop, 150, "", ""), idle,
		prompt(4000), ev(model.SessionEnd, 4010, "", ""),
	}
	got := OwnerWaits(classifyFull(t, evs, ActivityOpts{}))
	want := []Wait{
		{WaitIdle, actAt(10), actAt(100)},
		{WaitPermission, actAt(115), actAt(140)},
		{WaitIdle, actAt(150), actAt(150 + 1800)}, // cut at the 30 minute idle cap
	}
	if !slices.EqualFunc(got, want, func(a, b Wait) bool { return a.Kind == b.Kind && a.Start.Equal(b.Start) && a.End.Equal(b.End) }) {
		t.Errorf("OwnerWaits = %+v, want %+v", got, want)
	}
}

func TestOwnerWaitsSayDecisionAndMergeNeighbors(t *testing.T) {
	evs := []ActivityEvent{prompt(0), ev(model.Stop, 10, "", ""), prompt(500), ev(model.SessionEnd, 500, "", "")}
	asks := []Span{{Start: actAt(100), End: actAt(300), Why: WaitDecision}}
	got := OwnerWaits(classifyFull(t, evs, ActivityOpts{Asks: asks}))
	kinds := make([]string, len(got))
	for i, w := range got {
		kinds[i] = w.Kind
	}
	if !slices.Equal(kinds, []string{WaitIdle, WaitDecision, WaitIdle}) {
		t.Errorf("kinds = %v, want idle, decision, idle", kinds)
	}
	// an idle wait cut by the cap's bookkeeping or a sub-agent edge stays one wait
	cut := OwnerWaits(classifyFull(t, evs, ActivityOpts{Tasks: []Span{{Start: actAt(200), End: actAt(200)}}}))
	if len(cut) != 1 || !cut[0].Start.Equal(actAt(10)) || !cut[0].End.Equal(actAt(500)) {
		t.Errorf("OwnerWaits = %+v, want one idle wait 10s to 500s", cut)
	}
}
