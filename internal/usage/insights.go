package usage

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
)

// Session insights for the Charts tab: pure detectors over one session's
// activity events (in order) and its ActivityTime. No store, no clock.

// Loop thresholds. A loop is looked for inside one owner turn, per agent.
const (
	loopMinRuns    = 4   // the same command run this often is a loop
	loopMinFails   = 3   // or failing this often
	maxLoopCommand = 120 // runes of LoopRun.Command
)

// noiseRE is what a command ends with that does not change what it is:
// "2>&1", "| tail -5", "| head -n 20", in any order.
var noiseRE = regexp.MustCompile(`(?:\s*(?:\|\s*(?:tail|head)(?:\s+-n)?\s*-?\d+|2>&1))+\s*$`)

// normalizeCommand trims, collapses white space and drops the trailing noise.
func normalizeCommand(cmd string) string {
	s := strings.Join(strings.Fields(cmd), " ")
	if strings.Contains(s, "|") || strings.Contains(s, "2>&1") { // the only noise the regexp can match; it is slow on every other command
		s = noiseRE.ReplaceAllString(s, "")
	}
	return strings.TrimSpace(s)
}

// bashRun is one Bash call: its normalized command, who ran it, in which
// owner turn, when, and whether a PostToolUseFailure came back for it.
type bashRun struct {
	cmd, agent string
	turn       int
	at         time.Time
	failed     bool
	reason     string // the failure's error text
}

// bashRuns lists the Bash calls in order. A PostToolUseFailure carries no
// command, so it marks the run whose PreToolUse has the same tool_use_id (a
// failure with no such Pre in the events is dropped). A turn is the stretch
// from one typed prompt to the next; a task notification or agent message is
// a system turn and does not start one. shortcut: the store keeps 200
// characters of a command, so two long commands that differ later look equal.
func bashRuns(evs []ActivityEvent) []bashRun {
	var runs []bashRun
	byUse := map[string]int{}
	turn := 0
	for _, e := range evs {
		switch {
		case e.Kind == model.UserPromptSubmit && !message.SystemTurn(e.Prompt):
			turn++
		case e.Kind == model.PreToolUse && e.Tool == "Bash":
			if cmd := normalizeCommand(e.Command); cmd != "" {
				if e.ToolUseID != "" {
					byUse[e.ToolUseID] = len(runs)
				}
				runs = append(runs, bashRun{cmd: cmd, agent: e.Agent, turn: turn, at: e.At})
			}
		case e.Kind == model.PostToolUseFailure:
			if i, ok := byUse[e.ToolUseID]; ok {
				runs[i].failed, runs[i].reason = true, e.Note
			}
		}
	}
	return runs
}

// LoopRun is one command an agent kept running inside one owner turn.
type LoopRun struct {
	Command     string // normalized, at most 120 runes
	Count       int    // runs of it in the turn
	Fails       int    // of those, how many failed
	First, Last time.Time
	Wasted      time.Duration // from the second run to the last: the first run was not waste
	Failing     bool          // it failed at least 3 times
}

// LoopRuns finds repeated commands: the same normalized Bash command run at
// least 4 times in one owner turn by one agent, or failing (a
// PostToolUseFailure for it) at least 3 times in one. They come back in the
// order each loop began. Last is the start of the last run.
//
// Edit ping-pong (the same file edited between failing tests) is not
// detected: ActivityEvent carries no file path, since store.ActivityEvents
// reads only tool_input.command. Add tool_input.file_path there to build it.
func LoopRuns(evs []ActivityEvent) []LoopRun {
	type key struct {
		agent, cmd string
		turn       int
	}
	type group struct {
		ats   []time.Time
		fails int
	}
	var order []key
	groups := map[key]*group{}
	for _, r := range bashRuns(evs) {
		k := key{r.agent, r.cmd, r.turn}
		g := groups[k]
		if g == nil {
			g = &group{}
			groups[k] = g
			order = append(order, k)
		}
		g.ats = append(g.ats, r.at)
		if r.failed {
			g.fails++
		}
	}
	var out []LoopRun
	for _, k := range order {
		g := groups[k]
		n := len(g.ats)
		if n < loopMinRuns && g.fails < loopMinFails {
			continue
		}
		out = append(out, LoopRun{
			Command: cutRunes(k.cmd, maxLoopCommand), Count: n, Fails: g.fails,
			First: g.ats[0], Last: g.ats[n-1], Wasted: g.ats[n-1].Sub(g.ats[1]), Failing: g.fails >= loopMinFails,
		})
	}
	return out
}

// FailedCommand is one Bash call that failed.
type FailedCommand struct {
	Command string // normalized
	At      time.Time
	Reason  string // the error text ("Exit code N" for a non-zero exit)
}

// FailedCommands lists every failed Bash call (the join of a
// PostToolUseFailure to its PreToolUse that FailureKey needs), in order.
func FailedCommands(evs []ActivityEvent) []FailedCommand {
	var out []FailedCommand
	for _, r := range bashRuns(evs) {
		if r.failed {
			out = append(out, FailedCommand{Command: r.cmd, At: r.at, Reason: r.reason})
		}
	}
	return out
}

// benignPrograms exit non-zero as a routine answer (no match, a read, a test) rather than a failure to chase.
var benignPrograms = map[string]bool{"cat": true, "sed": true, "grep": true, "rg": true, "ls": true, "head": true, "tail": true, "diff": true, "test": true, "find": true, "which": true, "wc": true}

// Failure classes, checked in this order; the first match wins.
var failureClasses = []struct {
	name string
	re   *regexp.Regexp
}{
	{"commit hook", regexp.MustCompile(`\bgit commit\b`)},
	{"tests", regexp.MustCompile(`\b(go test|pytest|jest|vitest|cargo test|rspec|(npm|yarn|pnpm) (run )?test)\b`)},
	{"lint", regexp.MustCompile(`\b(golangci-lint|lint|gofumpt|staticcheck|go vet|eslint|prettier|ruff|clippy|fmt|make check(-fast|-local)?)\b`)},
	{"build", regexp.MustCompile(`\b(go build|go install|make build|tsc|cargo build|xcodebuild|swift build|(npm|yarn|pnpm) (run )?build)\b`)},
}

// FailureClass sorts a failed Bash call into commit hook, tests, lint, build or other. It is "" for a benign
// non-zero exit (a search or read program, a heredoc wrapper), which is not a failure to chase.
// shortcut: the class is a keyword match on the whole command, so "make check" reads as lint even when it ran the tests.
func FailureClass(command string) string {
	cmd := normalizeCommand(command)
	if strings.Contains(cmd, "<<") || benignPrograms[FailureKey(cmd)] {
		return ""
	}
	for _, c := range failureClasses {
		if c.re.MatchString(cmd) {
			return c.name
		}
	}
	return "other"
}

// OwnerInterrupted marks, per event in order, the owner's interrupts: a message typed while the agent was still in
// an owner turn (no Stop or StopFailure since its prompt), and a failed call whose error says the owner stopped it.
// Esc during thinking, or between calls, leaves no event and is not counted.
func OwnerInterrupted(evs []ActivityEvent) []bool {
	out := make([]bool, len(evs))
	open := false
	for i, e := range evs {
		switch {
		case e.Kind == model.UserPromptSubmit && e.Agent == "" && !message.SystemTurn(e.Prompt):
			out[i], open = open, true
		case (e.Kind == model.Stop || e.Kind == model.StopFailure) && e.Agent == "":
			open = false
		case e.Kind == model.PostToolUseFailure && strings.Contains(strings.ToLower(e.Note), "interrupt"):
			out[i] = true
		}
	}
	return out
}

// FailureKey names a failing command so the same failure groups across
// sessions: "go test ./cmd/curia -run X" is "go test", "cd x && make
// check-fast 2>&1 | tail -5" is "make check-fast", "npm run test" is "npm
// test", "./scripts/check.sh all" is "check.sh". "" for a blank command.
//
// shortcut: it keeps the program and, for the tools in keySubTools, the
// sub-command, taken from the first command of a chain; a flag that takes a
// value before the sub-command ("go -C dir test") is read wrong.
func FailureKey(command string) string {
	s := keyWrapRE.ReplaceAllString(keyLeadRE.ReplaceAllString(normalizeCommand(command), ""), "")
	if i := strings.IndexAny(s, "&;|"); i >= 0 {
		s = s[:i]
	}
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	prog := filepath.Base(f[0])
	takesScript, ok := keySubTools[prog]
	if !ok {
		return prog
	}
	var rest []string
	for _, a := range f[1:] {
		if !strings.HasPrefix(a, "-") {
			rest = append(rest, a)
		}
	}
	if len(rest) == 0 {
		return prog
	}
	if takesScript && rest[0] == "run" && len(rest) > 1 { // npm run test is npm test
		if rest = rest[1:]; rest[0] != "test" {
			return prog + " run " + rest[0]
		}
	}
	return prog + " " + rest[0]
}

var (
	keyLeadRE = regexp.MustCompile(shellLead)                                               // cd x &&, VAR=1
	keyWrapRE = regexp.MustCompile(`^(?:(?:nice(?:\s+-n\s*\d+)?|time|sudo|nohup|env)\s+)+`) // wrappers that run the real command
	// keySubTools are the programs whose first non-flag argument names the job;
	// true: "run" is followed by a script name (package managers).
	keySubTools = map[string]bool{
		"go": false, "git": false, "gh": false, "make": false, "cargo": false, "docker": false,
		"npm": true, "pnpm": true, "yarn": true, "npx": false,
	}
)

// SizeGrades are the session sizes, smallest first.
var SizeGrades = []string{"XS", "S", "M", "L", "XL"}

// SizeUnhealthy reports whether a grade is one to look at: L or XL.
func SizeUnhealthy(grade string) bool { return grade == "L" || grade == "XL" }

// SessionSize grades a session by its worst measure. Each measure, when it is
// over a limit, gives the grade of that limit; the session takes the highest:
//
//	grade            S      M      L      XL
//	cost             > $1   > $5   > $15  > $40
//	active time      > 10m  > 45m  > 2h   > 4h
//	owner messages   > 1    > 5    > 12   > 25
//	interrupts       > 0    > 2    > 5    > 10
//
// Under every S limit is XS. reasons names each measure at the session's
// grade, with its value and the limit it passed ("cost: $52.10 (over $40.00)");
// nil for XS. cost is dollars, active the time the agent worked, ownerPrompts
// the messages the owner typed and interrupts the times the owner stopped it.
func SessionSize(cost float64, active time.Duration, ownerPrompts, interrupts int) (grade string, reasons []string) {
	money := func(v float64) string { return fmt.Sprintf("$%.2f", v) }
	span := func(v float64) string { return ActivityDuration(time.Duration(v)) }
	count := func(v float64) string { return fmt.Sprintf("%.0f", v) }
	m := time.Minute
	ms := []struct {
		name   string
		value  float64
		limits [4]float64
		show   func(float64) string
	}{
		{"cost", cost, [4]float64{1, 5, 15, 40}, money},
		{"active time", float64(active), [4]float64{float64(10 * m), float64(45 * m), float64(2 * time.Hour), float64(4 * time.Hour)}, span},
		{"owner messages", float64(ownerPrompts), [4]float64{1, 5, 12, 25}, count},
		{"interrupts", float64(interrupts), [4]float64{0, 2, 5, 10}, count},
	}
	level := make([]int, len(ms))
	top := 0
	for i, x := range ms {
		for _, l := range x.limits {
			if x.value > l {
				level[i]++
			}
		}
		top = max(top, level[i])
	}
	if top == 0 {
		return SizeGrades[0], nil
	}
	for i, x := range ms {
		if level[i] == top {
			reasons = append(reasons, fmt.Sprintf("%s: %s (over %s)", x.name, x.show(x.value), x.show(x.limits[top-1])))
		}
	}
	return SizeGrades[top], reasons
}

// WaitIdle is the Wait.Kind of a plain turn end the owner has not answered;
// the other kinds are ActivityTime's WaitPermission, WaitDecision, WaitReview.
const WaitIdle = "idle"

// Wait is a stretch the session waited on the owner.
type Wait struct {
	Kind       string // WaitPermission, WaitDecision, WaitReview or WaitIdle
	Start, End time.Time
}

// OwnerWaits lists the waiting-on-me spans of a session's ClassifyActivity
// result, so it follows the same rules as every other waiting figure: an idle
// wait is capped by ActivityOpts.IdleCap, time covered by a sub-agent or a
// background command is not a wait on the owner, and a permission prompt
// lasts until the next event. Neighbors of one kind are joined.
func OwnerWaits(at ActivityTime) []Wait {
	var out []Wait
	for _, s := range at.Spans {
		if s.Class != ClassWaitingMe && s.Class != ClassIdle {
			continue
		}
		kind := s.Why
		if kind == WaitTurn || kind == "" {
			kind = WaitIdle
		}
		if n := len(out); n > 0 && out[n-1].Kind == kind && out[n-1].End.Equal(s.Start) {
			out[n-1].End = s.End
			continue
		}
		out = append(out, Wait{kind, s.Start, s.End})
	}
	return out
}
