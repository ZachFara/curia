package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
)

var ciJSON bool

// ciParallel is how many gh reads run at once; ciTotalLimit bounds the whole command.
const (
	ciParallel   = 4
	ciTotalLimit = 90 * time.Second
)

func init() {
	c := &cobra.Command{
		Use:   "ci [T-id]",
		Short: "Show tasks' pull requests and CI checks (read-only)",
		Long: "Shows, for one task or for every task that has a pull request, the pull request\n" +
			"(number, state, mergeable) and each CI check with its result and duration, read\n" +
			"through gh with a time limit. Nothing is written to GitHub. A task with no branch,\n" +
			"or a gh that is missing or not logged in, gives one line saying so; it never fails.\n" +
			"--json prints the same as JSON.",
		Args: cobra.MaximumNArgs(1),
		RunE: runCI,
	}
	c.Flags().BoolVar(&ciJSON, "json", false, "print JSON instead of text")
	rootCmd.AddCommand(c)
}

// ciEntry is one task's result as printed.
type ciEntry struct {
	Task string `json:"task"`
	review.CIResult
}

func runCI(cmd *cobra.Command, args []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	ctx, cancel := context.WithTimeout(cmd.Context(), ciTotalLimit)
	defer cancel()
	tasks, err := ciTasks(ctx, st, args)
	if err != nil {
		return err
	}
	entries := ciFetch(ctx, tasks)
	if len(args) == 0 { // the list is of tasks that have a pull request
		entries = ciWithPR(entries)
	}
	if ciJSON {
		return writeJSON(cmd.OutOrStdout(), entries, "  ")
	}
	return ciPrint(cmd.OutOrStdout(), entries)
}

func ciTasks(ctx context.Context, st *store.Store, args []string) ([]model.Task, error) {
	if len(args) == 1 {
		if !task.ValidID(args[0]) {
			return nil, fmt.Errorf("%q is not a task id like T-12", sanitize.Line(args[0], 40))
		}
		t, ok, err := st.GetTask(ctx, args[0])
		if err != nil || !ok {
			return nil, fmt.Errorf("no task %s", args[0])
		}
		return []model.Task{t}, nil
	}
	all, err := st.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(t model.Task) bool { return t.Branch == "" }), nil
}

// ciFetch reads every task's pull request, ciParallel at a time, in task order.
func ciFetch(ctx context.Context, tasks []model.Task) []ciEntry {
	out := make([]ciEntry, len(tasks))
	sem := make(chan struct{}, ciParallel)
	var wg sync.WaitGroup
	now := clock()
	for i, t := range tasks {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			out[i] = ciEntry{Task: t.ID, CIResult: review.FetchCI(ctx, t, now)}
		}()
	}
	wg.Wait()
	return out
}

// ciWithPR keeps the entries with a pull request, and each other line (gh missing, not logged in) once.
func ciWithPR(all []ciEntry) []ciEntry {
	var out []ciEntry
	seen := map[string]bool{}
	for _, e := range all {
		if e.PR != nil {
			out = append(out, e)
		} else if !strings.HasPrefix(e.Note, "no pull request") && !seen[e.Note] {
			seen[e.Note] = true
			out = append(out, e)
		}
	}
	return out
}

func ciPrint(w io.Writer, entries []ciEntry) error {
	if len(entries) == 0 {
		_, err := fmt.Fprintln(w, "no task has a pull request")
		return err
	}
	for _, e := range entries {
		if e.PR == nil {
			if _, err := fmt.Fprintf(w, "%s: %s\n", sanitize.Line(e.Task, 20), e.Note); err != nil {
				return err
			}
			continue
		}
		p := e.PR
		if _, err := fmt.Fprintf(w, "%s  PR #%d  %s  %s  %s\n", sanitize.Line(e.Task, 20), p.Number, p.State, strings.ToLower(p.Mergeable), p.URL); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, c := range p.Checks {
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", c.Name, c.Result, ciDuration(c.Seconds), c.URL)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	return nil
}

func ciDuration(s int64) string {
	if s <= 0 {
		return "-"
	}
	return (time.Duration(s) * time.Second).String()
}

// ciLine is the one line `curia show` prints: the PR and its checks, or why there is none.
func ciLine(r review.CIResult) string {
	if r.Slow {
		return "PR status: still checking"
	}
	if r.PR == nil {
		return "Pull request: " + r.Note
	}
	return "Pull request: " + r.PR.Line() + "  " + r.PR.URL
}

// ciOfTask reads the pull request of the task id names; ok is false when there is no such task.
func ciOfTask(ctx context.Context, st *store.Store, id string) (review.CIResult, bool) {
	t, ok, err := st.GetTask(ctx, id)
	if id == "" || err != nil || !ok {
		return review.CIResult{}, false
	}
	return review.FetchCIWithin(ctx, t, clock(), showCIWait), true
}

// showCIWait is how long `curia show` waits for gh before it says the PR status is still being checked.
var showCIWait = 3 * time.Second
