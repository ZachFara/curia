package main

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The review screens (roadmap W4, decision 0045): /review lists the pending
// reviews, /review/{id} shows one. The writes call the same review package
// functions as `curia review`. Merge is not offered: 0045 keeps it at a
// terminal, so approve always opens a pull request, whatever review.approve
// says. Only the diff stat is shown, not the diff body.

const (
	webReviewSummaryLimit = 2000
	webReviewCIWait       = 4 * time.Second // the page never waits longer for gh
)

// webTaskCosts is "$4.10 · 38m agent time" per task id over the last 24 hours, from the
// queries the Charts page runs (cost samples are per session, sub-agents included).
func webTaskCosts(ctx context.Context, st *store.Store, now time.Time) (map[string]string, error) {
	if costs, ok := webCostsHit(ctx, st, now); ok {
		return costs, nil
	}
	return webCostsLoad(ctx, st, now)
}

// webTaskCostsNow never waits: a cold cache starts the read in the background and gives ok false.
// The read is detached from the request (context.Background): it outlives it.
func webTaskCostsNow(st *store.Store, now time.Time) (map[string]string, bool) {
	ctx := context.Background()
	costs, ok := webCostsHit(ctx, st, now)
	if !ok {
		webCostsRefresh(ctx, st, now)
	}
	return costs, ok
}

// webCostsHit is the cached costs, started again in the background when stale.
func webCostsHit(ctx context.Context, st *store.Store, now time.Time) (map[string]string, bool) {
	v, ok := webCostsCache.Load(st)
	if !ok {
		return nil, false
	}
	e, _ := v.(webCostsEntry)
	if time.Since(e.at) >= webCostsTTL {
		webCostsRefresh(context.WithoutCancel(ctx), st, now)
	}
	return e.costs, true
}

// MIT-570: the 24 hour cost query reads every recent event (about 200 ms on a busy store), so a
// pages gets the last answer at once and an older one is recomputed in the background.
const webCostsTTL = 30 * time.Second

type webCostsEntry struct {
	at    time.Time
	costs map[string]string
}

var webCostsCache, webCostsRefreshing sync.Map // by *store.Store

func webCostsLoad(ctx context.Context, st *store.Store, now time.Time) (map[string]string, error) {
	costs, err := webTaskCostsRead(ctx, st, now)
	if err == nil {
		webCostsCache.Store(st, webCostsEntry{time.Now(), costs})
	}
	return costs, err
}

func webCostsRefresh(ctx context.Context, st *store.Store, now time.Time) {
	if _, busy := webCostsRefreshing.LoadOrStore(st, true); busy {
		return
	}
	go func() {
		defer webCostsRefreshing.Delete(st)
		_, _ = webCostsLoad(ctx, st, now)
	}()
}

func webTaskCostsRead(ctx context.Context, st *store.Store, now time.Time) (map[string]string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	const day = 24 * time.Hour
	cost, err := usageHistogram(ctx, st, now, usageHistOpts{By: "task", Since: day})
	if err != nil {
		return nil, err
	}
	act, err := activityBuild(ctx, st, now, activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes, activityOpts{Since: day, By: "task"})
	if err != nil {
		return nil, err
	}
	usd, secs := map[string]float64{}, map[string]float64{}
	for _, r := range cost.Rows {
		usd[r.Key] = r.Value
	}
	for _, r := range act.Rows {
		secs[r.Key] = r.AgentSecs
	}
	out := map[string]string{}
	for k := range usd {
		out[k] = ""
	}
	for k := range secs {
		out[k] = ""
	}
	for k := range out {
		out[k] = usage.CostCell(usd[k], true) + " · " + usage.ActivityDuration(time.Duration(secs[k]*float64(time.Second))) + " agent time"
	}
	return out, nil
}

// webCostText is the cost cell of a row whose task is taskID.
func webCostText(costs map[string]string, taskID string) string {
	if taskID == "" || costs == nil {
		return "" // no task, or costs not read yet: the table shows a dash
	}
	if s, ok := costs[taskID]; ok {
		return s
	}
	return "$0.00 · 0m agent time"
}

// webReviewCITimeout is a variable so that a test can make gh time out.
var webReviewCITimeout = webReviewCIWait

func init() {
	registerWebScreen(webScreen{
		Name: "review", Path: "/review", Title: "Review", Order: 40, Tmpl: webTmpl("review"),
		Page: webReviewList, Panels: map[string]webData{"main": webReviewList},
		Writes: map[string]webWrite{
			"approve": {Prepare: webReviewPrepareApprove, Run: webReviewRunApprove},
			"changes": {Prepare: webReviewPrepareChanges, Run: webReviewRunChanges},
			"drop":    {Prepare: webReviewPrepareDrop, Run: webReviewRunDrop},
		},
	})
	// No panels: the page runs git and gh, so it is not refetched every beat.
	registerWebScreen(webScreen{Name: "review-one", Path: "/review/{id}", Title: "Review", Tmpl: webTmpl("review_one"), Page: webReviewOne})
}

type webReviewRow struct{ ID, Task, Title, Age, Tests, Summary, Cost string }

func webReviewList(w *serveWeb, c *webCtx) (any, error) {
	costs, err := webTaskCosts(c.Ctx, w.Store, c.Now)
	if err != nil {
		return nil, err
	}
	rs, err := w.Store.ListReviews(c.Ctx, store.ReviewFilter{Statuses: []model.ReviewStatus{model.ReviewPending}})
	var rows []webReviewRow
	for _, r := range rs[:min(len(rs), servewebRowCap)] {
		t, found, terr := w.Store.GetTask(c.Ctx, r.TaskID)
		if terr != nil {
			return nil, terr
		}
		if !found || t.Status == model.TaskDropped {
			continue
		}
		rows = append(rows, webReviewRow{
			servewebText(r.ID, 20), servewebText(r.TaskID, 20), servewebText(t.Title, servewebTextLimit), ui.Age(r.CreatedAt, c.Now),
			servewebText(reviewsTestsText(r), 30), servewebText(reviewsFirstLine(r.Summary), servewebTextLimit), webCostText(costs, t.ID),
		})
	}
	return rows, err
}

type webReviewDecision struct{ ID, Question, Assumption string }

type webReviewCI struct {
	Line, Note string
	Checks     []struct{ Name, Result string }
}

type webReviewPage struct {
	Missing                            string // why there is nothing to show
	ID, Task, Title, Status, Tests, PR string
	Summary, TestsDetail               string
	DiffStat, DiffNote, Head, Branch   string
	CI                                 webReviewCI
	Assumptions, Blocking, Decided     []webReviewDecision
	Pending                            bool
	TitleChars, SummaryChars           int
	SummaryText                        string // SummaryChars with digit groups: "1,840"
	TitleLong                          bool   // the title runs over webTitleLimit
	Cost                               string
	Evidence                           []webSkillEvidence
	Skipped                            string // why the agent submitted without the skills the project requires
	Skill                              *webSkillForm
}

// webCount writes n with a comma before every group of three digits.
func webCount(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func webReviewDecisions(ds []model.Decision) []webReviewDecision {
	var out []webReviewDecision
	for _, d := range ds {
		out = append(out, webReviewDecision{servewebText(d.ID, 20), servewebText(d.Question, servewebTextLimit), servewebText(d.Assumption, servewebTextLimit)})
	}
	return out
}

func webReviewOne(w *serveWeb, c *webCtx) (any, error) {
	if !task.ValidReviewID(c.Param) {
		return webReviewPage{Missing: "not a review id"}, nil
	}
	r, found, err := w.Store.GetReview(c.Ctx, c.Param)
	if err != nil {
		return nil, err
	}
	t, tfound, err := w.Store.GetTask(c.Ctx, r.TaskID)
	if err != nil {
		return nil, err
	}
	if !found || !tfound {
		return webReviewPage{Missing: "no such review"}, nil
	}
	ds, err := w.Store.TaskDecisions(c.Ctx, t.ID)
	if err != nil {
		return nil, err
	}
	costs, err := webTaskCosts(c.Ctx, w.Store, c.Now)
	if err != nil {
		return nil, err
	}
	p := webReviewPage{
		Cost: webCostText(costs, t.ID), ID: r.ID, Task: servewebText(t.ID, 20), Title: servewebText(t.Title, servewebTextLimit), Status: reviewsStatusText(r),
		Tests: servewebText(reviewsTestsText(r), 30), TestsDetail: servewebText(r.TestsDetail, servewebTextLimit),
		Summary: servewebText(r.Summary, webReviewSummaryLimit), PR: servewebText(r.PRURL, 200), Branch: servewebText(t.Branch, 100),
		Pending: r.Status == model.ReviewPending, Skipped: servewebText(r.SkillsSkipped, 300),
		TitleChars: utf8.RuneCountInString(t.Title), SummaryChars: utf8.RuneCountInString(r.Summary),
	}
	p.TitleLong = p.TitleChars > webTitleLimit
	p.SummaryText = webCount(p.SummaryChars)
	a, b, d := review.Split(ds, c.Now)
	p.Assumptions, p.Blocking, p.Decided = webReviewDecisions(a), webReviewDecisions(b), webReviewDecisions(d)
	stat, note, head := review.DiffStat(c.Ctx, t, gitops.StatWidth)
	p.DiffStat, p.DiffNote, p.Head = stat, servewebText(note, 300), head
	p.CI = webReviewFetchCI(c.Ctx, t, c.Now)
	if p.Pending && r.SessionID != "" {
		p.Evidence = skillEvidence(c, w.Store, t, r, head)
		p.Skill = skillUI(c, w.skillChoices(c.Ctx), r.SessionID, true)
	}
	return p, nil
}

// webReviewFetchCI reads the pull request and its checks, for at most
// webReviewCITimeout.
func webReviewFetchCI(ctx context.Context, t model.Task, now time.Time) webReviewCI {
	cctx, cancel := context.WithTimeout(ctx, webReviewCITimeout)
	defer cancel()
	res := review.FetchCI(cctx, t, now)
	if cctx.Err() != nil {
		return webReviewCI{Note: "checking…"}
	}
	out := webReviewCI{Note: servewebText(res.Note, 300)}
	if res.PR != nil {
		out.Line = servewebText(res.PR.Line(), 200)
		for _, k := range res.PR.Checks[:min(len(res.PR.Checks), servewebRowCap)] {
			out.Checks = append(out.Checks, struct{ Name, Result string }{servewebText(k.Name, 80), servewebText(k.Result, 20)})
		}
	}
	return out
}

// webReviewPending is the pending review and task the form names.
func webReviewPending(w *serveWeb, c *webCtx, f url.Values) (model.Review, model.Task, error) {
	return review.Pending(c.Ctx, w.Store, f.Get("id"))
}

func webReviewPrepareApprove(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	r, t, err := webReviewPending(w, c, f)
	if err != nil {
		return "", err
	}
	if f.Get("head") == "" {
		return "", errors.New("the review shows no branch head to approve")
	}
	return "Approve " + servewebText(r.ID, 20) + ": open a pull request for branch " + servewebText(t.Branch, 100) +
		" at commit " + servewebText(f.Get("head"), 12) + ". Nothing is merged.", nil
}

func webReviewPrepareChanges(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	r, _, err := webReviewPending(w, c, f)
	if err != nil {
		return "", err
	}
	note, err := task.NormalizeNote(strings.TrimSpace(f.Get("note")))
	if err != nil {
		return "", errors.New("the note must be 1 to 600 characters once cleaned")
	}
	return "Request changes on " + servewebText(r.ID, 20) + " and send the agent this note: " + servewebText(note, 600), nil
}

func webReviewPrepareDrop(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	r, t, err := webReviewPending(w, c, f)
	if err != nil {
		return "", err
	}
	return "Drop " + servewebText(r.ID, 20) + " and task " + servewebText(t.ID, 20) + ". Its agent is not stopped.", nil
}

// webReviewAfter logs a review action's outcome and, once it closed the
// review, re-applies the task's window markers.
func webReviewAfter(w *serveWeb, c *webCtx, id, line string, err error) (string, error) {
	reviewLogOutcome(w.Log, id, line, err)
	if err == nil {
		if cfg, cerr := loadConfig(); cerr == nil {
			if r, found, gerr := w.Store.GetReview(c.Ctx, id); gerr == nil && found {
				reviewMarkers(c.Ctx, w.Store, w.Tmux, cfg.LogPath, r.TaskID)
			}
		}
	}
	return line, err
}

func webReviewRunApprove(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	if err = reconcile(c.Ctx, w.Store, w.Tmux, cfg.LogPath, c.Now); err != nil {
		return "", err
	}
	line, err := review.Approve(c.Ctx, review.Approval{
		Store: w.Store, Config: cfg, ReviewID: f.Get("id"), How: model.ApprovePR, Seen: f.Get("head"), Via: model.AnsweredSSH, Now: c.Now, Tmux: w.Tmux, Logger: w.Log,
	})
	return webReviewAfter(w, c, f.Get("id"), line, err)
}

func webReviewRunChanges(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	line, err := review.RequestChanges(c.Ctx, w.Store, w.Tmux, w.Log, f.Get("id"), f.Get("note"), model.AnsweredSSH, c.Now)
	return webReviewAfter(w, c, f.Get("id"), line, err)
}

func webReviewRunDrop(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	line, err := review.Drop(c.Ctx, w.Store, f.Get("id"), model.AnsweredSSH, c.Now)
	return webReviewAfter(w, c, f.Get("id"), line, err)
}
