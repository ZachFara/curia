package main

import (
	"cmp"
	"context"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

const oneDay = 24 * time.Hour

// rollupRun stores a day_rollups row per session for every full UTC day after the newest stored one that
// the events still hold whole (store.RollupFrom), so the Charts have history after events are pruned.
// Running it again changes nothing; today's partial day is never stored.
func rollupRun(ctx context.Context, st *store.Store, now time.Time, act config.Activity) error {
	from, ok, err := st.RollupFrom(ctx)
	to := now.UTC().Truncate(oneDay)
	if err != nil || !ok || !from.Before(to) {
		return err
	}
	// The day before gives the state each session was in at midnight.
	since := from.Add(-oneDay)
	items, err := activityItems(ctx, st, now, since, activityRulesFor(act.Rules), max(cmp.Or(act.IdleCap, 15*time.Minute), time.Minute), act.TaskTypes, activityOpts{})
	if err != nil {
		return err
	}
	evs, err := st.ActivityEvents(ctx, since, "")
	if err != nil {
		return err
	}
	starts, err := st.SubagentStarts(ctx, from, to)
	if err != nil {
		return err
	}
	spent, err := rollupCost(ctx, st, now, from, to)
	if err != nil {
		return err
	}
	var rows []store.DayRollup
	for _, it := range items {
		for _, r := range rollupSession(it, evs[it.s.ID], from, to) {
			r.SubagentsStarted = starts[store.RollupKey(r.Day, r.SessionID)]
			r.CostUSD = spent[store.RollupKey(r.Day, r.SessionID)]
			rows = append(rows, r)
		}
	}
	return st.UpsertRollups(ctx, rows)
}

// rollupCost is what each (day, session) spent in [from, to), by store.RollupKey, from the cost samples.
func rollupCost(ctx context.Context, st *store.Store, now, from, to time.Time) (map[string]float64, error) {
	cost, err := st.CostSince(ctx, from)
	if err != nil {
		return nil, err
	}
	spent := map[string]float64{}
	for _, c := range usage.CostRises(cost, now) {
		if !c.At.Before(from) && c.At.Before(to) {
			spent[store.RollupKey(c.At, c.SessionID)] += c.CostUSD
		}
	}
	return spent, nil
}

// rollupAcc is one session-day while it is built.
type rollupAcc struct {
	store.DayRollup
	wait    time.Duration
	byClass map[string]time.Duration
	failing map[string]bool
}

// rollupSession splits one session's classified spans and its events over the UTC days in [from, to).
func rollupSession(it activityItem, evs []usage.ActivityEvent, from, to time.Time) []store.DayRollup {
	days := map[int64]*rollupAcc{}
	get := func(t time.Time) *rollupAcc {
		d := t.UTC().Truncate(oneDay)
		if d.Before(from) || !d.Before(to) {
			return nil
		}
		if days[d.Unix()] == nil {
			days[d.Unix()] = &rollupAcc{
				DayRollup: store.DayRollup{Day: d, SessionID: it.s.ID, Repo: it.s.Repo, Model: it.s.Model, TaskID: it.s.TaskID, Kind: it.typ},
				byClass:   map[string]time.Duration{}, failing: map[string]bool{},
			}
		}
		return days[d.Unix()]
	}
	for _, sp := range it.t.Spans {
		rollupSpan(sp, get)
	}
	rollupEvents(evs, get)
	out := make([]store.DayRollup, 0, len(days))
	for _, r := range days {
		r.Seconds = map[string]int{}
		for c, d := range r.byClass {
			r.Seconds[c] = int(d.Round(time.Second) / time.Second)
		}
		r.WaitPermission, r.FailingCommands = int(r.wait.Round(time.Second)/time.Second), len(r.failing)
		out = append(out, r.DayRollup)
	}
	return out
}

// rollupSpan adds one span to its days' seconds; a span that crosses midnight is split there.
func rollupSpan(sp usage.Span, get func(time.Time) *rollupAcc) {
	if sp.Class == usage.ClassIdle { // not agent time, not stored
		return
	}
	for a := sp.Start; a.Before(sp.End); {
		end := a.UTC().Truncate(oneDay).Add(oneDay)
		if sp.End.Before(end) {
			end = sp.End
		}
		if r := get(a); r != nil {
			r.byClass[sp.Class] += end.Sub(a)
			if sp.Class == usage.ClassWaitingMe && sp.Why == usage.WaitPermission {
				r.wait += end.Sub(a)
			}
		}
		a = end
	}
}

// rollupEvents counts the session's events per day. A failed call's command is the Bash command of the
// PreToolUse with the same tool_use_id, which may be on an earlier day.
func rollupEvents(evs []usage.ActivityEvent, get func(time.Time) *rollupAcc) {
	cmds := map[string]string{}
	owner := usage.OwnerInterrupted(evs)
	for i, e := range evs {
		if e.Kind == model.PreToolUse && e.Tool == "Bash" && e.ToolUseID != "" {
			cmds[e.ToolUseID] = e.Command
		}
		if r := get(e.At); r != nil {
			r.count(e, cmds[e.ToolUseID])
			if owner[i] {
				r.Interrupts++
			}
		}
	}
}

// ownerInterrupts counts the owner's interrupts in one session's events (usage.OwnerInterrupted).
func ownerInterrupts(evs []usage.ActivityEvent) int {
	n := 0
	for _, owner := range usage.OwnerInterrupted(evs) {
		if owner {
			n++
		}
	}
	return n
}

// count adds one event; cmd is the command of the Bash call the event's tool_use_id names.
func (r *rollupAcc) count(e usage.ActivityEvent, cmd string) {
	switch {
	case e.Kind == model.PreToolUse:
		r.ToolCalls++
	case e.Kind == model.PostToolUseFailure:
		r.FailedCalls++
		if cmd != "" {
			r.failing[cmd] = true
		}
	case e.Kind == model.UserPromptSubmit && !message.SystemTurn(e.Prompt):
		r.OwnerPrompts++
	case e.Kind == model.Notification && e.Note == "permission_prompt":
		r.PermissionPrompts++
	case e.Kind == model.Notification && e.Note == "idle_prompt":
		r.IdlePrompts++
	}
}
