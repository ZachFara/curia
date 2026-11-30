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
	webPRsTTL     = time.Minute
	webPRsGHLimit = 10 * time.Second
	webPRsPerRepo = 15
	webPRsPreCap  = 20
)

func init() {
	// No panels: the page runs gh and git, so it is not refetched every beat.
	registerWebScreen(webScreen{
		Name: "prs", Path: "/prs", Title: "PRs", Order: 45, Tmpl: webTmpl("prs"),
		Assets: []string{"prs.css"}, Page: webPRs,
	})
}

type webPR struct {
	Number         int
	Title, Review  string
	State, Summary string
	URL            string // https only, else ""
	updated        string
}

type webPRRepo struct {
	Repo, Note string
	Open, Done []webPR
}

type webPRCached struct {
	at   time.Time
	repo webPRRepo
}

// webPRsCache holds each repository's last gh answer, by repository path.
var webPRsCache sync.Map

type webPRPre struct {
	Task, Title, Branch, Tests, TestsDetail, Review string
	Chars, Lines, Commits                           int
	Changes, Note                                   string // the diff stat's last line: counts only
}

type webPRsPage struct {
	Repos []webPRRepo
	Pre   []webPRPre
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
			page.Pre = append(page.Pre, webPRsPre(c.Ctx, t, r))
		}
	}
	wg.Wait()
	return page, nil
}

// webPRsPre is one waiting review: counts only, never the diff or the summary text.
func webPRsPre(ctx context.Context, t model.Task, r model.Review) webPRPre {
	p := webPRPre{
		Task: servewebText(t.ID, 20), Title: servewebText(t.Title, servewebTextLimit), Branch: servewebText(t.Branch, 100), Review: servewebText(r.ID, 20),
		Tests: servewebText(reviewsTestsText(r), 30), TestsDetail: servewebText(r.TestsDetail, servewebTextLimit),
		Chars: utf8.RuneCountInString(r.Summary),
	}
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
	webPRsCache.Store(repo, webPRCached{now, out})
	return out
}

func webPRsFetch(ctx context.Context, repo string) webPRRepo {
	out := webPRRepo{Repo: servewebText(filepath.Base(repo), 120)}
	gctx, cancel := context.WithTimeout(ctx, webPRsGHLimit)
	defer cancel()
	raw, err := review.GH(gctx, repo, "pr", "list", "--state", "all", "--limit", "30",
		"--json", "number,title,state,mergeable,url,reviewDecision,updatedAt,statusCheckRollup")
	var items []json.RawMessage
	if err == nil {
		err = json.Unmarshal(raw, &items)
	}
	if err != nil {
		out.Note = "no pull requests read: " + servewebText(err.Error(), 200)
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
		}
		if strings.HasPrefix(pr.URL, "https://") {
			p.URL = pr.URL
		}
		if p.State == "open" {
			p.Summary = servewebText(pr.Line(), 200)
			out.Open = append(out.Open, p)
		} else {
			out.Done = append(out.Done, p)
		}
	}
	slices.SortStableFunc(out.Done, func(a, b webPR) int { return cmp.Compare(b.updated, a.updated) })
	out.Open, out.Done = out.Open[:min(len(out.Open), webPRsPerRepo)], out.Done[:min(len(out.Done), webPRsPerRepo)]
	return out
}
