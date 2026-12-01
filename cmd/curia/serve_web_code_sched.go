package main

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
)

// MIT-555: "Send at…" on the Code composer. It stores an ordinary F22 schedule whose target is this one session
// (session:<id>); the monitor fires it through the normal delivery path (schedule_fire.go).

// webCodeSched is a schedule of this session shown above the composer.
type webCodeSched struct{ ID, Text, At string }

func codeSchedTarget(id string) string { return "session:" + id }

// codeResetAt is the earliest usage-window reset still ahead, plus the grace the monitor waits; zero if none is known.
func (w *serveWeb) codeResetAt(ctx context.Context, now time.Time) time.Time {
	usage, _ := w.Store.LatestUsage(ctx) // an unreadable usage table only hides the quick pick
	var out time.Time
	for _, u := range usage {
		if t := u.ResetsAt.Add(config.Default().Schedule.ResetGrace); u.ResetsAt.After(now) && (out.IsZero() || t.Before(out)) {
			out = t
		}
	}
	return out
}

// codeScheduled lists session id's active schedules, soonest first.
func (w *serveWeb) codeScheduled(ctx context.Context, id string) ([]webCodeSched, error) {
	list, err := w.Store.ListSchedules(ctx, 200)
	var out []webCodeSched
	for _, sc := range list {
		if sc.Target == codeSchedTarget(id) && sc.Status == "active" {
			out = append(out, webCodeSched{servewebText(sc.ID, 20), servewebText(sc.Text, codeMaxText), sc.NextRun.Local().Format("15:04")})
		}
	}
	return out, err
}

// codeSchedWhen resolves the quick pick or the date-time field into kind and time.
func (w *serveWeb) codeSchedWhen(ctx context.Context, pick, at string, now time.Time) (kind string, when time.Time, refusal string) {
	now = now.Local()
	switch pick {
	case "":
		pick = at
	case "tomorrow":
		pick = now.AddDate(0, 0, 1).Format("2006-01-02") + "T09:00"
	case "reset":
		if when = w.codeResetAt(ctx, now); when.IsZero() {
			return "", when, "not scheduled: no usage reset time is known yet"
		}
		return "on_reset", when, ""
	case "+30m", "+1h":
	default:
		return "", when, "not scheduled: unknown choice"
	}
	if pick == "" {
		return "", when, "not scheduled: pick a time"
	}
	when, err := scheduleParseAt(pick, now)
	if err != nil {
		return "", when, "not scheduled: pick a time in the future"
	}
	return "at", when, ""
}

// codeSchedule stores the composer's text as a schedule for session s; "replace" names the one an Edit supersedes.
func (w *serveWeb) codeSchedule(ctx context.Context, device string, s model.Session, f url.Values, now time.Time) string {
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	text, err := message.Normalize(get("text"))
	if err != nil || strings.HasPrefix(text, "/") || len([]rune(text)) > message.MaxText-40 {
		return "not scheduled: empty, a slash command, or too long"
	}
	kind, when, refusal := w.codeSchedWhen(ctx, get("when"), get("at"), now)
	if refusal != "" {
		return refusal
	}
	sc := store.Schedule{Text: text, Kind: kind, Spec: when.Format(time.RFC3339), Target: codeSchedTarget(s.ID), NextRun: when, CreatedVia: "web", CreatedAt: now}
	stored, err := w.Store.CreateSchedule(ctx, sc, scheduleMaxActive)
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "schedule", "err", sanitize.Line(err.Error(), 200))
		return servewebText("not scheduled: "+err.Error(), 300)
	}
	if replace := get("replace"); replace != "" {
		w.codeSchedCancel(ctx, s, replace)
	}
	w.record(ctx, device, s.TaskID, "scheduled "+stored.ID+" from Code", now)
	return "scheduled for " + when.Local().Format("15:04")
}

// codeSchedRoute runs /code/schedule and /code/schedule-cancel.
func (w *serveWeb) codeSchedRoute(ctx context.Context, route, device string, s model.Session, f url.Values, now time.Time) string {
	if route == "/code/schedule" {
		return w.codeSchedule(ctx, device, s, f, now)
	}
	if !w.codeSchedCancel(ctx, s, f.Get("id")) {
		return "not canceled: no such scheduled message"
	}
	return "canceled; nothing will be sent"
}

// codeSchedCancel cancels schedule id if it is one of session s's; it reports whether it did.
func (w *serveWeb) codeSchedCancel(ctx context.Context, s model.Session, id string) bool {
	sc, found, err := w.Store.GetSchedule(ctx, id)
	if err != nil || !found || sc.Target != codeSchedTarget(s.ID) {
		return false
	}
	return w.Store.UpdateScheduleStatus(ctx, id, []string{"active"}, "canceled", time.Time{}) == nil
}

// codeSendAt is the Send at date-time default: an hour from now, rounded up to the next 5 minutes, local.
func codeSendAt(now time.Time) string {
	return now.Local().Add(time.Hour + 5*time.Minute - time.Nanosecond).Truncate(5 * time.Minute).Format("2006-01-02T15:04")
}
