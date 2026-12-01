package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/lifecycle"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/ui"
)

// curia plan ls|start and the tmux Plan view: the web Plan screen's data
// (planList, planPrompt, planRelease in plandata.go) and its start, which the
// web runs as a held write and these run at once, for the user at a terminal.

var planFlagName, planFlagFolder, planFlagIdea, planFlagKey string

func init() {
	plan := &cobra.Command{Use: "plan", Short: "List plans and start a planning agent"}
	ls := &cobra.Command{Use: "ls", Short: "List the plans started", Args: cobra.NoArgs, RunE: runPlanLs}
	start := &cobra.Command{
		Use:   "start --name N --folder F --idea TEXT [--key CAIRN]",
		Short: "Start a planning agent for an idea in a git folder (the user only)",
		Long: "Opens a tmux window with an agent in the folder whose first prompt asks it to\n" +
			"interview you and file the project's tasks (the curia-plan skill), as the web\n" +
			"Plan tab does. --key links an existing Cairn project.",
		Args: cobra.NoArgs,
		RunE: userOnlyRunE("plan start", "start a planning agent", runPlanStart),
	}
	start.Annotations = userOnlyMark()
	start.Flags().StringVar(&planFlagName, "name", "", "the project's name")
	start.Flags().StringVar(&planFlagFolder, "folder", "", "the git folder to plan in")
	start.Flags().StringVar(&planFlagIdea, "idea", "", "the idea, in a sentence or two")
	start.Flags().StringVar(&planFlagKey, "key", "", "the Cairn project key to link (optional)")
	plan.AddCommand(ls, start)
	rootCmd.AddCommand(plan)
}

// planStart checks the folder, stores the first prompt and opens the agent's
// window; it returns a line saying what started.
func planStart(ctx context.Context, st *store.Store, tm tmux.Client, name, folder, idea, key string, now time.Time) (string, error) {
	name, prompt, err := planPrompt(name, idea, key)
	if err != nil {
		return "", err
	}
	if err = gitops.CheckRepo(ctx, folder); err != nil {
		return "", errors.New("the folder is not an existing git repository")
	}
	m, err := planRelease(ctx, st, name, folder, prompt, key, now)
	if err != nil {
		return "", err
	}
	pane, _, err := lifecycle.SpawnSession(ctx, st, tm, m, 0)
	if err != nil {
		return "", fmt.Errorf("%s: no window was opened: %s", m.ID, sanitize.Line(err.Error(), 200))
	}
	if _, err = st.ApplyMessage(ctx, m.ID, pane.ID, now); err != nil {
		return "", fmt.Errorf("%s: the agent started but the message was not recorded: %s", m.ID, sanitize.Line(err.Error(), 200))
	}
	return fmt.Sprintf("%s started a planning agent in a new window (%s)", m.ID, pane.ID), nil
}

func runPlanStart(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	line, err := planStart(cmd.Context(), st, newTmuxClient(), planFlagName, planFlagFolder, planFlagIdea, planFlagKey, clock())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), line)
	return err
}

func runPlanLs(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	_, plans, err := planList(cmd.Context(), st, clock())
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if len(plans) == 0 {
		_, err = fmt.Fprintln(out, "no plans started")
		return err
	}
	for _, p := range plans {
		state := "ended"
		if p.Session != "" {
			state = "running"
		}
		if _, err = fmt.Fprintf(out, "%s\t%s\t%s\n", sanitize.Line(p.Name, 80), state, sanitize.Line(p.Repo, 200)); err != nil {
			return err
		}
	}
	return nil
}

// planSource is the Plan view's source: the store and tmux of the dashboard.
type planSource struct {
	st  *store.Store
	tm  tmux.Client
	now func() time.Time
}

func (s planSource) List(ctx context.Context) ([]string, []ui.PlanRow, error) {
	repos, plans, err := planList(ctx, s.st, s.now())
	rows := make([]ui.PlanRow, len(plans))
	for i, p := range plans {
		rows[i] = ui.PlanRow{Name: p.Name, Repo: p.Repo, Session: p.Session}
	}
	return repos, rows, err
}

func (s planSource) Start(ctx context.Context, f ui.PlanForm) (string, error) {
	return planStart(ctx, s.st, s.tm, f.Name, f.Folder, f.Idea, f.Key, s.now())
}
