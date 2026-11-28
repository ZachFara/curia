package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/lifecycle"
	"github.com/ZachFara/curia/internal/mcp"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
)

// mcpAgent is mcp.Deps.Agent: the switches for a repository, from the user
// file as it is now (a switch the user flips takes effect on the next call).
func mcpAgent() func(string) config.Agent {
	home, err := os.UserHomeDir()
	if err != nil {
		return func(string) config.Agent { return config.Agent{} } // fail closed
	}
	return func(repo string) config.Agent { return config.AgentFor(configFile(home), repo) }
}

// mcpAct is mcp.Deps.Act: it carries out an action whose switch the tool
// already checked. The task, review or ticket must belong to the caller's
// repository, so a switch for one repository never reaches another.
func mcpAct(st *store.Store, cfg config.Config, tm tmux.Client, logger *slog.Logger) func(context.Context, mcp.Caller, string, mcp.ActArgs) (string, error) {
	return func(ctx context.Context, c mcp.Caller, action string, a mcp.ActArgs) (string, error) {
		repo, err := mcpActRepo(ctx, st, action, a.ID)
		if err != nil {
			return "", err
		}
		if repo != c.Repo {
			return "", fmt.Errorf("%s belongs to another repository than your session's", a.ID)
		}
		var out bytesLine
		switch action {
		case "mark_ready":
			if err = taskUpdate(ctx, cfg, a.ID, nil, func(t *model.Task) { t.Status = model.TaskReady }); err == nil {
				err = taskMarkReady(ctx, cfg, a.ID)
			}
			return a.ID + " ready", err
		case "spawn":
			r, serr := lifecycle.SpawnTask(ctx, st, tm, cfg, a.ID, lifecycle.SpawnOptions{Wait: lifecycle.SpawnWait, Out: io.Discard, ReadyOnly: true, FiledOK: true})
			if serr != nil {
				return "", serr
			}
			return lifecycle.SpawnLine(r), nil
		case "pause":
			err = lifecycle.PauseTask(ctx, st, tm, cfg, a.ID, lifecycle.PauseOptions{}, &out)
		case "resume":
			err = lifecycle.ResumeTask(ctx, st, tm, cfg, a.ID, &out)
		case "clean":
			err = lifecycle.CleanTask(ctx, st, tm, cfg, a.ID, false, &out)
		case "push":
			return lifecycle.PushTask(ctx, st, cfg, a.ID)
		case "approve_merge":
			return review.Approve(ctx, review.Approval{Store: st, Config: cfg, ReviewID: a.ID, How: model.ApproveHow(a.How), Seen: a.Head, Via: model.AnsweredCLI, Now: clock()})
		case "answer_ticket":
			return mcpAnswer(ctx, st, tm, logger, c, a)
		default:
			err = errors.New("unknown action")
		}
		return out.last(a.ID + " " + action + " done"), err
	}
}

// mcpActRepo is the repository of the task, review or ticket id names.
func mcpActRepo(ctx context.Context, st *store.Store, action, id string) (string, error) {
	switch action {
	case "approve_merge":
		_, t, err := review.Pending(ctx, st, id)
		return t.Repo, err
	case "answer_ticket":
		d, found, err := st.GetDecision(ctx, id)
		if err == nil && !found {
			err = fmt.Errorf("no decision %s", id)
		}
		return d.Repo, err
	}
	t, found, err := st.GetTask(ctx, id)
	if err == nil && !found {
		err = fmt.Errorf("no task %s", id)
	}
	return t.Repo, err
}

// mcpAnswer answers a ticket for an agent: the answer says who gave it.
func mcpAnswer(ctx context.Context, st *store.Store, tm tmux.Client, logger *slog.Logger, c mcp.Caller, a mcp.ActArgs) (string, error) {
	if (a.Option == "") == (a.Text == "") {
		return "", errors.New("give exactly one of option or text")
	}
	reason := "answered by agent session " + sanitize.Line(c.SessionID, 40)
	if a.Reason != "" {
		reason += ": " + a.Reason
	}
	out, err := deliver.Answer(ctx, st, tm, logger, a.ID, model.Answer{Key: a.Option, Text: a.Text, Reasoning: reason, Via: model.AnsweredCLI}, clock())
	if err != nil {
		return "", err
	}
	return decideLine(out), nil
}

// bytesLine collects what a lifecycle call prints and keeps its last line.
type bytesLine struct{ b []byte }

func (l *bytesLine) Write(p []byte) (int, error) { l.b = append(l.b, p...); return len(p), nil }

func (l *bytesLine) last(fallback string) string {
	s := sanitize.Line(string(l.b), 300)
	if s == "" {
		return fallback
	}
	return s
}

// agentSwitchOn reports whether the user switched action on for the
// repository of the working directory.
func agentSwitchOn(action string) bool {
	home, err := os.UserHomeDir()
	wd, werr := os.Getwd()
	if err != nil || werr != nil {
		return false
	}
	repo, _, _ := gitops.Info(context.Background(), wd, nil, subprocessTimeout)
	return config.AgentFor(configFile(home), repo).Allows(action)
}

// userOrSwitch is userOnly, except that when the user switched action on for
// this repository, any caller may (decision 0046). With the switch off,
// as before.
func userOrSwitch(command, what, action string) error {
	err := userOnly(command, what)
	if err != nil && agentSwitchOn(action) {
		return nil
	}
	return err
}
