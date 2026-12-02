package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
)

// The Cairn import (roadmap N1, decision D-25): For AI issues of one Cairn project become tasks, read
// through the Cairn CLI (cairn.cli of the config file) and never through its database.
// Everything the CLI prints is untrusted: bounded, parsed and cleaned by internal/task.

const (
	// cairnLimit bounds the whole import, and cairnCallLimit one CLI call.
	cairnLimit     = 2 * time.Minute
	cairnCallLimit = 20 * time.Second
	// cairnImportStatuses are the Cairn statuses that are imported: work not started, and work Cairn shows underway.
	// Done, Canceled and Duplicate are not listed; cairnClose reads them one by one.
	cairnImportStatuses = "Backlog,Inbox,Someday,Todo,Next,In Progress,Delegated,In Review"
)

// --cairn and --project; tests reset them.
var (
	cairnFlag        bool
	cairnProjectFlag string
)

var cairnProjectRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _-]{0,63}$`)

var errCairnOutput = errors.New("output over the cap")

// cairnRun runs the Cairn CLI with args and returns what it printed, at most task.CairnMaxOutput bytes.
// Its error text never holds what the CLI printed.
func cairnRun(ctx context.Context, cli string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, cairnCallLimit)
	defer cancel()
	c := exec.CommandContext(ctx, cli, args...)
	c.WaitDelay = time.Second
	pipe, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = c.Start(); err != nil {
		return nil, fmt.Errorf("cairn.cli did not start: %w", err)
	}
	out, rerr := io.ReadAll(io.LimitReader(pipe, task.CairnMaxOutput+1))
	_, _ = io.Copy(io.Discard, pipe)
	cause := errors.Join(c.Wait(), rerr)
	if len(out) > task.CairnMaxOutput {
		cause = errors.Join(cause, errCairnOutput)
	}
	if cause != nil {
		return nil, fmt.Errorf("cairn.cli %s failed: %w", sanitize.Line(args[0], 20), cause)
	}
	return out, nil
}

// cairnImportCmd imports the For AI issues of --project as tasks of --repo.
func cairnImportCmd(cmd *cobra.Command) error {
	if !cairnProjectRe.MatchString(cairnProjectFlag) {
		return errors.New("--project must be a Cairn project slug or name: letters, digits, space, _ and -, at most 64")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Cairn.CLI == "" {
		return fmt.Errorf("set cairn.cli in %s to the absolute path of the Cairn CLI (taskapp)", configFile("~"))
	}
	logger, closeLog := taskLogger(cfg)
	repo, branch, err := taskMainRepo(cmd.Context(), linearRepoFlag, logger)
	closeLog()
	if err != nil {
		return err
	}
	if branch == "" {
		return fmt.Errorf("HEAD is detached in %s: check out the branch imported tasks start from", sanitize.Line(repo, 200))
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	ctx, cancel := context.WithTimeout(cmd.Context(), cairnLimit)
	defer cancel()
	res, err := cairnSync(ctx, st, cfg.Cairn.CLI, cairnProjectFlag, repo, branch, clock())
	if err != nil {
		return err
	}
	return cairnPrint(cmd.OutOrStdout(), res)
}

// cairnFetch lists the project's For AI issues in the imported statuses, and reads each one and its
// relations: all read-only. It stores nothing; a failed call fails the whole import. Issues it cannot
// read as a task come back as rows saying why.
func cairnFetch(ctx context.Context, cli, project string) (issues []task.CairnIssue, skipped []linearRow, err error) {
	out, err := cairnRun(ctx, cli, "--json", "issue", "list", "--project", project, "--label", task.CairnLabel, "--status", cairnImportStatuses)
	if err != nil {
		return nil, nil, err
	}
	keys, err := task.ParseCairnList(out)
	if err != nil {
		return nil, nil, err
	}
	for _, key := range keys {
		if out, err = cairnRun(ctx, cli, "--json", "issue", "get", key); err != nil {
			return nil, nil, err
		}
		is, perr := task.ParseCairnIssue(out)
		if perr != nil || is.Key != key {
			skipped = append(skipped, linearRow{ref: key, outcome: linearSkipped, note: "issue not understood"})
			continue
		}
		issues = append(issues, is)
	}
	return issues, skipped, nil
}

// cairnBlocks reads the blocks relations of every issue.
func cairnBlocks(ctx context.Context, cli string, issues []task.CairnIssue) ([][2]int64, error) {
	var all [][2]int64
	for _, is := range issues {
		out, err := cairnRun(ctx, cli, "--json", "api", "call", "relations_for_issue", "--args", `{"id":`+strconv.FormatInt(is.ID, 10)+`}`)
		if err != nil {
			return nil, err
		}
		b, err := task.ParseCairnBlocks(out)
		if err != nil {
			return nil, err
		}
		all = append(all, b...)
	}
	return all, nil
}

// cairnStore stores each issue as a task (never touching status), then sets the needs between them.
// blocks are the relations of all issues, by Cairn id.
func cairnStore(ctx context.Context, st *store.Store, issues []task.CairnIssue, blocks [][2]int64, skipped []linearRow, repo, base string, now time.Time) (linearResult, error) {
	var res linearResult
	for _, r := range skipped {
		res.add(r)
	}
	prior, err := linearPrior(ctx, st, repo, model.SourceCairn)
	if err != nil {
		return res, err
	}
	var rows []linearRow
	var kept []task.CairnIssue
	stored := map[string]model.Task{} // by key
	for _, is := range issues {
		row, s, ok, err := cairnStoreOne(ctx, st, is, prior[is.Key], repo, base, now)
		if err != nil {
			return res, fmt.Errorf("store %s: %w (run the import again)", is.Key, err)
		}
		if ok {
			kept = append(kept, is)
			stored[is.Key] = s
		}
		rows = append(rows, row)
	}
	changed, refused := cairnSetNeeds(ctx, st, task.CairnNeeds(kept, blocks), stored, prior)
	for _, row := range rows {
		if changed[row.ref] && row.outcome == linearUnchanged {
			row.outcome = linearUpdated
		}
		if why := refused[row.ref]; why != "" {
			row.note += " (needs not set: " + why + ")"
		}
		res.add(row)
	}
	return res, nil
}

// cairnStoreOne stores one issue and says what happened; ok is false for a skipped issue.
func cairnStoreOne(ctx context.Context, st *store.Store, is task.CairnIssue, before model.Task, repo, base string, now time.Time) (row linearRow, s model.Task, ok bool, err error) {
	row = linearRow{ref: is.Key, outcome: linearSkipped}
	f, reason := task.CairnMap(is)
	t, ps := taskCheck(model.Task{
		Title: f.Title, Body: f.Body, Tags: f.Tags, Priority: f.Priority, Points: f.Points, Repo: repo, BaseBranch: base,
		Status: cmp.Or(is.Stored(), model.TaskBacklog), StartedAt: cairnStarted(is.Status, time.Time{}, now), Source: model.SourceCairn, SourceRef: is.Key, CreatedAt: now,
	}, nil)
	if reason == "" && len(ps) > 0 {
		reason = sanitize.Line(ps[0].Field+" "+ps[0].Problem, 200)
	}
	if reason != "" {
		row.note = reason
		return row, s, false, nil
	}
	s, created, err := st.ImportTask(ctx, t)
	if err != nil {
		return row, s, false, err
	}
	if !created {
		if s, err = cairnFollowStatus(ctx, st, s, is, now); err != nil {
			return row, s, false, err
		}
	}
	switch {
	case created:
		row.outcome = linearImported
	case before.ID != "" && before.Title == s.Title && before.Body == s.Body && slices.Equal(before.Tags, s.Tags) && ptrEq(before.Points, s.Points):
		row.outcome = linearUnchanged
	default:
		row.outcome = linearUpdated
	}
	row.note = s.ID + " " + s.Title
	return row, s, true, nil
}

// cairnFollowStatus moves a stored task to the status Cairn maps to (Stored, "" for none) and sets its started_at
// from Cairn's In Progress. A dropped task stays dropped (Curia's own call, or Cairn closed it). On a conflict the
// latest change wins: Cairn's status is taken only when Cairn changed after the task did (an unknown time counts as
// newer), and the move is noted on the task.
func cairnFollowStatus(ctx context.Context, st *store.Store, s model.Task, is task.CairnIssue, now time.Time) (model.Task, error) {
	want := is.Stored()
	status := want
	if want == "" || want == s.Status || s.Status == model.TaskDropped || (!is.UpdatedAt.IsZero() && !is.UpdatedAt.After(s.UpdatedAt)) {
		status = s.Status
	}
	started := cairnStarted(is.Status, s.StartedAt, now)
	if status == s.Status && started.Equal(s.StartedAt) {
		return s, nil
	}
	return st.UpdateTask(ctx, s.ID, func(t model.Task) (model.Task, error) {
		if status != t.Status {
			t.Notes = cairnNote(t.Notes, now, "Cairn is "+is.Status+": "+string(t.Status)+" -> "+string(status))
			t.UpdatedAt = now
		}
		t.Status, t.StartedAt = status, started
		return t, nil
	})
}

// cairnNote adds one dated line to a task's notes, unless they are full.
func cairnNote(notes string, now time.Time, line string) string {
	line = now.UTC().Format(time.RFC3339) + " cairn sync: " + sanitize.Line(line, 200) + "\n"
	if len(notes)+len(line) > task.MaxBody {
		return notes
	}
	return notes + line
}

// cairnStarted is the started_at Cairn's status gives: now when it is In Progress and cur is zero, cur kept while
// it stays In Progress, zero once Cairn says otherwise. An unknown status ("") leaves cur alone.
func cairnStarted(status string, cur, now time.Time) time.Time {
	switch {
	case status == "In Progress" && cur.IsZero():
		return now
	case status == "In Progress" || status == "":
		return cur
	}
	return time.Time{}
}

// cairnSetNeeds sets each stored task's needs to the tasks of the blocking keys, plus the old needs that
// are Cairn tasks left out of this import (a blocker that moved on in Cairn still blocks). It returns the
// keys whose needs changed, and why the store refused the others (a cycle): those keep their needs.
// shortcut: an edge to a task left out of the import is never removed by a re-import; fix when Cairn relation removal matters.
func cairnSetNeeds(ctx context.Context, st *store.Store, needs map[string][]string, stored map[string]model.Task, prior map[string]model.Task) (changed map[string]bool, refused map[string]string) {
	inSet := map[string]bool{}
	for _, s := range stored {
		inSet[s.ID] = true
	}
	old := map[string]bool{} // ids of Cairn tasks left out of this import
	for _, p := range prior {
		if !inSet[p.ID] {
			old[p.ID] = true
		}
	}
	changed, refused = map[string]bool{}, map[string]string{}
	for key, s := range stored {
		var want []string
		for _, k := range needs[key] {
			want = append(want, stored[k].ID)
		}
		for _, n := range s.Needs {
			if old[n] {
				want = append(want, n)
			}
		}
		sort.Strings(want)
		cur := slices.Sorted(slices.Values(s.Needs))
		if slices.Equal(want, cur) {
			continue
		}
		_, err := st.UpdateTask(ctx, s.ID, func(t model.Task) (model.Task, error) { t.Needs = want; return t, nil })
		if err != nil {
			refused[key] = sanitize.Line(err.Error(), 100)
			continue
		}
		changed[key] = true
	}
	return changed, refused
}

// cairnPrint writes one row per issue and the summary line; every field is clean.
func cairnPrint(w io.Writer, res linearResult) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, r := range res.rows {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", sanitize.Line(r.ref, 24), r.outcome, sanitize.Line(r.note, linearNoteRunes))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "imported %d, updated %d, unchanged %d, skipped %d\n", res.imported, res.updated, res.unchanged, res.skipped)
	return err
}

func ptrEq(a, b *float64) bool { return a == b || (a != nil && b != nil && *a == *b) }
