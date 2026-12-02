package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/transcript"
	"github.com/ZachFara/curia/internal/usage"
)

// rollupBackfillLimit bounds one run; each transcript is also size-bounded by internal/transcript.
const rollupBackfillLimit = 10 * time.Minute

func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:   "rollup-backfill",
		Short: "Fill the Charts history of days before the daily rollups from the Claude Code transcripts",
		Long: "curia rollup-backfill reads each session's transcript once and stores, for every full UTC day that has no\n" +
			"daily rollup, the agent time, tool calls and owner prompts, and shares the session's recorded cost over its days\n" +
			"by their tokens (input, cache creation and output; Curia keeps no price list). A measured row is never replaced,\n" +
			"so running it again changes nothing. It is not run by the hooks or the monitor.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			st, err := openStore(cfg)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			ctx, cancel := context.WithTimeout(cmd.Context(), rollupBackfillLimit)
			defer cancel()
			n, err := rollupBackfill(ctx, st, clock(), cfg.Activity)
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%d session-days written\n", n)
			return err
		},
	})
}

// rollupBackfill writes the missing day_rollups rows from the sessions' transcripts and returns how many it wrote.
func rollupBackfill(ctx context.Context, st *store.Store, now time.Time, act config.Activity) (int, error) {
	today := now.UTC().Truncate(oneDay)
	sessions, err := st.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return 0, err
	}
	stored, err := st.Rollups(ctx, time.Time{}, today)
	if err != nil {
		return 0, err
	}
	have := map[string]store.DayRollup{}
	for _, r := range stored {
		have[store.RollupKey(r.Day, r.SessionID)] = r
	}
	idleCap := max(cmp.Or(act.IdleCap, 30*time.Minute), time.Minute)
	var rows []store.DayRollup
	for _, s := range sessions {
		if s.TranscriptPath == "" {
			continue
		}
		if err = ctx.Err(); err != nil {
			return 0, err
		}
		var days map[time.Time]*transcript.Day
		if days, err = transcript.Days(s.TranscriptPath, idleCap); err != nil {
			return 0, err
		}
		rows = append(rows, backfillRows(s, days, have, today, usage.ActivityTaskType(s.Branch, act.TaskTypes))...)
	}
	return len(rows), st.BackfillRollups(ctx, rows)
}

// backfillRows are the rows of one session's finished days that have no cost yet. The cost the stored rows
// do not hold is shared over those days by their tokens.
func backfillRows(s model.Session, days map[time.Time]*transcript.Day, have map[string]store.DayRollup, today time.Time, kind string) []store.DayRollup {
	rest, weight := 0.0, int64(0)
	if s.CostKnown {
		rest = s.CostUSD
	}
	var todo []time.Time
	for d, v := range days {
		switch r, ok := have[store.RollupKey(d, s.ID)]; {
		case !d.Before(today):
		case ok && r.CostUSD > 0:
			rest -= r.CostUSD
		default:
			todo, weight = append(todo, d), weight+v.Weight
		}
	}
	slices.SortFunc(todo, time.Time.Compare)
	var rows []store.DayRollup
	for _, d := range todo {
		v := days[d]
		r := store.DayRollup{
			Day: d, SessionID: s.ID, Repo: s.Repo, Model: s.Model, TaskID: s.TaskID, Kind: kind,
			// The gap before an owner's prompt is idle after a finished turn, not waiting on me (MIT-634): left out.
			Seconds:   map[string]int{usage.ClassOther: int(v.Working.Seconds())},
			ToolCalls: v.ToolCalls, OwnerPrompts: v.OwnerPrompts,
		}
		if weight > 0 && rest > 0 {
			r.CostUSD = rest * float64(v.Weight) / float64(weight)
		}
		if _, stored := have[store.RollupKey(d, s.ID)]; !stored || r.CostUSD > 0 {
			rows = append(rows, r)
		}
	}
	return rows
}
