package usage

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// ModelSplit shares cost over models. A session's cost is the statusline's
// whole-session figure and sub-agent dollars are not recorded, so dollars go
// to the session's model and, for sub-agents started at or after since, tokens
// go to the sub-agent's own model (else its session's). name maps a model id
// to its label. names lists every label with dollars or tokens, dearest first.
func ModelSplit(cost []HistRow, sessions []model.Session, subs map[string][]model.Subagent, since time.Time, name func(string) string) (names []string, usd map[string]float64, tok map[string]int64) {
	modelOf := map[string]string{}
	for _, s := range sessions {
		modelOf[s.ID] = s.Model
	}
	usd, tok = map[string]float64{}, map[string]int64{}
	for _, r := range cost {
		usd[name(modelOf[r.Key])] += r.Value
	}
	for sid, list := range subs {
		for _, sub := range list {
			if !sub.StartedAt.Before(since) {
				tok[name(cmp.Or(sub.Model, modelOf[sid]))] += sub.TokensIn + sub.TokensOut
			}
		}
	}
	seen := map[string]bool{}
	for n := range usd {
		seen[n] = true
	}
	for n, v := range tok {
		seen[n] = seen[n] || v > 0
	}
	names = slices.SortedFunc(maps.Keys(seen), func(a, b string) int {
		return cmp.Or(cmp.Compare(usd[b], usd[a]), cmp.Compare(tok[b], tok[a]), cmp.Compare(a, b))
	})
	return names, usd, tok
}

// TopKeys is the n keys of per with the most cost over all their buckets, dearest first.
func TopKeys(per map[string][]Bucket, n int) []string {
	sum := func(bs []Bucket) (t float64) {
		for _, b := range bs {
			t += b.Value
		}
		return t
	}
	keys := slices.SortedFunc(maps.Keys(per), func(a, b string) int {
		return cmp.Or(cmp.Compare(sum(per[b]), sum(per[a])), cmp.Compare(a, b))
	})
	return keys[:min(len(keys), n)]
}
