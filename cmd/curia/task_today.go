package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/ui"
)

// Flags of `curia task today`; tests reset them.
var (
	taskTodaySince time.Duration
	taskTodayJSON  bool
)

func init() {
	today := &cobra.Command{
		Use:   "today",
		Short: "List in progress, up next and done since yesterday",
		Long: "Prints three lists from the task cards of `curia task ls`: in progress (running,\n" +
			"needs_decision or review), up next (ready tasks whose needs are all done, highest\n" +
			"priority first) and done (approved or merged within --since, default 24h).\n" +
			"--json prints the three lists as one object.",
		Args: cobra.NoArgs,
		RunE: runTaskToday,
	}
	today.Flags().DurationVar(&taskTodaySince, "since", 24*time.Hour, "the window of the done list")
	today.Flags().BoolVar(&taskTodayJSON, "json", false, "print one JSON object instead of the lists")
	taskCmd.AddCommand(today)
}

// taskTodayLists is the three lists of `curia task today`.
type taskTodayLists struct {
	inProgress, upNext, doneSince []task.Card
}

// taskTodayOf sorts cards into the three lists; a task is done since when its
// newest review was closed at or after since.
func taskTodayOf(cards []task.Card, since time.Time) taskTodayLists {
	var l taskTodayLists
	for _, c := range cards {
		switch {
		case c.Status == model.TaskRunning, c.Status == model.TaskNeedsDecision, c.Status == model.TaskReview:
			l.inProgress = append(l.inProgress, c)
		case c.Status == model.TaskReady && len(c.WaitingOn) == 0:
			l.upNext = append(l.upNext, c)
		case c.Status == model.TaskDone && !c.Review.ClosedAt.Before(since):
			l.doneSince = append(l.doneSince, c)
		}
	}
	slices.SortStableFunc(l.upNext, func(a, b task.Card) int { return cmp.Compare(a.Task.Priority, b.Task.Priority) })
	return l
}

func runTaskToday(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if err = reconcile(cmd.Context(), st, newTmuxClient(), cfg.LogPath, clock()); err != nil {
		return err
	}
	cards, err := taskCards(cmd.Context(), st, clock())
	if err != nil {
		return err
	}
	if err = taskBudgets(cmd.Context(), st, cfg, cards); err != nil {
		return err
	}
	l := taskTodayOf(cards, clock().Add(-taskTodaySince))
	if taskTodayJSON {
		return writeJSON(cmd.OutOrStdout(), taskTodayJSONOf(l), "  ")
	}
	return taskPrintToday(cmd.OutOrStdout(), l, taskTodaySince)
}

// taskTodayOut is the JSON of `curia task today`: the rows of ls, per list.
type taskTodayOut struct {
	InProgress []taskRow `json:"in_progress"`
	UpNext     []taskRow `json:"up_next"`
	DoneSince  []taskRow `json:"done_since"`
}

func taskTodayJSONOf(l taskTodayLists) taskTodayOut {
	return taskTodayOut{
		InProgress: taskRowsOf(l.inProgress),
		UpNext:     taskRowsOf(l.upNext),
		DoneSince:  taskRowsOf(l.doneSince),
	}
}

// taskPrintToday prints each list as a heading with its count, then one line
// per task: id, title, repository and status.
func taskPrintToday(w io.Writer, l taskTodayLists, since time.Duration) error {
	done := "Done since yesterday"
	if since != 24*time.Hour {
		done = "Done in the last " + since.String()
	}
	sections := []struct {
		head  string
		cards []task.Card
	}{{"In progress", l.inProgress}, {"Up next", l.upNext}, {done, l.doneSince}}
	for _, s := range sections {
		if _, err := fmt.Fprintf(w, "%s %d\n", s.head, len(s.cards)); err != nil {
			return err
		}
		for _, c := range s.cards {
			if _, err := fmt.Fprintf(w, "  %s  %s  %s  %s\n", c.Task.ID, sanitize.Line(c.Task.Title, task.MaxTitle),
				sanitize.Line(ui.RepoName(c.Task.Repo), 200), c.Status); err != nil {
				return err
			}
		}
	}
	return nil
}
