package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/transcript"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// curia time's flags; tests reset them.
var (
	activitySince time.Duration
	activityRepo  string
	activityTask  string
	activityBy    string
	activityJSON  bool
	activityHist  bool
	activityOver  string
	activitySess  string
)

func init() {
	c := &cobra.Command{
		Use:   "time",
		Short: "Show where agent time goes, and how much is waiting on me",
		Long: "Classifies each session's time (coding, reading, testing, building, waiting on CI,\n" +
			"git, thinking, waiting on me, other) from the stored hook events and prints agent\n" +
			"time (summed over sessions) and wall time, with the share of agent time spent\n" +
			"waiting on me. --by groups by class (default), task, type (the branch prefix),\n" +
			"repo or session. Read-only; no model is called.",
		Args: cobra.NoArgs,
		RunE: runActivity,
	}
	c.Flags().DurationVar(&activitySince, "since", 24*time.Hour, "how far back to look")
	c.Flags().StringVar(&activityRepo, "repo", "", "only this repository (name or path)")
	c.Flags().StringVar(&activityTask, "task", "", "only this task, e.g. T-42")
	c.Flags().StringVar(&activityBy, "by", "class", "group by class, task, type, repo or session")
	c.Flags().BoolVar(&activityJSON, "json", false, "print one JSON object instead of text")
	c.Flags().BoolVar(&activityHist, "histogram", false, "print agent time as a text histogram")
	c.Flags().StringVar(&activityOver, "over", "", "histogram as a time series: day or hour")
	c.Flags().StringVar(&activitySess, "session", "", "only this session (agent)")
	rootCmd.AddCommand(c)
}

// activityRow is one group of the report.
type activityRow struct {
	Key         string  `json:"key"`
	AgentSecs   float64 `json:"agent_seconds"`
	WallSecs    float64 `json:"wall_seconds"`
	WaitingSecs float64 `json:"waiting_on_me_seconds"`
}

// activitySession is one session of the report.
type activitySession struct {
	ID        string             `json:"session_id"`
	TaskID    string             `json:"task_id"`
	Repo      string             `json:"repo"`
	Type      string             `json:"type"`
	AgentSecs float64            `json:"agent_seconds"`
	WallSecs  float64            `json:"wall_seconds"`
	ByClass   map[string]float64 `json:"by_class"`
	// Background is the lifetime of background commands per class (the agent
	// may have worked meanwhile); Unfinished counts those with no completion seen.
	Background map[string]float64 `json:"background_by_class"`
	Unfinished int                `json:"unfinished_background"`
}

type activityReport struct {
	Since      string             `json:"since"`
	By         string             `json:"by"`
	AgentSecs  float64            `json:"agent_seconds"`
	WallSecs   float64            `json:"wall_seconds"`
	WaitShare  *float64           `json:"waiting_on_me_share"` // null without agent time
	Headline   string             `json:"headline"`
	ByClass    map[string]float64 `json:"by_class"`
	Background map[string]float64 `json:"background_by_class"`
	Unfinished int                `json:"unfinished_background"`
	Rows       []activityRow      `json:"rows"`
	Over       string             `json:"over,omitempty"` // --over: agent seconds per bucket
	Buckets    []usage.Bucket     `json:"buckets,omitempty"`
	Sessions   []activitySession  `json:"sessions"`
}

// activityItem is one classified session.
type activityItem struct {
	s     model.Session
	typ   string
	t     usage.ActivityTime
	agent time.Duration
	// agents are the session's sub-agents' own spans and failures, by agent id.
	agents map[string]usage.ActivityTime
}

// activityOpts is the selection of curia time (its flags).
type activityOpts struct {
	Since                         time.Duration
	Repo, Task, Session, By, Over string
}

// activityBuild classifies every session with events in the window.
// rulesFor gives the rules table for a repository (see activityRulesFor).
func activityBuild(ctx context.Context, st *store.Store, now time.Time, rulesFor func(repo string) *usage.ActivityRules, idleCap time.Duration, types []string, o activityOpts) (activityReport, error) {
	since := now.Add(-o.Since)
	items, err := activityItems(ctx, st, now, since, rulesFor, idleCap, types, o)
	if err != nil {
		return activityReport{}, err
	}
	rep := activitySummarize(items, since, o.By)
	if o.Over != "" {
		rep.Over = o.Over
		rep.Buckets, err = activitySeries(items, since, now, o.Over)
	}
	return rep, err
}

// activityItems classifies every session with events since the given time
// and selected by o (the web timeline reads the same items, with an empty o).
func activityItems(ctx context.Context, st *store.Store, now, since time.Time, rulesFor func(repo string) *usage.ActivityRules, idleCap time.Duration, types []string, o activityOpts) ([]activityItem, error) {
	evs, err := st.ActivityEvents(ctx, since, "")
	if err != nil {
		return nil, err
	}
	tasks, err := st.ActivitySubagents(ctx, since)
	if err != nil {
		return nil, err
	}
	asks, err := st.ActivityAsks(ctx, since)
	if err != nil {
		return nil, err
	}
	sessions, err := st.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	subs, err := st.ListSubagents(ctx)
	if err != nil {
		return nil, err
	}
	var items []activityItem
	for _, s := range sessions {
		if len(evs[s.ID]) == 0 || !activityWanted(s, o) {
			continue
		}
		attributeAgents(evs[s.ID], s, subs[s.ID], since)
		live := s.State != model.StateEnded && s.State != model.StateStale
		it := activityItem{s: s, typ: usage.ActivityTaskType(s.Branch, types)}
		ao := usage.ActivityOpts{IdleCap: idleCap, Since: since, Now: now, Live: live, Tasks: tasks[s.ID], Asks: asks[s.ID]}
		it.t = usage.ClassifyActivity(evs[s.ID], rulesFor(s.Repo), ao)
		it.agents = usage.ClassifyAgents(evs[s.ID], rulesFor(s.Repo), ao)
		for c, d := range it.t.ByClass {
			if c != usage.ClassIdle {
				it.agent += d
			}
		}
		items = append(items, it)
	}
	return items, nil
}

// attributeAgents gives the events of a sub-agent's tool calls its agent id
// when the hook did not (Claude Code leaves agent_id off most of them): a
// call's tool_use_id is looked up in the transcripts of the session's running
// or recent sub-agents. An id found in none stays on the session.
func attributeAgents(evs []usage.ActivityEvent, s model.Session, subs []model.Subagent, since time.Time) {
	owner := map[string]string{}
	for _, r := range subs {
		if r.AgentID == "" || (!r.Running && r.EndedAt.Before(since)) {
			continue
		}
		ids, _ := transcript.ToolUseIDs(transcript.SubagentPath(s.TranscriptPath, r.AgentID)) // an unreadable transcript attributes nothing
		for _, id := range ids {
			owner[id] = r.AgentID
		}
	}
	for i := range evs {
		if evs[i].Agent == "" && evs[i].ToolUseID != "" {
			evs[i].Agent = owner[evs[i].ToolUseID]
		}
	}
}

// activitySeries is the agent seconds of all items per --over bucket.
func activitySeries(items []activityItem, since, now time.Time, over string) ([]usage.Bucket, error) {
	var spans []usage.Span
	for _, it := range items {
		spans = append(spans, it.t.Spans...)
	}
	return usage.SpanSeries(spans, over, since, now)
}

// activityWanted applies --repo, --task and --session.
func activityWanted(s model.Session, o activityOpts) bool {
	return (o.Repo == "" || s.Repo == o.Repo || filepath.Base(s.Repo) == o.Repo) &&
		(o.Task == "" || s.TaskID == o.Task) && (o.Session == "" || s.ID == o.Session)
}

// activitySummarize totals the items and groups them by by.
func activitySummarize(items []activityItem, since time.Time, by string) activityReport {
	rep := activityReport{Since: since.UTC().Format(time.RFC3339), By: by, ByClass: map[string]float64{}, Background: map[string]float64{}, Rows: []activityRow{}, Sessions: []activitySession{}}
	byClass, bgClass := map[string]time.Duration{}, map[string]time.Duration{}
	var all []usage.ActivityTime
	var agent time.Duration
	for _, it := range items {
		sec := activitySession{
			ID: it.s.ID, TaskID: it.s.TaskID, Repo: it.s.Repo, Type: it.typ, ByClass: map[string]float64{}, Background: map[string]float64{}, Unfinished: it.t.Unfinished,
			AgentSecs: it.agent.Seconds(), WallSecs: usage.WallTime(it.t).Seconds(),
		}
		for c, d := range it.t.ByClass {
			byClass[c] += d
			sec.ByClass[c] = d.Seconds()
		}
		for c, d := range it.t.Background {
			bgClass[c] += d
			sec.Background[c] = d.Seconds()
		}
		rep.Unfinished += it.t.Unfinished
		rep.Sessions = append(rep.Sessions, sec)
		all = append(all, it.t)
		agent += it.agent
	}
	wall := usage.WallTime(all...)
	rep.AgentSecs, rep.WallSecs = agent.Seconds(), wall.Seconds()
	if agent > 0 {
		share := byClass[usage.ClassWaitingMe].Seconds() / agent.Seconds()
		rep.WaitShare = &share
	}
	for c, d := range bgClass {
		rep.Background[c] = d.Seconds()
	}
	rep.Headline = usage.ActivityHeadline(byClass, wall)
	for _, c := range usage.ActivityClasses {
		if d := byClass[c]; d > 0 {
			rep.ByClass[c] = d.Seconds()
			if by == "class" {
				rep.Rows = append(rep.Rows, activityRow{Key: c, AgentSecs: d.Seconds()})
			}
		}
	}
	if by != "class" {
		rep.Rows = activityGroups(items, by)
	}
	return rep
}

// activityGroups groups the items by, largest agent time first.
func activityGroups(items []activityItem, by string) []activityRow {
	groups := map[string][]usage.ActivityTime{}
	rows := map[string]*activityRow{}
	for _, it := range items {
		key := map[string]string{"task": it.s.TaskID, "type": it.typ, "repo": it.s.Repo, "session": it.s.ID}[by]
		if key == "" {
			key = "-"
		}
		if rows[key] == nil {
			rows[key] = &activityRow{Key: key}
		}
		rows[key].AgentSecs += it.agent.Seconds()
		rows[key].WaitingSecs += it.t.ByClass[usage.ClassWaitingMe].Seconds()
		groups[key] = append(groups[key], it.t)
	}
	out := make([]activityRow, 0, len(rows))
	for k, r := range rows {
		r.WallSecs = usage.WallTime(groups[k]...).Seconds()
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b activityRow) int {
		return cmp.Or(cmp.Compare(b.AgentSecs, a.AgentSecs), cmp.Compare(a.Key, b.Key))
	})
	return out
}

func runActivity(cmd *cobra.Command, _ []string) error {
	if !slices.Contains([]string{"class", "task", "type", "repo", "session"}, activityBy) {
		return fmt.Errorf("--by %q: want class, task, type, repo or session", activityBy)
	}
	if activityOver != "" && !activityHist {
		return fmt.Errorf("--over needs --histogram")
	}
	if activitySince <= 0 {
		return fmt.Errorf("--since %v: must be above zero", activitySince)
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if _, err = usage.NewActivityRules(cfg.Activity.Rules); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	rep, err := activityBuild(cmd.Context(), st, clock(), activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes,
		activityOpts{Since: activitySince, Repo: activityRepo, Task: activityTask, Session: activitySess, By: activityBy, Over: activityOver})
	if err != nil {
		return err
	}
	if activityJSON {
		return writeJSON(cmd.OutOrStdout(), rep, "  ")
	}
	if activityHist {
		return activityPrintHist(cmd.OutOrStdout(), rep)
	}
	return activityPrint(cmd.OutOrStdout(), rep)
}

// activityPrintHist draws the rows (and with --over the series) as bars of agent time.
func activityPrintHist(w io.Writer, rep activityReport) error {
	h := usage.Hist{By: rep.By, Over: rep.Over, Buckets: rep.Buckets}
	for _, r := range rep.Rows {
		h.Rows = append(h.Rows, usage.HistRow{Key: r.Key, Value: r.AgentSecs})
	}
	for _, l := range h.Lines(histWidth(), func(v float64) string { return usage.ActivityDuration(time.Duration(v * float64(time.Second))) }) {
		if _, err := fmt.Fprintln(w, l); err != nil {
			return err
		}
	}
	return nil
}

func activityPrint(w io.Writer, rep activityReport) error {
	_, _ = fmt.Fprintln(w, rep.Headline)
	if len(rep.Rows) == 0 {
		return nil
	}
	bg := map[string]time.Duration{}
	for c, sec := range rep.Background {
		bg[c] = time.Duration(sec * float64(time.Second))
	}
	if line := usage.ActivityBackgroundLine(bg, rep.Unfinished); line != "" {
		_, _ = fmt.Fprintln(w, line)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "%s\tAGENT\tWALL\tWAITING ON ME\n", map[string]string{"class": "CLASS", "task": "TASK", "type": "TYPE", "repo": "REPO", "session": "SESSION"}[rep.By])
	for _, r := range rep.Rows {
		wall, waiting := "", ""
		if rep.By != "class" {
			wall = usage.ActivityDuration(time.Duration(r.WallSecs * float64(time.Second)))
			waiting = fmt.Sprintf("%.0f%%", r.WaitingSecs*100/max(r.AgentSecs, 1))
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", ui.Cell(r.Key), usage.ActivityDuration(time.Duration(r.AgentSecs*float64(time.Second))), wall, waiting)
	}
	return tw.Flush()
}

// activityRepoRules returns the repository's own rules (F28) that may be
// added after the user's: each one compiled alone, those that fail dropped
// with a finding, the total capped at the user-rule limit. It never errors.
func activityRepoRules(user []config.ActivityRule, root string) ([]config.ActivityRule, []string) {
	rules, problems := config.RepoActivityRules(root)
	var ok []config.ActivityRule
	for i, r := range rules {
		if len(user)+len(ok) >= activityMaxRules {
			problems = append(problems, "repository config: activity rules over the limit of "+strconv.Itoa(activityMaxRules)+" ignored")
			break
		}
		if _, err := usage.NewActivityRules([]config.ActivityRule{r}); err != nil {
			problems = append(problems, fmt.Sprintf("repository config: activity rule %d ignored: %s", i, sanitize.Line(err.Error(), 200)))
			continue
		}
		ok = append(ok, r)
	}
	return ok, problems
}

// activityRulesFor is activityBuild's rulesFor: the user's rules, then the
// rules of the repository's own .curia/config.toml, for that repository only.
// activityRulesCache shares compiled rules (and their classification memo)
// between the chart tabs, which each classify the same events.
var activityRulesCache sync.Map // by the rules' text

func activityRulesFor(user []config.ActivityRule) func(string) *usage.ActivityRules {
	byRepo := map[string]*usage.ActivityRules{}
	return func(repo string) *usage.ActivityRules {
		if r, ok := byRepo[repo]; ok {
			return r
		}
		extra, _ := activityRepoRules(user, config.FindRepoRoot(repo))
		all := append(slices.Clone(user), extra...)
		key := fmt.Sprint(all)
		v, ok := activityRulesCache.Load(key)
		if !ok {
			r, err := usage.NewActivityRules(all)
			if err != nil { // cannot happen: every rule compiled alone and the total is capped
				r, _ = usage.NewActivityRules(user)
			}
			v, _ = activityRulesCache.LoadOrStore(key, r)
		}
		r, _ := v.(*usage.ActivityRules)
		byRepo[repo] = r
		return r
	}
}

// activityMaxRules is usage's cap on user rules (64); the repository's rules
// share it, so the table the classifier compiles never exceeds it.
const activityMaxRules = 64
