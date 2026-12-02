package main

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/ui"
)

// Rework: how much of what an agent merged was changed again within 14 days.
//
// shortcut: this counts per file, not per line. For each merged review, the agent's lines are the
// added and deleted lines of the commits reachable from its head between launch and merge; a later
// commit (on the repository's checked-out branch, within 14 days after the merge) that touches the
// same file reworks min(agent lines, later lines) of it. Upgrade to git blame when it matters.
const (
	reworkDays    = 14
	reworkMaxRuns = 30 // merged reviews measured
	reworkBudget  = 8 * time.Second
)

type qRework struct {
	ByProject, ByModel []qReworkRow
	Finding            string
	Few                string // fewer than qMinN merges: one muted line instead of the charts
	Note               string
}

type qReworkRow struct {
	Label        string
	Agent, Again int // lines
	Pct          int
	Width        float64
	Title        string
}

// gitLines runs git log with --numstat and sums added+deleted lines per file.
func gitLines(ctx context.Context, repo string, args ...string) map[string]int {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", repo, "log", "--no-merges", "--numstat", "--format="}, args...)...).Output()
	if err != nil {
		return nil
	}
	lines := map[string]int{}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != 3 {
			continue
		}
		a, _ := strconv.Atoi(f[0]) // "-" (binary) is 0
		d, _ := strconv.Atoi(f[1])
		lines[f[2]] += a + d
	}
	return lines
}

// reworkOf is the agent's lines and the part of them changed again.
func reworkOf(agent, later map[string]int) (total, again int) {
	for f, n := range agent {
		total += n
		again += min(n, later[f])
	}
	return
}

func qualityRework(ctx context.Context, merged []qMerged, now time.Time) qRework {
	ctx, cancel := context.WithTimeout(ctx, reworkBudget)
	defer cancel()
	proj, mdl := map[string]*qReworkRow{}, map[string]*qReworkRow{}
	add := func(m map[string]*qReworkRow, key, label string, total, again int) {
		r := m[key]
		if r == nil {
			r = &qReworkRow{Label: label}
			m[key] = r
		}
		r.Agent, r.Again = r.Agent+total, r.Again+again
	}
	var done int
	for _, m := range merged[:min(len(merged), reworkMaxRuns)] {
		if m.At.After(now.Add(-reworkDays * 24 * time.Hour)) {
			continue // the 14 days are not over yet
		}
		agent := gitLines(ctx, m.Repo, m.Head, "--since="+m.From.Format(time.RFC3339), "--until="+m.At.Format(time.RFC3339))
		later := gitLines(ctx, m.Repo, "HEAD", "^"+m.Head, "--since="+m.At.Format(time.RFC3339), "--until="+m.At.AddDate(0, 0, reworkDays).Format(time.RFC3339))
		total, again := reworkOf(agent, later)
		if total == 0 {
			continue
		}
		done++
		add(proj, m.Repo, ui.RepoName(m.Repo), total, again)
		add(mdl, m.Model, webModelName(m.Model), total, again)
	}
	out := qRework{
		ByProject: reworkRows(proj), ByModel: reworkRows(mdl),
		Note: "Counted per file: lines the agent wrote that a later commit touched in the same file within 14 days, so it can overstate. Merges younger than 14 days are not counted.",
	}
	var t, a int
	for _, r := range out.ByModel {
		t, a = t+r.Agent, a+r.Again
	}
	if t > 0 && done < qMinN {
		out.Few = fmt.Sprintf("%d%% of %d agent lines in %d merges were changed again within 14 days. Too few to chart: it needs %d.", 100*a/t, t, done, qMinN)
	} else if t > 0 {
		out.Finding = fmt.Sprintf("%d%% of %d agent lines in %d merges were changed again within 14 days.", 100*a/t, t, done)
	}
	return out
}

func reworkRows(m map[string]*qReworkRow) []qReworkRow {
	var rows []qReworkRow
	for _, r := range m {
		r.Pct = 100 * r.Again / max(r.Agent, 1)
		r.Width = float64(r.Pct)
		r.Title = fmt.Sprintf("%s: %d of %d lines changed again", r.Label, r.Again, r.Agent)
		rows = append(rows, *r)
	}
	slices.SortFunc(rows, func(a, b qReworkRow) int { return cmp.Or(cmp.Compare(b.Pct, a.Pct), cmp.Compare(a.Label, b.Label)) })
	return rows
}
