package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/fleet"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// The data of the Today screen, for the web page and the tmux UI alike.

// todayInfo is what Today shows: the three task lists of `curia task today`
// and the agents' own work (most sessions have no task). Lists and sessions
// are uncapped; the caller caps them.
type todayInfo struct {
	Lists   taskTodayLists
	Working []model.Session // working, waiting or needing a decision, most recent first
	Ended   []model.Session // ended since yesterday, most recent first
	Longest *model.Session  // the owner's item waiting longest (MIT-462), nil when none
}

// todayCard is the "While you were away" card: ID is "away" or "gap".
type todayCard struct{ ID, Text string }

// todayData reads both halves; a failed half is empty and its error is joined in.
func todayData(ctx context.Context, st *store.Store, now time.Time) (todayInfo, error) {
	cards, err := taskCards(ctx, st, now)
	info := todayInfo{Lists: taskTodayOf(cards, now.Add(-servewebSince))}
	ss, serr := st.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	clearOverTasks(ctx, st, ss)
	for i := range ss {
		if servewebNeedsYou(ss[i]) && (info.Longest == nil || ss[i].UpdatedAt.Before(info.Longest.UpdatedAt)) {
			info.Longest = &ss[i]
		}
	}
	for _, s := range fleet.RecentFirst(ss) {
		switch {
		case s.State == model.StateEnded && !s.UpdatedAt.Before(now.Add(-servewebSince)):
			info.Ended = append(info.Ended, s)
		case servewebWorking(s) || s.State == model.StateWaiting || s.State == model.StateNeedsDecision:
			info.Working = append(info.Working, s)
		}
	}
	return info, errors.Join(err, serr)
}

// todayAwayCard is the ended away period the user has not seen, as the text
// `curia back` prints (from the same awaySummary); nil when there is none. It
// marks nothing seen: store.MarkAwayShown does.
func todayAwayCard(ctx context.Context, st *store.Store) (*todayCard, error) {
	run, ok, err := st.UnshownAway(ctx)
	if err != nil || !ok {
		return nil, err
	}
	if run.Summary == "" {
		if err = awayFinish(ctx, st, &run); err != nil {
			return nil, err
		}
	}
	return &todayCard{"away", run.Summary}, nil
}

// todayGapCard sums up the stretch from `from` to now, for a device that was away without Curia knowing.
func todayGapCard(ctx context.Context, st *store.Store, from, now time.Time) (*todayCard, error) {
	text, err := awaySummary(ctx, st, store.AwayRun{StartedAt: from, EndedAt: now, EndsAt: now.Add(time.Nanosecond)})
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	// The first line names an away period and the last says how modes were restored: neither fits a plain gap.
	return &todayCard{"gap", "Since your last visit, " + from.Local().Format("2006-01-02 15:04") + ".\n" + strings.Join(lines[1:len(lines)-1], "\n") + "\n"}, nil
}
