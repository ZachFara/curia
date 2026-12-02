package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestChartFilterParseFallsBack(t *testing.T) {
	q := url.Values{"window": {"5y"}, "project": {"/r/gone"}, "model": {"claude-opus-5-5"}, "kind": {"nope"}}
	known := chartKnownOf([]model.Session{{Repo: "/r/api", Model: "claude-opus-5-5"}}, []string{"feat", "fix"})
	f := known.clean(parseChartFilter(q, serveT0))
	if f.Window != 7*24*time.Hour || !f.Since.Equal(serveT0.Add(-f.Window)) || !f.Now.Equal(serveT0) {
		t.Errorf("bad window: %+v; want 7d ending now", f)
	}
	if f.Project != "" || f.Kind != "" || f.Model != "claude-opus-5-5" {
		t.Errorf("filter = %+v; want the unknown project and kind dropped, the known model kept", f)
	}
	g := known.clean(parseChartFilter(url.Values{"window": {"30d"}, "project": {"/r/api"}, "kind": {"feat"}}, serveT0))
	if g.Window != 30*24*time.Hour || g.Project != "/r/api" || g.Kind != "feat" || g.Span() != "last 30 days" {
		t.Errorf("filter = %+v", g)
	}
	if !g.sessionWanted(model.Session{Repo: "/r/api", Branch: "feat/x"}) || g.sessionWanted(model.Session{Repo: "/r/api", Branch: "fix/x"}) || g.sessionWanted(model.Session{Repo: "/r/web", Branch: "feat/x"}) {
		t.Error("sessionWanted does not follow project and kind")
	}
}

// A tab keeps the filter in the tab strip, the window links and the panel's refetch query.
func TestChartsTabCarriesFilter(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	chartsSeed(t, f.st) // a session in /r/api on feat/x
	cookie := f.login(f.device("phone"))
	b := webGetReady(t, f, cookie, "/charts?tab=fun&window=30d&project=/r/api&kind=feat")
	for _, want := range []string{
		"Which days did agents work this year?",
		`href="/charts?kind=feat&amp;project=%2Fr%2Fapi&amp;tab=money&amp;window=30d"`,
		`href="/charts?kind=feat&amp;project=%2Fr%2Fapi&amp;tab=fun&amp;window=24h"`,
		`<a href="/charts?kind=feat&amp;project=%2Fr%2Fapi&amp;tab=fun&amp;window=30d" aria-current="page">Just interesting</a>`,
		`data-panel="charts/main?kind=feat&amp;project=%2Fr%2Fapi&amp;tab=fun&amp;window=30d"`,
		`<option value="/r/api" selected>api</option>`,
		`<input type="hidden" name="window" value="30d">`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("/charts?tab=fun lacks %q", want)
		}
	}
}

func TestChartsUnknownTabIsMoney(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	chartsSeed(t, f.st)
	cookie := f.login(f.device("phone"))
	b := webGetReady(t, f, cookie, "/charts?tab=nope")
	if !strings.Contains(b, "Cost per ticket, last 7 days") || !strings.Contains(b, `aria-current="page">Money</a>`) {
		t.Errorf("/charts?tab=nope is not the money tab: %s", b)
	}
}

// Every tab's template is in the switch that draws it (a misnamed define would draw nothing).
func TestChartTabsHaveTemplates(t *testing.T) {
	src := chartsTmpl()
	for _, tab := range chartTabs {
		if !strings.Contains(src, fmt.Sprintf(`{{if eq .Tmpl %q}}`, tab.Tmpl)) || webScreens.byName("charts").tmpl().Lookup(tab.Tmpl) == nil {
			t.Errorf("tab %q: no template %q in webtmpl/charts_%s.html", tab.Key, tab.Tmpl, tab.Key)
		}
	}
	if len(chartTabs) != 7 {
		t.Errorf("%d tabs; want 7", len(chartTabs))
	}
}

// The CSP has no style-src unsafe-inline, so the browser drops a style attribute: no tab may use one.
func TestChartsTabsUseNoInlineStyle(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	chartsSeed(t, f.st)
	cookie := f.login(f.device("phone"))
	for _, tab := range []string{"money", "attention", "friction", "flow", "quality", "models", "fun"} {
		if b := webGetReady(t, f, cookie, "/charts?tab="+tab); strings.Contains(b, " style=") {
			t.Errorf("/charts?tab=%s holds an inline style attribute", tab)
		}
	}
}

func TestQTopicCellLevel(t *testing.T) {
	p := qTopic{Name: "t", Total: 8, Over: 4, Cells: []qCell{{}, {Total: 4, Over: 0}, {Total: 4, Over: 4}}}
	p.finish([]string{"a", "b", "c"})
	if l := []int{p.Cells[0].Level, p.Cells[1].Level, p.Cells[2].Level}; l[0] != 0 || l[1] != 1 || l[2] != 4 {
		t.Errorf("levels = %v, want [0 1 4]", l)
	}
}
