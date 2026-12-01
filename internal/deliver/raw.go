package deliver

import (
	"context"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
)

// Raw types text, as it is, into the pane of session id and presses Enter: what
// the user typed, or a slash command such as /model, which Claude Code runs
// only when nothing is put in front of it (Message labels its text). Several
// lines are pasted as one prompt. It makes the typing path's checks (the
// session is live, on this server, and a capture shows the empty prompt, so a
// working or busy agent is refused) but not its store claim. shortcut: no
// claim, so a Stop hook may type a queued message at the same moment; the pane
// check is the guard, upgrade if that ever shows. It returns why nothing was typed, or "".
func Raw(ctx context.Context, st *store.Store, tm tmux.Client, log *slog.Logger, id, text string, now time.Time) string {
	r := &delivery{st: st, tm: tm, log: log, now: now, agentsOK: true}
	return r.raw(ctx, id, text)
}

// RawOrBusy is Raw that also says whether the refusal was the pane's (busy
// working, a prompt open, a draft in the box): the session is live, so the
// caller may queue the text for the agent's next stop instead.
func RawOrBusy(ctx context.Context, st *store.Store, tm tmux.Client, log *slog.Logger, id, text string, now time.Time) (busy bool, why string) {
	return (&delivery{st: st, tm: tm, log: log, now: now, midTurn: true}).rawOrBusy(ctx, id, text)
}

// SlashOrBusy is RawOrBusy for a slash command: never typed mid-turn (Claude
// Code runs it only from an idle, empty box), so a busy refusal means the
// caller holds it (a KindCommand message) for the monitor to type later.
func SlashOrBusy(ctx context.Context, st *store.Store, tm tmux.Client, log *slog.Logger, id, text string, now time.Time) (busy bool, why string) {
	return (&delivery{st: st, tm: tm, log: log, now: now, agentsOK: true}).rawOrBusy(ctx, id, text)
}

func (r *delivery) rawOrBusy(ctx context.Context, id, text string) (busy bool, why string) {
	sess, why := r.rawTarget(ctx, id)
	if why != "" {
		return false, why
	}
	if why = r.paneRefusal(ctx, id, sess); why != "" {
		return true, why
	}
	return false, r.rawType(ctx, sess, id, text)
}

// raw is RawOrBusy's typing for a caller that does not type mid-turn.
func (r *delivery) raw(ctx context.Context, id, text string) string {
	sess, why := r.rawTarget(ctx, id)
	if why == "" {
		why = r.paneRefusal(ctx, id, sess)
	}
	if why != "" {
		return why
	}
	return r.rawType(ctx, sess, id, text)
}

// rawType types text into the pane of sess, which the caller has checked.
func (r *delivery) rawType(ctx context.Context, sess model.Session, id, text string) string {
	tm, log := r.tm, r.log
	send := tm.SendKeys
	if strings.Contains(text, "\n") || utf8.RuneCountInString(text) < 2 { // SendKeys types one line of two characters or more
		send = tm.Paste
	}
	if err := send(ctx, sess.Pane, text); err != nil {
		log.Warn("deliver: raw typing failed", "id", id, "pane", sess.Pane, "err", err.Error())
		return "typing failed: " + errText(err)
	}
	return ""
}

// Interrupt presses Escape in the pane of session id while it is working, the
// way a user stops a turn. It returns why nothing was sent, or "".
func Interrupt(ctx context.Context, st *store.Store, tm tmux.Client, log *slog.Logger, id string, now time.Time) string {
	r := &delivery{st: st, tm: tm, log: log, now: now}
	sess, why := r.rawTarget(ctx, id)
	if why == "" && sess.State != model.StateWorking {
		why = "the agent is not working; nothing sent"
	}
	if why != "" {
		return why
	}
	if err := tm.Press(ctx, sess.Pane, "Escape"); err != nil {
		log.Warn("deliver: interrupt failed", "id", id, "pane", sess.Pane, "err", err.Error())
		return "interrupt failed: " + errText(err)
	}
	return ""
}

// Key presses one named key (see tmux.Client.Press) in the pane of session id.
// Unlike Raw it does not look at the prompt: keys are how a dialog is answered.
// It returns why nothing was sent, or "".
func Key(ctx context.Context, st *store.Store, tm tmux.Client, log *slog.Logger, id, key string, now time.Time) string {
	r := &delivery{st: st, tm: tm, log: log, now: now}
	sess, why := r.rawTarget(ctx, id)
	if why != "" {
		return why
	}
	if err := tm.Press(ctx, sess.Pane, key); err != nil {
		log.Warn("deliver: key failed", "id", id, "pane", sess.Pane, "err", err.Error())
		return "key failed: " + errText(err)
	}
	return ""
}

// rawTarget reconciles with the live panes and returns session id if it is
// live, in a pane of this server; else why not.
func (r *delivery) rawTarget(ctx context.Context, id string) (model.Session, string) {
	if why := r.reconcile(ctx, item{id: id}); why != "" {
		return model.Session{}, why
	}
	sess, found, err := r.st.GetSession(ctx, id)
	switch {
	case err != nil:
		return sess, "could not read the session"
	case !found || sess.Pane == "" || sess.State == model.StateEnded || sess.State == model.StateStale:
		return sess, "the session is not live"
	}
	return sess, r.serverRefusal(id, sess)
}

// Dialog is a numbered dialog on a pane, such as a permission prompt: its
// question, the options as shown, and the one the cursor is on (1-based).
type Dialog struct {
	Question string
	Body     []string // what is being approved: the lines between the dialog's top rule and its question
	Options  []string
	Selected int
}

// dialogBody reads up from line i to the dialog's top rule: what the dialog asks to approve.
func dialogBody(lines []string, i int) []string {
	var body []string
	for n := 0; i >= 0 && n < dialogBodyMax && !dialogRule(lines[i], '─'); i, n = i-1, n+1 {
		if l := sanitize.Line(lines[i], 200); l != "" && !dialogRule(l, '╌') {
			body = append([]string{l}, body...)
		}
	}
	return body
}

// dialogBodyMax bounds how far above the question the dialog body is read.
const dialogBodyMax = 30

// dialogRule reports whether l is a horizontal rule drawn with r (the dialog's top border, or a dashed
// rule around a preview).
func dialogRule(l string, r rune) bool {
	l = strings.TrimSpace(l)
	return l != "" && strings.Trim(l, string(r)) == ""
}

var dialogOption = regexp.MustCompile(`^\s*(❯)?\s*(\d+)\. +(.+?)\s*$`)

// ParseDialog reads a numbered dialog (options 1., 2., ...) off a capture,
// or reports false. The text is cleaned.
func ParseDialog(screen string) (Dialog, bool) {
	lines := strings.Split(screen, "\n")
	var d Dialog
	first := -1
	for i, l := range lines {
		m := dialogOption.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		if n == 1 { // a list starts: the last one on screen is the dialog
			d, first = Dialog{}, i
		}
		if first < 0 || n != len(d.Options)+1 {
			continue
		}
		d.Options = append(d.Options, sanitize.Line(m[3], 160))
		if m[1] != "" {
			d.Selected = len(d.Options)
		}
	}
	if len(d.Options) < 2 || d.Selected == 0 {
		return Dialog{}, false
	}
	i := first - 1
	for ; i >= 0 && d.Question == ""; i-- {
		d.Question = sanitize.Line(lines[i], 200)
	}
	d.Body = dialogBody(lines, i)
	return d, true
}

// Choose picks option n of the dialog on the pane of session id: the cursor
// moves to it with Up or Down and Enter confirms, so the key is never a
// guess about what a digit does. It refuses unless the pane shows a dialog
// (Esc to cancel and the like) with an option n. It returns why not, or "".
func Choose(ctx context.Context, st *store.Store, tm tmux.Client, log *slog.Logger, id string, n int, now time.Time) string {
	r := &delivery{st: st, tm: tm, log: log, now: now}
	sess, why := r.rawTarget(ctx, id)
	if why != "" {
		return why
	}
	cctx, cancel := context.WithTimeout(ctx, tmuxTimeout)
	capt, err := tm.CapturePane(cctx, sess.Pane)
	cancel()
	if err != nil || capt.Synchronized {
		return "could not read the agent's pane; nothing sent"
	}
	d, ok := ParseDialog(capt.Screen)
	if !ok || readCapture(capt) != promptDialog || n < 1 || n > len(d.Options) {
		return "the agent's pane shows no such choice; nothing sent"
	}
	keys := []string{"Enter"}
	for i := d.Selected; i != n; {
		if i < n {
			keys, i = append([]string{"Down"}, keys...), i+1
		} else {
			keys, i = append([]string{"Up"}, keys...), i-1
		}
	}
	if err := tm.Press(ctx, sess.Pane, keys...); err != nil {
		return "choosing failed: " + errText(err)
	}
	return ""
}
