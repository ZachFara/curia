package usage

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
)

// Text histograms of cost and activity time: one row per task or session, or
// one bar per hour or day. Pure; the commands read the store and print.

const (
	histMaxBuckets = 1000 // --since 30d --over hour is 720
	histMaxLabel   = 24   // runes of a row label
)

// HistRow is one bar of a per-task or per-session histogram.
type HistRow struct {
	Key   string  `json:"key"`
	Value float64 `json:"value"`
}

// Bucket is one bar of a time series; Start is the bucket's first instant.
type Bucket struct {
	Start time.Time `json:"start"`
	Value float64   `json:"value"`
}

// Hist is the rows and, with Over set, the time series.
type Hist struct {
	By      string    `json:"by"`
	Rows    []HistRow `json:"rows"`
	Over    string    `json:"over,omitempty"`
	Buckets []Bucket  `json:"buckets,omitempty"`
}

// bucketStarts lists the starts of the hour or day buckets that cover
// since..now (the first is since's hour or local midnight).
func bucketStarts(over string, since, now time.Time) ([]time.Time, error) {
	var first time.Time
	var next func(time.Time) time.Time
	switch over {
	case "hour":
		first, next = since.Truncate(time.Hour), func(t time.Time) time.Time { return t.Add(time.Hour) }
	case "day":
		y, m, d := since.Date()
		first, next = time.Date(y, m, d, 0, 0, 0, 0, since.Location()), func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	default:
		return nil, fmt.Errorf("--over %q: want day or hour", over)
	}
	var out []time.Time
	for t := first; !t.After(now); t = next(t) {
		if len(out) == histMaxBuckets {
			return nil, fmt.Errorf("--over %s: more than %d bars; shorten --since", over, histMaxBuckets)
		}
		out = append(out, t)
	}
	return out, nil
}

// PointSeries sums values into buckets by their time; points outside
// since..now are dropped.
func PointSeries(pts []Bucket, over string, since, now time.Time) ([]Bucket, error) {
	starts, err := bucketStarts(over, since, now)
	if err != nil {
		return nil, err
	}
	out := make([]Bucket, len(starts))
	for i, s := range starts {
		out[i].Start = s
	}
	for _, p := range pts {
		if p.Start.Before(since) || p.Start.After(now) {
			continue
		}
		i := sort.Search(len(starts), func(i int) bool { return starts[i].After(p.Start) }) - 1
		out[i].Value += p.Value
	}
	return out, nil
}

// SpanSeries sums the seconds of the spans into buckets; a span that crosses
// a boundary is split between the buckets.
func SpanSeries(spans []Span, over string, since, now time.Time) ([]Bucket, error) {
	starts, err := bucketStarts(over, since, now)
	if err != nil {
		return nil, err
	}
	out := make([]Bucket, len(starts))
	for i, s := range starts {
		out[i].Start = s
		end := now
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		for _, sp := range spans {
			if lo, hi := laterOf(sp.Start, laterOf(s, since)), earlierOf(sp.End, earlierOf(end, now)); hi.After(lo) {
				out[i].Value += hi.Sub(lo).Seconds()
			}
		}
	}
	return out, nil
}

// CostHist is the dollars spent in since..now per task or session (by), and
// with over set per hour or day, counting only the selected task and session
// (empty selects all). A session's spend is the rise between its cost
// samples; the first sample counts from zero, a fall counts nothing.
func CostHist(cost []model.CostSample, taskOf map[string]string, by, task, session, over string, since, now time.Time) (Hist, error) {
	if by != "task" && by != "session" {
		return Hist{}, fmt.Errorf("--by %q: want task or session", by)
	}
	h := Hist{By: by, Over: over, Rows: []HistRow{}}
	sums := map[string]float64{}
	var pts []Bucket
	for _, c := range costRises(cost, now) {
		t := taskOf[c.SessionID]
		if c.At.Before(since) || task != "" && t != task || session != "" && c.SessionID != session {
			continue
		}
		key := cmp.Or(map[string]string{"task": t, "session": c.SessionID}[by], "-")
		sums[key] += c.CostUSD
		pts = append(pts, Bucket{Start: c.At, Value: c.CostUSD})
	}
	for k, v := range sums {
		h.Rows = append(h.Rows, HistRow{Key: k, Value: v})
	}
	slices.SortFunc(h.Rows, func(a, b HistRow) int { return cmp.Or(cmp.Compare(b.Value, a.Value), cmp.Compare(a.Key, b.Key)) })
	if over != "" {
		var err error
		h.Buckets, err = PointSeries(pts, over, since, now)
		return h, err
	}
	return h, nil
}

// CostSplitRises is the cost per bucket of the window, in total and per task or session (by), of samples
// that already are one per rise (see CostRises).
func CostSplitRises(rises []model.CostSample, taskOf map[string]string, by, over string, since, now time.Time) ([]Bucket, map[string][]Bucket, error) {
	if by != "task" && by != "session" {
		return nil, nil, fmt.Errorf("--by %q: want task or session", by)
	}
	var all []Bucket
	pts := map[string][]Bucket{}
	for _, c := range rises {
		if c.At.Before(since) {
			continue
		}
		key := cmp.Or(map[string]string{"task": taskOf[c.SessionID], "session": c.SessionID}[by], "-")
		pts[key] = append(pts[key], Bucket{Start: c.At, Value: c.CostUSD})
		all = append(all, Bucket{Start: c.At, Value: c.CostUSD})
	}
	total, err := PointSeries(all, over, since, now)
	if err != nil {
		return nil, nil, err
	}
	per := make(map[string][]Bucket, len(pts))
	for k, p := range pts {
		if per[k], err = PointSeries(p, over, since, now); err != nil {
			return nil, nil, err
		}
	}
	return total, per, nil
}

// CostRises is costRises for readers outside the package: one sample per rise, by session then time.
func CostRises(cost []model.CostSample, now time.Time) []model.CostSample {
	return costRises(cost, now)
}

// costRises turns the cumulative samples into one sample per rise (CostUSD
// is the rise), dropping unbelievable readings, samples after now and falls.
func costRises(cost []model.CostSample, now time.Time) []model.CostSample {
	cost = slices.DeleteFunc(slices.Clone(cost), func(c model.CostSample) bool {
		return c.SessionID == "" || c.At.After(now) || math.IsNaN(c.CostUSD) || c.CostUSD < 0 || c.CostUSD > burnMaxUSD
	})
	slices.SortStableFunc(cost, func(a, b model.CostSample) int {
		return cmp.Or(cmp.Compare(a.SessionID, b.SessionID), a.At.Compare(b.At), cmp.Compare(a.N, b.N))
	})
	prev, prevID := 0.0, ""
	for i, c := range cost {
		if c.SessionID != prevID {
			prev, prevID = 0, c.SessionID
		}
		cost[i].CostUSD, prev = max(c.CostUSD-prev, 0), c.CostUSD
	}
	return slices.DeleteFunc(cost, func(c model.CostSample) bool { return c.CostUSD == 0 })
}

// Lines draws the rows, then the series, as bars that fit width columns,
// each ending with its value in format.
func (h Hist) Lines(width int, format func(float64) string) []string {
	var out []string
	rows := make([]Bucket, 0, len(h.Rows))
	labels := make([]string, 0, len(h.Rows))
	for _, r := range h.Rows {
		labels, rows = append(labels, r.Key), append(rows, Bucket{Value: r.Value})
	}
	out = append(out, bars(labels, rows, width, format)...)
	if len(h.Buckets) == 0 {
		return out
	}
	layout := "01-02 15:00"
	if h.Over == "day" {
		layout = "2006-01-02"
	}
	labels = labels[:0]
	for _, b := range h.Buckets {
		labels = append(labels, b.Start.Format(layout))
	}
	return append(append(out, "per "+h.Over), bars(labels, h.Buckets, width, format)...)
}

// bars is one line per value: padded label, a bar scaled so the largest
// value fills the room left in width, the value. A positive value gets at
// least one block.
func bars(labels []string, vals []Bucket, width int, format func(float64) string) []string {
	lw, vw, top := 0, 0, 0.0
	for i, v := range vals {
		labels[i] = sanitize.Line(labels[i], histMaxLabel) // labels are task titles and session names, which agents can write
		lw, vw, top = max(lw, utf8.RuneCountInString(labels[i])), max(vw, len(format(v.Value))), max(top, v.Value)
	}
	room := max(width-lw-vw-2, 1)
	out := make([]string, len(vals))
	for i, v := range vals {
		n := 0
		if top > 0 && v.Value > 0 {
			n = max(int(math.Round(v.Value/top*float64(room))), 1)
		}
		pad := strings.Repeat(" ", lw-utf8.RuneCountInString(labels[i]))
		out[i] = fmt.Sprintf("%s%s %s%s %s", labels[i], pad, strings.Repeat("█", n), strings.Repeat(" ", room-n), format(v.Value))
	}
	return out
}
