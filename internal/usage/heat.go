package usage

import (
	"cmp"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// HeatWindow is the span of the rolling spend rate the composer's grid reads.
const HeatWindow = 10 * time.Minute

// HeatRates is the spend rate (USD per hour) over HeatWindow ending at each
// minute that had any spend, sorted, and the rate ending at now. A session's
// first sample is a baseline, not spend; falls count nothing.
func HeatRates(cost []model.CostSample, now time.Time) (rates []float64, cur float64) {
	const minute = int64(time.Minute / time.Second)
	slices.SortStableFunc(cost, func(a, b model.CostSample) int {
		return cmp.Or(cmp.Compare(a.SessionID, b.SessionID), a.At.Compare(b.At), cmp.Compare(a.N, b.N))
	})
	rise, lo := map[int64]float64{}, int64(math.MaxInt64)
	var prev model.CostSample
	for _, c := range cost {
		p := prev
		prev = c
		if c.SessionID != p.SessionID || c.SessionID == "" || c.At.After(now) || c.CostUSD > burnMaxUSD {
			continue
		}
		if d := c.CostUSD - p.CostUSD; d > 0 {
			m := c.At.Unix() / minute
			rise[m] += d
			lo = min(lo, m)
		}
	}
	perHour := float64(time.Hour / HeatWindow)
	end, w := now.Unix()/minute, int64(HeatWindow/time.Minute)
	for m := lo; m <= end; m++ {
		sum := 0.0
		for k := m - w + 1; k <= m; k++ {
			sum += rise[k]
		}
		if m == end {
			cur = sum * perHour
		}
		if sum > 0 {
			rates = append(rates, sum*perHour)
		}
	}
	slices.Sort(rates)
	return rates, cur
}

// HeatRank is the share of the sorted rates at or below rate (0 when none).
func HeatRank(rates []float64, rate float64) float64 {
	if len(rates) == 0 {
		return 0
	}
	return float64(sort.Search(len(rates), func(i int) bool { return rates[i] > rate })) / float64(len(rates))
}

// Heat maps a rank to 0..1 over the middle 80% of use: p10 and below is 0,
// p90 and above is 1. cpu (load over cores) counts at half weight.
func Heat(rank, cpu float64) float64 {
	return max(min((rank-0.1)/0.8, 1), min(max(cpu, 0), 1)/2, 0)
}
