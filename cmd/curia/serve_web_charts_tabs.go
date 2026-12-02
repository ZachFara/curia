package main

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The charts screen (docs/web-app.md): one tab per question, one filter bar
// for all of them. A tab is its own serve_web_charts_<key>.go, which calls
// registerChartTab from its init, and webtmpl/charts_<key>.html, which
// defines "tab-<key>". /usage redirects here.

func init() {
	registerWebScreen(webScreen{
		Name: "charts", Path: "/charts", Title: "Charts", Order: 50, Tmpl: chartsTmpl(), Assets: []string{"charts.css", "timeline.css"},
		Page: webCharts, Panels: map[string]webData{"main": webCharts},
	})
}

// chartFilter is the filter bar: a session passes when it matches every set field.
type chartFilter struct {
	Project, Model, Kind string // a repository path, a model id, a task kind; "" is all
	Window               time.Duration
	Since, Now           time.Time
	HideLong             bool            // ?long=hide: leave out the long-runners
	Long                 map[string]bool // their session ids, filled before a tab is built when HideLong
}

// sessionWanted reports whether s passes Project, Model and Kind.
func (f chartFilter) sessionWanted(s model.Session) bool {
	return !f.Long[s.ID] && (f.Project == "" || s.Repo == f.Project) && (f.Model == "" || s.Model == f.Model) &&
		(f.Kind == "" || usage.ActivityTaskType(s.Branch, []string{f.Kind}) == f.Kind)
}

// Href is the /charts link to tab with this filter.
func (f chartFilter) Href(tab string) string {
	q := url.Values{"tab": {tab}, "window": {f.win().Label}}
	for k, v := range map[string]string{"project": f.Project, "model": f.Model, "kind": f.Kind, "long": map[bool]string{true: "hide"}[f.HideLong]} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return "/charts?" + q.Encode()
}

// LongToggle is the link to tab with the long-runners shown or hidden the other way.
func (f chartFilter) LongToggle(tab string) string {
	f.HideLong = !f.HideLong
	return f.Href(tab)
}

// Span is the window in words, for a chart's title: "last 7 days".
func (f chartFilter) Span() string { return f.win().Text }

func (f chartFilter) win() chartWindow {
	if i := slices.IndexFunc(chartWindows, func(w chartWindow) bool { return w.Span == f.Window }); i >= 0 {
		return chartWindows[i]
	}
	return chartWindows[chartDefaultWindow]
}

type chartWindow struct {
	Label, Text string
	Span        time.Duration
}

const chartDefaultWindow = 2 // 7d

var chartWindows = []chartWindow{
	{"1h", "last hour", time.Hour},
	{"24h", "last 24 hours", 24 * time.Hour},
	{"7d", "last 7 days", 7 * 24 * time.Hour},
	{"30d", "last 30 days", 30 * 24 * time.Hour},
	{"90d", "last 90 days", 90 * 24 * time.Hour},
}

// parseChartFilter reads the filter from a query; a window it does not know
// is 7d. Project, Model and Kind are copied as given: chartKnown.clean drops
// a value no session or config knows.
func parseChartFilter(q url.Values, now time.Time) chartFilter {
	w := chartWindows[chartDefaultWindow]
	for _, o := range chartWindows {
		if q.Get("window") == o.Label {
			w = o
		}
	}
	return chartFilter{Project: q.Get("project"), Model: q.Get("model"), Kind: q.Get("kind"), HideLong: q.Get("long") == "hide", Window: w.Span, Since: now.Add(-w.Span), Now: now}
}

// chartKnown is what the filter bar offers: every session's project and
// model, and the configured task kinds.
type chartKnown struct{ Projects, Models, Kinds []servewebRepo }

func chartKnownOf(sessions []model.Session, kinds []string) chartKnown {
	projects, models := map[string]bool{}, map[string]bool{}
	for _, s := range sessions {
		projects[s.Repo], models[s.Model] = true, true
	}
	delete(projects, "")
	delete(models, "")
	var k chartKnown
	for _, p := range slices.Sorted(maps.Keys(projects)) {
		k.Projects = append(k.Projects, servewebRepo{Value: p, Label: servewebText(ui.RepoName(p), 40)})
	}
	slices.SortStableFunc(k.Projects, func(a, b servewebRepo) int { return cmp.Compare(a.Label, b.Label) })
	for _, m := range slices.Sorted(maps.Keys(models)) {
		k.Models = append(k.Models, servewebRepo{Value: m, Label: webModelName(m)})
	}
	for _, t := range kinds {
		k.Kinds = append(k.Kinds, servewebRepo{Value: t, Label: t})
	}
	return k
}

// clean drops a Project, Model or Kind the filter bar does not offer.
func (k chartKnown) clean(f chartFilter) chartFilter {
	has := func(list []servewebRepo, v string) bool {
		return slices.ContainsFunc(list, func(o servewebRepo) bool { return o.Value == v })
	}
	if !has(k.Projects, f.Project) {
		f.Project = ""
	}
	if !has(k.Models, f.Model) {
		f.Model = ""
	}
	if !has(k.Kinds, f.Kind) {
		f.Kind = ""
	}
	return f
}

// chartTab is one tab: Build computes its data in the background and the
// template named Tmpl draws it, with a chartTabView as its dot.
type chartTab struct {
	Key, Title string
	Order      int
	Build      func(ctx context.Context, w *serveWeb, f chartFilter) (any, error)
	Tmpl       string // name of the {{define}} that draws the tab's data
}

// chartTabView is the dot of a tab's template.
type chartTabView struct {
	Tmpl  string
	Data  any // what Build returned
	F     chartFilter
	Q     url.Values // the page's query, for a tab's own switches (Build sees only F, so it builds every variant)
	Write bool
	CSRF  string
}

var chartTabs []chartTab // by Order

// registerChartTab adds a tab; it runs from init, so a bad or repeated key stops the binary at start-up.
func registerChartTab(t chartTab) {
	if t.Key == "" || t.Title == "" || t.Build == nil || t.Tmpl == "" || slices.ContainsFunc(chartTabs, func(o chartTab) bool { return o.Key == t.Key }) {
		panic(fmt.Sprintf("chart tab %q: needs a new key, a title, a build and a template", t.Key))
	}
	chartTabs = append(chartTabs, t)
	slices.SortStableFunc(chartTabs, func(a, b chartTab) int { return a.Order - b.Order })
}

// chartTabOf is the tab with key, else money.
func chartTabOf(key string) chartTab {
	i := slices.IndexFunc(chartTabs, func(t chartTab) bool { return t.Key == key })
	if i < 0 {
		i = slices.IndexFunc(chartTabs, func(t chartTab) bool { return t.Key == "money" })
	}
	return chartTabs[i]
}

// chartsTmpl is every webtmpl/charts*.html, then "chart-tab", which draws the
// tab whose Tmpl it is given: a template cannot call one by a computed name.
func chartsTmpl() string {
	files, err := fs.Glob(servewebFiles, "webtmpl/charts*.html")
	if err != nil {
		panic(err)
	}
	var b, sw strings.Builder
	for _, f := range files {
		b.Write(mustRead(servewebFiles, f))
		if k, ok := strings.CutPrefix(f, "webtmpl/charts_"); ok {
			name := "tab-" + strings.TrimSuffix(k, ".html")
			fmt.Fprintf(&sw, `{{if eq .Tmpl %q}}{{template %q .}}{{end}}`, name, name)
		}
	}
	return b.String() + `{{define "chart-tab"}}` + sw.String() + `{{end}}`
}

// chartsPage is the page: the tab strip, the filter bar and the tab.
type chartsPage struct {
	Tab, Window             string // the tab's key and the window's label, for the filter form
	F                       chartFilter
	Tabs, Windows           []servewebWindowLink
	Projects, Models, Kinds []servewebRepo
	Panel                   string // the page's query, so a refetch of the panel keeps the tab and filter
	View                    chartTabView
	Loading                 bool   // nothing computed yet: the page shows a placeholder
	Updated                 string // "Updated 20s ago", from the cache entry
	Insights                []chartInsight
}

func webCharts(w *serveWeb, c *webCtx) (any, error) {
	sessions, err := w.Store.ListSessions(c.Ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	var kinds []string
	if cfg, err := loadConfig(); err == nil {
		kinds = cfg.Activity.TaskTypes
	}
	known := chartKnownOf(sessions, kinds)
	f := known.clean(parseChartFilter(c.Query, c.Now))
	t := chartTabOf(c.Query.Get("tab"))
	p := chartsPage{
		Tab: t.Key, Window: f.win().Label, F: f, Projects: known.Projects, Models: known.Models, Kinds: known.Kinds,
		View: chartTabView{Tmpl: t.Tmpl, F: f, Q: c.Query, Write: c.Write, CSRF: c.CSRF},
	}
	if len(c.Query) > 0 {
		p.Panel = "?" + c.Query.Encode()
	}
	for _, o := range chartTabs {
		p.Tabs = append(p.Tabs, servewebWindowLink{o.Title, f.Href(o.Key), o.Key == t.Key})
	}
	for _, o := range chartWindows {
		g := f
		g.Window = o.Span
		p.Windows = append(p.Windows, servewebWindowLink{o.Label, g.Href(t.Key), o.Span == f.Window})
	}
	var age time.Duration
	p.View.Data, age, p.Loading = chartCached(w, c, t, f)
	if !p.Loading {
		p.Updated = webAgo(age)
	}
	d, _, _ := chartCached(w, c, chartsInsightsTab, f)
	p.Insights, _ = d.([]chartInsight)
	return p, nil
}

// The tabs take seconds to compute, so a page gets the last answer at once
// and one older than webChartsTTL is recomputed in the background; a cold
// cache shows a placeholder while the first computation runs.
const webChartsTTL = 60 * time.Second

type chartKey struct {
	st                   *store.Store
	tab                  string
	project, model, kind string
	window               time.Duration
	hideLong             bool
}

type chartEntry struct {
	at   time.Time
	data any
}

var chartCache, chartRefreshing sync.Map // by chartKey

// chartCached is the tab's last data and its age; cold is true when there is none yet.
func chartCached(w *serveWeb, c *webCtx, t chartTab, f chartFilter) (data any, age time.Duration, cold bool) {
	key := chartKey{w.Store, t.Key, f.Project, f.Model, f.Kind, f.Window, f.HideLong}
	v, ok := chartCache.Load(key)
	e, _ := v.(chartEntry)
	if !ok || time.Since(e.at) >= webChartsTTL {
		chartRefresh(w, c, t, f, key)
	}
	return e.data, time.Since(e.at), !ok
}

func chartRefresh(w *serveWeb, c *webCtx, t chartTab, f chartFilter, key chartKey) {
	if _, busy := chartRefreshing.LoadOrStore(key, true); busy {
		return
	}
	ctx := context.WithoutCancel(c.Ctx)
	go func() {
		defer chartRefreshing.Delete(key)
		if f.HideLong {
			f.Long = w.longRunners(ctx, f)
		}
		d, err := t.Build(ctx, w, f)
		if err != nil {
			w.Log.Error("serve: chart tab failed", "tab", t.Key, "err", sanitize.Line(err.Error(), 200))
			return
		}
		chartCache.Store(key, chartEntry{time.Now(), d})
	}()
}

// webAgo is "Updated 20s ago" for an age.
func webAgo(d time.Duration) string {
	switch {
	case d < 5*time.Second:
		return "Updated just now"
	case d < time.Minute:
		return fmt.Sprintf("Updated %ds ago", int(d.Seconds()))
	}
	return fmt.Sprintf("Updated %dm ago", int(d.Minutes()))
}
