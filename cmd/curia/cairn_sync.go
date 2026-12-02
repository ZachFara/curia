package main

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
)

// The Cairn sync (owner, 2026-11-29): the import of one Cairn project, by hand (`task import --cairn`) or
// by the monitor every cairn.sync_every for each cairn.projects entry. Cairn to Curia only: the status
// write-back (cairn_status.go) stays as it was.

// cairnClosedMark is the cairn_status of a task whose Cairn issue Cairn closed while an agent still ran:
// the write-back skips it, so Curia never reopens what Cairn closed.
const cairnClosedMark = "closed"

// cairnSync imports the For AI issues of one Cairn project into repo, then lets Cairn closing win.
func cairnSync(ctx context.Context, st *store.Store, cli, project, repo, base string, now time.Time) (linearResult, error) {
	issues, skipped, err := cairnFetch(ctx, cli, project)
	if err != nil {
		return linearResult{}, err
	}
	blocks, err := cairnBlocks(ctx, cli, issues)
	if err != nil {
		return linearResult{}, err
	}
	res, err := cairnStore(ctx, st, issues, blocks, skipped, repo, base, now)
	if err != nil {
		return res, err
	}
	closed, err := cairnClose(ctx, st, cli, repo, issues, now)
	for _, r := range closed {
		res.add(r)
	}
	return res, err
}

// cairnClose reads each open imported task of repo that the import did not list, and applies Cairn's
// closing: a Done issue makes its task done, a Canceled, Duplicate or archived one drops it.
// A task with a live agent is left alone and marked so the write-back cannot reopen the issue; the next
// pass after the agent ends drops it.
// shortcut: one `issue get` per open task not listed, every interval; fine for tens of tasks, batch if it hurts.
func cairnClose(ctx context.Context, st *store.Store, cli, repo string, listed []task.CairnIssue, now time.Time) ([]linearRow, error) {
	prior, err := linearPrior(ctx, st, repo, model.SourceCairn)
	if err != nil {
		return nil, err
	}
	cards, err := taskCards(ctx, st, now)
	if err != nil {
		return nil, err
	}
	live := map[string]bool{} // tasks with a live agent
	for _, c := range cards {
		live[c.Task.ID] = len(c.Sessions) > 0
	}
	var rows []linearRow
	for _, k := range cairnUnlisted(prior, listed) {
		out, err := cairnRun(ctx, cli, "--json", "issue", "get", k)
		if err != nil {
			return rows, err
		}
		is, perr := task.ParseCairnIssue(out)
		if perr != nil || is.Key != k || !is.Closed() {
			continue
		}
		row, err := cairnCloseOne(ctx, st, prior[k], live[prior[k].ID], is, now)
		if err != nil {
			return rows, err
		}
		if row.ref == "" {
			continue
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// cairnUnlisted returns the keys of the open tasks in prior that the import did not list, sorted.
func cairnUnlisted(prior map[string]model.Task, listed []task.CairnIssue) []string {
	inList := map[string]bool{}
	for _, is := range listed {
		inList[is.Key] = true
	}
	var keys []string
	for k, t := range prior {
		if !inList[k] && t.Status != model.TaskDropped && t.Status != model.TaskDone && task.CairnKeyRe.MatchString(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// cairnCloseOne closes t as Cairn did (done or dropped) unless an agent is live on it. A task only started
// (started_at, no live agent) is closed too: that was the stale Running.
func cairnCloseOne(ctx context.Context, st *store.Store, t model.Task, live bool, is task.CairnIssue, now time.Time) (linearRow, error) {
	to := is.Stored()
	row := linearRow{ref: t.SourceRef, outcome: linearUpdated}
	if live {
		_, err := st.ClaimCairnStatus(ctx, t.ID, t.CairnStatus, cairnClosedMark)
		row.outcome, row.note = linearUnchanged, "closed in Cairn, agent still running: left alone"
		return row, err
	}
	_, err := st.UpdateTask(ctx, t.ID, func(x model.Task) (model.Task, error) {
		x.Notes = cairnNote(x.Notes, now, "Cairn is "+is.Status+": "+string(x.Status)+" -> "+string(to))
		x.Status, x.UpdatedAt = to, now
		return x, nil
	})
	row.note = "closed in Cairn: " + string(to)
	return row, err
}

// cairnSync is the monitor job: every cairn.sync_every it runs the import for each cairn.projects entry.
// A failure is logged and tried again next interval; it never fails the tick.
func (e *monitorEnv) cairnSync(ctx context.Context) error {
	c := e.cfg.Cairn
	now := e.now()
	if c.CLI == "" || c.SyncEvery <= 0 || len(c.Projects) == 0 || now.Sub(e.lastCairnSync) < c.SyncEvery {
		return nil
	}
	e.lastCairnSync = now
	slugs := make([]string, 0, len(c.Projects))
	for s := range c.Projects {
		slugs = append(slugs, s)
	}
	slices.Sort(slugs)
	for _, slug := range slugs {
		if err := e.cairnSyncProject(ctx, slug, c.Projects[slug], now); err != nil {
			e.log.Warn("cairn sync failed", "project", slug, "err", sanitize.Line(err.Error(), 300))
		}
	}
	return nil
}

func (e *monitorEnv) cairnSyncProject(ctx context.Context, slug, dir string, now time.Time) error {
	repo, branch, err := taskMainRepo(ctx, dir, e.log)
	if err != nil {
		return err
	}
	if branch == "" {
		return fmt.Errorf("HEAD is detached in %s", sanitize.Line(repo, 200))
	}
	ctx, cancel := context.WithTimeout(ctx, cairnLimit)
	defer cancel()
	_, err = cairnSync(ctx, e.st, e.cfg.Cairn.CLI, slug, repo, branch, now)
	return err
}
