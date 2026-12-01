package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/ui"
)

// skillTyped checks name (a skill Claude Code can see) and ids (1 to
// skillMaxSessions distinct sessions) and returns the text to type and the
// ids; it is the check of the web form, shared by `curia skill run` and K.
func skillTyped(ctx context.Context, st *store.Store, name, extra string, ids []string) (string, []string, error) {
	if !slices.ContainsFunc(skillChoices(ctx, st), func(s webSkill) bool { return s.Name == name }) {
		return "", nil, fmt.Errorf("no such skill %q", servewebText(name, 60))
	}
	text := "/" + name
	if extra = sanitize.Line(extra, codeMaxText); extra != "" {
		text += " " + extra
	}
	uniq := slices.Compact(slices.Sorted(slices.Values(ids)))
	if len(uniq) == 0 || len(uniq) > skillMaxSessions {
		return "", nil, fmt.Errorf("choose 1 to %d sessions", skillMaxSessions)
	}
	return text, uniq, nil
}

// skillLines is one line per result: the session, then "sent" or why not.
func skillLines(rs []skillResult) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Label + ": sent"
		if r.Why != "" {
			out[i] = r.Label + ": not sent (" + r.Why + ")"
		}
	}
	return out
}

// skillsSource is the dashboard's ui.SkillsSource over the store; refused is
// the user guard's refusal, which stops the send.
type skillsSource struct {
	st      *store.Store
	tm      tmux.Client
	log     *slog.Logger
	refused error
}

func (s skillsSource) Skills(ctx context.Context) ([]ui.SkillRow, error) {
	var out []ui.SkillRow
	for _, k := range skillChoices(ctx, s.st) {
		out = append(out, ui.SkillRow{Name: k.Name, Desc: k.Desc, Source: k.Source})
	}
	return out, nil
}

// Sessions lists the live sessions, as the Run skill form offers them.
func (s skillsSource) Sessions(ctx context.Context) ([]ui.SkillTarget, error) {
	ss, err := s.st.ListSessions(ctx, store.ListFilter{})
	if err != nil {
		return nil, err
	}
	var out []ui.SkillTarget
	for _, x := range ss {
		if codeLive(x) {
			out = append(out, ui.SkillTarget{ID: x.ID, Label: codeLabel(x), State: string(x.State)})
		}
	}
	return out, nil
}

func (s skillsSource) Send(ctx context.Context, skill string, ids []string) ([]string, error) {
	if s.refused != nil {
		return nil, s.refused
	}
	text, ids, err := skillTyped(ctx, s.st, skill, "", ids)
	if err != nil {
		return nil, err
	}
	return skillLines(skillSend(ctx, s.st, s.tm, s.log, text, ids, clock())), nil
}

var _ ui.AutoSkillSource = settingsSource{}

// AutoSkills is the settings view's switches: each project with each pinned skill.
func (s settingsSource) AutoSkills(ctx context.Context) ([]ui.AutoSkillRow, error) {
	var out []ui.AutoSkillRow
	for _, r := range autoRepos(ctx, s.st) {
		for _, k := range r.Skills {
			out = append(out, ui.AutoSkillRow{Repo: k.Repo, Skill: k.Skill, On: k.On})
		}
	}
	return out, nil
}

// SetAutoSkill flips one switch, refused when the user guard refused the dashboard.
func (s settingsSource) SetAutoSkill(ctx context.Context, repo, skill string, on bool) (string, error) {
	if s.refused != nil {
		return "", s.refused
	}
	return autoSkillWrite(ctx, s.st, repo, skill, on, "dashboard")
}

func init() {
	parent := &cobra.Command{Use: "skill", Short: "List the skills Claude Code can see, or run one in sessions"}
	parent.AddCommand(&cobra.Command{
		Use: "ls", Short: "List the skills: user, project and plugin", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return skillStore(cmd, func(ctx context.Context, st *store.Store, _ *slog.Logger, w io.Writer) error {
				for _, k := range skillChoices(ctx, st) {
					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", k.Name, k.Source, k.Desc)
				}
				return nil
			})
		},
	})
	var extra string
	run := &cobra.Command{
		Use:         "run <skill> <session>...",
		Short:       "Type /<skill> into live sessions (the user only)",
		Annotations: userOnlyMark(),
		Long: "Types /<skill> (and --extra) into each session, through the guarded path the\n" +
			"Code page uses; a session that has ended or waits on a permission prompt is\n" +
			"named and skipped. One to 20 sessions. Refuses to run inside an agent session.",
		Args: cobra.MinimumNArgs(2),
		RunE: userOnlyRunE("skill run", "type a skill into sessions", func(cmd *cobra.Command, args []string) error {
			return skillStore(cmd, func(ctx context.Context, st *store.Store, lg *slog.Logger, w io.Writer) error {
				text, ids, err := skillTyped(ctx, st, args[0], extra, args[1:])
				if err != nil {
					return err
				}
				rs := skillSend(ctx, st, newTmuxClient(), lg, text, ids, clock())
				_, _ = fmt.Fprintln(w, strings.Join(skillLines(rs), "\n"))
				if slices.ContainsFunc(rs, func(r skillResult) bool { return r.Why != "" }) {
					return errors.New("not every session took it")
				}
				return nil
			})
		}),
	}
	run.Flags().StringVar(&extra, "extra", "", "text typed after the skill name")
	parent.AddCommand(run)
	rootCmd.AddCommand(parent)
}

// skillStore opens the config, the store and the log and runs fn.
func skillStore(cmd *cobra.Command, fn func(context.Context, *store.Store, *slog.Logger, io.Writer) error) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	lg, closeLog, err := openLog(cfg.LogPath)
	if err != nil {
		return err
	}
	defer func() { _ = closeLog() }()
	return fn(cmd.Context(), st, lg, cmd.OutOrStdout())
}
