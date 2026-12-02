package usage

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
)

// F27 activity time: classify a session's hook events into time per class.
// Pure; the store read is store.ActivityEvents. Classification happens at
// read time from the stored raw payloads, so rules can change and history
// is reclassified.

// Activity classes (spec F27).
const (
	ClassWaitingMe   = "waiting on me"
	ClassCoding      = "coding"
	ClassReading     = "reading"
	ClassTesting     = "testing"
	ClassBuilding    = "building"
	ClassCI          = "waiting on CI"
	ClassWaitingTask = "waiting on a task"
	ClassGit         = "git"
	ClassThinking    = "thinking"
	ClassResearching = "researching"
	ClassDriving     = "driving the app"   // screenshots, clicks, AppleScript, browser control
	ClassLooping     = "waiting in a loop" // a shell for/while/until loop or sleep: polling
	ClassOther       = "other"
	// ClassIdle is the wait after a finished turn, up to IdleCap: the agent is
	// done and nobody is blocked, so it is not agent time and not "waiting on me".
	ClassIdle = "idle"
)

// ActivityClasses lists the classes in report order.
var ActivityClasses = []string{ClassCoding, ClassReading, ClassTesting, ClassBuilding, ClassCI, ClassGit, ClassThinking, ClassResearching, ClassDriving, ClassWaitingMe, ClassWaitingTask, ClassLooping, ClassOther, ClassIdle}

// shellLead is what may come before the command a rule names: cd or export steps and VAR=value
// prefixes ("cd repo && go install" is building). 2026-12-01: these hid most of "other".
const shellLead = `^\s*((cd|pushd|export)\s+[^;&|]*?\s*(&&|;)\s*|[A-Za-z_][A-Za-z0-9_]*=\S*\s+)*`

const (
	maxActivityRules   = 64  // user rules
	maxActivityPattern = 200 // bytes of one pattern
	maxActivityCommand = 200 // runes of a Bash command that rules see
	maxActivityTool    = 100 // runes of a tool name that rules see
)

type activityRule struct {
	class      string
	tool, cmd  *regexp.Regexp // nil matches anything
	bashOnlyCm bool           // cmd is tested only against Bash commands
}

// ActivityRules is a compiled, ordered rules table. memo caches Class by tool
// and command (the regexps are the cost, and every chart tab classifies the
// same events); it is dropped when it grows past maxClassMemo.
type ActivityRules struct {
	rules []activityRule
	mu    sync.Mutex
	memo  map[[2]string]string
}

const maxClassMemo = 20000

// defaultActivityRules are the spec's defaults, in match order: CI before
// git (gh), a command that starts with git before testing (so a commit
// message cannot make it testing), testing before building (make test), and
// git after a shell separator last.
var defaultActivityRules = []config.ActivityRule{
	{Class: ClassWaitingTask, Tool: `^(Agent|Task)$`}, // the parent waits for its sub-agent
	{Class: ClassCoding, Tool: `^(Edit|Write|MultiEdit|NotebookEdit)$`},
	{Class: ClassResearching, Tool: `(?i)^(WebFetch|WebSearch|mcp__.*(context7|query-docs|search_documentation).*)$`}, // the web and doc lookups
	{Class: ClassReading, Tool: `^(Read|Grep|Glob|LS)$`},
	{Class: ClassCI, Match: `\bgh (run watch|pr checks\b.*--watch)`},
	{Class: ClassGit, Match: `^\s*(git|gh) `},
	{Class: ClassTesting, Match: `\b(go test|npm (run )?test|pytest|make (test|check)[\w-]*)\b`},
	{Class: ClassBuilding, Match: `\b(go (build|install|vet)|npm run build|make|docker build|swiftc|gofumpt|golangci-lint|staticcheck)\b`},
	{Class: ClassGit, Match: `(^|&&|;|\|)\s*(git|gh) `},
	{Class: ClassDriving, Tool: `(?i)^mcp__.*(claude-in-chrome|computer-use|computer_|Claude_Browser).*$`},
	{Class: ClassDriving, Match: shellLead + `(screencapture|osascript|cliclick)\b|\bswift\s+\S*(click|move|scroll|drag|key)\w*\.swift`},
	{Class: ClassLooping, Match: shellLead + `(for|while|until)\s|` + shellLead + `sleep\s`},
	{Class: ClassCoding, Match: shellLead + `(sed\s+(-[a-zA-Z]*i|--in-place)|perl\s+-[a-zA-Z]*i|cat\s*>|tee\s)`},
	{Class: ClassReading, Match: shellLead + `(cat|head|tail|sed|grep|rg|ls|find|wc|jq|less|tree|diff|file|stat)\b`},
}

// NewActivityRules compiles user rules (before the defaults). Go's regexp
// is RE2: matching is linear in the input, so a hostile pattern cannot
// make classification slow; the inputs are bounded as well, and the number
// and length of patterns are capped. An error names the rule and key.
func NewActivityRules(user []config.ActivityRule) (*ActivityRules, error) {
	if len(user) > maxActivityRules {
		return nil, fmt.Errorf("activity.rules: at most %d rules, got %d", maxActivityRules, len(user))
	}
	r := &ActivityRules{}
	for i, u := range user {
		if err := r.add(u, fmt.Sprintf("activity.rules[%d]", i)); err != nil {
			return nil, err
		}
	}
	for _, d := range defaultActivityRules {
		if err := r.add(d, "default rule "+d.Class); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *ActivityRules) add(c config.ActivityRule, name string) error {
	if !ValidRuleClass(c.Class) {
		return fmt.Errorf("%s.class: %q is not one of %s or a new lowercase name (letters, digits, dashes)", name, c.Class, strings.Join(ActivityClasses, ", "))
	}
	if c.Tool == "" && c.Match == "" {
		return fmt.Errorf("%s: needs tool or match", name)
	}
	rule := activityRule{class: c.Class, bashOnlyCm: true}
	for _, p := range []struct {
		key, pat string
		dst      **regexp.Regexp
	}{{"tool", c.Tool, &rule.tool}, {"match", c.Match, &rule.cmd}} {
		if p.pat == "" {
			continue
		}
		if len(p.pat) > maxActivityPattern {
			return fmt.Errorf("%s.%s: at most %d bytes", name, p.key, maxActivityPattern)
		}
		re, err := regexp.Compile(p.pat)
		if err != nil {
			return fmt.Errorf("%s.%s: not a valid regular expression: %w", name, p.key, err)
		}
		*p.dst = re
	}
	if rule.cmd != nil && rule.tool == nil { // match alone means a Bash command
		rule.tool = regexp.MustCompile(`^Bash$`)
	}
	r.rules = append(r.rules, rule)
	return nil
}

// Class returns the class of a tool call: the first rule whose tool pattern
// matches the tool name and whose match pattern matches the first 200
// characters of a Bash command. No rule: other.
func (r *ActivityRules) Class(tool, command string) string {
	tool, command = cutRunes(tool, maxActivityTool), cutRunes(command, maxActivityCommand)
	if tool != "Bash" {
		command = ""
	}
	key := [2]string{tool, command}
	r.mu.Lock()
	class, ok := r.memo[key]
	r.mu.Unlock()
	if ok {
		return class
	}
	class = r.classOf(tool, command)
	r.mu.Lock()
	if len(r.memo) >= maxClassMemo {
		r.memo = nil
	}
	if r.memo == nil {
		r.memo = map[[2]string]string{}
	}
	r.memo[key] = class
	r.mu.Unlock()
	return class
}

func (r *ActivityRules) classOf(tool, command string) string {
	for _, rule := range r.rules {
		if rule.tool != nil && !rule.tool.MatchString(tool) {
			continue
		}
		if rule.cmd != nil && !rule.cmd.MatchString(command) {
			continue
		}
		return rule.class
	}
	return ClassOther
}

func cutRunes(s string, n int) string {
	if len(s) <= n { // bytes >= runes
		return s
	}
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ActivityEvent is one stored hook event as the classifier needs it. Tool
// and Command are set on a PreToolUse only; Command is untrusted and is
// never shown or stored by activity.
type ActivityEvent struct {
	Kind          model.EventKind
	At            time.Time
	Tool, Command string
	// Agent is the agent_id a sub-agent's own event carries; "" for the
	// session's own events. Sub-agent events never move the parent's state.
	Agent string
	// Background commands (probe, Claude Code 2.1.329). On a PreToolUse:
	// Background is tool_input.run_in_background and ToolUseID the call's
	// id. On the PostToolUse (fired at once): ToolUseID and TaskID, the
	// response's backgroundTaskId. On a Stop: Listed are the ids of
	// background_tasks still running, and HasList says the field was there.
	// On a UserPromptSubmit: Prompt, its first bytes only (a task
	// notification names the finished id there). All untrusted and
	// bounded by the store read.
	Background bool
	ToolUseID  string
	TaskID     string
	Listed     []string
	HasList    bool
	Prompt     string
	// Note is a Notification's notification_type (permission_prompt, idle_prompt), or a PostToolUseFailure's error
	// text ("Exit code N" for a non-zero exit, "[Request interrupted by user...]" for an Esc), bounded.
	Note string
	// Interrupted marks a failure: a PostToolUse whose tool_response says the
	// call was interrupted, a PostToolUseFailure, or a StopFailure (MIT-437).
	Interrupted bool
}

// ActivityOpts bounds one session's classification. Since and Now clip the
// intervals (a zero Since clips nothing); Live counts the open interval up
// to Now (the session has not ended).
type ActivityOpts struct {
	IdleCap    time.Duration
	Since, Now time.Time
	Live       bool
	// Tasks are the session's sub-agent runs (start, end; a zero end is
	// still running, until Now). A capped wait that one of them covers is
	// waiting on a task, not waiting on me.
	Tasks []Span
	// Asks are the blocking decisions and pending reviews of the session
	// (Why is WaitDecision or WaitReview; a zero end is still open): a capped
	// wait one of them covers is waiting on that, not on a plain turn end.
	Asks []Span
}

// Span is a closed stretch of agent time.
type Span struct {
	Start, End time.Time
	Class      string // the activity class of the stretch
	Bash       bool   // a Bash call was in flight: the timeline draws a long one as a command
	// Why is what a waiting-on-a-task stretch waits on: WaitAgents, or
	// WaitCommand and the class of the background command.
	Why string
}

// Why values of a waiting-on-a-task span.
const (
	WaitAgents  = "agents"
	WaitCommand = "command:"
)

// Why values of a waiting-on-me span: what the owner is asked for.
const (
	WaitPermission = "permission"
	WaitDecision   = "decision"
	WaitReview     = "review"
	WaitTurn       = "turn"
)

// ActivityTime is one session's time per class and the spans it came from.
type ActivityTime struct {
	ByClass map[string]time.Duration
	Spans   []Span
	// Background is the lifetime of background commands per class, whether
	// or not the agent was working meanwhile (overlapping commands each
	// count in full); Unfinished is how many had no completion seen.
	Background map[string]time.Duration
	Unfinished int
	// Failed are the times of interrupted tool calls in the window.
	Failed []time.Time
}

// ClassifyActivity turns one session's events (in order) into time per
// class. A tool interval runs from its PreToolUse to its PostToolUse and
// parallel calls count once (first Pre to last Post, in the first call's
// class); the gap before a tool and after it is thinking; a Notification
// until the next event, and a turn end (or session start) until the next
// prompt, are waiting on me, the latter only up to IdleCap in all (a
// following idle Notification does not restart the cap).
//
// Background commands (see backgroundCommands) overlap like this: while the
// agent works (a tool, thinking) its time is that work's class and the
// command adds nothing (agent time counts once); after a turn end, time
// while a command runs is waiting on a task, not waiting on me, and it does not use up the idle cap:
// the user is not blamed for the agent waiting on its own command.
// A task notification or agent message is a system turn, not the user: it
// wakes the agent (thinking) but does not restart the idle cap.
//
// shortcut: the first event after the window start has no known earlier
// state, so the interval before it is dropped, and a command that started
// before the window is not seen; revisit if retention gets long.
func ClassifyActivity(all []ActivityEvent, rules *ActivityRules, o ActivityOpts) ActivityTime {
	var evs []ActivityEvent
	for _, e := range all {
		if e.Agent == "" {
			evs = append(evs, e)
		}
	}
	return classifyStream(evs, rules, o)
}

// classifyStream is ClassifyActivity for one agent's events (in order).
func classifyStream(evs []ActivityEvent, rules *ActivityRules, o ActivityOpts) ActivityTime {
	r := &activityRun{o: o, out: ActivityTime{ByClass: map[string]time.Duration{}, Background: map[string]time.Duration{}}}
	r.bg = backgroundCommands(evs, rules, o)
	for _, t := range o.Tasks {
		if t.End.IsZero() {
			t.End = o.Now
		}
		r.tasks = append(r.tasks, t)
	}
	for _, t := range o.Asks {
		if t.End.IsZero() {
			t.End = o.Now
		}
		r.asks = append(r.asks, t)
	}
	for _, c := range r.bg {
		a, b := laterOf(c.start, o.Since), earlierOf(c.end, o.Now)
		if b.After(a) {
			r.out.Background[c.class] += b.Sub(a)
		}
		if !c.done && c.end.After(o.Since) {
			r.out.Unfinished++
		}
	}
	for _, e := range evs {
		r.flush(e.At)
		r.step(e, rules)
	}
	if o.Live {
		r.flush(o.Now)
	}
	return r.out
}

// ClassifyAgents gives each sub-agent's own spans and failures (its tool
// calls and the gaps between them, classified as the session's are), by agent
// id. The sub-agent's time is its own work, not the parent's.
func ClassifyAgents(evs []ActivityEvent, rules *ActivityRules, o ActivityOpts) map[string]ActivityTime {
	by := map[string][]ActivityEvent{}
	for _, e := range evs {
		if e.Agent != "" {
			by[e.Agent] = append(by[e.Agent], e)
		}
	}
	out := make(map[string]ActivityTime, len(by))
	for id, es := range by {
		out[id] = classifyStream(es, rules, ActivityOpts{IdleCap: o.IdleCap, Since: o.Since, Now: o.Now})
	}
	return out
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func earlierOf(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// maxTaskID bounds a background task id (probe ids are 9 characters).
const maxTaskID = 64

// bgCommand is one background command: its lifetime and class. done says a
// completion was seen (a task notification, or a Stop that no longer lists
// it); otherwise it is unfinished.
type bgCommand struct {
	use, id, class string
	start, end     time.Time
	done           bool
}

// backgroundCommands finds a session's background commands: a PreToolUse
// with run_in_background starts one (class by the usual rules); its
// PostToolUse (same tool_use_id) names its task id; it ends at the task
// notification naming that id, else at the first Stop whose background_tasks
// no longer lists it. One with neither is unfinished and ends at the
// session's end, else now (live), else the last Stop that listed it (or the
// last event). A notification or Stop naming no known command is ignored.
func backgroundCommands(evs []ActivityEvent, rules *ActivityRules, o ActivityOpts) []*bgCommand {
	t := &bgTracker{seen: map[*bgCommand]time.Time{}, fg: map[string]string{}}
	for _, e := range evs {
		t.last = e.At
		switch {
		case e.Kind == model.PreToolUse && e.Background:
			t.cmds = append(t.cmds, &bgCommand{use: e.ToolUseID, class: rules.Class(e.Tool, e.Command), start: e.At})
		case e.Kind == model.PreToolUse && e.ToolUseID != "":
			t.fg[e.ToolUseID] = rules.Class(e.Tool, e.Command)
		case e.Kind == model.PostToolUse:
			t.named(e)
		case e.Kind == model.UserPromptSubmit && message.AgentBuilt(e.Prompt):
			t.notice(e)
		case e.Kind == model.Stop && e.HasList:
			t.stop(e)
		case e.Kind == model.SessionEnd:
			t.sessEnd = e.At
		}
	}
	for _, c := range t.cmds {
		if !c.done {
			c.end = laterOf(t.fallbackEnd(c, o), c.start)
		}
	}
	return t.cmds
}

// bgTracker is backgroundCommands' state: the commands, the last Stop that
// listed each, the session's end and its last event.
type bgTracker struct {
	cmds          []*bgCommand
	fg            map[string]string // tool_use_id to class of a call that was not started in the background
	seen          map[*bgCommand]time.Time
	sessEnd, last time.Time
}

func (t *bgTracker) find(pred func(*bgCommand) bool) *bgCommand {
	for i := len(t.cmds) - 1; i >= 0; i-- {
		if pred(t.cmds[i]) {
			return t.cmds[i]
		}
	}
	return nil
}

// named gives the command whose PostToolUse this is its task id. A call
// that began in the foreground and got a task id when it came back is one
// Claude Code moved to the background when its timeout passed
// (timedOutAfterMs): it is a command from that Post on.
func (t *bgTracker) named(e ActivityEvent) {
	if e.TaskID == "" || len(e.TaskID) > maxTaskID {
		return
	}
	if c := t.find(func(c *bgCommand) bool { return c.id == "" && c.use == e.ToolUseID }); c != nil {
		c.id = e.TaskID
	} else if class, ok := t.fg[e.ToolUseID]; ok {
		t.cmds = append(t.cmds, &bgCommand{use: e.ToolUseID, id: e.TaskID, class: class, start: e.At})
	}
}

// notice ends the command a task notification names; an unknown id is ignored.
func (t *bgTracker) notice(e ActivityEvent) {
	id := noticeTaskID(e.Prompt)
	if id == "" {
		return
	}
	if c := t.find(func(c *bgCommand) bool { return c.id == id && !c.done }); c != nil {
		c.end, c.done = e.At, true
	}
}

// stop notes which running commands a Stop lists; one it no longer lists ended.
func (t *bgTracker) stop(e ActivityEvent) {
	for _, c := range t.cmds {
		switch {
		case c.id == "" || c.done:
		case slices.Contains(e.Listed, c.id):
			t.seen[c] = e.At
		default:
			c.end, c.done = e.At, true
		}
	}
}

// fallbackEnd is where an unfinished command ends.
func (t *bgTracker) fallbackEnd(c *bgCommand, o ActivityOpts) time.Time {
	switch {
	case !t.sessEnd.IsZero():
		return t.sessEnd
	case o.Live:
		return o.Now
	case !t.seen[c].IsZero():
		return t.seen[c]
	}
	return t.last
}

// noticeTaskID is the id in a task notification's <task-id> element, within
// the bytes the store kept; "" when there is none or it is too long.
func noticeTaskID(prompt string) string {
	_, rest, ok := strings.Cut(prompt, "<task-id>")
	if !ok {
		return ""
	}
	id, _, ok := strings.Cut(rest, "</task-id>")
	if !ok || len(id) > maxTaskID {
		return ""
	}
	return id
}

// activityRun is ClassifyActivity's state: the open interval's class and
// start, the open tool calls, the idle cap left, and the background commands.
type activityRun struct {
	o              ActivityOpts
	out            ActivityTime
	bg             []*bgCommand
	tasks          []Span
	cur, toolClass string
	t              time.Time
	depth          int
	bash           bool // a Bash call is open
	capped         bool
	wake           bool // a system turn woke the capped wait: the cap is not restarted
	capLeft        time.Duration
	ask            string // why the open waiting-on-me stretch waits: WaitPermission or WaitTurn
	asks           []Span
}

// add counts [a, b) as class, clipped to the window.
func (r *activityRun) add(class string, a, b time.Time) { r.addWhy(class, "", a, b) }

// addWhy is add for a waiting-on-a-task stretch that says what it waits on;
// a foreground Agent or Task call waits on its sub-agent.
func (r *activityRun) addWhy(class, why string, a, b time.Time) {
	if class == ClassWaitingTask && why == "" {
		why = WaitAgents
	}
	if class == ClassWaitingMe && why == "" {
		why = r.ask
	}
	a, b = laterOf(a, r.o.Since), earlierOf(b, r.o.Now)
	if b.After(a) {
		r.out.ByClass[class] += b.Sub(a)
		r.out.Spans = append(r.out.Spans, Span{a, b, class, r.depth > 0 && r.bash, why})
	}
}

// flush closes the open interval at to. A capped wait (after a turn end) is
// cut at the background commands' and sub-agents' edges: where either runs
// it is waiting on a task, free of the cap; the rest is waiting on me, up
// to the cap.
func (r *activityRun) flush(to time.Time) {
	defer func() { r.t = to }()
	if r.cur == "" || !to.After(r.t) {
		return
	}
	if r.cur != ClassWaitingMe || !r.capped {
		r.addOpen(to)
		return
	}
	cuts := []time.Time{r.t, to}
	for _, s := range slices.Concat(r.bgSpans(), r.tasks, r.asks) {
		for _, p := range []time.Time{s.Start, s.End} {
			if p.After(r.t) && p.Before(to) {
				cuts = append(cuts, p)
			}
		}
	}
	slices.SortFunc(cuts, time.Time.Compare)
	for i := 1; i < len(cuts); i++ {
		a, b := cuts[i-1], cuts[i]
		covers := func(s Span) bool { return !s.Start.After(a) && !s.End.Before(b) }
		if why := r.waitWhy(covers); why != "" {
			r.addWhy(ClassWaitingTask, why, a, b)
			continue
		}
		end := a.Add(min(b.Sub(a), r.capLeft))
		r.capLeft -= end.Sub(a)
		why := r.askWhy(a, end)
		class := ClassWaitingMe
		if why == WaitTurn { // a finished turn blocks nobody
			class = ClassIdle
		}
		r.addWhy(class, why, a, end)
	}
}

// addOpen counts a non-capped interval up to to. With no hook event for more
// than IdleCap it is stuck or abandoned (an open turn nobody closed, a wait
// nobody answered): thinking ends at the last event and counts nothing, a
// wait on a Notification counts the cap only.
func (r *activityRun) addOpen(to time.Time) {
	if c := r.o.IdleCap; c > 0 && to.Sub(r.t) > c {
		switch r.cur {
		case ClassThinking:
			return
		case ClassWaitingMe:
			to = r.t.Add(c)
		}
	}
	r.add(r.cur, r.t, to)
}

// askWhy is the open decision or review that covers [a, b), else a plain turn end.
func (r *activityRun) askWhy(a, b time.Time) string {
	for _, why := range []string{WaitDecision, WaitReview} {
		if slices.ContainsFunc(r.asks, func(s Span) bool { return s.Why == why && !s.Start.After(a) && !s.End.Before(b) }) {
			return why
		}
	}
	return WaitTurn
}

// waitWhy is what a stretch is waiting on, sub-agents before background
// commands, or "" when nothing covers it.
func (r *activityRun) waitWhy(covers func(Span) bool) string {
	if slices.ContainsFunc(r.tasks, covers) {
		return WaitAgents
	}
	if i := slices.IndexFunc(r.bgSpans(), covers); i >= 0 {
		return WaitCommand + r.bgSpans()[i].Class
	}
	return ""
}

// bgSpans are the background commands as spans, for the cut points.
func (r *activityRun) bgSpans() []Span {
	out := make([]Span, 0, len(r.bg))
	for _, c := range r.bg {
		out = append(out, Span{Start: c.start, End: c.end, Class: c.class})
	}
	return out
}

// prompt is a UserPromptSubmit: the user typing, or a system turn (a task
// notification, an agent message) that wakes the agent and nobody typed.
func (r *activityRun) prompt(e ActivityEvent) {
	if !message.AgentBuilt(e.Prompt) {
		r.cur, r.capped, r.depth, r.wake = ClassThinking, false, 0, false
		return
	}
	if r.cur == ClassWaitingMe || r.cur == "" {
		r.wake = r.wake || r.capped
		r.cur, r.capped = ClassThinking, false
	}
}

// step opens the next interval for event e.
func (r *activityRun) step(e ActivityEvent, rules *ActivityRules) {
	switch e.Kind {
	case model.UserPromptSubmit:
		r.prompt(e)
	case model.PreToolUse:
		if r.depth == 0 {
			r.toolClass = rules.Class(e.Tool, e.Command)
			r.cur, r.bash = r.toolClass, false
		}
		r.bash = r.bash || e.Tool == "Bash"
		r.capped = false
		r.depth++
	case model.PostToolUse, model.PostToolUseFailure: // a failed call still ends its interval
		r.noteFailed(e)
		switch {
		case r.depth == 0: // a Post with no open Pre
		case r.depth > 1:
			r.depth--
			r.cur = r.toolClass
		default:
			r.depth = 0
			r.cur = ClassThinking
		}
	case model.Notification:
		r.notify(e)
	case model.Stop, model.StopFailure, model.SessionStart:
		r.noteFailed(e)
		if !r.wake || e.Kind == model.SessionStart {
			r.capLeft, r.wake = r.o.IdleCap, false
		}
		r.cur, r.capped, r.depth = ClassWaitingMe, true, 0
	case model.SessionEnd:
		r.cur, r.depth = "", 0
	}
}

// notify opens a wait on a Notification; one in a capped turn-end wait changes nothing.
func (r *activityRun) notify(e ActivityEvent) {
	if r.cur == ClassWaitingMe && r.capped {
		return
	}
	r.cur, r.capped, r.ask = ClassWaitingMe, false, WaitTurn
	if e.Note == "permission_prompt" {
		r.ask = WaitPermission
	}
}

// noteFailed records an interrupted PostToolUse inside the window.
func (r *activityRun) noteFailed(e ActivityEvent) {
	if e.Interrupted && !e.At.Before(r.o.Since) {
		r.out.Failed = append(r.out.Failed, e.At)
	}
}

// WallTime is the length of the union of every span of the sessions: the
// clock time with any session working.
func WallTime(ts ...ActivityTime) time.Duration {
	var spans []Span
	for _, a := range ts {
		spans = append(spans, a.Spans...)
	}
	slices.SortFunc(spans, func(a, b Span) int { return a.Start.Compare(b.Start) })
	var total time.Duration
	var end time.Time
	for _, s := range spans {
		if s.Class == ClassIdle { // nobody is working
			continue
		}
		if s.Start.Before(end) {
			s.Start = end
		}
		if s.End.After(s.Start) {
			total += s.End.Sub(s.Start)
			end = s.End
		}
	}
	return total
}

// ActivityTaskType is the first segment of the branch when it is one of
// types, else "untyped" (a spawned curia/T-<n>-<slug> branch is untyped,
// Ruling 155).
func ActivityTaskType(branch string, types []string) string {
	first, rest, ok := strings.Cut(branch, "/")
	if ok && rest != "" && slices.Contains(types, first) {
		return first
	}
	return "untyped"
}

// ActivityHeadline is the report's headline: the share of agent time spent
// waiting on me.
func ActivityHeadline(byClass map[string]time.Duration, wall time.Duration) string {
	var total time.Duration
	for c, d := range byClass {
		if c != ClassIdle {
			total += d
		}
	}
	if total <= 0 {
		return "no agent time in this window"
	}
	pct := float64(byClass[ClassWaitingMe]) * 100 / float64(total)
	return fmt.Sprintf("waiting on me: %.0f%% of %s agent time (wall %s)", pct, ActivityDuration(total), ActivityDuration(wall))
}

// ActivityBackgroundLine is one line on background commands, "" without any:
// their lifetime per class (shown beside the table because the agent may
// have worked meanwhile) and how many are unfinished.
func ActivityBackgroundLine(by map[string]time.Duration, unfinished int) string {
	var parts []string
	var total time.Duration
	for _, c := range ActivityClasses {
		if d := by[c]; d > 0 {
			parts = append(parts, c+" "+ActivityDuration(d))
			total += d
		}
	}
	if len(parts) == 0 && unfinished == 0 {
		return ""
	}
	line := fmt.Sprintf("background commands: %s (%s)", ActivityDuration(total), strings.Join(parts, ", "))
	if unfinished > 0 {
		line += fmt.Sprintf(", %d unfinished (no completion seen)", unfinished)
	}
	return line
}

// ActivityDuration is "6h 05m", or "7m" under an hour.
func ActivityDuration(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh %02dm", m/60, m%60)
}
