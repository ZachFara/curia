package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

// The data of the PRs screen, for the web page and the tmux UI alike: each
// repository's pull requests read through gh (read-only, like `curia ci`) and
// cached for webPRsTTL, the phases recorded for them, and the waiting reviews.

// prsRepos are the repositories of the tasks that are not dropped.
func prsRepos(ctx context.Context, st *store.Store) ([]string, error) {
	ts, err := st.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	var repos []string
	for _, t := range ts {
		if t.Repo != "" && t.Status != model.TaskDropped && !slices.Contains(repos, t.Repo) {
			repos = append(repos, t.Repo)
		}
	}
	return repos, nil
}

// prsFetchAll is each repository's pull requests, read in parallel (through the cache), in order.
func prsFetchAll(ctx context.Context, repos []string, now time.Time) []webPRRepo {
	out := make([]webPRRepo, len(repos))
	var wg sync.WaitGroup
	for i, r := range repos {
		wg.Go(func() { out[i] = webPRsRepo(ctx, r, now) })
	}
	wg.Wait()
	return out
}

// prsWarm reads every repository's pull requests once, so the first open of the PRs screen is cached.
func prsWarm(ctx context.Context, st *store.Store) {
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = webTaskCosts(ctx, st, clock()) })
	if repos, err := prsRepos(ctx, st); err == nil {
		prsFetchAll(ctx, repos, clock())
	}
	wg.Wait()
}

// prsFetchNow is each repository's cached pull requests without waiting for gh: one never read
// starts its read in the background and shows a note, and the page reloads itself until it is there.
// The reads are detached from the request (context.Background): they outlive it.
func prsFetchNow(repos []string, now time.Time) (out []webPRRepo, loading bool) {
	for _, r := range repos {
		e, ok := webPRsCached(r)
		if !ok || now.Sub(e.at) >= webPRsTTL {
			webPRsRefresh(context.Background(), r)
		}
		if !ok {
			out, loading = append(out, webPRRepo{Repo: servewebText(filepath.Base(r), 120), Path: r, Note: "Loading pull requests…"}), true
			continue
		}
		out = append(out, e.repo)
	}
	return out, loading
}

// webPRsCached is repo's cache entry, if it has one.
func webPRsCached(repo string) (webPRCached, bool) {
	v, _ := webPRsCache.Load(repo)
	e, ok := v.(webPRCached)
	return e, ok
}

// prsPair is one waiting review and its task.
type prsPair struct {
	Task   model.Task
	Review model.Review
}

// prsPending is the waiting reviews of the project ("" for all, else the repository's base name), up to webPRsPreCap.
func prsPending(ctx context.Context, st *store.Store, project string) ([]prsPair, error) {
	rs, err := st.ListReviews(ctx, store.ReviewFilter{Statuses: []model.ReviewStatus{model.ReviewPending}})
	if err != nil {
		return nil, err
	}
	var out []prsPair
	for _, r := range rs {
		if len(out) == webPRsPreCap {
			break
		}
		t, found, terr := st.GetTask(ctx, r.TaskID)
		if terr != nil {
			return nil, terr
		}
		if !found || t.Status == model.TaskDropped || (project != "" && filepath.Base(t.Repo) != project) {
			continue
		}
		out = append(out, prsPair{t, r})
	}
	return out, nil
}

// prsTaskOfURL maps each pull request URL a review kept to its task.
func prsTaskOfURL(ctx context.Context, st *store.Store) (map[string]string, error) {
	rs, err := st.ListReviews(ctx, store.ReviewFilter{})
	if err != nil {
		return nil, err
	}
	taskOf := map[string]string{}
	for _, r := range rs {
		if r.PRURL != "" {
			taskOf[r.PRURL] = r.TaskID
		}
	}
	return taskOf, nil
}

const (
	webPRsTTL         = time.Minute
	webPRsListLimit   = 10 * time.Second // the cheap list
	webPRsChecksLimit = 40 * time.Second // statusCheckRollup is the slow part (MIT-449)
	webPRsPerRepo     = 15
	webPRsPreCap      = 20
)

type webPR struct {
	Number         int
	Title, Review  string
	State, Summary string
	URL            string // https only, else ""
	Cost           string // what the task behind it cost; filled per page load, never cached
	Phase          string // the phase to record (review.CIPR.Phase)
	updated        string
}

type webPRRepo struct {
	Repo, Note   string // Note: the list failed, nothing to show
	Path         string // the repository path, the key of the recorded phases
	NoteDetail   string // the raw error behind Note
	ChecksNote   string // the list is shown but the checks could not be read
	ChecksDetail string // the raw error behind ChecksNote
	Open, Done   []webPR
	// ShowReview, ShowChecks and ShowCost: the column has a value in some row (webPRsColumns).
	ShowReview, ShowChecks, ShowCost bool
}

// webPRsByNumber orders pull requests newest first.
func webPRsByNumber(a, b webPR) int { return cmp.Compare(b.Number, a.Number) }

// webPRsColumns sets which of a repository's optional columns some row fills; an empty column is hidden.
// Review and Summary hold ui.Cell's dash for an empty value.
func webPRsColumns(r *webPRRepo) {
	dash := ui.Cell("")
	for _, rows := range [][]webPR{r.Open, r.Done} {
		for _, p := range rows {
			r.ShowReview = r.ShowReview || p.Review != dash
			r.ShowCost = r.ShowCost || p.Cost != ""
		}
	}
	for _, p := range r.Open { // only open rows have checks
		r.ShowChecks = r.ShowChecks || p.Summary != dash
	}
}

type webPRCached struct {
	at   time.Time
	repo webPRRepo
}

// webPRsCache holds each repository's last gh answer, by repository path.
var webPRsCache sync.Map

// webPRsProjects are the projects of the repositories, sorted, for the filter, and the repositories
// of the one the query names. An unknown project is ignored: the page shows every repository.
func webPRsProjects(repos []string, query string) ([]servewebRepo, string, []string) {
	var names []string
	for _, r := range repos {
		names = append(names, filepath.Base(r))
	}
	slices.Sort(names)
	names = slices.Compact(names)
	project := query
	if !slices.Contains(names, project) {
		project = ""
	}
	if project != "" {
		repos = slices.DeleteFunc(repos, func(r string) bool { return filepath.Base(r) != project })
	}
	var opts []servewebRepo
	for _, n := range names {
		opts = append(opts, servewebRepo{Value: n, Label: servewebText(n, 40)})
	}
	return opts, project, repos
}

// webPRsRepo is repo's pull requests from the cache. An entry older than webPRsTTL is still
// returned at once while gh is read again in the background (MIT-570); only a repository never
// read waits for gh.
func webPRsRepo(ctx context.Context, repo string, now time.Time) webPRRepo {
	if v, ok := webPRsCache.Load(repo); ok {
		if e, isEntry := v.(webPRCached); isEntry {
			if now.Sub(e.at) >= webPRsTTL {
				webPRsRefresh(context.WithoutCancel(ctx), repo)
			}
			return e.repo
		}
	}
	return webPRsLoad(ctx, repo)
}

// webPRsLoad reads repo through gh and caches the answer, a failure too: the page shows its note
// at once and reads gh again after webPRsTTL, instead of waiting on a slow gh at every load.
func webPRsLoad(ctx context.Context, repo string) webPRRepo {
	out := webPRsFetch(ctx, repo)
	webPRsCache.Store(repo, webPRCached{time.Now(), out})
	return out
}

// webPRsRefreshing holds the repositories whose background read runs, so a stale entry starts one only.
var webPRsRefreshing sync.Map

func webPRsRefresh(ctx context.Context, repo string) {
	if _, busy := webPRsRefreshing.LoadOrStore(repo, true); busy {
		return
	}
	go func() {
		defer webPRsRefreshing.Delete(repo)
		_ = webPRsLoad(ctx, repo)
	}()
}

// webPRsFetch reads the cheap list first, then the checks of the open ones under a longer
// limit. Note or ChecksNote is set when one failed, and then nothing is cached (webPRsRepo).
func webPRsFetch(ctx context.Context, repo string) webPRRepo {
	out := webPRRepo{Repo: servewebText(filepath.Base(repo), 120), Path: repo}
	lctx, cancel := context.WithTimeout(ctx, webPRsListLimit)
	defer cancel()
	raw, err := review.GH(lctx, repo, "pr", "list", "--state", "all", "--limit", "30",
		"--json", "number,title,state,url,reviewDecision,updatedAt")
	var items []json.RawMessage
	if err == nil {
		err = json.Unmarshal(raw, &items)
	}
	if err != nil {
		out.Note, out.NoteDetail = webPlainError("Could not read pull requests from GitHub; it will retry on the next load", err)
		return out
	}
	for _, it := range items {
		var m struct{ Title, ReviewDecision, UpdatedAt string }
		pr, perr := review.ParseCI(it, time.Now())
		if perr != nil || json.Unmarshal(it, &m) != nil {
			continue
		}
		p := webPR{
			Number: pr.Number, Title: servewebText(m.Title, servewebTextLimit), State: strings.ToLower(pr.State),
			Review: strings.ToLower(strings.ReplaceAll(servewebText(m.ReviewDecision, 40), "_", " ")), updated: m.UpdatedAt,
			Phase: pr.Phase(),
		}
		if strings.HasPrefix(pr.URL, "https://") {
			p.URL = pr.URL
		}
		if p.State == "open" {
			out.Open = append(out.Open, p)
		} else {
			out.Done = append(out.Done, p)
		}
	}
	slices.SortStableFunc(out.Done, func(a, b webPR) int { return cmp.Compare(b.updated, a.updated) })
	out.Open, out.Done = out.Open[:min(len(out.Open), webPRsPerRepo)], out.Done[:min(len(out.Done), webPRsPerRepo)]
	slices.SortFunc(out.Open, webPRsByNumber)
	slices.SortFunc(out.Done, webPRsByNumber)
	if len(out.Open) > 0 {
		webPRsChecks(ctx, repo, &out)
	}
	return out
}

// webPRsChecks fills Summary of the open pull requests from one `gh pr list --state open`.
func webPRsChecks(ctx context.Context, repo string, out *webPRRepo) {
	cctx, cancel := context.WithTimeout(ctx, webPRsChecksLimit)
	defer cancel()
	raw, err := review.GH(cctx, repo, "pr", "list", "--state", "open", "--limit", "30",
		"--json", "number,state,mergeable,url,statusCheckRollup")
	var items []json.RawMessage
	if err == nil {
		err = json.Unmarshal(raw, &items)
	}
	if err != nil {
		out.ChecksNote, out.ChecksDetail = webPlainError("Could not read CI checks from GitHub; they are read again on the next load", err)
		return
	}
	line, phase := map[int]string{}, map[int]string{}
	for _, it := range items {
		if pr, perr := review.ParseCI(it, time.Now()); perr == nil {
			line[pr.Number], phase[pr.Number] = servewebText(pr.Line(), 200), pr.Phase()
		}
	}
	for i := range out.Open {
		out.Open[i].Summary = line[out.Open[i].Number]
		if ph := phase[out.Open[i].Number]; ph != "" {
			out.Open[i].Phase = ph
		}
	}
}

// prsRecord notes the phase of every pull request read (the PR watch does too).
func prsRecord(ctx context.Context, st *store.Store, repos []webPRRepo, now time.Time) error {
	for _, r := range repos {
		open := r.Open
		if r.ChecksNote != "" { // the open phases are unknown, not "open": record nothing
			open = nil
		}
		for _, p := range append(slices.Clone(open), r.Done...) {
			if err := st.RecordPRPhase(ctx, r.Path, p.Number, p.Phase, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// webPRsHistory reads the recorded phases of every repository, by "path/number", and the earliest start.
func webPRsHistory(ctx context.Context, st *store.Store, repos []webPRRepo, now time.Time) (map[string][]store.PRPhase, time.Time, error) {
	hist, axis := map[string][]store.PRPhase{}, now
	for _, r := range repos {
		ps, err := st.PRPhases(ctx, r.Path)
		if err != nil {
			return nil, axis, err
		}
		for _, p := range ps {
			k := fmt.Sprintf("%s/%d", r.Path, p.Number)
			hist[k] = append(hist[k], p)
			axis = minTime(axis, p.Start)
		}
	}
	return hist, axis, nil
}
