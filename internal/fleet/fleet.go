// Package fleet is the view over every session at once: it marks sessions
// whose pane is gone as stale, settles sessions a denial or an interrupt left
// working or waiting, ranks sessions by how much they need the user, and
// builds the status-bar badge.
package fleet

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
)

// Reconcile marks stale, with UpdatedAt now, every session that is neither
// ended nor already stale and whose non-empty Pane is not among live, or
// whose non-zero StartedAt is before the live server's start: a restarted
// server numbers its panes from %0 again, so the pane id now names another
// pane. A session with no pane (started outside tmux) is never marked stale,
// and neither is one recorded on another tmux server: its Socket is known and
// differs from the live server's, the first non-empty Socket among live
// (pane ids are reused across servers). An unknown socket on either side
// decides nothing.
// Each change goes through store.UpdateSession and re-checks the stored row,
// because a hook may have moved, restarted or ended the session since it was
// listed. It returns the distinct non-empty tmux windows of the sessions it
// marked stale, whose attention markers may now be out of date.
func Reconcile(ctx context.Context, st *store.Store, live []tmux.Pane, now time.Time) ([]string, error) {
	srv := newServer(live)
	sessions, err := st.ListSessions(ctx, store.ListFilter{})
	if err != nil {
		return nil, fmt.Errorf("fleet: reconcile: %w", err)
	}
	var windows []string
	for _, s := range sessions {
		if !srv.goneFrom(s, s.Pane) {
			continue
		}
		window, err := markStale(ctx, st, s, srv, now)
		if err != nil {
			return windows, fmt.Errorf("fleet: reconcile: %w", err)
		}
		if window != "" && !slices.Contains(windows, window) {
			windows = append(windows, window)
		}
	}
	return windows, nil
}

// Gone reports whether session s, neither ended nor stale and in a pane,
// has lost its pane on the tmux server whose panes are live: the pane is not
// listed, or s started before that server did (a restarted or another
// server numbers its panes from %0 again). It is Reconcile's rule, for
// callers that must decide without writing.
func Gone(live []tmux.Pane, s model.Session) bool {
	return newServer(live).goneFrom(s, s.Pane)
}

// OtherServer reports whether session s was recorded on another tmux server
// than the one whose panes are live: its Socket is known and differs from
// that server's, the first non-empty Socket among live. A pane of live with
// s's pane id is then not s's pane (pane ids are reused across servers). An
// unknown socket on either side is false. It is Reconcile's rule.
func OtherServer(live []tmux.Pane, s model.Session) bool {
	return newServer(live).elsewhere(s)
}

// Socket is the socket of the tmux server whose panes are live: the first
// non-empty Socket among them, "" when none reports one.
func Socket(live []tmux.Pane) string {
	return newServer(live).socket
}

// OtherSocket is OtherServer's rule for a caller that knows the socket of
// its tmux server ("" when it does not) rather than its panes: s's Socket
// is known and differs from socket. It is the one rule for telling apart
// two servers' panes with the same id; the store's SQL (EndOthersInPane,
// MarkSeen, sharesPane) repeats it.
func OtherSocket(socket string, s model.Session) bool {
	return s.Socket != "" && socket != "" && s.Socket != socket
}

// server is what Reconcile knows of the live tmux server.
type server struct {
	alive  map[string]bool
	start  time.Time // zero when no pane reported it
	socket string    // "" when no pane reported it
}

func newServer(live []tmux.Pane) server {
	srv := server{alive: make(map[string]bool, len(live))}
	for _, p := range live {
		srv.alive[p.ID] = true
		if p.ServerStart.After(srv.start) {
			srv.start = p.ServerStart
		}
		if srv.socket == "" {
			srv.socket = p.Socket
		}
	}
	return srv
}

// goneFrom reports whether s is still a live session in pane whose pane is
// gone, that is, whether s should become stale: s is not on another server,
// and pane is not on the server or s started before the server did.
func (srv server) goneFrom(s model.Session, pane string) bool {
	if s.Pane == "" || s.Pane != pane || s.State == model.StateEnded || s.State == model.StateStale {
		return false
	}
	if srv.elsewhere(s) {
		return false // on another server, whose panes were not listed
	}
	return !srv.alive[pane] || (!s.StartedAt.IsZero() && s.StartedAt.Before(srv.start))
}

// elsewhere reports whether s was recorded on another server than srv:
// both sockets are known and differ.
func (srv server) elsewhere(s model.Session) bool {
	return OtherSocket(srv.socket, s)
}

// markStale marks the session listed as stale, deciding again from the
// stored row inside the update. It returns the window of the row it marked,
// or "" when it marked none.
func markStale(ctx context.Context, st *store.Store, listed model.Session, srv server, now time.Time) (string, error) {
	var window string
	err := st.UpdateSession(ctx, listed.ID, func(cur model.Session, _ bool) model.Session {
		window = ""
		// Sessions are never deleted, so the row is found; if it were not,
		// cur has an empty ID and UpdateSession refuses to write it.
		if srv.goneFrom(cur, listed.Pane) {
			cur.State, cur.UpdatedAt = model.StateStale, now
			window = cur.TmuxWindow
		}
		return cur
	})
	if err != nil {
		return "", err
	}
	return window, nil
}

// WithReviews returns a copy of sessions in which ReviewPending is set on every session that is neither
// ended nor stale and whose TaskID is a key of pending (task id to review id). The input is not changed.
func WithReviews(sessions []model.Session, pending map[string]string) []model.Session {
	out := slices.Clone(sessions)
	for i := range out {
		_, ok := pending[out[i].TaskID]
		out[i].ReviewPending = ok && out[i].TaskID != "" &&
			out[i].State != model.StateEnded && out[i].State != model.StateStale
	}
	return out
}

// Rank groups, in order: needs_decision, waiting, review-ready (idle with
// ReviewPending, seen or not), idle-unseen, working, idle-seen, stale, then
// any state it does not know. Within a group the oldest UpdatedAt comes
// first. Rank returns a new slice; s is unchanged.
func Rank(s []model.Session) []model.Session {
	out := slices.Clone(s)
	slices.SortStableFunc(out, func(a, b model.Session) int {
		return cmp.Or(cmp.Compare(group(a), group(b)), a.UpdatedAt.Compare(b.UpdatedAt))
	})
	return out
}

// Rank groups, in order. groupJump is the last group Next jumps to.
const (
	groupNeedsDecision = iota
	groupWaiting
	groupReviewReady
	groupIdleUnseen
	groupWorking
	groupIdleSeen
	groupStale
	groupUnknown

	groupJump = groupIdleUnseen
)

func group(s model.Session) int {
	switch s.State {
	case model.StateNeedsDecision:
		return groupNeedsDecision
	case model.StateWaiting:
		return groupWaiting
	case model.StateIdle:
		if s.ReviewPending {
			return groupReviewReady
		}
		if unseen(s) {
			return groupIdleUnseen
		}
		return groupIdleSeen
	case model.StateWorking:
		return groupWorking
	case model.StateStale:
		return groupStale
	default:
		return groupUnknown
	}
}

// unseen reports whether s changed since the user last focused its pane. A
// session never focused (zero SeenAt) is unseen.
func unseen(s model.Session) bool {
	return s.SeenAt.IsZero() || s.SeenAt.Before(s.UpdatedAt)
}

// Counts is what the badge shows: open blocking tickets, waiting sessions
// and reviews, and whether auto-send has tripped off.
type Counts struct {
	Decisions, Undelivered, Waiting, Reviews int
	AutoOff                                  bool
	// Forecast is the usage warning, already rendered; empty when there is none.
	Forecast string
}

// Count counts the sessions waiting for input, whether or not they have
// been seen, and takes Decisions from openBlocking, the number of open
// blocking tickets across all sessions (Plan 2 section 4.10), not from
// needs_decision sessions, and Undelivered from undelivered, the answers
// the agents have not got yet (Ruling 89). Reviews is not counted here: the
// caller sets it from store.PendingReviews.
func Count(s []model.Session, openBlocking, undelivered int) Counts {
	c := Counts{Decisions: openBlocking, Undelivered: undelivered}
	for _, x := range s {
		if x.State == model.StateWaiting {
			c.Waiting++
		}
	}
	return c
}

// Badge renders c as "D<n> Q<n> W<n> R<n>", leaving out zero parts; it is
// the empty string when every count is zero. Q counts the answers and
// instructions not yet delivered to their agent (Ruling 89). A non-empty
// Forecast follows the counts. When AutoOff is set the last part is
// "auto-off", alone when nothing else is shown.
func Badge(c Counts) string {
	var parts []string
	for _, p := range []struct {
		letter string
		n      int
	}{{"D", c.Decisions}, {"Q", c.Undelivered}, {"W", c.Waiting}, {"R", c.Reviews}} {
		if p.n != 0 {
			parts = append(parts, fmt.Sprintf("%s%d", p.letter, p.n))
		}
	}
	if c.Forecast != "" {
		parts = append(parts, c.Forecast)
	}
	if c.AutoOff {
		parts = append(parts, "auto-off")
	}
	return strings.Join(parts, " ")
}

// Next returns the first ranked session that has a pane and is
// needs_decision, waiting, review-ready or idle-unseen, and false if there
// is none.
func Next(s []model.Session) (model.Session, bool) {
	for _, x := range Rank(s) {
		if x.Pane != "" && group(x) <= groupJump {
			return x, true
		}
	}
	return model.Session{}, false
}

// RecentFirst is the dashboard's order: the sessions waiting on an answer
// (a decision, a prompt, a review) keep Rank's order at the top, and the rest
// follow newest UpdatedAt first. A finished turn you have not looked at is not
// pinned: the owner wants the newest sessions on top, and pinning those put a
// 14-hour-old idle session first (2026-12-01). Rank, and so curia ls and
// curia next, is unchanged.
func RecentFirst(s []model.Session) []model.Session {
	out := Rank(s)
	n := 0
	for n < len(out) && group(out[n]) < groupIdleUnseen {
		n++
	}
	slices.SortStableFunc(out[n:], func(a, b model.Session) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return out
}
