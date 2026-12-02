package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/ZachFara/curia/internal/gitops"
)

// The Plan screen (MIT-509, D-36): start a project from an idea. Start is a
// held write that opens an agent session in the folder, as the Talk page does
// (D-24: the message is its first prompt); the interview is that session's
// conversation, shown on /plan/{id} with the Code page's templates and send box.
func init() {
	registerWebScreen(webScreen{
		Name: "plan", Path: "/plan", Title: "Plan", Order: 19, Tmpl: webTmpl("plan"),
		Page:   webPlanPage,
		Writes: map[string]webWrite{"start": {Prepare: planPrepare, Run: planRun}},
	})
	registerWebScreen(webScreen{
		Name: "plan-one", Path: "/plan/{id}", Title: "Plan", Tmpl: webTmpl("code") + webTmpl("term") + webTmpl("plan_one"),
		Assets: []string{"code.css"}, Off: func(w *serveWeb) bool { return !w.Code }, Page: webPlanOne,
	})
}

type webPlanRow struct {
	Name, Repo, Link string
	State            string // planState: failed, starting, ended, or "" while its session is live
}

type webPlanData struct {
	Repos []string
	Plans []webPlanRow
}

type webPlanTask struct{ ID, Title, Status string }

// webPlanView is the Code page's view plus the plan's description and tasks.
type webPlanView struct {
	webCodeView
	Description string
	Tasks       []webPlanTask
}

func webPlanPage(w *serveWeb, c *webCtx) (any, error) {
	repos, plans, err := planList(c.Ctx, w.Store, c.Now)
	if err != nil {
		return nil, err
	}
	var p webPlanData
	for _, r := range repos {
		p.Repos = append(p.Repos, servewebText(r, servewebTextLimit))
	}
	for _, pl := range plans {
		row := webPlanRow{Name: servewebText(pl.Name, 80), Repo: servewebText(pl.Repo, servewebTextLimit), State: pl.State}
		if pl.Session != "" {
			row.Link = "/plan/" + url.PathEscape(pl.Session)
		}
		p.Plans = append(p.Plans, row)
	}
	return p, nil
}

func webPlanOne(w *serveWeb, c *webCtx) (any, error) {
	d, err := webCodeChat(w, c)
	if err != nil {
		return nil, err
	}
	cv, ok := d.(webCodeView)
	if !ok {
		return nil, errWebNotFound
	}
	v := webPlanView{webCodeView: cv}
	s, _, err := w.Store.GetSession(c.Ctx, c.Param)
	if err != nil {
		return nil, err
	}
	if v.Description, err = planDescription(c.Ctx, w.Store, s.Repo); err != nil {
		return nil, err
	}
	if v.Description != "" {
		v.Description = servewebText(v.Description, 2000)
	}
	cards, err := taskCards(c.Ctx, w.Store, c.Now)
	for _, k := range cards {
		if k.Task.Repo == s.Repo && len(v.Tasks) < 50 {
			v.Tasks = append(v.Tasks, webPlanTask{servewebText(k.Task.ID, 40), servewebText(k.Task.Title, 120), string(k.Status)})
		}
	}
	return v, err
}

// planForm is the form's name, folder, first prompt and Cairn key, or the reason it is refused.
func planForm(f url.Values) (name, folder, prompt, key string, err error) {
	key = f.Get("key")
	name, prompt, err = planPrompt(f.Get("name"), f.Get("idea"), key)
	return name, strings.TrimSpace(f.Get("folder")), prompt, key, err
}

func planPrepare(_ *serveWeb, c *webCtx, f url.Values) (string, error) {
	name, folder, prompt, _, err := planForm(f)
	if err != nil {
		return "", err
	}
	if err := gitops.CheckRepo(c.Ctx, folder); err != nil {
		return "", errors.New("the folder is not an existing git repository")
	}
	return fmt.Sprintf("Start a planning agent for %q in %s with this first prompt: %s", name, folder, prompt), nil
}

func planRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	name, folder, prompt, key, err := planForm(f)
	if err != nil {
		return "", err
	}
	m, err := planRelease(c.Ctx, w.Store, name, folder, prompt, key, c.Now)
	if err != nil {
		return "", err
	}
	if w.Apps != nil { // Plan starts app sessions by default (MIT-564)
		return w.startApp(c.Ctx, m, "", "", c.Now), nil
	}
	return w.spawnHeldSession(c.Ctx, m, c.Now), nil
}
