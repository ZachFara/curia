package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
)

// Run a skill in many sessions (MIT-485): one held write, POST /w/skills/send
// with `skill`, optional `extra` and one `session` per chosen session. One
// confirmation types "/<skill> <extra>" into each, through the same guarded
// typing path as the Code page (deliver.Raw), and says per session what
// happened. The screen has no page and no nav entry, as Jump has; its path
// has an {id} so the confirm page's Back is "/".
func init() {
	registerWebScreen(webScreen{
		Name: "skills", Path: "/skills/{id}", Title: "Skills", Tmpl: `{{define "body"}}{{end}}`,
		Off:    func(*serveWeb) bool { return true },
		Page:   func(*serveWeb, *webCtx) (any, error) { return nil, errWebNotFound },
		Writes: map[string]webWrite{"send": {Prepare: skillPrepare, Run: skillRun}},
	})
}

const skillMaxSessions = 20

func (w *serveWeb) skillChoices(ctx context.Context) []webSkill { return skillChoices(ctx, w.Store) }

// skillForm checks the form: a skill that exists and one to skillMaxSessions
// distinct session ids. It returns the text to type and the ids.
func (w *serveWeb) skillForm(ctx context.Context, form url.Values) (text string, ids []string, err error) {
	name := form.Get("skill")
	if !slices.ContainsFunc(w.skillChoices(ctx), func(s webSkill) bool { return s.Name == name }) {
		return "", nil, fmt.Errorf("no such skill %q", servewebText(name, 60))
	}
	text = "/" + name
	if extra := sanitize.Line(form.Get("extra"), codeMaxText); extra != "" {
		text += " " + extra
	}
	for _, id := range form["session"] {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > skillMaxSessions {
		return "", nil, fmt.Errorf("choose 1 to %d sessions", skillMaxSessions)
	}
	return text, ids, nil
}

func skillPrepare(w *serveWeb, c *webCtx, form url.Values) (string, error) {
	text, ids, err := w.skillForm(c.Ctx, form)
	if err != nil {
		return "", err
	}
	var labels []string
	for _, id := range ids {
		s, found, err := w.Store.GetSession(c.Ctx, id)
		if err != nil || !found {
			return "", fmt.Errorf("no such session %q", servewebText(id, 40))
		}
		labels = append(labels, codeLabel(s))
	}
	return fmt.Sprintf("Type %s into %d sessions: %s. Each is checked again when you confirm; any that cannot take it are named afterwards.", text, len(ids), strings.Join(labels, ", ")), nil
}

func skillRun(w *serveWeb, c *webCtx, form url.Values) (string, error) {
	text, ids, err := w.skillForm(c.Ctx, form)
	if err != nil {
		return "", err
	}
	rs := w.skillSend(c, text, ids)
	var failed []string
	for _, r := range rs {
		if r.Why != "" {
			failed = append(failed, r.Label+" ("+r.Why+")")
		}
	}
	out := fmt.Sprintf("Sent %s to %d of %d sessions.", servewebText(text, 80), len(rs)-len(failed), len(rs))
	if len(failed) > 0 {
		out += " Not sent: " + strings.Join(failed, "; ")
	}
	return out, nil
}

// skillSend types text into each session and returns one result per id, in order.
func (w *serveWeb) skillSend(c *webCtx, text string, ids []string) []skillResult {
	out := skillSend(c.Ctx, w.Store, w.Tmux, w.Log, text, ids, c.Now)
	for _, r := range out {
		if r.Why == "" {
			w.record(c.Ctx, c.Device, r.Task, "sent "+servewebText(text, 80)+" from a batch", c.Now)
		}
	}
	return out
}

// webSkillForm is the "Run skill" form of a page: Session is the one session
// it sends to; empty, it sends to the ticked rows that name form="skills-form".
type webSkillForm struct {
	CSRF, Session string
	Skills        []webSkill
}

// webSkillEvidence is one pinned skill's run state, in words.
type webSkillEvidence struct {
	Name, Text string
	Switch     webAutoSwitch
}

// webAutoSwitch is the per-project switch under a pinned skill, "Agents run this before submitting"
// (MIT-511). CSRF is empty when the page cannot write: the state is then shown as text.
type webAutoSwitch struct {
	CSRF, Repo, Skill string
	Back              string // set on the Settings page: the confirm shows there, in place
	On                bool
}

// skillUI is the form for a page, or nil when writes are off or no skill is found.
// perSession is true for a form that sends to one session: with none, there is no form.
func skillUI(c *webCtx, skills []webSkill, session string, perSession bool) *webSkillForm {
	if !c.Write || len(skills) == 0 || perSession && session == "" {
		return nil
	}
	return &webSkillForm{CSRF: c.CSRF, Session: session, Skills: skills}
}

// skillEvidence says for each pinned skill whether the review's session ran it
// after the commit head was made; a git or store failure leaves it empty.
func skillEvidence(c *webCtx, st *store.Store, t model.Task, r model.Review, head string) []webSkillEvidence {
	runs := skillRunsOf(c.Ctx, st, t, r, head, c.Now)
	out := make([]webSkillEvidence, len(runs))
	for i, run := range runs {
		out[i] = webSkillEvidence{Name: run.Name, Text: run.Text, Switch: webAutoSwitch{Repo: t.Repo, Skill: run.Skill, On: run.AutoOn}}
		if c.Write {
			out[i].Switch.CSRF = c.CSRF
		}
	}
	return out
}
