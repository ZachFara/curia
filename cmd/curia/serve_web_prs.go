package main

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
)

// The PRs screen (MIT-425, MIT-428): pull requests per repository Curia knows, read through
// gh (read-only, like `curia ci`) and cached, and the work that is not in a pull request yet
// (the pending reviews). A repository's gh answer is reused for webPRsTTL.

func init() {
	// No panels: the page runs gh and git, so it is not refetched every beat.
	registerWebScreen(webScreen{
		Name: "prs", Path: "/prs", Title: "PRs", Order: 45, Tmpl: webTmpl("prs"),
		Assets: []string{"charts.css", "prs.css"}, Page: webPRs,
	})
}

// webTitleLimit is the usual longest pull request title, in characters.
const webTitleLimit = 72

type webPRPre struct {
	Task, Title, Branch, Tests, TestsDetail, Review, Head string
	Chars, Lines, Commits, TitleChars                     int
	TitleLong                                             bool   // the title runs over webTitleLimit
	DescText                                              string // Chars with digit groups: "1,840"
	Changes, Note                                         string // the diff stat's last line: counts only
	Cost                                                  string
	Skill                                                 *webSkillForm
}

type webPRsPage struct {
	Repos    []webPRRepo
	Pre      []webPRPre
	Groups   []webPRGroup
	Axis     string
	Project  string         // the project filter, "" for all
	Projects []servewebRepo // every project a task belongs to, for the filter
	Loading  bool           // gh or the costs are still being read: the page reloads itself
}

func webPRs(w *serveWeb, c *webCtx) (any, error) {
	repos, err := prsRepos(c.Ctx, w.Store)
	if err != nil {
		return nil, err
	}
	page := webPRsPage{}
	page.Projects, page.Project, repos = webPRsProjects(repos, c.Query.Get("project"))
	costs, costsOK := webTaskCostsNow(w.Store, c.Now)
	var reposLoading bool
	page.Repos, reposLoading = prsFetchNow(repos, c.Now)
	page.Loading = reposLoading || !costsOK
	page.Pre, err = webPRsPending(c, w, page.Project, costs)
	if err != nil {
		return nil, err
	}
	if err = prsRecord(c.Ctx, w.Store, page.Repos, c.Now); err != nil {
		return nil, err
	}
	if err = webPRsGroups(c.Ctx, w.Store, &page, c.Now); err != nil {
		return nil, err
	}
	return page, webPRsCosts(c, w, costs, &page)
}

// webPRsPending is the waiting reviews of the project ("" for all) as page rows.
func webPRsPending(c *webCtx, w *serveWeb, project string, costs map[string]string) ([]webPRPre, error) {
	pairs, err := prsPending(c.Ctx, w.Store, project)
	if err != nil {
		return nil, err
	}
	skills := w.skillChoices(c.Ctx)
	var pre []webPRPre
	for _, k := range pairs {
		p := webPRsPre(c.Ctx, k.Task, k.Review)
		p.Cost = webCostText(costs, k.Task.ID)
		p.Skill = skillUI(c, skills, k.Review.SessionID, true)
		pre = append(pre, p)
	}
	return pre, nil
}

// webPRsPre is one waiting review: counts only, never the diff or the summary text.
func webPRsPre(ctx context.Context, t model.Task, r model.Review) webPRPre {
	p := webPRPre{
		Task: servewebText(t.ID, 20), Title: servewebText(t.Title, servewebTextLimit), Branch: servewebText(t.Branch, 100), Review: servewebText(r.ID, 20),
		Tests: servewebText(reviewsTestsText(r), 30), TestsDetail: servewebText(r.TestsDetail, servewebTextLimit),
		Chars: utf8.RuneCountInString(r.Summary), TitleChars: utf8.RuneCountInString(t.Title),
	}
	p.TitleLong = p.TitleChars > webTitleLimit
	p.DescText = webCount(p.Chars)
	if s := strings.TrimSpace(r.Summary); s != "" {
		p.Lines = strings.Count(s, "\n") + 1
	}
	stat, note, head := review.DiffStat(ctx, t, gitops.StatWidth)
	p.Note = servewebText(note, 200)
	if stat != "" {
		lines := strings.Split(strings.TrimSpace(stat), "\n")
		p.Changes = servewebText(lines[len(lines)-1], 200)
	}
	p.Head = head
	if head != "" {
		p.Commits, _ = gitops.Ahead(ctx, t, head)
	}
	return p
}

// webPRsCosts puts each pull request's task cost on its row, matching the pull request URL a
// closed review kept. The rows are copied: the cached ones are shared.
func webPRsCosts(c *webCtx, w *serveWeb, costs map[string]string, page *webPRsPage) error {
	taskOf, err := prsTaskOfURL(c.Ctx, w.Store)
	if err != nil {
		return err
	}
	for i := range page.Repos {
		for _, rows := range []*[]webPR{&page.Repos[i].Open, &page.Repos[i].Done} {
			*rows = slices.Clone(*rows)
			for j := range *rows {
				(*rows)[j].Cost = webCostText(costs, taskOf[(*rows)[j].URL])
			}
		}
		webPRsColumns(&page.Repos[i])
	}
	return nil
}
