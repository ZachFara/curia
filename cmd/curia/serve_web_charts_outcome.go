package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
)

// What was finished, the way the owner works (MIT-635): commits on each repository's main line
// (git log), Cairn tickets moved to Done (the Cairn CLI), and the ticket a session worked on,
// read from the MIT-### or T-### its prompts or branch name. Curia's own tasks, reviews and
// pull requests are barely used, so the money and models charts do not hang on them.

// outcomeTTL is how long one repository's git log or one Cairn project's Done list is reused,
// so a chart page never runs git or the Cairn CLI on every load.
const outcomeTTL = 2 * time.Minute

// outcomes is what shipped in the window. A why is set when a source could not be read.
type outcomes struct {
	Merges          []time.Time          // commits on main
	Closed          map[string]time.Time // ticket key -> when Cairn closed it, in the window
	Link            map[string]string    // session id -> the ticket it worked on
	Titles          map[string]string    // ticket key -> its Cairn title, for the Done tickets read
	Commits, Rework int
	GitRead         int // repositories whose git log was read
	GitWhy          string
	CairnWhy        string
}

type outcomeEntry struct {
	at   time.Time
	val  any
	fail error
}

var (
	outcomeMu    sync.Mutex
	outcomeCache = map[string]outcomeEntry{}
)

// outcomeCached returns what load gave for key within outcomeTTL, loading it again after.
func outcomeCached[T any](key string, now time.Time, load func() (T, error)) (T, error) {
	outcomeMu.Lock()
	defer outcomeMu.Unlock()
	if e, ok := outcomeCache[key]; ok && now.Sub(e.at) < outcomeTTL && now.After(e.at) {
		v, _ := e.val.(T)
		return v, e.fail
	}
	v, err := load()
	outcomeCache[key] = outcomeEntry{at: now, val: v, fail: err}
	return v, err
}

var branchTicket = regexp.MustCompile(`(?i)(?:^|[/_-])(mit)-([0-9]{1,7})(?:$|[/_-])`)

// sessionTicket is the ticket or task a session worked on: its Curia task, else the ticket its
// prompts name, else the one in its branch name ("fix/mit-635-x"). "" is none.
func sessionTicket(s model.Session, link map[string]string) string {
	if s.TaskID != "" {
		return s.TaskID
	}
	if k := link[s.ID]; k != "" {
		return k
	}
	if m := branchTicket.FindStringSubmatch(s.Branch); m != nil {
		return strings.ToUpper(m[1]) + "-" + m[2]
	}
	return ""
}

// loadOutcomes reads the commits and the closed tickets for the filter's project (all when "").
func loadOutcomes(ctx context.Context, st *store.Store, f chartFilter, sessions []model.Session) (outcomes, error) {
	cfg, err := loadConfig()
	if err != nil {
		return outcomes{}, err
	}
	o := outcomes{Closed: map[string]time.Time{}, Titles: map[string]string{}}
	if o.Link, err = st.SessionTickets(ctx, f.Now.Add(-90*24*time.Hour)); err != nil {
		return outcomes{}, err
	}
	repos := map[string]bool{}
	for _, r := range cfg.Cairn.Projects {
		repos[r] = true
	}
	for _, s := range sessions {
		if s.Repo != "" && !s.UpdatedAt.Before(f.Since) {
			repos[s.Repo] = true
		}
	}
	o.GitWhy = o.readGit(ctx, f, repos)
	o.CairnWhy = o.readCairn(ctx, f, cfg.Cairn)
	return o, nil
}

// readGit adds the main-line commits of each wanted repository; it returns why one failed, or "".
func (o *outcomes) readGit(ctx context.Context, f chartFilter, repos map[string]bool) (why string) {
	paths := make([]string, 0, len(repos))
	for r := range repos {
		if f.Project == "" || r == f.Project {
			paths = append(paths, r)
		}
	}
	slices.Sort(paths)
	var failed []string
	for _, r := range paths {
		cs, err := outcomeCached(fmt.Sprintf("git|%s|%d", r, f.Window), f.Now, func() ([]gitops.Commit, error) {
			return gitops.MainLog(ctx, r, f.Since)
		})
		if err != nil {
			failed = append(failed, filepath.Base(r)) // skipped: the other repositories still count
			continue
		}
		o.GitRead++
		for _, c := range cs {
			o.Merges = append(o.Merges, c.At)
		}
		o.Commits += len(cs)
		o.Rework += gitops.Rework(cs)
	}
	if len(failed) > 0 {
		why = "git log failed for " + strings.Join(failed, ", ")
	}
	if len(paths) == 0 {
		why = "no repository in this window"
	}
	return why
}

// readCairn adds the Done tickets of each Cairn project whose repository is wanted; it returns
// why they could not be read, or "".
func (o *outcomes) readCairn(ctx context.Context, f chartFilter, c config.Cairn) (why string) {
	if c.CLI == "" {
		return "cairn.cli is not set in the config file"
	}
	slugs := make([]string, 0, len(c.Projects))
	for slug, repo := range c.Projects {
		if (f.Project == "" || repo == f.Project) && cairnProjectRe.MatchString(slug) {
			slugs = append(slugs, slug)
		}
	}
	slices.Sort(slugs)
	for _, slug := range slugs {
		done, err := outcomeCached("cairn|"+slug, f.Now, func() (map[string]doneTicket, error) { return cairnDoneOf(ctx, c.CLI, slug) })
		if err != nil {
			why = "the Cairn CLI failed for " + slug
			continue
		}
		for k, t := range done {
			o.Closed[k] = t.At // every Done ticket: closedPassing cuts to the window
			o.Titles[k] = t.Title
		}
	}
	if len(slugs) == 0 && why == "" {
		why = "no Cairn project is mapped to this repository (cairn.projects)"
	}
	return why
}

type cairnDone struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Updated string `json:"updated"`
}

// doneTicket is a Done ticket: when Cairn last changed it, and its title (untrusted text, cleaned on display).
type doneTicket struct {
	At    time.Time
	Title string
}

// cairnDoneOf lists the Done tickets of one Cairn project, newest first, through the Cairn CLI.
func cairnDoneOf(ctx context.Context, cli, project string) (map[string]doneTicket, error) {
	out, err := cairnRun(ctx, cli, "--json", "issue", "list", "--project", project, "--status", "Done", "--sort", "updated", "--limit", "300")
	if err != nil {
		return nil, err
	}
	var rows []cairnDone
	if len(out) > task.CairnMaxOutput || json.Unmarshal(out, &rows) != nil {
		return nil, errors.New("cairn output not understood")
	}
	got := map[string]doneTicket{}
	for _, r := range rows {
		if at, err := time.Parse(time.RFC3339Nano, r.Updated); err == nil && task.CairnKeyRe.MatchString(r.Key) {
			got[r.Key] = doneTicket{At: at, Title: r.Title}
		}
	}
	return got, nil
}
