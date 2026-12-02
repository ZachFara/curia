package main

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/transcript"
	"github.com/ZachFara/curia/internal/usage"
)

func init() {
	registerWebScreen(webScreen{
		Name: "board", Path: "/board", Title: "Board", Order: 30, Tmpl: webTmpl("board"), Assets: []string{"board.css"},
		Page: webBoard, Panels: map[string]webData{"main": webBoard},
	})
}

type servewebColumn struct {
	Heading, Icon, Status string
	Count, More           int
	Cards                 []servewebCard
}

type servewebCard struct {
	ID, Title, Repo, Priority string
	Key                       string   // the Cairn key of an imported task, "" otherwise
	Tag                       string   // "proj-N" color class of the project tag; "" when no tag is shown
	BlockedBy                 string   // ids of the needs not done, "" when none
	Moves                     []string // the drop targets this card may go to (writes on)
	Agent                     []servewebAgent
	Notes                     []servewebNote // the agents' log on the task, oldest first
	Cost, Time, Review        string         // "" when unknown or the toggle is off
	Points                    string         // "" when none or the toggle is off
	Tokens                    string         // "" when no session has any
	tokens                    int64          // the sort keys of the table; points is -1 when none
	secs                      time.Duration
	cost, points              float64
}

// servewebAgent is a live session working on the card.
type servewebAgent struct{ ID, State string }

// servewebNote is one line of a task's notes: when it was written (UTC) and the rest of the line.
type servewebNote struct{ At, Text string }

// boardNotes splits the notes log (one "RFC3339 session: text" line each, as update_task writes it).
func boardNotes(notes string) []servewebNote {
	var out []servewebNote
	for _, line := range strings.Split(notes, "\n") {
		at, text, _ := strings.Cut(strings.TrimSpace(line), " ")
		if at == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			at = t.UTC().Format("2006-01-02 15:04")
		}
		out = append(out, servewebNote{servewebText(at, 40), servewebText(text, servewebTextLimit)})
	}
	return out
}

type servewebBoardPage struct {
	Cols  []servewebColumn
	Table bool
	Sort  string            // the table's sort key: tokens, time, cost, points or ""
	Heads map[string]string // the sortable headers' addresses, by key
	Query string            // "" or "?view=...&repo=...": a refetch of the panel keeps them
	Links []servewebWindowLink
	Repo  string // the project chosen in the dropdown, "" for all
	Repos []servewebRepo
	Cfg   config.WebBoard
}

// servewebRepo is one entry of the project dropdown: the repository's name and its label.
type servewebRepo struct{ Value, Label string }

// boardIcons are the status icons of the columns.
var boardIcons = map[model.TaskStatus]string{
	model.TaskBacklog: "○", model.TaskReady: "◔", model.TaskRunning: "▶", model.TaskNeedsDecision: "?",
	model.TaskReview: "◎", model.TaskDone: "●", model.TaskDropped: "○",
}

// boardCfg reads [web.board] now, so a toggle shows at once; the defaults when the file cannot be read.
func boardCfg() config.WebBoard {
	path, err := configUserPath()
	if err != nil {
		return config.Default().Web.Board
	}
	c, _, err := configResolve(path)
	if err != nil {
		return config.Default().Web.Board
	}
	return c.Web.Board
}

func webBoard(w *serveWeb, c *webCtx) (any, error) {
	cfg := boardCfg()
	repo, table := c.Query.Get("repo"), c.Query.Get("view") == "table"
	sort := c.Query.Get("sort")
	page := servewebBoardPage{Table: table, Cfg: cfg, Sort: sort, Query: boardQuery(table, repo, sort)}
	cards, err := taskCards(c.Ctx, w.Store, c.Now)
	if err != nil {
		return page, err
	}
	page.Heads = map[string]string{}
	for _, k := range []string{"cost", "tokens", "time", "points"} {
		page.Heads[k] = boardHref("table", repo, k)
	}
	page.Links, page.Repo, page.Repos = boardLinks(table, repo), repo, boardRepos(cards)
	agentSecs, err := boardAgentSecs(w, c, cfg)
	if err != nil {
		return page, err
	}
	tokens := boardTokens(c.Ctx, w.Store, cfg)
	for _, st := range []model.TaskStatus{model.TaskBacklog, model.TaskReady, model.TaskRunning, model.TaskNeedsDecision, model.TaskReview, model.TaskDone, model.TaskDropped} {
		h := strings.ReplaceAll(string(st), "_", " ")
		col := servewebColumn{Heading: strings.ToUpper(h[:1]) + h[1:], Icon: boardIcons[st], Status: string(st)}
		for _, k := range cards {
			if k.Status != st || (repo != "" && filepath.Base(k.Task.Repo) != repo) {
				continue
			}
			card := boardCard(w, c, k, cfg)
			if card.secs = agentSecs[k.Task.ID]; card.secs > 0 {
				card.Time = usage.ActivityDuration(card.secs)
			}
			if card.tokens = tokens[k.Task.ID]; card.tokens > 0 {
				card.Tokens = usage.TokensCell(int(min(card.tokens, 1<<31-1)), true)
			}
			col.Count++
			col.Cards = append(col.Cards, card)
		}
		boardSort(col.Cards, sort)
		if len(col.Cards) > servewebColumnCap {
			col.More, col.Cards = len(col.Cards)-servewebColumnCap, col.Cards[:servewebColumnCap]
		}
		page.Cols = append(page.Cols, col)
	}
	return page, nil
}

// boardSort orders a column by a table header's key, biggest first, cards without a value last.
// An unknown key keeps the order of the task list.
func boardSort(cards []servewebCard, key string) {
	val := map[string]func(servewebCard) float64{
		"tokens": func(k servewebCard) float64 { return float64(k.tokens) },
		"time":   func(k servewebCard) float64 { return k.secs.Seconds() },
		"cost":   func(k servewebCard) float64 { return k.cost },
		"points": func(k servewebCard) float64 { return k.points },
	}[key]
	if val != nil {
		slices.SortStableFunc(cards, func(a, b servewebCard) int { return cmp.Compare(val(b), val(a)) })
	}
}

type tokenStamp struct {
	size int64
	mod  time.Time
	n    int64
}

var (
	boardTokenMu    sync.Mutex
	boardTokenCache = map[string]tokenStamp{} // shortcut: grows with transcripts seen, restart clears it
)

// boardTokens is the tokens (input plus output) of every transcript of each task's sessions, any state,
// read once per file change. Nothing is read when the toggle is off.
func boardTokens(ctx context.Context, st *store.Store, cfg config.WebBoard) map[string]int64 {
	out := map[string]int64{}
	if !cfg.Cost {
		return out
	}
	sessions, err := st.ListSessions(ctx, store.ListFilter{})
	if err != nil {
		return out
	}
	boardTokenMu.Lock()
	defer boardTokenMu.Unlock()
	for _, s := range sessions {
		if s.TaskID == "" || s.TranscriptPath == "" {
			continue
		}
		fi, err := os.Stat(s.TranscriptPath)
		if err != nil {
			continue
		}
		e := boardTokenCache[s.TranscriptPath]
		if e.size != fi.Size() || !e.mod.Equal(fi.ModTime()) {
			sum, _ := transcript.Summarize(s.TranscriptPath)
			e = tokenStamp{fi.Size(), fi.ModTime(), sum.TokensIn + sum.TokensOut}
			boardTokenCache[s.TranscriptPath] = e
		}
		out[s.TaskID] += e.n
	}
	return out
}

// boardAgentSecs is the agent time per task over the last 30 days; nothing is read when the toggle is off.
func boardAgentSecs(w *serveWeb, c *webCtx, cfg config.WebBoard) (map[string]time.Duration, error) {
	agentSecs := map[string]time.Duration{}
	if !cfg.Time {
		return agentSecs, nil
	}
	items, err := activityItems(c.Ctx, w.Store, c.Now, c.Now.Add(-30*24*time.Hour), activityRulesFor(w.Activity.Rules), max(cmp.Or(w.Activity.IdleCap, 15*time.Minute), time.Minute), w.Activity.TaskTypes, activityOpts{})
	for _, it := range items {
		agentSecs[it.s.TaskID] += it.agent
	}
	return agentSecs, err
}

func boardCard(w *serveWeb, c *webCtx, k task.Card, cfg config.WebBoard) servewebCard {
	pri := k.Task.Priority
	if pri == 0 {
		pri = model.PriorityNormal
	}
	card := servewebCard{ID: k.Task.ID, Title: servewebText(k.Task.Title, servewebTextLimit), Repo: servewebText(filepath.Base(k.Task.Repo), 40), Priority: fmt.Sprint(pri)}
	card.Key = boardCairnKey(k.Task)
	card.Notes = boardNotes(k.Task.Notes)
	if len(k.WaitingOn) > 0 { // servewebText turns "" into a dash
		card.BlockedBy = servewebText(strings.Join(k.WaitingOn, " "), 80)
	}
	for _, s := range k.Sessions {
		card.Agent = append(card.Agent, servewebAgent{servewebText(s.ID, 40), servewebText(string(s.State), 20)})
	}
	card.points = -1
	if p := k.Task.Points; cfg.Points && p != nil {
		card.points = *p
		card.Points = strconv.FormatFloat(*p, 'f', -1, 64)
	}
	if cfg.Cost {
		if b, err := w.Store.TaskBudget(c.Ctx, k.Task.ID, 0); err == nil && b.Known {
			card.Cost, card.cost = fmt.Sprintf("$%.2f", b.Spent), b.Spent
		}
	}
	if r := k.Review; cfg.Review && r.ID != "" {
		card.Review = servewebText(fmt.Sprintf("%s, tests %s", r.Status, r.Tests), 60)
		if r.PRURL != "" {
			card.Review += ", PR"
		}
	}
	if cfg.Repo && c.Query.Get("repo") == "" { // the project tag replaces the repo text on the card
		card.Tag = projectClass(card.Repo)
	}
	if w.Write {
		card.Moves = servewebMovesFrom(k.Status)
	}
	return card
}

// boardCairnKey is the Cairn key an import stored as the source ref, "" for any other task.
func boardCairnKey(t model.Task) string {
	if t.Source != model.SourceCairn {
		return ""
	}
	return servewebText(t.SourceRef, 40)
}

// boardHref is the board's address for a view ("" or "table") and a repo ("" for all).
func boardHref(view, repo, sort string) string {
	v := url.Values{}
	if sort != "" {
		v.Set("sort", sort)
	}
	if view != "" {
		v.Set("view", view)
	}
	if repo != "" {
		v.Set("repo", repo)
	}
	if len(v) == 0 {
		return "/board"
	}
	return "/board?" + v.Encode()
}

func boardQuery(table bool, repo, sort string) string {
	view := ""
	if table {
		view = "table"
	}
	return strings.TrimPrefix(boardHref(view, repo, sort), "/board")
}

// boardLinks are the view switch; the project dropdown is boardRepos.
func boardLinks(table bool, repo string) []servewebWindowLink {
	return []servewebWindowLink{{"Kanban", boardHref("", repo, ""), !table}, {"Table", boardHref("table", repo, ""), table}}
}

// boardRepos lists the repositories of the open cards, sorted, for the project dropdown.
func boardRepos(cards []task.Card) []servewebRepo {
	var repos []string
	for _, k := range cards {
		if r := filepath.Base(k.Task.Repo); !slices.Contains(repos, r) {
			repos = append(repos, r)
		}
	}
	slices.Sort(repos)
	out := make([]servewebRepo, 0, len(repos))
	for _, r := range repos {
		out = append(out, servewebRepo{Value: r, Label: servewebText(r, 40)})
	}
	return out
}

// projectClass is the tag color of a repository: stable for its name, one of six fixed classes (board.css).
func projectClass(repo string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(repo))
	return fmt.Sprintf("proj-%d", h.Sum32()%6)
}
