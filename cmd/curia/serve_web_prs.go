package main

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/store"
)

// The PRs screen (MIT-425, MIT-428): pull requests per repository Curia knows, read through
// gh (read-only, like `curia ci`) and cached, and the work that is not in a pull request yet
// (the pending reviews). A repository's gh answer is reused for webPRsTTL.

const (
	webPRsTTL         = time.Minute
	webPRsListLimit   = 10 * time.Second // the cheap list
	webPRsChecksLimit = 40 * time.Second // statusCheckRollup is the slow part (MIT-449)
	webPRsPerRepo     = 15
	webPRsPreCap      = 20
)

func init() {
	// No panels: the page runs gh and git, so it is not refetched every beat.
	registerWebScreen(webScreen{
		Name: "prs", Path: "/prs", Title: "PRs", Order: 45, Tmpl: webTmpl("prs"),
		Assets: []string{"charts.css", "prs.css"}, Page: webPRs,
	})
}

type webPR struct {
	Number         int
	Title, Review  string
	State, Summary string
	URL            string // https only, else ""
	Cost           string // what the task behind it cost; filled per page load, never cached
	Phase          string // the phase to record (review.CIPR.Phase)
	updated        string
}

type webPRRepo struct {
	Repo, Note   string // Note: the list failed, nothing to show
	Path         string // the repository path, the key of the recorded phases
	NoteDetail   string // the raw error behind Note
	ChecksNote   string // the list is shown but the checks could not be read
	ChecksDetail string // the raw error behind ChecksNote
	Open, Done   []webPR
}

type webPRCached struct {
	at   time.Time
	repo webPRRepo
}

// webPRsCache holds each repository's last gh answer, by repository path.
var webPRsCache sync.Map

// webTitleLimit is the usual longest pull request title, in characters.
const webTitleLimit = 72

type webPRPre struct {
	Task, Title, Branch, Tests, TestsDetail, Review string
	Chars, Lines, Commits, TitleChars               int
	TitleLong                                       bool   // the title runs over webTitleLimit
	Changes, Note                                   string // the diff stat's last line: counts only
	Cost                                            string
}

type webPRsPage struct {
	Repos  []webPRRepo
	Pre    []webPRPre
	Groups []webPRGroup
	Axis   string
}

func webPRs(w *serveWeb, c *webCtx) (any, error) {
	ts, err := w.Store.ListTasks(c.Ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	var repos []string
	for _, t := range ts {
		if t.Repo != "" && t.Status != model.TaskDropped && !slices.Contains(repos, t.Repo) {
			repos = append(repos, t.Repo)
		}
	}
	costs, err := webTaskCosts(c.Ctx, w.Store, c.Now)
	if err != nil {
		return nil, err
	}
	page := webPRsPage{Repos: make([]webPRRepo, len(repos))}
	var wg sync.WaitGroup
	for i, r := range repos {
		wg.Go(func() { page.Repos[i] = webPRsRepo(c.Ctx, r, c.Now) })
	}
	rs, err := w.Store.ListReviews(c.Ctx, store.ReviewFilter{Statuses: []model.ReviewStatus{model.ReviewPending}})
	if err != nil {
		return nil, err
	}
	for _, r := range rs[:min(len(rs), webPRsPreCap)] {
		t, found, terr := w.Store.GetTask(c.Ctx, r.TaskID)
		if terr != nil {
			return nil, terr
		}
		if found && t.Status != model.TaskDropped {
			p := webPRsPre(c.Ctx, t, r)
			p.Cost = webCostText(costs, t.ID)
			page.Pre = append(page.Pre, p)
		}
	}
	wg.Wait()
	if err = webPRsRecord(c.Ctx, w.Store, &page, c.Now); err != nil {
		return nil, err
	}
	if err = webPRsGroups(c.Ctx, w.Store, &page, c.Now); err != nil {
		return nil, err
	}
	return page, webPRsCosts(c, w, costs, &page)
}

// webPRsPre is one waiting review: counts only, never the diff or the summary text.
func webPRsPre(ctx context.Context, t model.Task, r model.Review) webPRPre {
	p := webPRPre{
		Task: servewebText(t.ID, 20), Title: servewebText(t.Title, servewebTextLimit), Branch: servewebText(t.Branch, 100), Review: servewebText(r.ID, 20),
		Tests: servewebText(reviewsTestsText(r), 30), TestsDetail: servewebText(r.TestsDetail, servewebTextLimit),
		Chars: utf8.RuneCountInString(r.Summary), TitleChars: utf8.RuneCountInString(t.Title),
	}
	p.TitleLong = p.TitleChars > webTitleLimit
	if s := strings.TrimSpace(r.Summary); s != "" {
		p.Lines = strings.Count(s, "\n") + 1
	}
	stat, note, head := review.DiffStat(ctx, t, gitops.StatWidth)
	p.Note = servewebText(note, 200)
	if stat != "" {
		lines := strings.Split(strings.TrimSpace(stat), "\n")
		p.Changes = servewebText(lines[len(lines)-1], 200)
	}
	if head != "" {
		p.Commits, _ = gitops.Ahead(ctx, t, head)
	}
	return p
}

// webPRsRepo is repo's pull requests from the cache, or from gh when the cache is older than webPRsTTL.
func webPRsRepo(ctx context.Context, repo string, now time.Time) webPRRepo {
	if v, ok := webPRsCache.Load(repo); ok {
		if e, isEntry := v.(webPRCached); isEntry && now.Sub(e.at) < webPRsTTL {
			return e.repo
		}
	}
	out := webPRsFetch(ctx, repo)
	if out.Note == "" && out.ChecksNote == "" { // a failure is never cached: the next load retries
		webPRsCache.Store(repo, webPRCached{now, out})
	}
	return out
}

// webPRsCosts puts each pull request's task cost on its row, matching the pull request URL a
// closed review kept. The rows are copied: the cached ones are shared.
func webPRsCosts(c *webCtx, w *serveWeb, costs map[string]string, page *webPRsPage) error {
	rs, err := w.Store.ListReviews(c.Ctx, store.ReviewFilter{})
	if err != nil {
		return err
	}
	taskOf := map[string]string{}
	for _, r := range rs {
		if r.PRURL != "" {
			taskOf[r.PRURL] = r.TaskID
		}
	}
	for i := range page.Repos {
		for _, rows := range []*[]webPR{&page.Repos[i].Open, &page.Repos[i].Done} {
			*rows = slices.Clone(*rows)
			for j := range *rows {
				(*rows)[j].Cost = webCostText(costs, taskOf[(*rows)[j].URL])
			}
		}
	}
	return nil
}

// webPRsFetch reads the cheap list first, then the checks of the open ones under a longer
// limit. Note or ChecksNote is set when one failed, and then nothing is cached (webPRsRepo).
func webPRsFetch(ctx context.Context, repo string) webPRRepo {
	out := webPRRepo{Repo: servewebText(filepath.Base(repo), 120), Path: repo}
	lctx, cancel := context.WithTimeout(ctx, webPRsListLimit)
	defer cancel()
	raw, err := review.GH(lctx, repo, "pr", "list", "--state", "all", "--limit", "30",
		"--json", "number,title,state,url,reviewDecision,updatedAt")
	var items []json.RawMessage
	if err == nil {
		err = json.Unmarshal(raw, &items)
	}
	if err != nil {
		out.Note, out.NoteDetail = webPlainError("Could not read pull requests from GitHub; it will retry on the next load", err)
		return out
	}
	for _, it := range items {
		var m struct{ Title, ReviewDecision, UpdatedAt string }
		pr, perr := review.ParseCI(it, time.Now())
		if perr != nil || json.Unmarshal(it, &m) != nil {
			continue
		}
		p := webPR{
			Number: pr.Number, Title: servewebText(m.Title, servewebTextLimit), State: strings.ToLower(pr.State),
			Review: strings.ToLower(strings.ReplaceAll(servewebText(m.ReviewDecision, 40), "_", " ")), updated: m.UpdatedAt,
			Phase: pr.Phase(),
		}
		if strings.HasPrefix(pr.URL, "https://") {
			p.URL = pr.URL
		}
		if p.State == "open" {
			out.Open = append(out.Open, p)
		} else {
			out.Done = append(out.Done, p)
		}
	}
	slices.SortStableFunc(out.Done, func(a, b webPR) int { return cmp.Compare(b.updated, a.updated) })
	out.Open, out.Done = out.Open[:min(len(out.Open), webPRsPerRepo)], out.Done[:min(len(out.Done), webPRsPerRepo)]
	if len(out.Open) > 0 {
		webPRsChecks(ctx, repo, &out)
	}
	return out
}

// webPRsChecks fills Summary of the open pull requests from one `gh pr list --state open`.
func webPRsChecks(ctx context.Context, repo string, out *webPRRepo) {
	cctx, cancel := context.WithTimeout(ctx, webPRsChecksLimit)
	defer cancel()
	raw, err := review.GH(cctx, repo, "pr", "list", "--state", "open", "--limit", "30",
		"--json", "number,state,mergeable,url,statusCheckRollup")
	var items []json.RawMessage
	if err == nil {
		err = json.Unmarshal(raw, &items)
	}
	if err != nil {
		out.ChecksNote, out.ChecksDetail = webPlainError("Could not read CI checks from GitHub; they are read again on the next load", err)
		return
	}
	line, phase := map[int]string{}, map[int]string{}
	for _, it := range items {
		if pr, perr := review.ParseCI(it, time.Now()); perr == nil {
			line[pr.Number], phase[pr.Number] = servewebText(pr.Line(), 200), pr.Phase()
		}
	}
	for i := range out.Open {
		out.Open[i].Summary = line[out.Open[i].Number]
		if ph := phase[out.Open[i].Number]; ph != "" {
			out.Open[i].Phase = ph
		}
	}
}
