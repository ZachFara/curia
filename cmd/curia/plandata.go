package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/route"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
)

// The data and the store half of starting a plan session, for the web Plan
// screen and the tmux UI alike (the plan agent itself is spawned by the caller).

const planPrefix = "Use the curia-plan skill."

// planInfo is one started plan; Session is its session's id, "" when that has ended.
// State is set by planState.
type planInfo struct {
	Name, Repo, Session, State string
}

// planState is what a plan's row says after its folder: "failed" when the folder is gone, "" while
// its session is live, "starting" for its first hour without one, then "ended" (its first prompt was
// delivered to a pane, so it ran and finished).
func planState(folder string, started, now time.Time, linked bool) string {
	switch _, err := os.Stat(folder); {
	case errors.Is(err, fs.ErrNotExist):
		return "failed"
	case linked:
		return ""
	case now.Sub(started) > time.Hour:
		return "ended"
	}
	return "starting"
}

// planList is the repositories a plan can start in and the plans started, and
// flags each plan's live session as a plan session (idempotent).
func planList(ctx context.Context, st *store.Store, now time.Time) (repos []string, plans []planInfo, err error) {
	cands, sessions, err := sayCandidates(ctx, st, now)
	if err != nil {
		return nil, nil, err
	}
	for _, k := range cands {
		if k.Type == route.TargetRepo && !slices.Contains(repos, k.Repo) {
			repos = append(repos, k.Repo)
		}
	}
	msgs, err := st.ListMessages(ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgDelivered}})
	if err != nil {
		return nil, nil, err
	}
	for _, m := range msgs {
		if m.Kind != model.KindSession || !strings.HasPrefix(m.Text, planPrefix) {
			continue
		}
		pl := planInfo{Name: planName(m.Text), Repo: m.TargetRepo}
		if i := slices.IndexFunc(sessions, func(s model.Session) bool { return s.Pane != "" && s.Pane == m.ResultRef }); i >= 0 {
			pl.Session = sessions[i].ID
			if err := planMarkSession(ctx, st, pl.Session, now); err != nil {
				return nil, nil, err
			}
		}
		pl.State = planState(m.TargetRepo, m.CreatedAt, now, pl.Session != "")
		plans = append(plans, pl)
	}
	return repos, plans, nil
}

// planName is the project name in a first prompt "... Project: <name>. Idea: ...".
func planName(text string) string {
	_, rest, _ := strings.Cut(text, "Project: ")
	name, _, _ := strings.Cut(rest, ". Idea: ")
	return name
}

// planPrompt is the first prompt, or the reason the form is refused.
func planPrompt(name, idea, key string) (cleanName, prompt string, err error) {
	name, idea, key = sanitize.Line(name, 80), sanitize.Line(idea, 500), sanitize.Line(key, 40)
	if name == "" || idea == "" {
		return "", "", errors.New("a name and an idea are needed")
	}
	prompt = fmt.Sprintf("%s Project: %s. Idea: %s.", planPrefix, name, strings.TrimRight(idea, "."))
	if key != "" {
		prompt += " Cairn project: " + key + "."
	}
	if n := len([]rune(prompt)); n > message.MaxText {
		return "", "", fmt.Errorf("the idea is too long (%d of %d characters)", n, message.MaxText)
	}
	return name, prompt, nil
}

// planRelease links the Cairn project (when key is given), stores the first
// prompt as a held message for the new session in folder and releases it. The
// caller spawns the session for the returned message.
func planRelease(ctx context.Context, st *store.Store, name, folder, prompt, key string, now time.Time) (model.Message, error) {
	if key = sanitize.Line(key, 40); key != "" {
		if err := planLinkCairn(ctx, st, folder, name, key, now); err != nil {
			return model.Message{}, err
		}
	}
	m := sayPlanRow(sayPlan{}, prompt, model.KindSession, model.MsgHeld, model.RoutedConfirmed, now)
	m.TargetRepo, m.HoldUntil = folder, now.Add(servewebHold)
	m, err := st.CreateMessage(ctx, m)
	if err != nil {
		return m, err
	}
	_, err = st.ReleaseMessage(ctx, m.ID)
	return m, err
}
