package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

func TestServewebHeaderShowsCountsNeedsAndSpend(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	ctx := context.Background()
	d := pushTicket(t, f.st, "Pick <b>A</b> or B?", model.ReversCheap, 2)
	if err := f.st.UpsertSession(ctx, model.Session{ID: "s1", Agent: "claude", State: model.StateWorking, Repo: "/r/api", StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.Ingest(ctx, store.Reading{SessionID: "s1", At: serveT0.Add(-20 * time.Minute), CostUSD: new(10.0)}, serveT0.Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.Ingest(ctx, store.Reading{SessionID: "s1", At: serveT0.Add(-time.Minute), CostUSD: new(12.0)}, serveT0.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	b := servewebBody(t, f.do(http.MethodGet, "/charts", cookie, nil))
	for _, want := range []string{
		`data-needs="1"`, `data-needs-title="Pick &lt;b&gt;A&lt;/b&gt; or B?"`,
		`data-badge="/decisions">1</b>`, `href="/charts"`, `$12.00 today`, `$6.00/h now`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if want := `data-needs-path="/decisions/` + d.ID + `"`; !strings.Contains(b, want) { // a notification click opens the item
		t.Errorf("page lacks %s", want)
	}
	p := servewebBody(t, f.do(http.MethodGet, "/p/header/bar", cookie, nil))
	if !strings.Contains(p, `data-badge-for="/decisions"`) || !strings.Contains(p, `$12.00 today`) {
		t.Errorf("panel = %s (decision %s)", p, d.ID)
	}
}
