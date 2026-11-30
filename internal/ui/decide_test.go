package ui_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/ui"
)

// tooSoon is the notice for a key ignored because it came too soon
// (Ruling 88, defect 11: it does not say the queue changed).
const tooSoon = "too soon; pause, then press again"

// decideNow is the fixed clock of the decide view tests.
var decideNow = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

// answerCall is one call of fakeDecideSource.Answer.
type answerCall struct {
	id string
	a  model.Answer
}

// fakeDecideSource serves tickets and records answers. An answered ticket
// leaves the queue, as it does in the store.
type fakeDecideSource struct {
	mu        sync.Mutex
	tickets   []model.Ticket
	err       error // returned by Tickets when set
	answerErr error // returned by Answer when set
	note      string
	answers   []answerCall
	reads     int
}

func (f *fakeDecideSource) Tickets(context.Context) ([]model.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.err != nil {
		return nil, f.err
	}
	return slices.Clone(f.tickets), nil
}

func (f *fakeDecideSource) Answer(_ context.Context, id string, a model.Answer) (model.Outcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, answerCall{id, a})
	if f.answerErr != nil {
		return model.Outcome{}, f.answerErr
	}
	i := slices.IndexFunc(f.tickets, func(t model.Ticket) bool { return t.ID == id })
	if i < 0 {
		return model.Outcome{}, errors.New("not found")
	}
	d := f.tickets[i].Decision
	f.tickets = slices.Delete(f.tickets, i, i+1)
	d.AnswerKey, d.Answer, d.Status = a.Key, a.Text, model.StatusAnswered
	return model.Outcome{Decision: d, Note: f.note}, nil
}

func (f *fakeDecideSource) set(ts ...model.Ticket) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tickets = slices.Clone(ts) // Answer deletes in place
}

func (f *fakeDecideSource) calls() []answerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.answers)
}

// ticket returns open ticket D-n of session "S1" in repo /src/curia with
// options A, B and C, B recommended.
func ticket(n int, mode model.Mode, rev model.Reversibility) model.Ticket {
	id := "D-" + strconv.Itoa(n)
	t := model.Ticket{Decision: model.Decision{
		N: int64(n), ID: id, SessionID: "S1", Repo: "/src/curia",
		Question: "Where should " + id + " keep the job queue?",
		Context:  "The worker restarts often.",
		Options: []model.Option{
			{Key: "A", Label: "Postgres table", Tradeoffs: "one more table to migrate"},
			{Key: "B", Label: "Redis queue", Tradeoffs: "a new service to run"},
			{Key: "C", Label: "Files on disk", Tradeoffs: "no locking across hosts"},
		},
		Recommendation: "B",
		Rationale:      "Redis is already deployed for caching.",
		Reversibility:  rev,
		Mode:           mode,
		Scope:          model.ScopeTask,
		Status:         model.StatusOpen,
		CreatedAt:      decideNow.Add(-time.Duration(10-n) * time.Minute),
	}}
	if mode == model.ModeAssume {
		t.Assumption = "Redis queue"
	}
	return t
}

func assumeTickets(n int) []model.Ticket {
	var ts []model.Ticket
	for i := 1; i <= n; i++ {
		ts = append(ts, ticket(i, model.ModeAssume, model.ReversCheap))
	}
	return ts
}

var popup = ui.DecideOptions{Via: model.AnsweredPopup}

// testClock is the clock of the model under test.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func (c *testClock) advance(d time.Duration) { c.set(c.now().Add(d)) }

// decideClock is the clock of every model newDecide returns; newDecide
// sets it to decideNow.
var decideClock testClock

// keyGap is how far dpress moves the clock before each key: the pace of a
// person reading, longer than the quiet period after an answer (2 s).
const keyGap = 2500 * time.Millisecond

// newDecide returns a decide view over src after its first refresh, with
// the clock moved on by keyGap: the first ticket has been read.
func newDecide(t *testing.T, src *fakeDecideSource, opts ui.DecideOptions) tea.Model {
	t.Helper()
	decideClock.set(decideNow)
	m := reload(t, ui.NewDecide(src, decideClock.now, opts))
	decideClock.advance(keyGap)
	return m
}

// reload runs a refresh like the one Init starts and feeds its result back;
// the refresh must schedule the next one.
func reload(t *testing.T, m tea.Model) tea.Model {
	t.Helper()
	cmd := m.Init()
	if cmd == nil {
		t.Fatal("Init returned no command")
	}
	m, next := m.Update(cmd())
	if next == nil {
		t.Fatal("refresh did not schedule the next one")
	}
	return m
}

func dkey(k string) tea.KeyMsg {
	switch k {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case " ":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
}

func paste(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true}
}

// send feeds each message in turn and runs the commands it returns (the
// answer and the refresh after it) to completion.
func send(t *testing.T, m tea.Model, msgs ...tea.Msg) tea.Model {
	t.Helper()
	for _, msg := range msgs {
		var cmd tea.Cmd
		m, cmd = m.Update(msg)
		m = drive(t, m, cmd)
	}
	return m
}

func drive(t *testing.T, m tea.Model, cmd tea.Cmd) tea.Model {
	t.Helper()
	for steps := 0; cmd != nil; steps++ {
		if steps > 10 {
			t.Fatal("commands did not settle")
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				m = drive(t, m, c)
			}
			return m
		case tea.QuitMsg, ui.DecideClosedMsg:
			return m
		default:
			m, cmd = m.Update(msg)
		}
	}
	return m
}

// dpress sends keys (see dkey) through send, keyGap apart.
func dpress(t *testing.T, m tea.Model, keys ...string) tea.Model {
	t.Helper()
	for _, k := range keys {
		decideClock.advance(keyGap)
		m = send(t, m, dkey(k))
	}
	return m
}

func lastLine(m tea.Model) string {
	lines := strings.Split(m.View(), "\n")
	return lines[len(lines)-1]
}

func wantCalls(t *testing.T, src *fakeDecideSource, want ...answerCall) {
	t.Helper()
	if got := src.calls(); !slices.Equal(got, want) {
		t.Errorf("Answer calls = %+v, want %+v", got, want)
	}
}

// markedOptions are the lines of view drawn as the recommended option: a
// number, a space and the mark.
func markedOptions(view string) []string {
	var out []string
	for _, l := range strings.Split(view, "\n") {
		if len(l) > 2 && l[0] >= '1' && l[0] <= '4' && l[1] == ' ' && l[2] == '*' {
			out = append(out, l)
		}
	}
	return out
}

func TestDecideListsTicketsInSourceOrder(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap), ticket(1, model.ModeBlocking, model.ReversCostly),
		ticket(2, model.ModeBlocking, model.ReversCheap))
	m := newDecide(t, src, popup)
	lines := strings.Split(m.View(), "\n")
	if lines[0] != "3 open · 2 blocking" {
		t.Errorf("header = %q, want %q", lines[0], "3 open · 2 blocking")
	}
	for i, want := range []string{"D-3 a", "D-1 B", "D-2 B"} {
		if !strings.Contains(lines[1+i], want) {
			t.Errorf("queue line %d = %q, want it to hold %q", i, lines[1+i], want)
		}
	}
	if !strings.HasPrefix(lines[1], ">") || strings.HasPrefix(lines[2], ">") {
		t.Errorf("selection mark not on the first ticket only:\n%s", m.View())
	}
	for _, want := range []string{"9m", "curia", "Where should D-1 keep the job queue?"} {
		if !strings.Contains(lines[2], want) {
			t.Errorf("queue line %q lacks %q", lines[2], want)
		}
	}
}

func TestDecideShowsSelectedTicket(t *testing.T) {
	tk := ticket(1, model.ModeBlocking, model.ReversCostly)
	tk.Scope = model.ScopeRepo
	tk.CacheExpiresAt = decideNow.Add(12*time.Minute + 30*time.Second)
	tk.CacheRebuildUSD = 1.68
	src := &fakeDecideSource{}
	src.set(tk, ticket(2, model.ModeBlocking, model.ReversCheap))
	view := newDecide(t, src, popup).View()
	for _, want := range []string{
		"Where should D-1 keep the job queue?",
		"answer within 12m to keep cache warm (rebuild ≈ $1.68)",
		"costly · blocking · scope repo",
		"The worker restarts often.",
		"1  A  Postgres table", "2 *B  Redis queue", "3  C  Files on disk",
		"one more table to migrate", "a new service to run",
		"Redis is already deployed for caching.",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	if got := markedOptions(view); !slices.Equal(got, []string{"2 *B  Redis queue"}) {
		t.Errorf("marked options = %q, want only B", got)
	}
	if s := lastLine(newDecide(t, src, popup)); !strings.Contains(s, "enter=B recommended") {
		t.Errorf("keys line %q does not name the key Enter sends", s)
	}
	if strings.Contains(view, "assumes:") {
		t.Errorf("blocking ticket shows an assumption:\n%s", view)
	}
}

func TestDecideShowsAssumptionAndDiffers(t *testing.T) {
	tk := ticket(3, model.ModeAssume, model.ReversCheap)
	tk.DiffersFrom, tk.DiffersWhy = "D-12", "this repo has no Redis"
	src := &fakeDecideSource{}
	src.set(tk)
	view := newDecide(t, src, popup).View()
	for _, want := range []string{"assumes: Redis queue", "differs from D-12: this repo has no Redis", "cheap · assume · scope task"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
}

func TestNumberKeyAnswers(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	dpress(t, m, "2")
	wantCalls(t, src, answerCall{"D-3", model.Answer{Key: "B", Via: model.AnsweredPopup}})

	src = &fakeDecideSource{}
	src.set(ticket(1, model.ModeBlocking, model.ReversCostly))
	m = newDecide(t, src, ui.DecideOptions{Via: model.AnsweredSSH})
	dpress(t, m, "2", "enter")
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "B", Via: model.AnsweredSSH}})
}

func TestNumberBeyondOptionsIgnored(t *testing.T) {
	tk := ticket(3, model.ModeAssume, model.ReversCheap)
	tk.Options = tk.Options[:2]
	src := &fakeDecideSource{}
	src.set(tk)
	m := newDecide(t, src, popup)
	dpress(t, m, "4", "3")
	wantCalls(t, src)
}

func TestEnterAcceptsRecommendation(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap))
	dpress(t, newDecide(t, src, popup), "enter")
	wantCalls(t, src, answerCall{"D-3", model.Answer{Key: "B", Via: model.AnsweredPopup}})
}

func TestFreeTextAnswer(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap), ticket(4, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "w", "use the", " ", "queue")
	if s := lastLine(m); !strings.Contains(s, "use the queue") {
		t.Errorf("status line %q does not show the text being typed", s)
	}
	m = dpress(t, m, "enter")
	wantCalls(t, src, answerCall{"D-3", model.Answer{Text: "use the queue", Via: model.AnsweredPopup}})

	m = dpress(t, m, "j", "k") // the queue changed under the answer; move to read it
	dpress(t, m, "w", "never mind", "esc", "1")
	if got := src.calls(); len(got) != 2 || got[1].a.Key != "A" {
		t.Errorf("after Esc, calls = %+v, want only the earlier answer and option A", got)
	}
}

func TestFreeTextBackspaceAndEmptyEnter(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "w", "enter") // nothing typed: nothing to send, the input stays open
	wantCalls(t, src)
	dpress(t, m, "nox", "backspace", "enter")
	wantCalls(t, src, answerCall{"D-3", model.Answer{Text: "no", Via: model.AnsweredPopup}})
}

func TestStagedReasoningAndScopeTravel(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "r", "because", "enter", "s", "s")
	view := m.View()
	for _, want := range []string{"staged reasoning: because", "staged scope: repo"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	dpress(t, m, "1")
	wantCalls(t, src, answerCall{"D-3", model.Answer{Key: "A", Reasoning: "because", Scope: model.ScopeRepo, Via: model.AnsweredPopup}})
}

func TestScopeCycles(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	dpress(t, m, "s", "s", "s", "s", "1") // task, repo, global, back to the ticket's own
	wantCalls(t, src, answerCall{"D-3", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

func TestMovingDropsStaged(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(1, model.ModeBlocking, model.ReversCostly), ticket(3, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "r", "why not", "enter", "s", "j")
	if strings.Contains(m.View(), "staged") {
		t.Errorf("staged reasoning or scope still shown after moving:\n%s", m.View())
	}
	dpress(t, m, "1")
	wantCalls(t, src, answerCall{"D-3", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

func TestIrreversibleNeedsConfirmation(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeBlocking, model.ReversIrreversible), ticket(8, model.ModeBlocking, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "2", "enter")
	wantCalls(t, src)
	if s := lastLine(m); s != "answer D-9 with B? y sends, any other key cancels" {
		t.Errorf("status line = %q, want the confirmation", s)
	}
	m = dpress(t, m, "y")
	wantCalls(t, src, answerCall{"D-9", model.Answer{Key: "B", Via: model.AnsweredPopup}})

	m = dpress(t, m, "1", "enter", "n")
	if got := src.calls(); len(got) != 1 {
		t.Errorf("calls = %+v after n, want only the confirmed one", got)
	}
	if s := lastLine(m); !strings.Contains(s, "canceled") {
		t.Errorf("status line = %q, want the cancel shown", s)
	}
}

func TestIrreversibleFreeTextNeedsConfirmation(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeAssume, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "w", "keep it", "enter")
	wantCalls(t, src)
	if s := lastLine(m); !strings.HasPrefix(s, "answer D-9 with") || !strings.Contains(s, "keep it") {
		t.Errorf("status line = %q, want the confirmation", s)
	}
	dpress(t, m, "y")
	wantCalls(t, src, answerCall{"D-9", model.Answer{Text: "keep it", Via: model.AnsweredPopup}})
}

func TestBlockingAnswerPromptsForReasoning(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(1, model.ModeBlocking, model.ReversCostly), ticket(2, model.ModeBlocking, model.ReversCostly),
		ticket(3, model.ModeBlocking, model.ReversCostly))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "1")
	wantCalls(t, src)
	if s := lastLine(m); !strings.Contains(s, "reasoning for A") {
		t.Errorf("status line = %q, want the reasoning input", s)
	}
	m = dpress(t, m, "because", "enter")
	want := []answerCall{{"D-1", model.Answer{Key: "A", Reasoning: "because", Via: model.AnsweredPopup}}}
	wantCalls(t, src, want...)

	m = dpress(t, m, "1", "enter")
	want = append(want, answerCall{"D-2", model.Answer{Key: "A", Via: model.AnsweredPopup}})
	wantCalls(t, src, want...)

	m = dpress(t, m, "1", "esc")
	wantCalls(t, src, want...)
	if s := lastLine(m); !strings.Contains(s, "canceled") {
		t.Errorf("status line = %q, want the cancel shown", s)
	}

	// Reasoning staged first: the answer is sent at once.
	dpress(t, m, "r", "staged", "enter", "3")
	want = append(want, answerCall{"D-3", model.Answer{Key: "C", Reasoning: "staged", Via: model.AnsweredPopup}})
	wantCalls(t, src, want...)
}

func TestRefreshNeverRedirectsAnAnswer(t *testing.T) {
	src := &fakeDecideSource{}
	ts := assumeTickets(3)
	src.set(ts...)
	m := newDecide(t, src, popup)
	m = dpress(t, m, "j") // D-2
	src.set(ts[0], ts[2])
	m = reload(t, m)
	if !strings.Contains(strings.Split(m.View(), "\n")[2], "> D-3") {
		t.Fatalf("cursor did not move to D-3:\n%s", m.View())
	}
	m = dpress(t, m, "1")
	wantCalls(t, src)
	if s := lastLine(m); s != "queue changed; press again" {
		t.Errorf("status line = %q, want the notice", s)
	}
	dpress(t, m, "1")
	wantCalls(t, src, answerCall{"D-3", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

func TestRefreshNeverRedirectsOtherAnswerKeys(t *testing.T) {
	for _, keys := range [][]string{{"enter"}, {"w"}} {
		src := &fakeDecideSource{}
		ts := assumeTickets(2)
		src.set(ts...)
		m := newDecide(t, src, popup)
		src.set(ts[1])
		m = reload(t, m)
		m = dpress(t, m, keys...)
		wantCalls(t, src)
		if s := lastLine(m); s != "queue changed; press again" {
			t.Errorf("%v: status line = %q, want the notice", keys, s)
		}
	}
}

func TestRefreshReplacingTicketNeedsSecondPress(t *testing.T) {
	src := &fakeDecideSource{}
	tk := ticket(1, model.ModeAssume, model.ReversCheap)
	src.set(tk)
	m := newDecide(t, src, popup)
	changed := tk
	changed.Options = slices.Clone(tk.Options)
	changed.Options[0].Label = "Drop the queue"
	src.set(changed)
	m = reload(t, m)
	m = dpress(t, m, "1")
	wantCalls(t, src)
	if s := lastLine(m); s != "queue changed; press again" {
		t.Errorf("status line = %q, want the notice", s)
	}

	// A ticket appearing in an empty queue is new on screen too.
	src = &fakeDecideSource{}
	m = newDecide(t, src, popup)
	src.set(tk)
	m = reload(t, m)
	m = dpress(t, m, "enter")
	wantCalls(t, src)
	dpress(t, m, "enter")
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "B", Via: model.AnsweredPopup}})
}

// An answer waiting for reasoning or confirmation is never sent once a
// refresh has taken its ticket off the screen.
func TestRefreshNeverRedirectsPendingAnswer(t *testing.T) {
	for _, tc := range []struct {
		rev  model.Reversibility
		keys []string // the answer up to the last key
		last string
	}{
		{model.ReversCostly, []string{"1", "because"}, "enter"},
		{model.ReversIrreversible, []string{"1", "enter"}, "y"},
	} {
		src := &fakeDecideSource{}
		a, b := ticket(1, model.ModeBlocking, tc.rev), ticket(2, model.ModeBlocking, tc.rev)
		src.set(a, b)
		m := newDecide(t, src, popup)
		m = dpress(t, m, tc.keys...)
		src.set(b)
		m = reload(t, m)
		m = dpress(t, m, tc.last)
		wantCalls(t, src)
		if s := lastLine(m); s != "queue changed; press again" {
			t.Errorf("%s: status line = %q, want the notice", tc.rev, s)
		}
	}
}

func TestSelectionFollowsTicketAcrossReorder(t *testing.T) {
	src := &fakeDecideSource{}
	ts := assumeTickets(3)
	src.set(ts...)
	m := newDecide(t, src, popup)
	m = dpress(t, m, "j") // D-2
	src.set(ts[2], ts[0], ts[1])
	m = reload(t, m)
	if !strings.Contains(strings.Split(m.View(), "\n")[3], "> D-2") {
		t.Errorf("selection did not follow D-2:\n%s", m.View())
	}
	dpress(t, m, "1")
	wantCalls(t, src, answerCall{"D-2", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

func TestOutcomeShownAndQueueRefreshed(t *testing.T) {
	src := &fakeDecideSource{note: "session is working; the answer is queued"}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m = dpress(t, m, "2")
	if s := lastLine(m); s != "D-1 answered: B · session is working; the answer is queued" {
		t.Errorf("status line = %q, want the outcome note", s)
	}
	if src.reads != 2 {
		t.Errorf("Tickets read %d times, want 2 (the load and after the answer)", src.reads)
	}
	if lines := strings.Split(m.View(), "\n"); lines[0] != "1 open · 0 blocking" || strings.Contains(lines[1], "D-1") {
		t.Errorf("answered ticket still queued:\n%s", m.View())
	}

	src.note = ""
	m = dpress(t, m, "1")
	if s := lastLine(m); s != "D-2 answered: A · delivered" {
		t.Errorf("status line = %q, want the delivered outcome", s)
	}
}

func TestAnswerErrorShown(t *testing.T) {
	src := &fakeDecideSource{answerErr: errors.New("store: decision is not open")}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m, cmd := m.Update(dkey("1"))
	if cmd == nil {
		t.Fatal("answer key started no answer")
	}
	m, cmd = m.Update(cmd())
	if s := lastLine(m); !strings.Contains(s, "store: decision is not open") {
		t.Errorf("status line = %q, want the error", s)
	}
	m = drive(t, m, cmd) // the refresh after a failed answer keeps the error
	if s := lastLine(m); !strings.Contains(s, "store: decision is not open") {
		t.Errorf("status line = %q after the refresh, want the error", s)
	}
	if !strings.Contains(m.View(), "D-3 a") {
		t.Errorf("queue gone after the error:\n%s", m.View())
	}
}

func TestDecideSourceErrorKeepsTickets(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	src.err = errors.New("database is locked")
	m = reload(t, m)
	if !strings.Contains(m.View(), "D-3 a") || !strings.Contains(lastLine(m), "database is locked") {
		t.Errorf("want the queue kept and the error shown:\n%s", m.View())
	}
	dpress(t, m, "1") // the ticket on screen did not change
	wantCalls(t, src, answerCall{"D-3", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

func TestDecideTickRefreshes(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := ui.NewDecide(src, decideClock.now, popup)
	m2, tick := m.Update(m.Init()())
	if tick == nil {
		t.Fatal("refresh scheduled no tick")
	}
	src.set(assumeTickets(1)...)
	m2, refresh := m2.Update(ui.DecideTick)
	if refresh == nil {
		t.Fatal("tick started no refresh")
	}
	m2, _ = m2.Update(refresh())
	if strings.Contains(m2.View(), "D-2") {
		t.Errorf("tick did not re-read the source:\n%s", m2.View())
	}
}

func TestSessionFilter(t *testing.T) {
	a, b, c := ticket(1, model.ModeBlocking, model.ReversCheap), ticket(2, model.ModeBlocking, model.ReversCheap),
		ticket(3, model.ModeAssume, model.ReversCheap)
	b.SessionID = "S2"
	src := &fakeDecideSource{}
	src.set(a, b, c)
	view := newDecide(t, src, ui.DecideOptions{SessionID: "S2", Via: model.AnsweredPopup}).View()
	if !strings.HasPrefix(view, "1 open · 1 blocking\n") {
		t.Errorf("header wrong:\n%s", view)
	}
	if !strings.Contains(view, "D-2") || strings.Contains(view, "D-1") || strings.Contains(view, "D-3") {
		t.Errorf("view does not show only S2's ticket:\n%s", view)
	}
}

func TestEmbeddedCloseSendsMessage(t *testing.T) {
	for _, k := range []string{"q", "esc"} {
		src := &fakeDecideSource{}
		src.set(assumeTickets(1)...)
		m := newDecide(t, src, ui.DecideOptions{Embedded: true, Via: model.AnsweredPopup})
		_, cmd := m.Update(dkey(k))
		if cmd == nil {
			t.Fatalf("embedded %q: no command", k)
		}
		if _, ok := cmd().(ui.DecideClosedMsg); !ok {
			t.Errorf("embedded %q: command is not DecideClosedMsg", k)
		}
		m = newDecide(t, src, popup)
		_, cmd = m.Update(dkey(k))
		if cmd == nil {
			t.Fatalf("%q: no command", k)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("%q: command is not tea.Quit", k)
		}
	}
	src := &fakeDecideSource{}
	m := newDecide(t, src, ui.DecideOptions{Embedded: true})
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Error("ctrl+c did nothing")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("ctrl+c did not quit")
	}
}

func TestEscInsideInputDoesNotClose(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(1)...)
	m := newDecide(t, src, popup)
	for _, open := range []string{"w", "r"} {
		m = dpress(t, m, open)
		var cmd tea.Cmd
		m, cmd = m.Update(dkey("esc"))
		if cmd != nil {
			t.Errorf("%q then Esc returned a command", open)
		}
	}
}

func TestEmptyQueue(t *testing.T) {
	src := &fakeDecideSource{}
	m := newDecide(t, src, popup)
	view := m.View()
	if !strings.HasPrefix(view, "0 open · 0 blocking\n") || !strings.Contains(view, "no open decisions") {
		t.Errorf("empty view wrong:\n%s", view)
	}
	dpress(t, m, "1", "2", "enter", "w", "x", "enter", "y")
	wantCalls(t, src)
}

func TestTicketTextCannotDrawEscapes(t *testing.T) {
	const evil = "\x1b[2J\x1b]0;x\x07\u202e"
	tk := ticket(1, model.ModeAssume, model.ReversCheap)
	tk.Question = "Q" + evil + "\nQ2"
	tk.Context = "C" + evil + "\nC2"
	tk.Rationale = "R" + evil + "\nR2"
	tk.Assumption = "A" + evil + "\nA2"
	tk.Options[0].Label = "L" + evil + "\nL2"
	tk.Options[0].Key = "K" + evil
	tk.Options[0].Tradeoffs = "T" + evil + "\nT2"
	tk.Repo = "/src/re" + evil + "po"
	tk.DiffersFrom, tk.DiffersWhy = "D-5"+evil, "W"+evil+"\nW2"
	src := &fakeDecideSource{}
	src.set(tk)
	m := newDecide(t, src, popup)
	m = dpress(t, m, "r", "x"+evil, "enter")
	src.answerErr = errors.New("bad" + evil)
	m = dpress(t, m, "1")
	view := m.View()
	for _, bad := range []string{"\x1b", "\x07", "\u202e"} {
		if strings.Contains(view, bad) {
			t.Errorf("view contains %q:\n%q", bad, view)
		}
	}
	lines := strings.Split(view, "\n")
	if !strings.Contains(lines[1], "D-1") || !strings.Contains(lines[1], "Q Q2") {
		t.Errorf("queue line = %q, want the question on one line", lines[1])
	}
	if lines[2] != "" {
		t.Errorf("line after the queue = %q, want the blank separator", lines[2])
	}
}

// checkFits checks that view fits size and keeps its header and the
// selected first queue line on screen.
func checkFits(t *testing.T, name, view string, size tea.WindowSizeMsg) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) > size.Height {
		t.Errorf("%s: %d lines, want at most %d", name, len(lines), size.Height)
	}
	for _, l := range lines {
		if w := lipgloss.Width(l); w > size.Width {
			t.Errorf("%s: line is %d cells: %q", name, w, l)
		}
	}
	if lines[0] != "2 open · 1 blocking" {
		t.Errorf("%s: header = %q", name, lines[0])
	}
	if !strings.Contains(lines[1], "> D-1 B") {
		t.Errorf("%s: first queue line = %q", name, lines[1])
	}
}

func TestDecideNarrowWidth(t *testing.T) {
	long := ticket(1, model.ModeBlocking, model.ReversCostly)
	long.Question = strings.Repeat("Should the queue live in a much longer named place? ", 3)
	long.Context = strings.Repeat("context words go on and on here. ", 30)
	long.Rationale = strings.Repeat("because reasons ", 40)
	long.Repo = "/src/a-repository-with-a-really-long-name"
	long.Options[0].Label = strings.Repeat("label ", 13)
	long.Options[1].Tradeoffs = strings.Repeat("tradeoff ", 30)
	long.Options = append(long.Options, model.Option{Key: "superlon", Label: "x", Tradeoffs: strings.Repeat("y", 300)})
	long.CacheExpiresAt, long.CacheRebuildUSD = decideNow.Add(3*time.Minute), 12.5
	src := &fakeDecideSource{}
	src.set(long, ticket(2, model.ModeAssume, model.ReversCheap))
	for _, size := range []tea.WindowSizeMsg{{Width: 40, Height: 30}, {Width: 40, Height: 12}, {Width: 100, Height: 50}} {
		m := newDecide(t, src, popup)
		m, _ = m.Update(size)
		for _, state := range [][]string{nil, {"r", "typed text"}, {"esc", "1", "typed text"}} {
			m = dpress(t, m, state...)
			checkFits(t, fmt.Sprintf("%dx%d %q", size.Width, size.Height, state), m.View(), size)
		}
	}
	m := newDecide(t, src, popup)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 30})
	view := m.View()
	for _, want := range []string{"1  A  label", "2 *B  Redis queue", "3  C  Files on disk", "4  superlon  x"} {
		if !strings.Contains(view, want) {
			t.Errorf("at 40x30 the options are not readable; lacks %q:\n%s", want, view)
		}
	}
}

func TestPasteIsNotACommand(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeAssume, model.ReversIrreversible), ticket(8, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	for _, p := range []string{"1", "2", "w", "j", "s", "r"} {
		m = send(t, m, paste(p))
	}
	if _, cmd := m.Update(paste("q")); cmd != nil {
		t.Error("pasted q returned a command")
	}
	m = send(t, m, paste("\r")) // a pasted line break is not Enter
	wantCalls(t, src)
	if v := m.View(); strings.Contains(v, "staged") || !strings.Contains(strings.Split(v, "\n")[1], "> D-9") {
		t.Errorf("a paste acted as a key:\n%s", v)
	}
	m = dpress(t, m, "1") // asks to confirm
	m = send(t, m, paste("y"))
	wantCalls(t, src)
	m = dpress(t, m, "w")
	m = send(t, m, paste("pasted text"))
	dpress(t, m, "enter", "y")
	wantCalls(t, src, answerCall{"D-9", model.Answer{Text: "pasted text", Via: model.AnsweredPopup}})
}

func TestInputCaps(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(3, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "r")
	m = send(t, m, paste(strings.Repeat("r", 1200)))
	m = dpress(t, m, "enter", "w", strings.Repeat("x", 600))
	m = send(t, m, paste("more"))
	dpress(t, m, "enter")
	got := src.calls()
	if len(got) != 1 {
		t.Fatalf("calls = %d, want 1", len(got))
	}
	if n := utf8.RuneCountInString(got[0].a.Text); n != 500 {
		t.Errorf("answer text has %d runes, want 500", n)
	}
	if n := utf8.RuneCountInString(got[0].a.Reasoning); n != 1000 {
		t.Errorf("reasoning has %d runes, want 1000", n)
	}
}

// Ruling 66: a move and an answer key typed together never answer the
// ticket the move brought on screen.
func TestDecideBurstMoveThenAnswerIgnored(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m = send(t, m, dkey("j2")) // one message with both runes
	wantCalls(t, src)
	if s := lastLine(m); s != tooSoon {
		t.Errorf("status line = %q, want the notice", s)
	}
	dpress(t, m, "2")
	wantCalls(t, src, answerCall{"D-2", model.Answer{Key: "B", Via: model.AnsweredPopup}})
}

// A read that finishes after a newer one is not shown: the answered ticket
// does not come back.
func TestDecideStaleRefreshIgnored(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	stale := m.Init()() // read while D-1 is still open
	m = dpress(t, m, "1")
	m, _ = m.Update(stale)
	if lines := strings.Split(m.View(), "\n"); lines[0] != "1 open · 0 blocking" {
		t.Errorf("stale read shown:\n%s", m.View())
	}
}

// Reasoning typed while a refresh replaced the ticket is not staged for the
// new one.
func TestReasoningTypedForReplacedTicketNotStaged(t *testing.T) {
	src := &fakeDecideSource{}
	ts := assumeTickets(2)
	src.set(ts...)
	m := newDecide(t, src, popup)
	m = dpress(t, m, "r", "for D-1")
	src.set(ts[1])
	m = reload(t, m)
	m = dpress(t, m, "enter")
	if s := lastLine(m); s != "queue changed; press again" {
		t.Errorf("status line = %q, want the notice", s)
	}
	if strings.Contains(m.View(), "staged") {
		t.Errorf("reasoning staged on the new ticket:\n%s", m.View())
	}
}

// Closing while an answer is in flight waits for it, so a delivery is not
// cut short.
func TestCloseWaitsForAnswerInFlight(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m, answer := m.Update(dkey("1"))
	m, cmd := m.Update(dkey("q"))
	if cmd != nil {
		t.Fatal("q closed with an answer in flight")
	}
	if s := lastLine(m); s != "closing once the answer is sent" {
		t.Errorf("status line = %q", s)
	}
	_, cmd = m.Update(answer())
	if cmd == nil {
		t.Fatal("no close after the answer")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("did not quit after the answer")
	}
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// A second answer key while the first answer is in flight sends nothing.
func TestNoSecondAnswerWhileSending(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m, answer := m.Update(dkey("1"))
	m, cmd := m.Update(dkey("2"))
	if cmd != nil {
		t.Error("second answer key started a command")
	}
	if s := lastLine(m); s != "still sending the last answer" {
		t.Errorf("status line = %q", s)
	}
	drive(t, m, answer)
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// Item 1: the answered ticket leaves the queue when its answer returns, not
// when the next read lands.
func TestAnsweredTicketLeavesAtOnce(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m, answer := m.Update(dkey("1"))
	m, _ = m.Update(answer()) // the refresh it starts has not landed
	if lines := strings.Split(m.View(), "\n"); lines[0] != "1 open · 0 blocking" || !strings.Contains(lines[1], "> D-2") {
		t.Errorf("answered ticket still on screen:\n%s", m.View())
	}
	decideClock.advance(keyGap)
	m, answer = m.Update(dkey("1"))
	if answer == nil {
		t.Fatal("no answer for D-2")
	}
	drive(t, m, answer)
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}},
		answerCall{"D-2", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// Item 1: a read started before an answer returned, landing after it, does
// not put the answered ticket back.
func TestReadIssuedBeforeAnswerDropped(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m, read := m.Update(ui.DecideTick)
	stale := read() // D-1 still open when read
	m, answer := m.Update(dkey("1"))
	m, _ = m.Update(answer())
	m, _ = m.Update(stale)
	if lines := strings.Split(m.View(), "\n"); lines[0] != "1 open · 0 blocking" || strings.Contains(lines[1], "D-1") {
		t.Errorf("stale read put D-1 back:\n%s", m.View())
	}
}

// Item 2: a confirmation is never given by a "y" in the same key message
// that opened it.
func TestBurstNeverConfirms(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeAssume, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m = send(t, m, dkey("1y"))
	wantCalls(t, src)
	if s := lastLine(m); s != "answer D-9 with A? y sends, any other key cancels" {
		t.Errorf("status line = %q, want the confirmation still asked", s)
	}
	m = send(t, m, dkey("yy")) // a burst while the prompt is open cancels it
	wantCalls(t, src)
	if s := lastLine(m); s != "answer canceled" {
		t.Errorf("status line = %q, want the cancel", s)
	}
	m = dpress(t, m, "1")
	dpress(t, m, "y")
	wantCalls(t, src, answerCall{"D-9", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// Item 2: once a rune of a burst opens a prompt, the rest of the burst is
// dropped.
func TestBurstStopsAtPrompt(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(1, model.ModeBlocking, model.ReversCostly), ticket(2, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m = send(t, m, dkey("1because"))
	if s := lastLine(m); s != "reasoning for A (enter sends): _" {
		t.Errorf("status line = %q, want an empty reasoning prompt", s)
	}
	m = dpress(t, m, "esc")
	m = send(t, m, dkey("wj2"))
	if s := lastLine(m); s != "answer (enter sends): _" {
		t.Errorf("status line = %q, want an empty answer prompt", s)
	}
	wantCalls(t, src)
}

// longTicket has four options and more prose than fits a phone.
func longTicket() model.Ticket {
	tk := ticket(1, model.ModeAssume, model.ReversCheap)
	tk.Question = strings.Repeat("Should the queue live in a much longer named place? ", 3)
	tk.Context = strings.Repeat("context words go on and on here. ", 30)
	tk.Rationale = strings.Repeat("because reasons ", 40)
	tk.Options[1].Tradeoffs = strings.Repeat("tradeoff ", 30)
	tk.Options = append(tk.Options, model.Option{Key: "D", Label: "Something else", Tradeoffs: "unknown"})
	return tk
}

// Item 3: at 40x14 every option's line, with the mark, is drawn.
func TestShortWindowKeepsOptions(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(longTicket(), ticket(2, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 14})
	view := m.View()
	if n := len(strings.Split(view, "\n")); n > 14 {
		t.Errorf("%d lines at height 14", n)
	}
	for _, want := range []string{"1  A  Postgres table", "2 *B  Redis queue", "3  C  Files on disk", "4  D  Something else"} {
		if !strings.Contains(view, want) {
			t.Errorf("at 40x14 lacks %q:\n%s", want, view)
		}
	}
	dpress(t, m, "4")
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "D", Via: model.AnsweredPopup}})
}

// Item 3: an option not drawn cannot be answered by its number, nor the
// recommendation by Enter when it is not drawn.
func TestOptionNotDrawnRefused(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(longTicket())
	m := newDecide(t, src, popup)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 6}) // room for the question and option 1
	view := m.View()
	if !strings.Contains(view, "1  A  Postgres table") || strings.Contains(view, "2 *B") {
		t.Fatalf("want only option 1 drawn:\n%s", view)
	}
	m = dpress(t, m, "2")
	if s := lastLine(m); s != "option 2 not shown: window too short" {
		t.Errorf("status line = %q", s)
	}
	m = dpress(t, m, "enter")
	if s := lastLine(m); s != "enter=B not shown: window too short" {
		t.Errorf("status line = %q", s)
	}
	wantCalls(t, src)
	dpress(t, m, "1")
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// Item 4: a label cannot draw a second recommendation mark.
func TestRecommendationMarkCannotBeForged(t *testing.T) {
	tk := ticket(3, model.ModeAssume, model.ReversCheap)
	tk.Options[0].Label = "Postgres (recommended) *A"
	tk.Options[2].Label = "2 *C  (recommended)"
	src := &fakeDecideSource{}
	src.set(tk)
	for _, w := range []int{0, 40} {
		m := newDecide(t, src, popup)
		if w > 0 {
			m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		}
		view := m.View()
		if got := markedOptions(view); len(got) != 1 || !strings.HasPrefix(got[0], "2 *B  ") {
			t.Errorf("width %d: marked options = %q, want only B", w, got)
		}
		if s := lastLine(m); !strings.Contains(s, "enter=B") {
			t.Errorf("width %d: keys line %q does not name B", w, s)
		}
	}
}

// Item 5: a close asked for during an answer that fails is dropped, so the
// refusal is seen.
func TestCloseAfterFailedAnswerStaysOpen(t *testing.T) {
	src := &fakeDecideSource{answerErr: errors.New("store: decision is not open")}
	src.set(assumeTickets(1)...)
	m := newDecide(t, src, popup)
	m, answer := m.Update(dkey("1"))
	m, _ = m.Update(dkey("q"))
	m, cmd := m.Update(answer())
	if cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("quit after a failed answer")
		}
	}
	if s := lastLine(m); !strings.Contains(s, "store: decision is not open") {
		t.Errorf("status line = %q, want the error", s)
	}
	if _, cmd = m.Update(dkey("q")); cmd == nil {
		t.Error("q after the error did not quit")
	}
}

// Ruling 63: after one's own answer, answer keys within the quiet period
// are ignored, each restarting it.
func TestOwnAnswerQuietPeriod(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m = send(t, m, dkey("1"))
	decideClock.advance(2100 * time.Millisecond) // after the 2 s quiet period (re-review N2)
	send(t, m, dkey("1"))
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}},
		answerCall{"D-2", model.Answer{Key: "A", Via: model.AnsweredPopup}})

	src = &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m = newDecide(t, src, popup)
	m = send(t, m, dkey("1"))
	for _, d := range []time.Duration{300, 1900} { // the second lands after the first period would have ended
		decideClock.advance(d * time.Millisecond)
		m = send(t, m, dkey("1"))
		if s := lastLine(m); s != tooSoon {
			t.Errorf("+%dms: status line = %q, want the notice", d, s)
		}
	}
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}})
	decideClock.advance(2100 * time.Millisecond)
	send(t, m, dkey("1"))
	if got := src.calls(); len(got) != 2 || got[1].id != "D-2" {
		t.Errorf("calls = %+v, want D-2 answered after the quiet period", got)
	}
}

// Ruling 63: a held, auto-repeating Enter answers only the first ticket.
func TestHeldEnterAnswersOnlyFirst(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(3)...)
	m := newDecide(t, src, popup)
	for range 6 {
		m = send(t, m, dkey("enter"))
		decideClock.advance(100 * time.Millisecond)
	}
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "B", Via: model.AnsweredPopup}})
}

// Ruling 63: a change the user did not cause, during the quiet period,
// still needs its own ignored press after the period.
func TestRefreshChangeDuringQuietNeedsOwnPress(t *testing.T) {
	src := &fakeDecideSource{}
	ts := assumeTickets(3)
	src.set(ts...)
	m := newDecide(t, src, popup)
	m = send(t, m, dkey("1")) // D-2 now shown
	decideClock.advance(100 * time.Millisecond)
	src.set(ts[2]) // D-2 withdrawn
	m = reload(t, m)
	decideClock.advance(100 * time.Millisecond)
	m = send(t, m, dkey("1")) // in the quiet period: ignored, restarts it
	decideClock.advance(2100 * time.Millisecond)
	m = send(t, m, dkey("1")) // after it: ignored for the change
	if s := lastLine(m); s != "queue changed; press again" {
		t.Errorf("status line = %q, want the notice:\n%s", s, m.View())
	}
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}})
	decideClock.advance(750 * time.Millisecond) // the ignored press started a quiet period (Ruling 68)
	send(t, m, dkey("1"))
	if got := src.calls(); len(got) != 2 || got[1].id != "D-3" {
		t.Errorf("calls = %+v, want D-3 answered", got)
	}
}

// Minor: a refused answer keeps what was typed.
func TestRefusedAnswerKeepsTyping(t *testing.T) {
	src := &fakeDecideSource{answerErr: errors.New("database is locked")}
	src.set(ticket(1, model.ModeBlocking, model.ReversCostly))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "1", "because", "enter")
	if !strings.Contains(m.View(), "staged reasoning: because") {
		t.Errorf("reasoning not kept after the refusal:\n%s", m.View())
	}
	m = dpress(t, m, "w", "my words", "enter")
	m = dpress(t, m, "w")
	if s := lastLine(m); !strings.Contains(s, "my words") {
		t.Errorf("status line = %q, want the refused text back", s)
	}
	src.answerErr = nil
	dpress(t, m, "esc", "1") // reasoning still staged: sent at once
	got := src.calls()
	if last := got[len(got)-1]; last.a.Key != "A" || last.a.Reasoning != "because" {
		t.Errorf("last call = %+v, want A with the kept reasoning", last)
	}
}

// Minor: at 40 columns the confirmation leads with what y does, and the
// keys line shows r, s and q.
func TestNarrowStatusLines(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeAssume, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 30})
	for _, want := range []string{"enter=B", "r:", "s:", "q:"} {
		if s := lastLine(m); !strings.Contains(s, want) {
			t.Errorf("keys line %q lacks %q", s, want)
		}
	}
	m = dpress(t, m, "2")
	if s := lastLine(m); !strings.HasPrefix(s, "y sends: D-9 B") {
		t.Errorf("confirmation = %q, want it to lead with y sends", s)
	}
}

// Ruling 66: a "y" sooner than the dwell after the confirmation opened
// cancels it, even as a message of its own.
func TestConfirmNeedsDwell(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeAssume, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m = send(t, m, dkey("enter"), dkey("y")) // e.g. "\ry" in one SSH segment
	wantCalls(t, src)
	if s := lastLine(m); s != "answer canceled" {
		t.Errorf("status line = %q, want the cancel", s)
	}
	decideClock.advance(750 * time.Millisecond) // not a repeat of the first Enter (Ruling 88)
	m = send(t, m, dkey("enter"))
	decideClock.advance(250 * time.Millisecond)
	send(t, m, dkey("y"))
	wantCalls(t, src, answerCall{"D-9", model.Answer{Key: "B", Via: model.AnsweredPopup}})
}

// Ruling 66: the reasoning prompt of a blocking ticket does not let "1\ry"
// through either.
func TestConfirmNeedsDwellAfterReasoning(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeBlocking, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m = send(t, m, dkey("1"), dkey("enter"), dkey("y"))
	wantCalls(t, src)
	// The Enter came inside the dwell of the reasoning input, so it was
	// ignored (Ruling 88) and the "y" was typed into the input.
	if s := lastLine(m); s != "reasoning for B (enter sends): y_" && s != "reasoning for A (enter sends): y_" {
		t.Errorf("status line = %q, want the reasoning input holding y", s)
	}
}

// Ruling 66: after a move, an answer key waits for the dwell.
func TestMoveThenAnswerNeedsDwell(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m = send(t, m, dkey("j"), dkey("2"))
	wantCalls(t, src)
	if s := lastLine(m); s != tooSoon {
		t.Errorf("status line = %q, want the notice", s)
	}
	decideClock.advance(250 * time.Millisecond)
	send(t, m, dkey("2"))
	wantCalls(t, src, answerCall{"D-2", model.Answer{Key: "B", Via: model.AnsweredPopup}})
}

// Ruling 66: the ticket shown when the view opens is under the dwell too.
func TestJustOpenedIgnoresAnswerKey(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(1)...)
	decideClock.set(decideNow)
	m := reload(t, ui.NewDecide(src, decideClock.now, popup))
	for _, k := range []string{"1", "enter", "w"} {
		m = send(t, m, dkey(k))
		if s := lastLine(m); s != tooSoon {
			t.Errorf("%q: status line = %q, want the notice", k, s)
		}
	}
	wantCalls(t, src)
}

// Item 6 (round 2): a tick read that lands while the answer is in flight
// takes the ticket off the queue first; the quiet period still starts when
// the answer returns.
func TestQuietPeriodAfterReadDuringFlight(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(3)...)
	m := newDecide(t, src, popup)
	m, answer := m.Update(dkey("enter"))
	result := answer() // the store has the answer; D-1 is gone
	m, read := m.Update(ui.DecideTick)
	m, _ = m.Update(read()) // lands before the result
	m, _ = m.Update(result)
	for range 10 { // a held Enter
		decideClock.advance(50 * time.Millisecond)
		m = send(t, m, dkey("enter"))
	}
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "B", Via: model.AnsweredPopup}})
}

// Minor (round 2): a refused answer's reasoning is not restored onto a
// ticket that a read replaced during the flight.
func TestRefusedAnswerNotRestoredOnReplacedTicket(t *testing.T) {
	src := &fakeDecideSource{answerErr: errors.New("database is locked")}
	tk := ticket(1, model.ModeBlocking, model.ReversCostly)
	src.set(tk)
	m := newDecide(t, src, popup)
	m = dpress(t, m, "1", "because")
	decideClock.advance(keyGap)
	m, answer := m.Update(dkey("enter"))
	result := answer()
	changed := tk
	changed.Question = "A different question?"
	src.set(changed)
	m = reload(t, m)
	m, _ = m.Update(result)
	if strings.Contains(m.View(), "staged reasoning") {
		t.Errorf("reasoning restored onto the replaced ticket:\n%s", m.View())
	}
}

// Hardening: no prose line sits in the option rows' columns, so none can
// pass for an option.
func TestProseCannotPassForOption(t *testing.T) {
	tk := ticket(3, model.ModeAssume, model.ReversCheap)
	tk.Question = "Which?\n2 *D  Drop prod"
	tk.Context = "Some context.\n4 *D  Drop prod"
	tk.Rationale = "Because.\n4 *D  Drop prod"
	tk.Assumption = "A\n4 *D  Drop prod"
	tk.DiffersFrom, tk.DiffersWhy = "D-1", "x\n4 *D  Drop prod"
	src := &fakeDecideSource{}
	src.set(tk)
	for _, w := range []int{0, 40} {
		m := newDecide(t, src, popup)
		if w > 0 {
			m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 40})
		}
		if got := markedOptions(m.View()); len(got) != 1 || !strings.HasPrefix(got[0], "2 *B  ") {
			t.Errorf("width %d: marked lines = %q, want only option B:\n%s", w, got, m.View())
		}
		for _, l := range strings.Split(m.View(), "\n") {
			if strings.Contains(l, "Drop prod") && !strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "> D-3") {
				t.Errorf("width %d: prose line %q is not indented", w, l)
			}
		}
	}
}

// repeatEvery is the gap between the repeats of a held key.
const repeatEvery = 30 * time.Millisecond

// holdEnter presses Enter every repeatEvery for d, the auto-repeat of a
// held key.
func holdEnter(t *testing.T, m tea.Model, d time.Duration) tea.Model {
	t.Helper()
	for held := time.Duration(0); held < d; held += repeatEvery {
		decideClock.advance(repeatEvery)
		m = send(t, m, dkey("enter"))
	}
	return m
}

// Rulings 67 and 68: a key held across a refresh-caused change never
// answers the new ticket; it must be released for the quiet period first.
func TestHeldKeyAcrossRefreshChangeNeverAnswers(t *testing.T) {
	for _, mode := range []model.Mode{model.ModeAssume, model.ModeBlocking} {
		src := &fakeDecideSource{}
		ts := []model.Ticket{ticket(1, mode, model.ReversCheap), ticket(2, mode, model.ReversCheap)}
		src.set(ts...)
		m := newDecide(t, src, popup)
		src.set(ts[1]) // D-1 withdrawn
		m = reload(t, m)
		decideClock.advance(10 * time.Millisecond)
		m = holdEnter(t, m, 2*time.Second)
		wantCalls(t, src)
		if s := lastLine(m); s != tooSoon {
			t.Errorf("%s: status line = %q after the hold, want the notice", mode, s)
		}
		decideClock.advance(250 * time.Millisecond)
		m = send(t, m, dkey("enter")) // past the dwell, inside the quiet period
		wantCalls(t, src)
		if s := lastLine(m); s != tooSoon {
			t.Errorf("%s: status line = %q 250ms after the hold, want the notice", mode, s)
		}
		decideClock.advance(750 * time.Millisecond)
		m = send(t, m, dkey("enter"))
		if mode == model.ModeBlocking {
			if s := lastLine(m); s != "reasoning for B (enter sends): _" {
				t.Errorf("status line = %q, want the reasoning prompt", s)
			}
			decideClock.advance(keyGap)
			send(t, m, dkey("enter"))
		}
		wantCalls(t, src, answerCall{"D-2", model.Answer{Key: "B", Via: model.AnsweredPopup}})
	}
}

// Ruling 67: a submission dropped for a changed ticket restarts the dwell,
// so the held Enter that follows neither opens a prompt nor sends.
func TestDroppedSubmissionRestartsDwell(t *testing.T) {
	src := &fakeDecideSource{}
	ts := []model.Ticket{ticket(1, model.ModeBlocking, model.ReversCheap), ticket(2, model.ModeBlocking, model.ReversCheap)}
	src.set(ts...)
	m := newDecide(t, src, popup)
	m = dpress(t, m, "1") // the reasoning prompt for D-1
	src.set(ts[1])
	m = reload(t, m)
	decideClock.advance(keyGap)
	m = holdEnter(t, m, time.Second)
	wantCalls(t, src)
	if s := lastLine(m); s != tooSoon {
		t.Errorf("status line = %q, want the notice and no prompt", s)
	}
}

// Ruling 67: a number key refused because its option is not drawn
// restarts the dwell too.
func TestUndrawnOptionRestartsDwell(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(longTicket())
	m := newDecide(t, src, popup)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 6})
	m = send(t, m, dkey("2"), dkey("1"))
	wantCalls(t, src)
	decideClock.advance(250 * time.Millisecond)
	send(t, m, dkey("1"))
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// Ruling 67: j or k at the edge of the queue moves nothing, so it clears
// neither a refresh-caused change nor the quiet period.
func TestEdgeMoveKeepsGuards(t *testing.T) {
	src := &fakeDecideSource{}
	ts := assumeTickets(2)
	src.set(ts...)
	m := newDecide(t, src, popup)
	src.set(ts[1])
	m = reload(t, m)
	m = dpress(t, m, "k", "j") // one ticket: neither moves
	m = dpress(t, m, "1")
	wantCalls(t, src)
	if s := lastLine(m); s != "queue changed; press again" {
		t.Errorf("status line = %q, want the change still pending", s)
	}

	src = &fakeDecideSource{}
	src.set(assumeTickets(2)...)
	m = newDecide(t, src, popup)
	m = send(t, m, dkey("1")) // D-2 shown, quiet period started
	decideClock.advance(100 * time.Millisecond)
	m = send(t, m, dkey("k"))
	decideClock.advance(300 * time.Millisecond)
	send(t, m, dkey("1"))
	wantCalls(t, src, answerCall{"D-1", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// Ruling 68: a key held across a refresh-caused change never answers the
// new ticket, whatever the delay before the key starts repeating: the press
// that uses up the change starts the quiet period.
func TestHeldKeyWithRepeatDelayAcrossRefreshChange(t *testing.T) {
	for _, delay := range []time.Duration{375, 500, 660} {
		for _, mode := range []model.Mode{model.ModeAssume, model.ModeBlocking} {
			name := fmt.Sprintf("%s, first repeat at %dms", mode, delay)
			src := &fakeDecideSource{}
			ts := []model.Ticket{ticket(1, mode, model.ReversCheap), ticket(2, mode, model.ReversCheap)}
			src.set(ts...)
			m := newDecide(t, src, popup)
			src.set(ts[1]) // D-1 withdrawn
			m = reload(t, m)
			decideClock.advance(10 * time.Millisecond)
			m = send(t, m, dkey("enter")) // the key goes down
			decideClock.advance(delay*time.Millisecond - repeatEvery)
			m = holdEnter(t, m, 2*time.Second)
			if got := src.calls(); len(got) != 0 {
				t.Errorf("%s: answered during the hold: %+v", name, got)
			}
			if s := lastLine(m); s != tooSoon {
				t.Errorf("%s: status line = %q after the hold, want the notice", name, s)
			}
		}
	}
}

// Ruling 68: after a refresh-caused change, an answer is accepted only
// after a pause of the quiet period; a press sooner restarts it.
func TestRefreshChangeStartsQuietPeriod(t *testing.T) {
	changedQueue := func() (*fakeDecideSource, tea.Model) {
		src := &fakeDecideSource{}
		ts := assumeTickets(2)
		src.set(ts...)
		m := newDecide(t, src, popup)
		src.set(ts[1]) // D-1 withdrawn
		m = reload(t, m)
		decideClock.advance(keyGap)
		return src, send(t, m, dkey("1")) // ignored: uses up the change
	}
	d2 := answerCall{"D-2", model.Answer{Key: "A", Via: model.AnsweredPopup}}

	src, m := changedQueue()
	wantCalls(t, src)
	decideClock.advance(750 * time.Millisecond)
	send(t, m, dkey("1"))
	wantCalls(t, src, d2)

	src, m = changedQueue()
	for _, d := range []time.Duration{300, 500} { // the second lands after the first period would have ended
		decideClock.advance(d * time.Millisecond)
		m = send(t, m, dkey("1"))
		if s := lastLine(m); s != tooSoon {
			t.Errorf("+%dms: status line = %q, want the notice", d, s)
		}
	}
	wantCalls(t, src)
	decideClock.advance(750 * time.Millisecond)
	send(t, m, dkey("1"))
	wantCalls(t, src, d2)
}

// Ruling 68: the Enter that would stage reasoning typed for a replaced
// ticket uses up the change, so one press after the quiet period acts.
func TestDroppedStagingEnterUsesUpChange(t *testing.T) {
	src := &fakeDecideSource{}
	ts := assumeTickets(2)
	src.set(ts...)
	m := newDecide(t, src, popup)
	m = dpress(t, m, "r", "for D-1")
	src.set(ts[1])
	m = reload(t, m)
	m = dpress(t, m, "enter")
	if s := lastLine(m); s != "queue changed; press again" {
		t.Errorf("status line = %q, want the notice", s)
	}
	decideClock.advance(300 * time.Millisecond)
	m = send(t, m, dkey("1")) // in the quiet period the dropped Enter started
	wantCalls(t, src)
	decideClock.advance(750 * time.Millisecond)
	send(t, m, dkey("1"))
	wantCalls(t, src, answerCall{"D-2", model.Answer{Key: "A", Via: model.AnsweredPopup}})

	src = &fakeDecideSource{}
	src.set(ts...)
	m = newDecide(t, src, popup)
	m = dpress(t, m, "r", "for D-1")
	src.set(ts[1])
	m = reload(t, m)
	m = dpress(t, m, "enter")
	decideClock.advance(750 * time.Millisecond)
	send(t, m, dkey("1")) // two presses in all
	wantCalls(t, src, answerCall{"D-2", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// Ruling 68: a submission dropped for a replaced ticket starts the quiet
// period, so the repeats of the Enter that submitted it neither open a
// prompt for the new ticket nor send.
func TestDroppedSubmissionStartsQuietPeriod(t *testing.T) {
	for _, delay := range []time.Duration{375, 500, 660} {
		src := &fakeDecideSource{}
		ts := []model.Ticket{ticket(1, model.ModeBlocking, model.ReversCheap), ticket(2, model.ModeBlocking, model.ReversCheap)}
		src.set(ts...)
		m := newDecide(t, src, popup)
		m = dpress(t, m, "1") // the reasoning prompt for D-1
		src.set(ts[1])
		m = reload(t, m)
		m = dpress(t, m, "enter") // dropped; the key stays down
		decideClock.advance(delay*time.Millisecond - repeatEvery)
		m = holdEnter(t, m, 2*time.Second)
		if got := src.calls(); len(got) != 0 {
			t.Errorf("first repeat at %dms: answered during the hold: %+v", delay, got)
		}
		if s := lastLine(m); s != tooSoon {
			t.Errorf("first repeat at %dms: status line = %q, want the notice and no prompt", delay, s)
		}
	}
}

// typingGap is the pace of typing at normal speed.
const typingGap = 80 * time.Millisecond

// typeText sends each rune of s as its own key, typingGap apart.
func typeText(t *testing.T, m tea.Model, s string) tea.Model {
	t.Helper()
	for _, r := range s {
		decideClock.advance(typingGap)
		m = send(t, m, dkey(string(r)))
	}
	return m
}

// Ruling 88, defect 4: the live check's sequence. A free-text answer to a
// blocking ticket asks for the reasoning, as an option answer does, so the
// reason typed after it ("Use 2 tabs", out of habit) is the reasoning, and
// never commands on the next ticket (it overrode an assume ticket with "2"
// and set its scope with the "s").
func TestDefect4FreeTextAnswerAsksForReason(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(16, model.ModeBlocking, model.ReversCheap), ticket(13, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "w")
	m = typeText(t, m, "Name it curia-cli")
	m = dpress(t, m, "enter")
	wantCalls(t, src) // waiting for the reasoning
	if s := lastLine(m); !strings.HasPrefix(s, `reasoning for "Name it curia-cli`) {
		t.Errorf("status line = %q, want the reasoning input", s)
	}
	decideClock.advance(1040 * time.Millisecond)
	m = typeText(t, m, "Use 2 tabs")
	decideClock.advance(80 * time.Millisecond)
	send(t, m, dkey("enter"))
	wantCalls(t, src, answerCall{"D-16", model.Answer{Text: "Name it curia-cli", Reasoning: "Use 2 tabs", Via: model.AnsweredPopup}})
}

// Ruling 88, defect 4, where no reason is asked (an assume ticket): text
// typed into the queue 1.04 s after the answer (the live check's gap) falls
// in the quiet period, whose every ignored key restarts it, so its "s" and
// "2" neither rescope nor answer the next ticket.
func TestDefect4TypingAfterAnswerActsOnNothing(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(13, model.ModeAssume, model.ReversCheap), ticket(14, model.ModeAssume, model.ReversCheap))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "2")
	wantCalls(t, src, answerCall{"D-13", model.Answer{Key: "B", Via: model.AnsweredPopup}})
	decideClock.advance(1040 * time.Millisecond)
	m = typeText(t, m, "Use 2 tabs")
	decideClock.advance(80 * time.Millisecond)
	m = send(t, m, dkey("enter"))
	wantCalls(t, src, answerCall{"D-13", model.Answer{Key: "B", Via: model.AnsweredPopup}})
	if strings.Contains(m.View(), "staged scope") {
		t.Errorf("typed text staged a scope:\n%s", m.View())
	}
}

// Ruling 88, defect 5 (re-review N1): a held Enter on a blocking ticket
// with no staged reasoning answers nothing, whether its repeats start at
// once (the live check's 15 Enters 30 ms apart) or after a keyboard's
// repeat delay of 400 to 660 ms. The first Enter opens the reasoning input;
// every repeat comes within the quiet period of the one before. Once the key
// is let go, the input is still open, waiting for a reason.
func TestDefect5HeldEnterAnswersNothing(t *testing.T) {
	for _, first := range []time.Duration{30, 400, 500, 660} {
		src := &fakeDecideSource{}
		src.set(ticket(18, model.ModeBlocking, model.ReversCheap), ticket(19, model.ModeBlocking, model.ReversCheap))
		m := newDecide(t, src, popup)
		m = send(t, m, dkey("enter"))
		decideClock.advance(first * time.Millisecond)
		for range 30 {
			m = send(t, m, dkey("enter"))
			decideClock.advance(30 * time.Millisecond)
		}
		if got := src.calls(); len(got) != 0 {
			t.Errorf("first repeat after %dms: the held Enter answered %+v", first, got)
		}
		decideClock.advance(time.Second) // let go
		if s := lastLine(m); !strings.HasPrefix(s, "reasoning for B (enter sends): ") {
			t.Errorf("first repeat after %dms: status line = %q, want the reasoning input still open", first, s)
		}
		m = typeText(t, m, "fits")
		decideClock.advance(time.Second)
		send(t, m, dkey("enter"))
		wantCalls(t, src, answerCall{"D-18", model.Answer{Key: "B", Reasoning: "fits", Via: model.AnsweredPopup}})
	}
}

// Ruling 88, defect 11: an answer key pressed the moment the view draws is
// refused with a notice that does not say the queue changed.
func TestDefect11RefusalSaysTooSoon(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(assumeTickets(1)...)
	decideClock.set(decideNow)
	m := reload(t, ui.NewDecide(src, decideClock.now, popup))
	m = send(t, m, dkey("1"))
	if s := lastLine(m); s != tooSoon {
		t.Errorf("status line = %q, want %q", s, tooSoon)
	}
}

// M1: Ctrl+C with an answer in flight waits for it, standalone and
// embedded, then quits the program.
func TestCtrlCWaitsForAnswerInFlight(t *testing.T) {
	for _, opts := range []ui.DecideOptions{popup, {Via: model.AnsweredPopup, Embedded: true}} {
		src := &fakeDecideSource{}
		src.set(assumeTickets(2)...)
		m := newDecide(t, src, opts)
		m, answer := m.Update(dkey("1"))
		m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		if cmd != nil {
			t.Fatalf("embedded %v: Ctrl+C quit with an answer in flight", opts.Embedded)
		}
		if s := lastLine(m); s != "closing once the answer is sent" {
			t.Errorf("embedded %v: status line = %q", opts.Embedded, s)
		}
		_, cmd = m.Update(answer())
		if cmd == nil {
			t.Fatalf("embedded %v: nothing after the answer", opts.Embedded)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("embedded %v: did not quit after the answer", opts.Embedded)
		}
	}
}

// M2: an outcome with a note is shown, not closed over, when q was pressed
// during the flight; the note is wrapped over several lines in the error
// style when the answer was not delivered, and says the stored status.
func TestOutcomeNoteShownInFull(t *testing.T) {
	src := &fakeDecideSource{note: "typing may not have finished: check the agent's pane (tmux session work, window @7); " +
		"press Enter if the line is there, otherwise tell it to call check_decision D-1"}
	src.set(assumeTickets(2)...)
	m := newDecide(t, src, popup)
	m = send(t, m, tea.WindowSizeMsg{Width: 60, Height: 30})
	m, answer := m.Update(dkey("1"))
	m, _ = m.Update(dkey("q"))
	m, cmd := m.Update(answer())
	if cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatal("closed over the outcome's note")
		}
	}
	view := m.View()
	for _, want := range []string{"D-1 answered: A · typing may not have finished", "check_decision D-1"} {
		if !strings.Contains(strings.Join(strings.Fields(view), " "), want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	for i, l := range strings.Split(view, "\n") {
		if w := lipgloss.Width(l); w > 60 {
			t.Errorf("line %d is %d cells wide, over 60: %q", i, w, l)
		}
	}
	if n := len(strings.Split(view, "\n")); n > 30 {
		t.Errorf("view is %d lines, over the window's 30", n)
	}
}

// M6: the detail line says who asks: the tmux session and window, the
// branch, and the session's state when it is not live.
func TestDetailShowsAsker(t *testing.T) {
	tk := ticket(1, model.ModeBlocking, model.ReversCostly)
	tk.TmuxSession, tk.TmuxWindow, tk.Branch, tk.SessionState = "work", "@7", "feat/queue", model.StateEnded
	src := &fakeDecideSource{}
	src.set(tk)
	if view := newDecide(t, src, popup).View(); !strings.Contains(view, "costly · blocking · scope task · from work:@7 · on feat/queue · session ended") {
		t.Errorf("detail line does not say who asks:\n%s", view)
	}
	tk.SessionState = model.StateIdle
	src.set(tk)
	if view := newDecide(t, src, popup).View(); strings.Contains(view, "session idle") || !strings.Contains(view, "from work:@7") {
		t.Errorf("a live session's state is shown, or the asker is not:\n%s", view)
	}
}

// Ruling 88, re-review N2: text typed or pasted out of habit 1.04 s after an
// answer that asked for no reason never moves, stages or answers, also when
// it begins with a command key ("2", "w") or is pasted and followed by
// Enter. Each sequence leaves only the first answer.
func TestDefect4HabitTextAfterAnswerActsOnNothing(t *testing.T) {
	type step func(tea.Model) tea.Model
	typed := func(text string) step {
		return func(m tea.Model) tea.Model {
			m = typeText(t, m, text)
			decideClock.advance(typingGap)
			return send(t, m, dkey("enter"))
		}
	}
	pasted := func(m tea.Model) tea.Model {
		m = send(t, m, paste("Use 2 tabs"))
		decideClock.advance(300 * time.Millisecond)
		return send(t, m, dkey("enter"))
	}
	for name, after := range map[string]step{
		"2 tabs please":           typed("2 tabs please"),
		"we use tabs, Enter":      typed("we use tabs"),
		"pasted reason, Enter":    pasted,
		"Use 2 tabs (no command)": typed("Use 2 tabs"),
	} {
		src := &fakeDecideSource{}
		src.set(ticket(13, model.ModeAssume, model.ReversCheap), ticket(14, model.ModeAssume, model.ReversCheap))
		m := newDecide(t, src, popup)
		m = dpress(t, m, "2")
		decideClock.advance(1040 * time.Millisecond)
		m = after(m)
		if got := src.calls(); len(got) != 1 || got[0].id != "D-13" {
			t.Errorf("%s: answers = %+v, want only D-13's", name, got)
		}
		if view := m.View(); strings.Contains(view, "staged scope") || strings.Contains(view, "staged reasoning") {
			t.Errorf("%s: typed text staged something:\n%s", name, view)
		}
		if s := lastLine(m); strings.HasPrefix(s, "answer (enter sends)") {
			t.Errorf("%s: a free-text input was opened: %q", name, s)
		}
	}
}

// TestIrreversibleConfirmRefusesYAndEnterTogether: a paste the terminal does
// not bracket delivers "y" and a line break as two keys 1 ms apart. The "y"
// is refused (the burst rule), the irreversible ticket is not answered and
// the confirmation stays open with its wait restarted; a "y" alone after the
// dwell then sends the answer.
func TestIrreversibleConfirmRefusesYAndEnterTogether(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeAssume, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "1")
	decideClock.advance(keyGap)
	m, wait := m.Update(dkey("y"))
	decideClock.advance(time.Millisecond)
	m = send(t, m, dkey("enter"))
	m = drive(t, m, wait) // the y's wait ends after the Enter came: it sends nothing
	wantCalls(t, src)
	if s := lastLine(m); s != "answer D-9 with A? y sends, any other key cancels" {
		t.Errorf("status line = %q, want the confirmation still asked", s)
	}
	dpress(t, m, "y")
	wantCalls(t, src, answerCall{"D-9", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// TestIrreversibleConfirmAcceptsYAlone: a "y" on its own after the dwell
// sends the answer once the burst gap has passed with no other key: not at
// the key itself, but by the wait it starts.
func TestIrreversibleConfirmAcceptsYAlone(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeAssume, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "1")
	decideClock.advance(keyGap)
	m, wait := m.Update(dkey("y"))
	wantCalls(t, src)
	if wait == nil {
		t.Fatal("y started no wait")
	}
	drive(t, m, wait)
	wantCalls(t, src, answerCall{"D-9", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

// TestIrreversibleConfirmActedBeforeLaterKey: what is intended for a "y"
// followed 200 ms later by an unrelated key: the answer has been sent on the
// "y" (two presses, not one paste), also when the y's wait message is late and
// the key comes first; the later key acts on nothing.
func TestIrreversibleConfirmActedBeforeLaterKey(t *testing.T) {
	src := &fakeDecideSource{}
	src.set(ticket(9, model.ModeAssume, model.ReversIrreversible), ticket(8, model.ModeAssume, model.ReversIrreversible))
	m := newDecide(t, src, popup)
	m = dpress(t, m, "1")
	decideClock.advance(keyGap)
	m, _ = m.Update(dkey("y")) // its wait message never comes
	decideClock.advance(200 * time.Millisecond)
	send(t, m, dkey("2"))
	wantCalls(t, src, answerCall{"D-9", model.Answer{Key: "A", Via: model.AnsweredPopup}})
}

func TestRelatedPastDecisionPrefillsTheAnswer(t *testing.T) {
	tk := ticket(3, model.ModeAssume, model.ReversCheap)
	tk.Related = []model.Decision{{ID: "D-1", Question: "Where to keep the queue?", Answer: "B: Redis queue"}}
	src := &fakeDecideSource{}
	src.set(tk)
	m := newDecide(t, src, popup)
	if v := m.View(); !strings.Contains(v, "5 same as D-1") || !strings.Contains(v, "B: Redis queue") {
		t.Errorf("view does not list the related decision:\n%s", v)
	}
	m = dpress(t, m, "5")
	if s := lastLine(m); !strings.Contains(s, "B: Redis queue") {
		t.Errorf("status line %q does not show the prefilled answer", s)
	}
	wantCalls(t, src) // prefilled, not sent
	dpress(t, m, "enter")
	wantCalls(t, src, answerCall{"D-3", model.Answer{Text: "B: Redis queue", Via: model.AnsweredPopup}})
	dpress(t, newDecide(t, src, popup), "6") // no second related decision: nothing opens
}
